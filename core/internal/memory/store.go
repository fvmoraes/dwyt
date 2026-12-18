// Package memory implements DWYT's Native Memory Engine: a deterministic,
// offline-first index over the Obsidian vaults that the dwyt_obsidian MCP
// serves. The Markdown files remain the source of truth — every table here is
// a rebuildable index, except two explicitly operational ledgers (retrieval
// use and processing events) which only record engine history, never
// knowledge itself.
//
// Architecture rules mirrored from the product spec:
//   - capture / sanitize / classify / persist / index / retrieve / relate /
//     consolidate / version / expire, each as a small deterministic component;
//   - no extra processes, no external services at the fundamental level;
//   - Level 2 (semantic) uses a local, dependency-free feature-hashing
//     embedder behind a small interface, and can be turned off;
//   - Level 3 (cognitive, LLM) is disabled until the user opts in.
package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Schema version of the memory engine's own tables. Bump when a rebuild of
// derived data is required; migrations are idempotent and additive.
const schemaVersion = 1

// State values of the memory lifecycle (A.21). Transitions are reversible;
// nothing is ever deleted automatically.
const (
	StateActive      = "active"
	StateDormant     = "dormant"
	StateArchived    = "archived"
	StateSuperseded  = "superseded"
	StateConflicting = "conflicting"
)

// Epistemic classes (A.07): what kind of claim the memory makes.
const (
	ClassFact       = "fact"
	ClassHypothesis = "hypothesis"
	ClassPreference = "preference"
	ClassSuggestion = "suggestion"
	ClassDecision   = "decision"
	ClassTemporary  = "temporary"
)

// Categories aligned with the existing vault areas (A.06/A.07).
const (
	CatDecision      = "decision"
	CatPreference    = "preference"
	CatErrorSolution = "error_solution"
	CatConstraint    = "constraint"
	CatProcedure     = "procedure"
	CatPending       = "pending"
	CatNote          = "note"
	CatSession       = "session"
	CatHandoff       = "handoff"
	CatCheckpoint    = "checkpoint"
	CatBootstrap     = "bootstrap"
)

// Scopes (A.25).
const (
	ScopeSession  = "session"
	ScopeProject  = "project"
	ScopePersonal = "personal"
	ScopeGlobal   = "global"
)

// ModelVersion identifies the embedder that produced a stored vector, so a
// format change can trigger a clean reindex instead of silent garbage.
const ModelVersion = "hash-v1"

// Memory is one indexed unit of knowledge. Path points at the Markdown note
// inside the project vault — the durable artifact.
type Memory struct {
	ID           string            `json:"id"`
	ProjectID    string            `json:"project_id"`
	Path         string            `json:"path"`
	Title        string            `json:"title"`
	Category     string            `json:"category"`
	Epistemic    string            `json:"epistemic"`
	Origin       string            `json:"origin"`
	Agent        string            `json:"agent,omitempty"`
	Session      string            `json:"session,omitempty"`
	Scope        string            `json:"scope"`
	State        string            `json:"state"`
	Version      int               `json:"version"`
	Superseded   string            `json:"superseded_by,omitempty"`
	Words        int               `json:"words"`
	Hash         string            `json:"hash"`
	MTime        int64             `json:"mtime"`
	Size         int64             `json:"size"`
	CreatedAt    int64             `json:"created_at"`
	UpdatedAt    int64             `json:"updated_at"`
	RetrievedAt  int64             `json:"retrieved_at,omitempty"`
	UseCount     int               `json:"use_count"`
	Relevance    float64           `json:"relevance"`
	Confidence   string            `json:"confidence"` // confirmed | inferred (heuristic)
	Entities     []string          `json:"entities,omitempty"`
	Provenance   map[string]string `json:"provenance,omitempty"`
	Vector       []byte            `json:"-"`
	ModelVersion string            `json:"model_version,omitempty"`
	Body         string            `json:"-"` // only loaded for FTS/snippets
}

