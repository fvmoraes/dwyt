package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Briefing (A.10): compact session-start context. Selection = pending items +
// recent decisions + hybrid retrieval for the session goal, under a hard token
// budget. Canonical/instruction content that the agent already has is skipped
// by origin, not by guessing what the agent knows.
type Briefing struct {
	GeneratedAt int64    `json:"generated_at"`
	BudgetWords int      `json:"budget_words"`
	Items       []Result `json:"items"`
	Pending     []Result `json:"pending,omitempty"`
	WordsUsed   int      `json:"words_used"`
	Truncated   bool     `json:"truncated"`
}

func (e *Engine) Briefing(ctx context.Context, projectID, goal string, budgetWords int) (*Briefing, error) {
	if budgetWords <= 0 {
		budgetWords = 1200
	}
	out := &Briefing{GeneratedAt: time.Now().Unix(), BudgetWords: budgetWords}
	remaining := budgetWords

	add := func(r Result) bool {
		words := countWords(r.Excerpt)
		if words > remaining {
			remaining = 0
			out.Truncated = true
			return false
		}
		remaining -= words
		out.WordsUsed += words
		out.Items = append(out.Items, r)
		return true
	}

	// 1. Open pending work first — most actionable for a new session.
	pending, err := e.store.db.Query(
		`SELECT id FROM memory_meta WHERE project_id = ? AND category = 'pending' AND state = 'active'
		 ORDER BY updated_at DESC LIMIT 5`, projectID)
	if err == nil {
		for pending.Next() {
			var id string
			if pending.Scan(&id) != nil {
				continue
			}
			if m, err := e.store.Get(id); err == nil && m != nil {
				body, _ := e.readNote(projectID, m.Path)
				r := Result{Memory: *m, Excerpt: snippet(body, 400), Untrusted: true, MatchKinds: []string{"pending"}}
				if !add(r) {
					break
				}
			}
		}
		_ = pending.Close()
	}

	// 2. Recent confirmed decisions (permanent knowledge the agent needs).
	// Bootstrap-synthesized notes are skipped: that knowledge is already
	// available live through dwyt_codebase, and the spec forbids briefing the
	// agent with what its own context already carries.
	drows, err := e.store.db.Query(
		`SELECT id FROM memory_meta WHERE project_id = ? AND category = 'decision' AND state = 'active'
		 AND origin != 'bootstrap'
		 ORDER BY confidence = 'confirmed' DESC, updated_at DESC LIMIT 5`, projectID)
	if err == nil {
		for drows.Next() {
			var id string
			if drows.Scan(&id) != nil {
				continue
			}
			if m, err := e.store.Get(id); err == nil && m != nil {
				body, _ := e.readNote(projectID, m.Path)
				if !add(Result{Memory: *m, Excerpt: snippet(body, 300), Untrusted: true, MatchKinds: []string{"decision"}}) {
					break
				}
			}
		}
		_ = drows.Close()
	}

	// 3. Hybrid retrieval against the session goal (skipped when no goal).
	if goal != "" && remaining > 100 {
		results, err := e.Retrieve(ctx, RetrieveOptions{
			Query: goal, ProjectID: projectID, Limit: 6, BudgetWords: remaining,
		})
		if err == nil {
			for _, r := range results {
				if r.Origin == "bootstrap" {
					continue // already available through dwyt_codebase
				}
				if !add(r) {
					break
				}
			}
		}
	}
	out.Pending = filterKind(out.Items, "pending")
	// The briefing's own token cost is operational data: persisted so the
	// dashboard can show the last measured cost (A.29/A.28).
	_ = e.store.Record("briefing_tokens", projectID, fmt.Sprintf("%d", out.WordsUsed))
	return out, nil
}

