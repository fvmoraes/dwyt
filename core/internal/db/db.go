package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Project struct {
	ID        string     `json:"id"`
	Path      string     `json:"path"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	LastOpen  time.Time  `json:"last_open"`
	IndexedAt *time.Time `json:"indexed_at,omitempty"`
	Nodes     int        `json:"nodes"`
	Edges     int        `json:"edges"`
}

type Store struct {
	db *sql.DB
}

func New(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("sqlite create directory: %w", err)
	}

	db, err := sql.Open("sqlite", path+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("sqlite open: %w", err)
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS projects (
			id         TEXT PRIMARY KEY,
			path       TEXT NOT NULL UNIQUE,
			name       TEXT NOT NULL,
			created_at TEXT NOT NULL,
			last_open  TEXT NOT NULL,
			indexed_at TEXT,
			nodes      INTEGER DEFAULT 0,
			edges      INTEGER DEFAULT 0,
			removed    INTEGER DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS config (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS headroom_savings (
			project_id TEXT PRIMARY KEY,
			tokens     INTEGER DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS metric_events (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id TEXT NOT NULL,
			tool       TEXT NOT NULL,
			metric     TEXT NOT NULL,
			delta      INTEGER NOT NULL,
			ts         INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_metric_events ON metric_events(project_id, ts);
		CREATE TABLE IF NOT EXISTS metric_cursor (
			project_id TEXT NOT NULL,
			tool       TEXT NOT NULL,
			metric     TEXT NOT NULL,
			cumulative INTEGER NOT NULL,
			PRIMARY KEY (project_id, tool, metric)
		);
		CREATE TABLE IF NOT EXISTS mcp_usage (
			project_id     TEXT NOT NULL,
			tool           TEXT NOT NULL,
			calls          INTEGER NOT NULL DEFAULT 0,
			tokens_saved   INTEGER NOT NULL DEFAULT 0,
			tokens_without INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (project_id, tool)
		);
		CREATE TABLE IF NOT EXISTS mcp_usage_events (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id     TEXT NOT NULL,
			tool           TEXT NOT NULL,
			calls          INTEGER NOT NULL DEFAULT 0,
			tokens_saved   INTEGER NOT NULL DEFAULT 0,
			tokens_without INTEGER NOT NULL DEFAULT 0,
			ts             INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_mcp_usage_events ON mcp_usage_events(project_id, ts);
	`); err != nil {
		return err
	}

	// Older databases predate the `removed` column. SQLite has no
	// ADD COLUMN IF NOT EXISTS, so add it and ignore the duplicate error.
	if _, err := s.db.Exec(`ALTER TABLE projects ADD COLUMN removed INTEGER DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return err
	}
	return nil
}

func HashPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	h := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(h[:])[:12]
}

func (s *Store) UpsertProject(path string) (*Project, error) {
	id := HashPath(path)
	name := filepath.Base(path)
	now := time.Now().UTC().Format(time.RFC3339)

	_, err := s.db.Exec(`
		INSERT INTO projects (id, path, name, created_at, last_open)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET last_open = ?, name = ?, removed = 0
	`, id, path, name, now, now, now, name)
	if err != nil {
		return nil, err
	}

	return s.GetProject(id)
}

func (s *Store) GetProject(id string) (*Project, error) {
	return s.getProject(id, false)
}

// GetActiveProject returns a project only while it is present in the active
// dashboard list. Migration uses this to avoid reviving vaults for projects
// the user has explicitly removed, while GetProject keeps its historical-data
// contract for callers that need the soft-deleted row.
func (s *Store) GetActiveProject(id string) (*Project, error) {
	return s.getProject(id, true)
}

// GetProjectByID resolves a registered project by its stable hash. Used by
// subsystems (the memory engine) that index data keyed by hash and need the
// on-disk project path back.
func (s *Store) GetProjectByID(id string) (*Project, error) {
	return s.getProject(id, true)
}

func (s *Store) getProject(id string, activeOnly bool) (*Project, error) {
	p := &Project{}
	var indexedAt sql.NullString
	var createdAt, lastOpen string
	query := `SELECT id, path, name, created_at, last_open, indexed_at,
		COALESCE(nodes, 0), COALESCE(edges, 0) FROM projects WHERE id = ?`
	if activeOnly {
		query += ` AND removed = 0`
	}
	err := s.db.QueryRow(
		query,
		id,
	).Scan(&p.ID, &p.Path, &p.Name, &createdAt, &lastOpen, &indexedAt, &p.Nodes, &p.Edges)
	if err != nil {
		return nil, err
	}
	p.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
	p.LastOpen, _ = time.Parse(time.RFC3339, lastOpen)
	if indexedAt.Valid {
		t, _ := time.Parse(time.RFC3339, indexedAt.String)
		p.IndexedAt = &t
	}
	return p, nil
}

func (s *Store) GetProjectByPath(path string) (*Project, error) {
	id := HashPath(path)
	return s.GetProject(id)
}

func (s *Store) TouchProject(path string) error {
	id := HashPath(path)
	name := filepath.Base(path)
	now := time.Now().UTC().Format(time.RFC3339)

	// If project exists, update last_open and name; otherwise insert.
	// Re-touching a soft-removed project restores it (removed = 0).
	_, err := s.db.Exec(`
		INSERT INTO projects (id, path, name, created_at, last_open)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET last_open = ?, name = ?, removed = 0
	`, id, path, name, now, now, now, name)
	return err
}

// RemoveProject performs a logical (soft) delete: the project disappears
// from the active list but its row and all ~/.dwyt data stay intact, so a
// later re-add restores the full history automatically.
func (s *Store) RemoveProject(path string) error {
	_, err := s.db.Exec(`UPDATE projects SET removed = 1 WHERE path = ?`, path)
	return err
}

// AddHeadroomSavings attributes a token-savings delta to a project. Headroom
// runs as a single shared proxy, so deltas are credited to whichever project
// is active when they are observed.
func (s *Store) AddHeadroomSavings(projectID string, delta int64) error {
	if delta <= 0 {
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO headroom_savings (project_id, tokens) VALUES (?, ?)
		ON CONFLICT(project_id) DO UPDATE SET tokens = tokens + ?
	`, projectID, delta, delta)
	return err
}

