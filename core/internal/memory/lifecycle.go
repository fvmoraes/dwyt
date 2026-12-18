package memory

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Lifecycle (A.21): transitions are deterministic and reversible. Architectural
// decisions do not decay by age; temporaries do. Nothing is ever deleted.
var decayRules = []struct {
	category         string
	dormantAfterDays int64 // 0 = never decays
}{
	{CatDecision, 0},
	{CatConstraint, 0},
	{CatPreference, 0},
	{CatProcedure, 365},
	{CatErrorSolution, 180},
	{CatPending, 30},
	{CatSession, 14},
	{CatCheckpoint, 14},
	{CatNote, 180},
}

// RunDecay applies the dormant transition to stale memories (A.21). Confirmed
// knowledge and permanent categories are exempt. Returns how many memories
// went dormant.
func (e *Engine) RunDecay(projectID string) (int, error) {
	now := time.Now().Unix()
	changed := 0
	for _, rule := range decayRules {
		if rule.dormantAfterDays <= 0 {
			continue
		}
		cutoff := now - rule.dormantAfterDays*86400
		res, err := e.store.db.Exec(
			`UPDATE memory_meta SET state = ? WHERE project_id = ? AND category = ?
			 AND state = 'active' AND confidence != 'confirmed'
			 AND MAX(COALESCE(NULLIF(retrieved_at,0), updated_at), updated_at) < ?`,
			StateDormant, projectID, rule.category, cutoff)
		if err != nil {
			return changed, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed += int(n)
		}
	}
	if changed > 0 {
		_ = e.store.Record("decay", projectID, fmt.Sprintf("dormant=%d", changed))
	}
	return changed, nil
}

// SetState moves a memory between lifecycle states (A.21). Superseded must
// point at its replacement; conflicting pairs keep both sides alive.
func (e *Engine) SetState(id, state, supersededBy string) error {
	switch state {
	case StateActive, StateDormant, StateArchived, StateSuperseded, StateConflicting:
	default:
		return fmt.Errorf("memory: unknown state %q", state)
	}
	if state == StateSuperseded && supersededBy == "" {
		return fmt.Errorf("memory: superseded requires a replacement id")
	}
	_, err := e.store.db.Exec(
		`UPDATE memory_meta SET state = ?, superseded_by = ?, updated_at = ? WHERE id = ?`,
		state, supersededBy, time.Now().Unix(), id)
	if err == nil {
		_ = e.store.Record("state", id, state)
	}
	return err
}

// Consolidation (A.22): deterministic grouping by category + shared entities.
// It creates a structured summary note that points at the originals, which are
// archived (never deleted). Restore brings them back.
type ConsolidationGroup struct {
	Category string   `json:"category"`
	Entities []string `json:"entities"`
	IDs      []string `json:"ids"`
}

// Consolidate merges one group: writes the summary note, archives members,
// and records the operation. The summary is reversible via Restore.
func (e *Engine) Consolidate(projectID string, group ConsolidationGroup, summaryText string) (string, error) {
	if len(group.IDs) < 2 {
		return "", fmt.Errorf("memory: consolidation needs at least two memories")
	}
	if strings.TrimSpace(summaryText) == "" {
		return "", fmt.Errorf("memory: summary text required")
	}
	clean, secrets := e.sanitizer.Sanitize(summaryText)
	now := time.Now().Unix()
	path := fmt.Sprintf("consolidations/%s-%d.md", group.Category, now)
	ids := strings.Join(group.IDs, ", ")
	entities := strings.Join(group.Entities, ", ")
	body := strings.Join([]string{
		"---",
		"category: " + group.Category,
		"epistemic: " + ClassFact,
		"origin: consolidation",
		"scope: " + ScopeProject,
		"state: " + StateActive,
		"sources: " + ids,
		"---",
		"",
		"# Consolidated " + group.Category,
		"",
		clean,
		"",
		"## Sources (archived, restorable)",
		"",
	}, "\n")
	for _, id := range group.IDs {
		m, err := e.store.Get(id)
		if err != nil {
			return "", err
		}
		body += fmt.Sprintf("- [[%s]] \u2014 %s\n", m.Path, m.Title)
	}
	if len(secrets) > 0 {
		body += fmt.Sprintf("\n> sanitized: %d pattern(s) redacted\n", len(secrets))
	}
	m := &Memory{
		ProjectID:  projectID,
		Path:       path,
		Title:      "Consolidated " + group.Category,
		Category:   group.Category,
		Epistemic:  ClassFact,
		Origin:     "consolidation",
		Scope:      ScopeProject,
		Hash:       sha256hex(body),
		MTime:      now,
		Size:       int64(len(body)),
		Words:      countWords(body),
		Entities:   group.Entities,
		Provenance: map[string]string{"sources": ids, "entities": entities},
	}
	m.ID = MemoryID(projectID, path)
	if err := e.writeNote(projectID, path, body); err != nil {
		return "", err
	}
	if e.semantic {
		m.Vector = e.embedder.Embed(Normalize(body))
		m.ModelVersion = ModelVersion
	}
	if err := e.store.UpsertMeta(m, body); err != nil {
		return "", err
	}
	for _, id := range group.IDs {
		if err := e.SetState(id, StateSuperseded, m.ID); err != nil {
			return "", err
		}
	}
	_ = e.store.Record("consolidate", m.ID, ids)
	return m.ID, nil
}