// Event is the processing log entry (A.03/A.27) — engine history, not knowledge.
type Event struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Kind   string `json:"kind"` // capture|dedup|consolidate|decay|lint|restore|dream|error
	Ref    string `json:"ref,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// SpoolItem is one queued capture waiting for processing (A.08).
type SpoolItem struct {
	ID        int64  `json:"id"`
	DedupeKey string `json:"dedupe_key"`
	Payload   string `json:"payload"`
	Attempts  int    `json:"attempts"`
	NextAt    int64  `json:"next_at"`
	CreatedAt int64  `json:"created_at"`
	LastError string `json:"last_error,omitempty"`
}

// Store owns the memory engine's SQLite tables. It shares the daemon's WAL
// connection so a CLI writer (hook ingestion) can coexist.
type Store struct {
	db *sql.DB
}

// New opens (and migrates) the memory engine schema on the given handle.
func New(db *sql.DB) (*Store, error) {
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("memory schema: %w", err)
	}
	return s, nil
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS memory_meta (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			path TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'note',
			epistemic TEXT NOT NULL DEFAULT 'fact',
			origin TEXT NOT NULL DEFAULT 'manual',
			agent TEXT NOT NULL DEFAULT '',
			session TEXT NOT NULL DEFAULT '',
			scope TEXT NOT NULL DEFAULT 'project',
			state TEXT NOT NULL DEFAULT 'active',
			version INTEGER NOT NULL DEFAULT 1,
			superseded_by TEXT NOT NULL DEFAULT '',
			words INTEGER NOT NULL DEFAULT 0,
			hash TEXT NOT NULL,
			mtime INTEGER NOT NULL,
			size INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			retrieved_at INTEGER NOT NULL DEFAULT 0,
			use_count INTEGER NOT NULL DEFAULT 0,
			relevance REAL NOT NULL DEFAULT 50,
			confidence TEXT NOT NULL DEFAULT 'inferred',
			entities TEXT NOT NULL DEFAULT '[]',
			provenance TEXT NOT NULL DEFAULT '{}',
			vector BLOB,
			model_version TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_memory_path ON memory_meta(project_id, path)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_state ON memory_meta(project_id, state)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(
			id UNINDEXED, title, body, tokenize='unicode61 remove_diacritics 2'
		)`,
		`CREATE TABLE IF NOT EXISTS memory_edges (
			src TEXT NOT NULL,
			dst TEXT NOT NULL,
			kind TEXT NOT NULL,
			PRIMARY KEY (src, dst, kind)
		)`,
		`CREATE TABLE IF NOT EXISTS memory_versions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			memory_id TEXT NOT NULL,
			version INTEGER NOT NULL,
			body TEXT NOT NULL,
			meta TEXT NOT NULL,
			at INTEGER NOT NULL,
			UNIQUE (memory_id, version)
		)`,
		// Operational ledgers — not rebuildable from Markdown, retention-bounded.
		`CREATE TABLE IF NOT EXISTS memory_use (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			memory_id TEXT NOT NULL,
			at INTEGER NOT NULL,
			kind TEXT NOT NULL DEFAULT 'retrieve',
			query TEXT NOT NULL DEFAULT '',
			useful INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_use ON memory_use(memory_id, at)`,
		`CREATE TABLE IF NOT EXISTS memory_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			at INTEGER NOT NULL,
			kind TEXT NOT NULL,
			ref TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_events ON memory_events(at)`,
		`CREATE TABLE IF NOT EXISTS memory_spool (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			dedupe_key TEXT NOT NULL,
			payload TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			next_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			last_error TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_memory_spool_dedupe ON memory_spool(dedupe_key)`,
		`CREATE TABLE IF NOT EXISTS memory_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id TEXT NOT NULL,
			from_agent TEXT NOT NULL DEFAULT '',
			to_agent TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			at INTEGER NOT NULL,
			resolved INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_messages ON memory_messages(project_id, resolved)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	// Version marker for future additive migrations.
	var v int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM memory_events WHERE kind='schema'`).Scan(&v); err != nil {
		return err
	}
	if v == 0 {
		return s.recordLocked(Event{Kind: "schema", Detail: "memory schema v" + itoa(schemaVersion)})
	}
	return nil
}