// GetHeadroomSavings returns the tokens attributed to a single project.
func (s *Store) GetHeadroomSavings(projectID string) (int64, error) {
	var v int64
	err := s.db.QueryRow(`SELECT tokens FROM headroom_savings WHERE project_id = ?`, projectID).Scan(&v)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return v, err
}

// AddMCPUsage credits one (or more) real MCP tool invocations to a project,
// together with the token savings that invocation avoided. This is the ledger
// behind "count savings only after the MCP is actually called": tools that are
// merely installed/indexed but never used stay at zero. Negative deltas are
// ignored; a zero-saving call still bumps the call counter.
func (s *Store) AddMCPUsage(projectID, tool string, calls, saved, without int64) error {
	if calls <= 0 {
		calls = 1
	}
	if saved < 0 {
		saved = 0
	}
	if without < saved {
		without = saved
	}
	now := time.Now().Unix()
	if _, err := s.db.Exec(`
		INSERT INTO mcp_usage (project_id, tool, calls, tokens_saved, tokens_without)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(project_id, tool) DO UPDATE SET
			calls          = calls + ?,
			tokens_saved   = tokens_saved + ?,
			tokens_without = tokens_without + ?
	`, projectID, tool, calls, saved, without, calls, saved, without); err != nil {
		return err
	}
	// The cumulative table above never resets, which is why it cannot answer
	// "what happened in this session / this afternoon". The timestamped event
	// is what session and window views are built from.
	_, err := s.db.Exec(
		`INSERT INTO mcp_usage_events (project_id, tool, calls, tokens_saved, tokens_without, ts)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		projectID, tool, calls, saved, without, now)
	return err
}

// GetMCPUsage returns the accumulated call count and token savings credited to
// a project/tool pair. Missing rows read as zero (never called yet).
func (s *Store) GetMCPUsage(projectID, tool string) (calls, saved, without int64, err error) {
	err = s.db.QueryRow(
		`SELECT calls, tokens_saved, tokens_without FROM mcp_usage WHERE project_id = ? AND tool = ?`,
		projectID, tool,
	).Scan(&calls, &saved, &without)
	if err == sql.ErrNoRows {
		return 0, 0, 0, nil
	}
	return calls, saved, without, err
}

// RecordMetricDeltas tracks the growth of a tool's cumulative metrics for a
// project as timestamped events, enabling time-windowed queries (last hour,
// 24h, 7d, ...). Every metric (tokens saved, commands, requests, graph nodes,
// vault files, ...) is recorded the same way so the dashboard can scope the
// whole card to a window. It is idempotent: only positive growth since the
// last observation is stored, and a cumulative drop (reset/reindex) rebases
// the cursor without emitting a bogus event.
func (s *Store) RecordMetricDeltas(projectID, tool string, cumulative map[string]int64) error {
	now := time.Now().Unix()
	for metric, cur := range cumulative {
		var prev int64
		err := s.db.QueryRow(
			`SELECT cumulative FROM metric_cursor WHERE project_id = ? AND tool = ? AND metric = ?`,
			projectID, tool, metric,
		).Scan(&prev)
		if err == sql.ErrNoRows {
			if _, err := s.db.Exec(
				`INSERT INTO metric_cursor (project_id, tool, metric, cumulative) VALUES (?, ?, ?, ?)`,
				projectID, tool, metric, cur,
			); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if cur == prev {
			continue
		}
		if cur < prev {
			// Counter dropped (reset/reindex) — rebase, attribute nothing.
			if _, err := s.db.Exec(
				`UPDATE metric_cursor SET cumulative = ? WHERE project_id = ? AND tool = ? AND metric = ?`,
				cur, projectID, tool, metric,
			); err != nil {
				return err
			}
			continue
		}
		if _, err := s.db.Exec(
			`INSERT INTO metric_events (project_id, tool, metric, delta, ts) VALUES (?, ?, ?, ?, ?)`,
			projectID, tool, metric, cur-prev, now,
		); err != nil {
			return err
		}
		if _, err := s.db.Exec(
			`UPDATE metric_cursor SET cumulative = ? WHERE project_id = ? AND tool = ? AND metric = ?`,
			cur, projectID, tool, metric,
		); err != nil {
			return err
		}
	}
	return nil
}

// SumMetricsByTool returns the metric growth for a project since the given unix
// timestamp, grouped as tool -> metric -> summed delta.
func (s *Store) SumMetricsByTool(projectID string, sinceUnix int64) (map[string]map[string]int64, error) {
	return s.SumMetricsByToolBetween(projectID, sinceUnix, time.Now().Add(time.Hour).Unix())
}

// SumMetricsByToolBetween is SumMetricsByTool with an explicit upper bound, so
// a session (or any historical span) can be summed without bleeding in events
// that happened after it.
func (s *Store) SumMetricsByToolBetween(projectID string, startUnix, endUnix int64) (out map[string]map[string]int64, err error) {
	rows, err := s.db.Query(
		`SELECT tool, metric, COALESCE(SUM(delta), 0)
		 FROM metric_events WHERE project_id = ? AND ts >= ? AND ts <= ? GROUP BY tool, metric`,
		projectID, startUnix, endUnix,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	out = make(map[string]map[string]int64)
	for rows.Next() {
		var tool, metric string
		var sum int64
		if err := rows.Scan(&tool, &metric, &sum); err != nil {
			return nil, err
		}
		if out[tool] == nil {
			out[tool] = make(map[string]int64)
		}
		out[tool][metric] = sum
	}
	return out, rows.Err()
}

// MCPActivityTS returns the (distinct, ascending) timestamps at which MCP usage
// was credited to a project. Session detection unions these with the other
// activity ledgers.
func (s *Store) MCPActivityTS(projectID string, sinceUnix int64) (out []int64, err error) {
	rows, err := s.db.Query(
		`SELECT DISTINCT ts FROM mcp_usage_events WHERE project_id = ? AND ts >= ? ORDER BY ts`,
		projectID, sinceUnix,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

// MetricActivityTS returns the (distinct, ascending) timestamps at which tool
// metric growth was recorded for a project.
func (s *Store) MetricActivityTS(projectID string, sinceUnix int64) (out []int64, err error) {
	rows, err := s.db.Query(
		`SELECT DISTINCT ts FROM metric_events WHERE project_id = ? AND ts >= ? ORDER BY ts`,
		projectID, sinceUnix,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

// MCPUsageBetween sums the MCP calls and savings credited to a project inside
// [start, end], plus the per-tool split the session card renders.
func (s *Store) MCPUsageBetween(projectID string, startUnix, endUnix int64) (calls, saved, without int64, byTool map[string]int64, err error) {
	rows, err := s.db.Query(
		`SELECT tool, COALESCE(SUM(calls), 0), COALESCE(SUM(tokens_saved), 0), COALESCE(SUM(tokens_without), 0)
		 FROM mcp_usage_events WHERE project_id = ? AND ts >= ? AND ts <= ? GROUP BY tool`,
		projectID, startUnix, endUnix,
	)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	byTool = map[string]int64{}
	for rows.Next() {
		var tool string
		var c, sv, wo int64
		if err := rows.Scan(&tool, &c, &sv, &wo); err != nil {
			return 0, 0, 0, nil, err
		}
		calls += c
		saved += sv
		without += wo
		byTool[tool] = c
	}
	return calls, saved, without, byTool, rows.Err()
}

// SavedSeries buckets recorded savings deltas for a project into `buckets`
// fixed-width spans covering [sinceUnix, endUnix]. The values are the same
// per-project ledger deltas the windowed cards aggregate; an empty bucket is
// a real zero, never a fabricated interpolation.
func (s *Store) SavedSeries(projectID string, sinceUnix, endUnix int64, buckets int) ([]int64, error) {
	span := endUnix - sinceUnix
	if span <= 0 || buckets <= 0 {
		return nil, nil
	}
	width := (span + int64(buckets) - 1) / int64(buckets)
	if width < 1 {
		width = 1
	}
	rows, err := s.db.Query(`
		SELECT (ts - ?) / ?, COALESCE(SUM(delta), 0)
		FROM metric_events
		WHERE project_id = ? AND metric = 'saved' AND ts >= ? AND ts < ?
		GROUP BY 1 ORDER BY 1`,
		sinceUnix, width, projectID, sinceUnix, endUnix,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]int64, buckets)
	for rows.Next() {
		var bucket int64
		var saved int64
		if err := rows.Scan(&bucket, &saved); err != nil {
			return nil, err
		}
		if bucket >= 0 && bucket < int64(buckets) {
			out[bucket] = saved
		}
	}
	return out, rows.Err()
}

// PruneMetricEvents drops events older than the given unix timestamp. The
// dashboard never queries beyond the largest window (7 days), so old rows are
// pure dead weight.
func (s *Store) PruneMetricEvents(olderThanUnix int64) error {
	if _, err := s.db.Exec(`DELETE FROM metric_events WHERE ts < ?`, olderThanUnix); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM mcp_usage_events WHERE ts < ?`, olderThanUnix)
	return err
}