// Restore undoes an archival or superseding move (A.22/A.27).
func (e *Engine) Restore(id string) error {
	return e.SetState(id, StateActive, "")
}

// ── Memory Lint (A.23) ──────────────────────────────────────────────────────

type LintFinding struct {
	Kind    string   `json:"kind"` // broken_link|conflict|stale|no_origin|bad_meta|duplicate
	ID      string   `json:"id,omitempty"`
	Detail  string   `json:"detail"`
	Targets []string `json:"targets,omitempty"`
}

// Lint validates the base and reports — never auto-resolves (A.23).
func (e *Engine) Lint(projectID string) ([]LintFinding, error) {
	findings := []LintFinding{}

	// Broken wikilinks: unresolved targets recorded by the edge table.
	rows, err := e.store.db.Query(
		`SELECT src, dst FROM memory_edges WHERE kind = 'wikilink' AND dst LIKE 'unresolved:%'`)
	if err != nil {
		return findings, err
	}
	for rows.Next() {
		var src, dst string
		if rows.Scan(&src, &dst) == nil {
			findings = append(findings, LintFinding{
				Kind:   "broken_link",
				ID:     src,
				Detail: strings.TrimPrefix(dst, "unresolved:"),
			})
		}
	}
	_ = rows.Close()

	// Conflicts: two active facts/decisions sharing an entity with opposite
	// assertions is hard to prove — flag same-entity pairs for review instead
	// of guessing, exactly as the spec requires.
	type pair struct{ a, b string }
	seenPair := map[pair]bool{}
	erows, err := e.store.db.Query(`
		SELECT e1.src, e2.src FROM memory_edges e1
		JOIN memory_edges e2 ON e1.dst = e2.dst AND e1.kind = e2.kind AND e1.src < e2.src
		JOIN memory_meta m1 ON m1.id = e1.src
		JOIN memory_meta m2 ON m2.id = e2.src
		WHERE e1.kind = 'mentions' AND m1.project_id = ? AND m2.project_id = ?
		  AND m1.category = m2.category AND m1.epistemic IN ('fact','decision')
		  AND m2.epistemic IN ('fact','decision')
		  AND m1.state = 'active' AND m2.state = 'active'
		LIMIT 64`, projectID, projectID)
	if err != nil {
		return findings, err
	}
	for erows.Next() {
		var a, b string
		if erows.Scan(&a, &b) == nil && !seenPair[pair{a, b}] {
			seenPair[pair{a, b}] = true
			findings = append(findings, LintFinding{
				Kind:    "conflict",
				Detail:  "two active memories in the same category share an entity — review",
				Targets: []string{a, b},
			})
		}
	}
	_ = erows.Close()

	// Stale: temporaries past their decay window still marked active.
	cutoff := time.Now().AddDate(0, 0, -30).Unix()
	srows, err := e.store.db.Query(
		`SELECT id, category FROM memory_meta WHERE project_id = ? AND state = 'active'
		 AND category IN ('pending','checkpoint','session') AND updated_at < ?`,
		projectID, cutoff)
	if err != nil {
		return findings, err
	}
	for srows.Next() {
		var id, cat string
		if srows.Scan(&id, &cat) == nil {
			findings = append(findings, LintFinding{Kind: "stale", ID: id, Detail: cat + " older than 30d"})
		}
	}
	_ = srows.Close()

	// No origin: hook captures must carry provenance.
	nrows, err := e.store.db.Query(
		`SELECT id FROM memory_meta WHERE project_id = ? AND origin LIKE 'hook:%'
		 AND (agent = '' OR session = '') AND state = 'active'`, projectID)
	if err != nil {
		return findings, err
	}
	for nrows.Next() {
		var id string
		if nrows.Scan(&id) == nil {
			findings = append(findings, LintFinding{Kind: "no_origin", ID: id, Detail: "hook capture missing agent/session"})
		}
	}
	_ = nrows.Close()

	// Duplicates: same exact hash, both active.
	drows, err := e.store.db.Query(
		`SELECT group_concat(id, ','), hash FROM memory_meta
		 WHERE project_id = ? AND state = 'active' GROUP BY hash HAVING COUNT(*) > 1`,
		projectID)
	if err != nil {
		return findings, err
	}
	for drows.Next() {
		var ids, hash string
		if drows.Scan(&ids, &hash) == nil {
			findings = append(findings, LintFinding{Kind: "duplicate", Detail: ids})
		}
	}
	_ = drows.Close()
	return findings, nil
}

// NoteByPathForLint lets lint answer "does a wikilink target exist" quickly
// without loading bodies.
func (e *Store) PathExists(projectID, relPath string) (bool, error) {
	var one int
	err := e.db.QueryRow(
		`SELECT 1 FROM memory_meta WHERE project_id = ? AND path = ? LIMIT 1`,
		projectID, relPath).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}