// Reset re-creates every rebuildable index (meta/FTS/edges) from scratch.
// The operational ledgers (use/events/versions/messages/spool) are preserved.
func (s *Store) Reset() error {
	for _, stmt := range []string{
		`DELETE FROM memory_fts`,
		`DELETE FROM memory_edges`,
		`DELETE FROM memory_meta`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// recordLocked inserts an engine event. Kept tiny and locked to the caller's
// transaction discipline.
func (s *Store) recordLocked(e Event) error {
	if e.At == 0 {
		e.At = time.Now().Unix()
	}
	_, err := s.db.Exec(
		`INSERT INTO memory_events (at, kind, ref, detail) VALUES (?,?,?,?)`,
		e.At, e.Kind, e.Ref, e.Detail,
	)
	return err
}

// Record appends an engine event (audit trail of processing decisions).
func (s *Store) Record(kind, ref, detail string) error {
	return s.recordLocked(Event{Kind: kind, Ref: ref, Detail: detail})
}

// UpsertMeta writes one memory row (inside a caller transaction when needed)
// and keeps the FTS/edge rows in step.
func (s *Store) UpsertMeta(m *Memory, body string) error {
	if m.ID == "" || m.ProjectID == "" || m.Path == "" {
		return fmt.Errorf("memory: id, project and path are required")
	}
	now := time.Now().Unix()
	entities, _ := json.Marshal(orEmptyList(m.Entities))
	provenance, _ := json.Marshal(orEmptyMap(m.Provenance))

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevVersion int
	var prevCreated int64
	err = tx.QueryRow(`SELECT version, created_at FROM memory_meta WHERE id = ?`, m.ID).Scan(&prevVersion, &prevCreated)
	switch {
	case err == sql.ErrNoRows:
		m.Version, m.CreatedAt = 1, now
	case err != nil:
		return err
	default:
		m.Version, m.CreatedAt = prevVersion+1, prevCreated
	}
	if m.UpdatedAt == 0 {
		m.UpdatedAt = now
	}
	if m.State == "" {
		m.State = StateActive
	}
	if m.Confidence == "" {
		m.Confidence = "inferred"
	}
	if m.Relevance == 0 && prevVersion == 0 {
		m.Relevance = 50 // neutral heuristic prior for brand-new memories
	}

	_, err = tx.Exec(`INSERT INTO memory_meta
		(id, project_id, path, title, category, epistemic, origin, agent, session, scope,
		 state, version, superseded_by, words, hash, mtime, size, created_at, updated_at,
		 retrieved_at, use_count, relevance, confidence, entities, provenance, vector, model_version)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, category=excluded.category, epistemic=excluded.epistemic,
			origin=excluded.origin, agent=excluded.agent, session=excluded.session,
			scope=excluded.scope, state=excluded.state, version=excluded.version,
			superseded_by=excluded.superseded_by, words=excluded.words, hash=excluded.hash,
			mtime=excluded.mtime, size=excluded.size, updated_at=excluded.updated_at,
			relevance=excluded.relevance, confidence=excluded.confidence,
			entities=excluded.entities, provenance=excluded.provenance,
			vector=excluded.vector, model_version=excluded.model_version`,
		m.ID, m.ProjectID, m.Path, m.Title, m.Category, m.Epistemic, m.Origin,
		m.Agent, m.Session, m.Scope, m.State, m.Version, m.Superseded, m.Words,
		m.Hash, m.MTime, m.Size, m.CreatedAt, m.UpdatedAt, m.RetrievedAt,
		m.UseCount, m.Relevance, m.Confidence, string(entities), string(provenance),
		nullBytes(m.Vector), m.ModelVersion,
	)
	if err != nil {
		return err
	}
	// FTS row follows the memory: one row per id, replaced wholesale.
	if _, err = tx.Exec(`DELETE FROM memory_fts WHERE id = ?`, m.ID); err != nil {
		return err
	}
	if m.State == StateActive || m.State == StateDormant {
		if _, err = tx.Exec(`INSERT INTO memory_fts (id, title, body) VALUES (?,?,?)`,
			m.ID, m.Title, snippet(body, 8000)); err != nil {
			return err
		}
	}
	// Version history: one row per distinct content state. The first index
	// stores v1; every real content change stores the new state, so restore
	// always has the previous bodies available.
	if body != "" {
		var latestBody string
		err = tx.QueryRow(`SELECT body FROM memory_versions WHERE memory_id = ? ORDER BY version DESC LIMIT 1`,
			m.ID).Scan(&latestBody)
		switch {
		case err == sql.ErrNoRows:
			if _, err = tx.Exec(`INSERT INTO memory_versions (memory_id, version, body, meta, at)
				VALUES (?,?,?,?,?)`, m.ID, m.Version, body, string(provenance), now); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if latestBody != body {
				if _, err = tx.Exec(`INSERT INTO memory_versions (memory_id, version, body, meta, at)
					VALUES (?,?,?,?,?)`, m.ID, m.Version, body, string(provenance), now); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

// Get loads one memory row (without body).
func (s *Store) Get(id string) (*Memory, error) {
	return scanMemory(s.db.QueryRow(`SELECT `+memoryCols+` FROM memory_meta WHERE id = ?`, id))
}

// ByPath loads the memory indexed for a vault path (project-relative).
func (s *Store) ByPath(projectID, path string) (*Memory, error) {
	return scanMemory(s.db.QueryRow(
		`SELECT `+memoryCols+` FROM memory_meta WHERE project_id = ? AND path = ?`, projectID, path))
}

const memoryCols = `id, project_id, path, title, category, epistemic, origin, agent, session, scope,
	state, version, superseded_by, words, hash, mtime, size, created_at, updated_at,
	retrieved_at, use_count, relevance, confidence, entities, provenance, vector, model_version`

func scanMemory(row *sql.Row) (*Memory, error) {
	var m Memory
	var entities, provenance string
	var vector []byte
	err := row.Scan(&m.ID, &m.ProjectID, &m.Path, &m.Title, &m.Category, &m.Epistemic,
		&m.Origin, &m.Agent, &m.Session, &m.Scope, &m.State, &m.Version, &m.Superseded,
		&m.Words, &m.Hash, &m.MTime, &m.Size, &m.CreatedAt, &m.UpdatedAt, &m.RetrievedAt,
		&m.UseCount, &m.Relevance, &m.Confidence, &entities, &provenance, &vector, &m.ModelVersion)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(entities), &m.Entities)
	_ = json.Unmarshal([]byte(provenance), &m.Provenance)
	m.Vector = vector
	return &m, nil
}

// Delete removes a memory from the index (user-requested only; the vault file
// stays untouched — the index is rebuildable).
func (s *Store) Delete(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DELETE FROM memory_meta WHERE id = ?`,
		`DELETE FROM memory_fts WHERE id = ?`,
		`DELETE FROM memory_edges WHERE src = ? OR dst = ?`,
	} {
		args := []any{id, id}
		if stmt == `DELETE FROM memory_meta WHERE id = ?` || stmt == `DELETE FROM memory_fts WHERE id = ?` {
			args = args[:1]
		}
		if _, err := tx.Exec(stmt, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CountByState summarizes the index for one project (dashboard A.29).
func (s *Store) CountByState(projectID string) (map[string]int, error) {
	rows, err := s.db.Query(
		`SELECT state, COUNT(*) FROM memory_meta WHERE project_id = ? GROUP BY state`, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		out[state] = n
	}
	return out, rows.Err()
}

func snippet(body string, max int) string {
	body = strings.TrimSpace(body)
	if len(body) <= max {
		return body
	}
	cut := body[:max]
	if i := strings.LastIndexByte(cut, '\n'); i > max/2 {
		cut = cut[:i]
	}
	return cut
}

func orEmptyList(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func orEmptyMap(v map[string]string) map[string]string {
	if v == nil {
		return map[string]string{}
	}
	return v
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