func filterKind(items []Result, kind string) []Result {
	var out []Result
	for _, r := range items {
		for _, k := range r.MatchKinds {
			if k == kind {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// Handoff (A.12): structured context transfer. Sanitized before persisting,
// scoped to one project, never carries credentials.
type Handoff struct {
	Path         string   `json:"path,omitempty"`
	Goal         string   `json:"goal"`
	State        string   `json:"state"`
	Decisions    []string `json:"decisions,omitempty"`
	Restrictions []string `json:"restrictions,omitempty"`
	Files        []string `json:"files,omitempty"`
	Changes      []string `json:"changes,omitempty"`
	Pending      []string `json:"pending,omitempty"`
	Tests        []string `json:"tests,omitempty"`
	Next         []string `json:"next,omitempty"`
	FromAgent    string   `json:"from_agent,omitempty"`
	CreatedAt    int64    `json:"created_at,omitempty"`
	Summary      string   `json:"summary,omitempty"`
}

func (h Handoff) render() string {
	join := func(items []string) string {
		if len(items) == 0 {
			return "- —"
		}
		var lines []string
		for _, it := range items {
			lines = append(lines, "- "+it)
		}
		return strings.Join(lines, "\n")
	}
	return strings.Join([]string{
		"---",
		"category: " + CatHandoff,
		"epistemic: " + ClassFact,
		"origin: handoff",
		"agent: " + h.FromAgent,
		"scope: " + ScopeProject,
		"state: " + StateActive,
		"---",
		"",
		"# Handoff: " + h.Goal,
		"",
		"## Goal",
		h.Goal,
		"",
		"## Current state",
		h.State,
		"",
		"## Decisions",
		join(h.Decisions),
		"",
		"## Restrictions",
		join(h.Restrictions),
		"",
		"## Files",
		join(h.Files),
		"",
		"## Changes",
		join(h.Changes),
		"",
		"## Pending",
		join(h.Pending),
		"",
		"## Tests executed",
		join(h.Tests),
		"",
		"## Next steps",
		join(h.Next),
		"",
	}, "\n")
}

// SaveHandoff sanitizes, writes the note and indexes it (A.12).
func (e *Engine) SaveHandoff(projectID string, h Handoff) (*Memory, error) {
	h.Goal = firstLine(h.Goal)
	if strings.TrimSpace(h.Goal) == "" {
		return nil, fmt.Errorf("memory: handoff requires a goal")
	}
	now := time.Now().Unix()
	h.CreatedAt = now
	path := fmt.Sprintf("handoffs/%d-%s.md", now, slugify(h.Goal))
	// Sanitize every field through one body render + scan.
	body := e.sanitizeHandoff(h)
	h2 := h
	h2.Summary, _ = e.sanitizer.Sanitize(h.Goal)
	m := &Memory{
		ProjectID:  projectID,
		Path:       path,
		Title:      "Handoff: " + h2.Summary,
		Category:   CatHandoff,
		Epistemic:  ClassFact,
		Origin:     "handoff",
		Agent:      h.FromAgent,
		Scope:      ScopeProject,
		Hash:       sha256hex(body),
		MTime:      now,
		Size:       int64(len(body)),
		Words:      countWords(body),
		Entities:   ExtractEntities(body, 10),
		Provenance: map[string]string{"agent": h.FromAgent},
	}
	m.ID = MemoryID(projectID, path)
	if err := e.writeNote(projectID, path, body); err != nil {
		return nil, err
	}
	if e.semantic {
		m.Vector = e.embedder.Embed(Normalize(body))
		m.ModelVersion = ModelVersion
	}
	if err := e.store.UpsertMeta(m, body); err != nil {
		return nil, err
	}
	_ = e.store.Record("handoff", m.ID, h.FromAgent)
	m.Body = body
	return m, nil
}

// sanitizeHandoff renders and redacts the handoff body.
func (e *Engine) sanitizeHandoff(h Handoff) string {
	clean, _ := e.sanitizer.Sanitize(h.render())
	return clean
}

// LatestHandoff returns the most recent handoff for a project (resume path).
func (e *Engine) LatestHandoff(projectID string) (*Memory, error) {
	row := e.store.db.QueryRow(
		`SELECT `+memoryCols+` FROM memory_meta
		 WHERE project_id = ? AND category = ? AND state = 'active'
		 ORDER BY updated_at DESC LIMIT 1`, projectID, CatHandoff)
	m, err := scanMemory(row)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Checkpoint (A.13): a compact continuity snapshot taken before a context
// compaction. Hard cap 512 tokens; the compaction itself stays untouched.
func (e *Engine) SaveCheckpoint(projectID, agent, session, goal, pending string) (*Memory, error) {
	text := strings.TrimSpace(goal)
	if text == "" {
		return nil, nil
	}
	if TokenEstimate(pending) > 512 {
		pending = firstWords(pending, 380)
	}
	cleanGoal, _ := e.sanitizer.Sanitize(text)
	cleanPending, _ := e.sanitizer.Sanitize(pending)
	now := time.Now().Unix()
	path := fmt.Sprintf("90-sessions/checkpoint-%d.md", now)
	body := strings.Join([]string{
		"---",
		"category: " + CatCheckpoint,
		"origin: hook:compaction:" + strings.ToLower(agent),
		"agent: " + agent,
		"session: " + session,
		"scope: " + ScopeSession,
		"state: " + StateActive,
		"---",
		"",
		"# Checkpoint before compaction",
		"",
		cleanGoal,
		"",
		cleanPending,
		"",
	}, "\n")
	m := &Memory{
		ProjectID:  projectID,
		Path:       path,
		Title:      "Checkpoint " + cleanGoal,
		Category:   CatCheckpoint,
		Epistemic:  ClassTemporary,
		Origin:     "hook:compaction:" + strings.ToLower(agent),
		Agent:      agent,
		Session:    session,
		Scope:      ScopeSession,
		Hash:       sha256hex(body),
		MTime:      now,
		Size:       int64(len(body)),
		Words:      countWords(body),
		Provenance: map[string]string{"agent": agent, "session": session},
	}
	m.ID = MemoryID(projectID, path)
	if err := e.writeNote(projectID, path, body); err != nil {
		return nil, err
	}
	if err := e.store.UpsertMeta(m, body); err != nil {
		return nil, err
	}
	_ = e.store.Record("checkpoint", m.ID, agent)
	return m, nil
}

// Messages (A.26): lightweight async notes between agents, project-scoped.
type Message struct {
	ID        int64  `json:"id,omitempty"`
	FromAgent string `json:"from_agent,omitempty"`
	ToAgent   string `json:"to_agent,omitempty"`
	Kind      string `json:"kind"` // request|result|warning|blocker|pending|handoff
	Body      string `json:"body"`
	At        int64  `json:"at,omitempty"`
	Resolved  bool   `json:"resolved"`
}

func (e *Engine) SendMessage(projectID string, msg Message) (int64, error) {
	switch msg.Kind {
	case "request", "result", "warning", "blocker", "pending", "handoff":
	default:
		return 0, fmt.Errorf("memory: unknown message kind %q", msg.Kind)
	}
	clean, _ := e.sanitizer.Sanitize(msg.Body)
	now := time.Now().Unix()
	res, err := e.store.db.Exec(
		`INSERT INTO memory_messages (project_id, from_agent, to_agent, kind, body, at)
		 VALUES (?,?,?,?,?,?)`,
		projectID, msg.FromAgent, msg.ToAgent, msg.Kind, clean, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

func (e *Engine) OpenMessages(projectID string, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := e.store.db.Query(
		`SELECT id, from_agent, to_agent, kind, body, at, resolved FROM memory_messages
		 WHERE project_id = ? AND resolved = 0 ORDER BY at DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Message{}
	for rows.Next() {
		var m Message
		var resolved int
		if err := rows.Scan(&m.ID, &m.FromAgent, &m.ToAgent, &m.Kind, &m.Body, &m.At, &resolved); err != nil {
			return nil, err
		}
		m.Resolved = resolved == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

func (e *Engine) ResolveMessage(id int64) error {
	_, err := e.store.db.Exec(`UPDATE memory_messages SET resolved = 1 WHERE id = ?`, id)
	return err
}

// ── Versioning, export, restore (A.27) ──────────────────────────────────────

type Version struct {
	Version int    `json:"version"`
	At      int64  `json:"at"`
	Body    string `json:"body"`
}

func (e *Engine) Versions(memoryID string) ([]Version, error) {
	rows, err := e.store.db.Query(
		`SELECT version, at, body FROM memory_versions WHERE memory_id = ? ORDER BY version DESC`,
		memoryID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Version{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Version, &v.At, &v.Body); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RestoreVersion rewrites the vault note with a historical body and bumps the
// index (the note keeps its path; a new version row is created by UpsertMeta).
func (e *Engine) RestoreVersion(projectID, memoryID string, version int) error {
	var body string
	err := e.store.db.QueryRow(
		`SELECT body FROM memory_versions WHERE memory_id = ? AND version = ?`,
		memoryID, version).Scan(&body)
	if err != nil {
		return fmt.Errorf("memory: version %d not found: %w", version, err)
	}
	m, err := e.store.Get(memoryID)
	if err != nil {
		return err
	}
	if err := e.writeNote(projectID, m.Path, body); err != nil {
		return err
	}
	f := NoteFile{Path: m.Path, Title: m.Title, MTime: time.Now().Unix(), Size: int64(len(body))}
	return e.indexNote(projectID, memoryID, f, body)
}

// Export dumps the index metadata (not bodies — the vault owns those) as a
// portable JSONL line set. Opt-in tooling, never automatic (A.25/A.27).
func (e *Engine) Export(projectID string) (string, error) {
	rows, err := e.store.db.Query(
		`SELECT id, path, title, category, epistemic, origin, agent, session, scope,
		 state, version, use_count, relevance, confidence, entities, provenance, updated_at
		 FROM memory_meta WHERE project_id = ? ORDER BY path`, projectID)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var m Memory
		var entities, provenance string
		if err := rows.Scan(&m.ID, &m.Path, &m.Title, &m.Category, &m.Epistemic, &m.Origin,
			&m.Agent, &m.Session, &m.Scope, &m.State, &m.Version, &m.UseCount, &m.Relevance,
			&m.Confidence, &entities, &provenance, &m.UpdatedAt); err != nil {
			return "", err
		}
		_ = json.Unmarshal([]byte(entities), &m.Entities)
		_ = json.Unmarshal([]byte(provenance), &m.Provenance)
		line, err := json.Marshal(m)
		if err != nil {
			return "", err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String(), rows.Err()
}

// ── Engine stats for the dashboard (A.29) ───────────────────────────────────

type EngineStats struct {
	Total              int            `json:"total"`
	ByState            map[string]int `json:"by_state"`
	ByCategory         map[string]int `json:"by_category"`
	Captures           int            `json:"captures_auto"`
	QueriesLexical     int            `json:"queries_lexical"`
	QueriesSemantic    int            `json:"queries_semantic"`
	Handoffs           int            `json:"handoffs"`
	Consolidations     int            `json:"consolidations"`
	Duplicates         int            `json:"duplicates_found"`
	RetrieveP50Ms      float64        `json:"retrieve_p50_ms"`
	LastBriefingTokens int            `json:"last_briefing_tokens"`
	SpoolPending       int            `json:"spool_pending"`
	MessagesOpen       int            `json:"messages_open"`
	StorageBytes       int64          `json:"storage_bytes"`
	SemanticEnabled    bool           `json:"semantic_enabled"`
	EmbedModel         string         `json:"embed_model"`
	Dreaming           string         `json:"dreaming"` // off|enabled
	GraphEdges         int            `json:"graph_edges"`
}

func (e *Engine) Stats(projectID string) (*EngineStats, error) {
	s := &EngineStats{
		ByState:         map[string]int{},
		ByCategory:      map[string]int{},
		SemanticEnabled: e.semantic,
		EmbedModel:      ModelVersion,
		Dreaming:        e.dreamingLabel(),
	}
	if e.dreamConfig != nil && e.dreamConfig.Enabled {
		s.Dreaming = "enabled"
	}
	count := func(query string, args ...any) (int, error) {
		var n int
		err := e.store.db.QueryRow(query, args...).Scan(&n)
		return n, err
	}
	s.Total, _ = count(`SELECT COUNT(*) FROM memory_meta WHERE project_id = ?`, projectID)
	rows, err := e.store.db.Query(
		`SELECT category, COUNT(*) FROM memory_meta WHERE project_id = ? GROUP BY category`, projectID)
	if err == nil {
		for rows.Next() {
			var c string
			var n int
			if rows.Scan(&c, &n) == nil {
				s.ByCategory[c] = n
			}
		}
		_ = rows.Close()
	}
	s.ByState, _ = e.store.CountByState(projectID)
	s.Captures, _ = count(`SELECT COUNT(*) FROM memory_meta WHERE project_id = ? AND origin LIKE 'hook:%'`, projectID)
	s.Handoffs, _ = count(`SELECT COUNT(*) FROM memory_meta WHERE project_id = ? AND category = 'handoff'`, projectID)
	s.Consolidations, _ = count(`SELECT COUNT(*) FROM memory_meta WHERE project_id = ? AND origin = 'consolidation'`, projectID)
	s.QueriesLexical, _ = count(`SELECT COUNT(DISTINCT query) FROM memory_use WHERE kind = 'retrieve' AND at > ?`, time.Now().AddDate(0, 0, -7).Unix())
	// Semantic queries are the subset of retrieves where a semantic match fired.
	s.QueriesSemantic, _ = count(`SELECT COUNT(*) FROM memory_events WHERE kind = 'retrieve_semantic' AND at > ?`,
		time.Now().AddDate(0, 0, -7).Unix())
	s.Duplicates, _ = count(`SELECT COUNT(*) FROM (SELECT hash FROM memory_meta WHERE project_id = ? AND state = 'active' GROUP BY hash HAVING COUNT(*) > 1)`, projectID)
	s.SpoolPending, _ = count(`SELECT COUNT(*) FROM memory_spool WHERE next_at <= ?`, time.Now().Unix())
	s.MessagesOpen, _ = count(`SELECT COUNT(*) FROM memory_messages WHERE project_id = ? AND resolved = 0`, projectID)
	var bytes int64
	_ = e.store.db.QueryRow(`SELECT COALESCE(SUM(size),0) FROM memory_meta WHERE project_id = ?`, projectID).Scan(&bytes)
	s.StorageBytes = bytes
	_ = e.store.db.QueryRow(`SELECT COUNT(*) FROM memory_edges WHERE src IN (SELECT id FROM memory_meta WHERE project_id = ?)`,
		projectID).Scan(&s.GraphEdges)
	// Retrieval latency p50 from the last hundred recorded measures.
	var lat []float64
	lrows, err := e.store.db.Query(
		`SELECT detail FROM memory_events WHERE kind = 'retrieve_ms' AND ref = ? ORDER BY at DESC LIMIT 100`, projectID)
	if err == nil {
		for lrows.Next() {
			var d string
			if lrows.Scan(&d) == nil {
				var v float64
				if _, err := fmt.Sscanf(d, "%f", &v); err == nil {
					lat = append(lat, v)
				}
			}
		}
		_ = lrows.Close()
	}
	if len(lat) > 0 {
		sortFloats(lat)
		s.RetrieveP50Ms = lat[len(lat)/2]
	}
	// Last measured briefing cost (A.29: operational cost, real not estimated).
	var lastBriefing string
	if err := e.store.db.QueryRow(
		`SELECT detail FROM memory_events WHERE kind = 'briefing_tokens' AND ref = ? ORDER BY at DESC LIMIT 1`,
		projectID).Scan(&lastBriefing); err == nil {
		if v, convErr := strconv.Atoi(lastBriefing); convErr == nil {
			s.LastBriefingTokens = v
		}
	}
	return s, nil
}

func sortFloats(v []float64) {
	sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func slugify(s string) string {
	n := Normalize(s)
	words := strings.Fields(n)
	if len(words) > 5 {
		words = words[:5]
	}
	return strings.Join(words, "-")
}