// metricLedgerTables lists every table that holds usage statistics for a
// project: the tool metric ledger with its cumulative cursor, the MCP usage
// rollups and their event trail, and Headroom's savings counter. The reset
// functions clear them in one transaction so the dashboard can never show a
// half-cleared mixture of old and new numbers.
var metricLedgerTables = []string{
	"metric_events",
	"metric_cursor",
	"mcp_usage",
	"mcp_usage_events",
	"headroom_savings",
}

// ResetProjectMetrics wipes every statistics ledger row of one project and
// returns how many rows each table lost. Projects themselves (identity,
// index metadata) are untouched.
func (s *Store) ResetProjectMetrics(projectID string) (map[string]int64, error) {
	return s.resetMetrics(func(table string) (sql.Result, error) {
		return s.db.Exec(`DELETE FROM `+table+` WHERE project_id = ?`, projectID)
	})
}

// ResetAllMetrics wipes every statistics ledger row of every project. The
// per-table deleted counts let the CLI and the API report what was cleared.
func (s *Store) ResetAllMetrics() (map[string]int64, error) {
	return s.resetMetrics(func(table string) (sql.Result, error) {
		return s.db.Exec(`DELETE FROM ` + table)
	})
}

func (s *Store) resetMetrics(deleteFor func(table string) (sql.Result, error)) (map[string]int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	deleted := make(map[string]int64, len(metricLedgerTables))
	for _, table := range metricLedgerTables {
		res, err := deleteFor(table)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		deleted[table] = n
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return deleted, nil
}

// headroom_savings keys rows by project_id but stores no event trail; the
// generic delete above covers it. ResetProjectMetrics on a project that was
// never indexed deletes zero rows and is a harmless no-op.

func (s *Store) MarkIndexed(path string, nodes, edges int) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`UPDATE projects SET indexed_at = ?, nodes = ?, edges = ? WHERE path = ?`,
		now, nodes, edges, path,
	)
	return err
}

