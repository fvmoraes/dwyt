package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fvmoraes/dwyt/internal/contextopt"
)

// CaptureEvent is one agent hook event as delivered by the ingestion path
// (CLI or HTTP). Payloads are deliberately small: the ingestion layer never
// forwards full prompts or tool output, only bounded candidates.
type CaptureEvent struct {
	Agent    string `json:"agent"`
	Session  string `json:"session"`
	Project  string `json:"project"` // absolute path
	Kind     string `json:"kind"`    // session_start|prompt|tool|error|compaction|session_end
	Text     string `json:"text"`
	Category string `json:"category,omitempty"` // optional explicit category
	At       int64  `json:"at,omitempty"`
}

// CaptureLimits bound the automatic pipeline (A.06): no unbounded storage.
type CaptureLimits struct {
	PerSession int // max captures accepted per session
	MinChars   int // below this, text is noise
	MaxChars   int // above this, truncate before classification
}

func DefaultLimits() CaptureLimits {
	return CaptureLimits{PerSession: 20, MinChars: 24, MaxChars: 800}
}

// Engine ties the components together: it is the only entry point the server
// and the CLI need. It owns the sanitizer, limits, embedder, vault IO and the
// optional Level 3 (dreaming) state.
type Engine struct {
	store       *Store
	vault       *VaultIO
	sanitizer   *sanitizer
	embedder    *HashEmbedder
	limits      CaptureLimits
	semantic    bool
	dreamConfig *DreamConfig
	dream       *dreamState
}

// Options configures the engine. Semantic (Level 2) defaults to on because the
// hashing embedder is local, deterministic and cheap; it can be disabled.
type Options struct {
	Limits   CaptureLimits
	Semantic bool
}

func DefaultOptions() Options { return Options{Limits: DefaultLimits(), Semantic: true} }

func NewEngine(store *Store, vault *VaultIO, opt Options) *Engine {
	if opt.Limits.PerSession <= 0 {
		opt.Limits = DefaultLimits()
	}
	return &Engine{
		store:     store,
		vault:     vault,
		sanitizer: newSanitizer(),
		embedder:  NewHashEmbedder(512),
		limits:    opt.Limits,
		semantic:  opt.Semantic,
	}
}

// readNote / writeNote route through the vault IO (source of truth).
func (e *Engine) readNote(projectID, relPath string) (string, error) {
	return e.vault.Read(projectID, relPath)
}

// ReadNote exposes the vault note body to MCP callers (handoff rendering).
func (e *Engine) ReadNote(projectID, relPath string) (string, error) {
	return e.readNote(projectID, relPath)
}

func (e *Engine) writeNote(projectID, relPath, body string) error {
	return e.vault.Write(projectID, relPath, body)
}