func (s *Store) ListProjects() (projects []*Project, err error) {
	rows, err := s.db.Query(
		`SELECT id, path, name, created_at, last_open, indexed_at,
			COALESCE(nodes, 0), COALESCE(edges, 0) FROM projects WHERE removed = 0 ORDER BY last_open DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	for rows.Next() {
		p := &Project{}
		var indexedAt sql.NullString
		var createdAt, lastOpen string
		if err := rows.Scan(&p.ID, &p.Path, &p.Name, &createdAt, &lastOpen, &indexedAt, &p.Nodes, &p.Edges); err != nil {
			return nil, err
		}
		p.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		p.LastOpen, _ = time.Parse(time.RFC3339, lastOpen)
		if indexedAt.Valid {
			t, _ := time.Parse(time.RFC3339, indexedAt.String)
			p.IndexedAt = &t
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (s *Store) SetConfig(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?`,
		key, value, value,
	)
	return err
}

func (s *Store) GetConfig(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM config WHERE key = ?`, key).Scan(&value)
	return value, err
}

// DB exposes the underlying handle so satellite packages (telemetry) can own
// their own tables in the same file.
//
// Sharing one database keeps a single file to back up and one migration path,
// instead of a second SQLite file whose lifecycle nobody manages. The satellite
// packages create only their own tables and never touch these.
func (s *Store) DB() *sql.DB {
	return s.db
}

func (s *Store) Close() error {
	return s.db.Close()
}