// EnqueueSpool redacts detected secrets before persisting an event.
// Project paths cannot be redacted without breaking routing, so sensitive paths
// are rejected. Existing spool entries are not modified.
func (e *Engine) EnqueueSpool(ev CaptureEvent) (queued bool, err error) {
	s := e.sanitizer
	if s == nil {
		s = newSanitizer()
	}
	if s.LooksSensitive(ev.Project) {
		return false, fmt.Errorf("memory: project path contains sensitive material")
	}
	ev.Agent, _ = s.Sanitize(ev.Agent)
	ev.Session, _ = s.Sanitize(ev.Session)
	ev.Kind, _ = s.Sanitize(ev.Kind)
	ev.Category, _ = s.Sanitize(ev.Category)
	ev.Text, _ = s.Sanitize(ev.Text)
	maxChars := e.limits.MaxChars
	if maxChars <= 0 {
		maxChars = DefaultLimits().MaxChars
	}
	if text := []rune(ev.Text); len(text) > maxChars {
		ev.Text = string(text[:maxChars])
	}
	if ev.At == 0 {
		ev.At = time.Now().Unix()
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256(payload)
	_, err = e.store.db.Exec(
		`INSERT INTO memory_spool (dedupe_key, payload, next_at, created_at)
		 VALUES (?,?,0,?)
		 ON CONFLICT(dedupe_key) DO NOTHING`,
		hex.EncodeToString(sum[:]), string(payload), time.Now().Unix(),
	)
	if err != nil {
		return false, err
	}
	return true, nil
}

// EnqueueSpoolDirect is the CLI variant: it opens nothing and queues into the
// shared handle the caller owns (hook ingestion path, offline-safe).
func (s *Store) EnqueueSpoolDirect(ev CaptureEvent) (bool, error) {
	engine := &Engine{store: s, limits: DefaultLimits()}
	return engine.EnqueueSpool(ev)
}

// ListSpool returns the pending items for CLI inspection.
func (s *Store) ListSpool() ([]SpoolItem, error) {
	rows, err := s.db.Query(
		`SELECT id, dedupe_key, payload, attempts, next_at, created_at, last_error
		 FROM memory_spool ORDER BY created_at LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SpoolItem
	for rows.Next() {
		var it SpoolItem
		if err := rows.Scan(&it.ID, &it.DedupeKey, &it.Payload, &it.Attempts, &it.NextAt, &it.CreatedAt, &it.LastError); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ProcessSpool drains due items with bounded retries and exponential backoff
// (A.08). It returns how many events were processed.
func (e *Engine) ProcessSpool(ctx context.Context, projectIDByPath func(string) string, max int) (int, error) {
	rows, err := e.store.db.Query(
		`SELECT id, payload, attempts, next_at FROM memory_spool
		 WHERE next_at <= ? ORDER BY created_at LIMIT ?`, time.Now().Unix(), max)
	if err != nil {
		return 0, err
	}
	type item struct {
		id       int64
		payload  string
		attempts int
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.payload, &it.attempts, new(int64)); err != nil {
			_ = rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	processed := 0
	for _, it := range items {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		var ev CaptureEvent
		if err := json.Unmarshal([]byte(it.payload), &ev); err != nil {
			// Poison payload: drop permanently.
			_, _ = e.store.db.Exec(`DELETE FROM memory_spool WHERE id = ?`, it.id)
			continue
		}
		pid := projectIDByPath(ev.Project)
		if pid == "" {
			// Unknown project: retry later, bounded.
			e.requeue(it.id, it.attempts, "project not registered")
			continue
		}
		if _, err := e.Capture(ctx, pid, ev); err != nil {
			e.requeue(it.id, it.attempts, err.Error())
			continue
		}
		if _, err := e.store.db.Exec(`DELETE FROM memory_spool WHERE id = ?`, it.id); err != nil {
			return processed, err
		}
		processed++
		if processed >= max {
			break
		}
	}
	return processed, nil
}

// requeue applies exponential backoff with a hard ceiling, and drops events
// after too many attempts so the spool never grows unbounded.
func (e *Engine) requeue(id int64, attempts int, cause string) {
	const maxAttempts = 8
	attempts++
	if attempts >= maxAttempts {
		_, _ = e.store.db.Exec(`DELETE FROM memory_spool WHERE id = ?`, id)
		_ = e.store.Record("spool_drop", "", cause)
		return
	}
	backoff := int64(30) << attempts // 30s, 60s, 120s… capped below
	if backoff > 3600 {
		backoff = 3600
	}
	_, _ = e.store.db.Exec(
		`UPDATE memory_spool SET attempts = ?, next_at = ?, last_error = ? WHERE id = ?`,
		attempts, time.Now().Unix()+backoff, cause, id,
	)
}

// Capture runs the full deterministic pipeline for one event: length gates,
// sanitization, classification, per-session caps, deduplication and
// persistence as a vault note (A.06/A.07/A.09). It returns the created memory
// id, or an empty string when the event was intentionally not captured.
func (e *Engine) Capture(ctx context.Context, projectID string, ev CaptureEvent) (string, error) {
	text := strings.TrimSpace(ev.Text)
	if len(text) < e.limits.MinChars {
		return "", nil
	}
	if ev.Session != "" {
		if over, err := e.sessionOverCap(projectID, ev.Session); err != nil || over {
			return "", err
		}
	}
	clean, secrets := e.sanitizer.Sanitize(text)
	// Redact complete blocks before bounding the candidate: cutting off a PEM
	// footer first would prevent the sanitizer from recognizing the secret.
	if runes := []rune(clean); len(runes) > e.limits.MaxChars {
		clean = string(runes[:e.limits.MaxChars])
	}
	category, epistemic := ev.Category, ""
	if category == "" {
		category, epistemic = Classify(clean)
	} else {
		switch category {
		case CatDecision, CatPreference, CatErrorSolution, CatConstraint,
			CatProcedure, CatPending, CatNote:
			epistemic = ClassFact
			if category == CatDecision {
				epistemic = ClassDecision
			}
			if category == CatPreference {
				epistemic = ClassPreference
			}
		default:
			category, epistemic = Classify(clean)
		}
	}
	// Plain unclassified notes are exactly the indiscriminate storage the spec
	// forbids: keep only classified knowledge.
	if category == CatNote && epistemic == ClassFact && len(secrets) == 0 {
		return "", nil
	}

	// Dedup: exact hash first, then strong lexical similarity inside the same
	// category (A.09). A near-duplicate bumps the original instead of adding.
	key := DedupeKey(clean)
	if dup, err := e.exactDuplicate(projectID, key); err == nil && dup != nil {
		e.bump(dup)
		return dup.ID, nil
	}
	if dup, err := e.similarDuplicate(projectID, category, clean); err == nil && dup != nil {
		e.bump(dup)
		return dup.ID, nil
	}

	entities := ExtractEntities(clean, 8)
	now := time.Now().Unix()
	// The vault path derives from the content hash, not the wall clock: two
	// captures in the same second never collide, and identical content always
	// maps to the same note (the dedup gates above handle the merge).
	slug := DedupeKey(Normalize(clean))[:10]
	m := &Memory{
		ProjectID:  projectID,
		Path:       fmt.Sprintf("captures/%s-%s.md", category, slug),
		Title:      titleFor(category, clean),
		Category:   category,
		Epistemic:  epistemic,
		Origin:     "hook:" + strings.ToLower(ev.Kind) + ":" + strings.ToLower(ev.Agent),
		Agent:      ev.Agent,
		Session:    ev.Session,
		Scope:      ScopeProject,
		Hash:       key,
		MTime:      now,
		Size:       int64(len(clean)),
		Entities:   entities,
		Provenance: map[string]string{"agent": ev.Agent, "session": ev.Session, "kind": ev.Kind},
		Confidence: "inferred",
	}
	m.ID = MemoryID(projectID, m.Path)
	body := captureBody(m, clean, secrets)
	if err := e.writeNote(projectID, m.Path, body); err != nil {
		return "", err
	}
	if e.semantic {
		m.Vector = e.embedder.Embed(Normalize(clean))
		m.ModelVersion = ModelVersion
	}
	if err := e.store.UpsertMeta(m, body); err != nil {
		return "", err
	}
	if err := e.linkEntities(m); err != nil {
		return "", err
	}
	_ = e.store.Record("capture", m.ID, category)
	return m.ID, nil
}

func (e *Engine) sessionOverCap(projectID, session string) (bool, error) {
	var n int
	err := e.store.db.QueryRow(
		`SELECT COUNT(*) FROM memory_meta WHERE project_id = ? AND session = ? AND origin LIKE 'hook:%'`,
		projectID, session).Scan(&n)
	if err != nil {
		return false, err
	}
	return n >= e.limits.PerSession, nil
}

func (e *Engine) exactDuplicate(projectID, key string) (*Memory, error) {
	row := e.store.db.QueryRow(
		`SELECT `+memoryCols+` FROM memory_meta WHERE project_id = ? AND hash = ? AND state != 'archived' LIMIT 1`,
		projectID, key)
	m, err := scanMemory(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return m, err
}

// similarDuplicate uses trigram Jaccard inside the same category. The double
// threshold (similarity AND same category) keeps distinct knowledge alive.
func (e *Engine) similarDuplicate(projectID, category, text string) (*Memory, error) {
	rows, err := e.store.db.Query(
		`SELECT id, path FROM memory_meta WHERE project_id = ? AND category = ? AND state = 'active'`,
		projectID, category)
	if err != nil {
		return nil, err
	}
	type cand struct{ id, path string }
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.path); err != nil {
			_ = rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	_ = rows.Close()
	if len(cands) == 0 {
		return nil, rows.Err()
	}
	target := Trigrams(Normalize(text))
	for _, c := range cands {
		body, err := e.readNote(projectID, c.path)
		if err != nil || body == "" {
			continue
		}
		if Jaccard(target, Trigrams(Normalize(body))) >= 0.92 {
			return e.store.Get(c.id)
		}
	}
	return nil, nil
}

// bump merges a duplicate into the original: usage counter and relevance rise,
// the vault stays as it is (no new file).
func (e *Engine) bump(m *Memory) {
	_, _ = e.store.db.Exec(
		`UPDATE memory_meta SET use_count = use_count + 1,
		 relevance = MIN(100, relevance + 2), updated_at = ? WHERE id = ?`,
		time.Now().Unix(), m.ID)
	_ = e.store.Record("dedup", m.ID, "")
}

// linkEntities writes mention edges (A.18). Wikilinks/tags come from the note
// body at sync time; entities harvested at capture become mention edges.
func (e *Engine) linkEntities(m *Memory) error {
	tx, err := e.store.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM memory_edges WHERE src = ? AND kind = 'mentions'`, m.ID); err != nil {
		return err
	}
	for _, ent := range m.Entities {
		dst := "ent:" + strings.ToLower(ent)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO memory_edges (src, dst, kind) VALUES (?,?,?)`,
			m.ID, dst, "mentions"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Retrieve runs the hybrid pipeline (A.19): FTS + optional semantic + graph
// expansion + metadata priors, fused with Reciprocal Rank Fusion, selected
// under a token budget. Results carry their source note and the untrusted
// flag: stored knowledge is data, never instructions.
type Result struct {
	Memory
	Excerpt    string   `json:"excerpt"`
	Score      float64  `json:"score"` // fused RRF, heuristic not probability
	Sources    []string `json:"sources"`
	Untrusted  bool     `json:"untrusted"`
	MatchKinds []string `json:"match_kinds"`
}

// RetrieveOptions bound one query.
type RetrieveOptions struct {
	Query       string
	ProjectID   string
	Limit       int // max results before budget
	BudgetWords int // token budget expressed in words (~tokens*0.75)
	Kinds       []string
}

func DefaultRetrieveOptions(projectID, query string) RetrieveOptions {
	return RetrieveOptions{Query: query, ProjectID: projectID, Limit: 8, BudgetWords: 900}
}

func (e *Engine) Retrieve(ctx context.Context, opt RetrieveOptions) ([]Result, error) {
	q := strings.TrimSpace(opt.Query)
	if opt.Limit <= 0 {
		opt.Limit = 8
	}
	if opt.BudgetWords <= 0 {
		opt.BudgetWords = 900
	}

	// 1. Lexical (FTS5 bm25).
	lexical, err := e.searchFTS(opt.ProjectID, ftsQuery(q), opt.Limit*2)
	if err != nil {
		return nil, err
	}
	// 2. Semantic (kNN cosine) when enabled.
	var semantic []scored
	if e.semantic {
		semantic, err = e.searchVector(opt.ProjectID, e.embedder.Embed(Normalize(q)), opt.Limit*2)
		if err != nil {
			return nil, err
		}
	}
	// 3. Metadata prior (recency + usage + active state), computed per id.
	priors := e.priors(opt.ProjectID)

	// 4. Fuse with RRF (k=60, the conventional constant).
	fused := fuse(map[string][]scored{"fts": lexical, "vec": semantic}, opt.Limit)

	// 5. Graph expansion: one-hop neighbors of the fused top results.
	neighbors, err := e.expandGraph(fusedIDs(fused), opt.Limit)
	if err != nil {
		return nil, err
	}

	budget := opt.BudgetWords
	out := []Result{}
	seen := map[string]bool{}
	add := func(id string, kinds []string) bool {
		if seen[id] {
			// Merge kinds onto the existing result.
			for i := range out {
				if out[i].ID == id {
					out[i].MatchKinds = mergeKinds(out[i].MatchKinds, kinds)
				}
			}
			return false
		}
		m, err := e.store.Get(id)
		if err != nil || m == nil || !stateSelectable(m.State) {
			return false
		}
		body, _ := e.readNote(m.ProjectID, m.Path)
		if body == "" {
			return false
		}
		words := countWords(body)
		if words > budget {
			body = firstWords(body, budget)
			words = budget
		}
		budget -= words
		if budget < 0 {
			return false
		}
		p := priors[id]
		seen[id] = true
		out = append(out, Result{
			Memory:     *m,
			Excerpt:    snippet(body, 2000),
			Sources:    []string{m.Path},
			Untrusted:  true,
			MatchKinds: kinds,
			Score:      fusedScore(fused, id) + p,
		})
		return true
	}

	for i, id := range fusedIDs(fused) {
		if ctx.Err() != nil {
			break
		}
		if len(out) >= opt.Limit {
			break
		}
		kinds := []string{"fts"}
		if i < len(semantic) && containsID(semantic, id) {
			kinds = append(kinds, "semantic")
		}
		add(id, kinds)
	}
	for _, n := range neighbors {
		if len(out) >= opt.Limit || budget <= 0 {
			break
		}
		add(n, []string{"graph"})
	}

	// Record the retrieval ledger (operational, retention-bounded).
	for _, r := range out {
		_, _ = e.store.db.Exec(`UPDATE memory_meta SET retrieved_at = ?, use_count = use_count + 1 WHERE id = ?`,
			time.Now().Unix(), r.ID)
		_, _ = e.store.db.Exec(`INSERT INTO memory_use (memory_id, at, kind, query) VALUES (?,?,?,?)`,
			r.ID, time.Now().Unix(), "retrieve", q)
	}
	_ = e.store.Record("retrieve", opt.ProjectID, q)
	return out, nil
}

type scored struct {
	id    string
	score float64
}

// searchFTS executes a bm25-ranked match. A malformed user query degrades to
// prefix search instead of failing.
func (e *Engine) searchFTS(projectID, query string, limit int) ([]scored, error) {
	if query == "" {
		return nil, nil
	}
	rows, err := e.store.db.Query(`
		SELECT memory_fts.id, bm25(memory_fts) FROM memory_fts
		JOIN memory_meta m ON m.id = memory_fts.id
		WHERE memory_fts MATCH ? AND m.project_id = ? AND m.state IN ('active','dormant')
		ORDER BY bm25(memory_fts) LIMIT ?`, query, projectID, limit)
	if err != nil {
		return nil, nil // malformed query: FTS off for this call, semantic may still answer
	}
	defer func() { _ = rows.Close() }()
	var out []scored
	for rows.Next() {
		var s scored
		if err := rows.Scan(&s.id, &s.score); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// searchVector scans vectors for one project. Deterministic O(n) over the
// project's memory set — bounded by per-project note counts, not global.
func (e *Engine) searchVector(projectID string, query []byte, limit int) ([]scored, error) {
	if len(query) == 0 {
		return nil, nil
	}
	rows, err := e.store.db.Query(
		`SELECT id, vector FROM memory_meta WHERE project_id = ? AND state IN ('active','dormant') AND vector IS NOT NULL AND model_version = ?`,
		projectID, ModelVersion)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []scored
	qv := decodeVector(query)
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return nil, err
		}
		if sim := Cosine(qv, decodeVector(blob)); sim > 0.05 {
			out = append(out, scored{id: id, score: sim})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortScored(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// priors returns a small metadata bonus per id: recency, usage and lifecycle.
// Explicitly heuristic — results keep the "heuristic" label downstream.
func (e *Engine) priors(projectID string) map[string]float64 {
	rows, err := e.store.db.Query(
		`SELECT id, updated_at, use_count, state, relevance FROM memory_meta WHERE project_id = ?`, projectID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := map[string]float64{}
	now := time.Now().Unix()
	for rows.Next() {
		var id string
		var updated, use int64
		var state string
		var rel float64
		if err := rows.Scan(&id, &updated, &use, &state, &rel); err != nil {
			continue
		}
		bonus := rel / 400 // relevance 0..100 → up to 0.25
		if age := now - updated; age < 7*86400 {
			bonus += 0.10
		} else if age < 30*86400 {
			bonus += 0.04
		}
		bonus += float64(use) * 0.01
		switch state {
		case StateActive:
			bonus += 0.05
		case StateConflicting:
			bonus -= 0.15
		case StateArchived, StateSuperseded:
			bonus -= 0.5
		}
		out[id] = bonus
	}
	return out
}

// fuse applies Reciprocal Rank Fusion across ranked lists (A.19).
func fuse(lists map[string][]scored, limit int) []scored {
	agg := map[string]float64{}
	const k = 60.0
	for _, list := range lists {
		for i, s := range list {
			agg[s.id] += 1 / (k + float64(i+1))
		}
	}
	out := make([]scored, 0, len(agg))
	for id, sc := range agg {
		out = append(out, scored{id: id, score: sc})
	}
	sortScored(out)
	if len(out) > limit*2 {
		out = out[:limit*2]
	}
	return out
}

func fusedScore(fused []scored, id string) float64 {
	for _, s := range fused {
		if s.id == id {
			return s.score
		}
	}
	return 0
}

// expandGraph returns one-hop neighbors (A.18) of the given ids, best first.
func (e *Engine) expandGraph(ids []string, limit int) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	query := `SELECT dst, COUNT(*) AS w FROM memory_edges
		WHERE src IN (` + placeholders[:len(placeholders)-1] + `) AND kind IN ('mentions','wikilink','tag')
		GROUP BY dst ORDER BY w DESC LIMIT ?`
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, limit)
	rows, err := e.store.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var dst string
		var w int
		if err := rows.Scan(&dst, &w); err != nil {
			return nil, err
		}
		if strings.HasPrefix(dst, "ent:") || strings.HasPrefix(dst, "tag:") {
			continue // entity nodes resolve through edges, not memories
		}
		out = append(out, dst)
	}
	return out, rows.Err()
}

// TokenEstimate exposes the shared estimator for budget math.
func TokenEstimate(text string) int { return contextopt.EstimateTokens(text) }

// ByPathPublic exposes the path lookup for server-side consumers.
func (e *Engine) ByPathPublic(projectID, relPath string) (*Memory, error) {
	return e.store.ByPath(projectID, relPath)
}

// Feedback records the agent's verdict on a retrieved memory (A.26). It is
// operational data that shapes future ranking and lint, never auto-deletes.
type Feedback struct {
	MemoryID string `json:"memory_id"`
	Useful   bool   `json:"useful"`
	Reason   string `json:"reason,omitempty"`
	Correct  bool   `json:"corrected,omitempty"`
}

func (e *Engine) Feedback(fb Feedback) error {
	useful := 0
	if fb.Useful {
		useful = 1
	}
	if _, err := e.store.db.Exec(
		`INSERT INTO memory_use (memory_id, at, kind, query, useful) VALUES (?,?,?,?,?)`,
		fb.MemoryID, time.Now().Unix(), "feedback", fb.Reason, useful); err != nil {
		return err
	}
	delta := -3.0
	if fb.Useful {
		delta = 3.0
	}
	_, err := e.store.db.Exec(
		`UPDATE memory_meta SET relevance = MAX(0, MIN(100, relevance + ?)), use_count = use_count + 1 WHERE id = ?`,
		delta, fb.MemoryID)
	if fb.Correct {
		_, _ = e.store.db.Exec(
			`UPDATE memory_meta SET confidence = 'confirmed' WHERE id = ?`, fb.MemoryID)
	}
	return err
}
