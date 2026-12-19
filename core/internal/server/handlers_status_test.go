package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/platform"
	"github.com/fvmoraes/dwyt/internal/procman"
	"github.com/gin-gonic/gin"
)

func TestProjectMetricsDoNotUseGlobalRTK(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell fixture")
	}
	ds, store, _ := sessionTestServer(t)
	ds.DwytBin = t.TempDir()
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(ds.DwytBin, platform.DWYTLauncherName("rtk"))
	const script = "#!/bin/sh\necho 'Total commands: 900'\necho 'Tokens saved: 999 (50%)'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := url.QueryEscape(ds.DefaultProject)
	req := httptest.NewRequest(http.MethodGet, "/api/tool-details?window=all&path="+path, nil)
	rec, details := do(t, ds, ds.apiToolDetails, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tool details: %d %s", rec.Code, rec.Body)
	}
	rtk := details["rtk"].(map[string]any)
	p, _ := rtk["provenance"].(map[string]any)
	if rtk["tokens_saved"] != float64(0) || p["tokens_saved"] != "unsupported" {
		t.Fatalf("global RTK data shown for project without .rtk: %v", rtk)
	}
}

func TestWindowedToolDetailsDefaultToActiveProject(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	ds.DwytBin, ds.StartCwd = t.TempDir(), t.TempDir()
	for project, saved := range map[string]int64{ds.StartCwd: 700, ds.DefaultProject: 25} {
		pid := db.HashPath(project)
		if err := store.RecordMetricDeltas(pid, "rtk", map[string]int64{"saved": 0, "without": 0}); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordMetricDeltas(pid, "rtk", map[string]int64{"saved": saved, "without": 1000}); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/tool-details?window=1h", nil)
	rec, details := do(t, ds, ds.apiToolDetails, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tool details: %d %s", rec.Code, rec.Body)
	}
	rtk := details["rtk"].(map[string]any)
	if rtk["tokens_saved"] != float64(25) || rtk["pct_saved"] != 2.5 {
		t.Errorf("expected 25 of 1000 in active project: %v", rtk)
	}
	p, _ := rtk["provenance"].(map[string]any)
	if p["tokens_saved"] != "observed" {
		t.Errorf("missing RTK measurement source: %v", rtk)
	}
}

func TestSavingsWindowReadFailureClearsLifetimeCounters(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	d := &ToolDetail{TokensSaved: 9000, TotalCommands: 200, PctSaved: 80, Scope: "project"}
	ds.applySavingsWindow(ds.DefaultProject, map[string]*ToolDetail{"rtk": d}, 1)
	if d.TokensSaved != 0 || d.TotalCommands != 0 || d.PctSaved != 0 {
		t.Errorf("could not load window, returned lifetime counters: %+v", d)
	}
}

func TestCalculateGlobalTokenSavingsScopesAndIncludesZeroSavings(t *testing.T) {
	t.Parallel()
	details := map[string]*ToolDetail{
		"headroom": {Scope: "global", TokensSaved: 800, WithoutDWYTTokens: 900},
		"rtk":      {Scope: "project", TokensSaved: 0, WithoutDWYTTokens: 300},
		"obsidian": {
			TokensSaved: 50, WithoutDWYTTokens: 100,
			EstimationSource: "usage_ledger:obsidian_mcp_calls",
		},
	}
	got := calculateGlobalTokenSavings(details)
	if got.TokensSaved != 50 || got.WithoutDWYTTokens != 400 || got.WithDWYTTokens != 350 {
		t.Errorf("want project totals 50 saved of 400, got %+v", got)
	}
	if got.EstimationSource == "" {
		t.Error("MCP savings must retain their estimated source")
	}
}

func TestEstimateCodebaseTokenSavings(t *testing.T) {
	saved, used := estimateCodebaseTokenSavings(1000, 3000)
	if saved <= 0 {
		t.Fatalf("expected codebase savings, got saved=%d used=%d", saved, used)
	}
	if used <= 0 {
		t.Fatalf("expected MCP token cost, got %d", used)
	}
}

func TestEstimateObsidianTokenSavingsIgnoresTinyVault(t *testing.T) {
	saved, used := estimateObsidianTokenSavings(3, 400)
	if saved != 0 || used != 0 {
		t.Fatalf("tiny vault should not report savings, got saved=%d used=%d", saved, used)
	}
}

func TestEstimateObsidianTokenSavings(t *testing.T) {
	saved, used := estimateObsidianTokenSavings(6, 12000)
	if saved <= 0 {
		t.Fatalf("expected obsidian savings, got saved=%d used=%d", saved, used)
	}
	if used <= 0 {
		t.Fatalf("expected Obsidian MCP token cost, got %d", used)
	}
}

func TestCodebaseCallEstimateIsBoundedPerCall(t *testing.T) {
	// Empty graph yields nothing.
	if saved, _ := codebaseCallEstimate(0, 0); saved != 0 {
		t.Fatalf("expected 0 savings for empty graph, got %d", saved)
	}
	// A single lookup must not claim the whole graph; it is capped.
	small, _ := codebaseCallEstimate(10, 30)
	big, _ := codebaseCallEstimate(100000, 300000)
	if small <= 0 || big <= 0 {
		t.Fatalf("expected positive per-call savings, got small=%d big=%d", small, big)
	}
	if big != small && big < small {
		t.Fatalf("larger graph should not reduce per-call savings: small=%d big=%d", small, big)
	}
	// The per-call ceiling stays deliberately conservative: eight symbol
	// reads minus the query cost. 25×72 inflated the ledger ~4×.
	if big > 8*64 {
		t.Fatalf("per-call savings must stay bounded below 8*64, got %d", big)
	}
	if _, used := codebaseCallEstimate(100000, 300000); used != 120 {
		t.Fatalf("per-call query cost = %d, want 120", used)
	}
}

func TestRecordMCPCallCreditsCodebaseLedger(t *testing.T) {
	dwytHome := t.TempDir()
	projectPath := t.TempDir()
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.TouchProject(projectPath); err != nil {
		t.Fatal(err)
	}
	writeCodebaseGraphDB(t, dwytHome, projectPath, 100, 300)

	ds := &DashboardServer{
		DwytHome:       dwytHome,
		DefaultProject: projectPath,
		Store:          store,
		ProcMan:        procman.New(dwytHome),
	}

	// No calls yet → ledger empty.
	calls, saved, _, _ := store.GetMCPUsage(db.HashPath(projectPath), "codebase")
	if calls != 0 || saved != 0 {
		t.Fatalf("expected empty ledger before any call, got calls=%d saved=%d", calls, saved)
	}

	ds.recordMCPCall("codebase", "search_graph")
	ds.recordMCPCall("codebase", "trace_path")

	calls, saved, without, _ := store.GetMCPUsage(db.HashPath(projectPath), "codebase")
	if calls != 2 {
		t.Fatalf("expected 2 recorded calls, got %d", calls)
	}
	if saved <= 0 || without < saved {
		t.Fatalf("expected positive savings after calls, got saved=%d without=%d", saved, without)
	}
}

func TestCalculateGlobalTokenSavingsUsesLocalEstimates(t *testing.T) {
	details := map[string]*ToolDetail{
		"codebase-memory-mcp": {
			TokensSaved:       1000,
			TokensUsed:        200,
			WithoutDWYTTokens: 1200,
			WithDWYTTokens:    200,
			EstimationSource:  "local_estimate:codebase_graph_metadata",
		},
		"obsidian": {
			TokensSaved:       500,
			TokensUsed:        100,
			WithoutDWYTTokens: 600,
			WithDWYTTokens:    100,
			EstimationSource:  "local_estimate:obsidian_markdown_bytes",
		},
	}
	global := calculateGlobalTokenSavings(details)
	if global.TokensSaved != 1500 || global.WithoutDWYTTokens != 1800 || global.WithDWYTTokens != 300 {
		t.Fatalf("unexpected global savings: %#v", global)
	}
	if global.EstimationSource == "" {
		t.Fatal("expected estimation source for local estimates")
	}
}

func TestDetailCBMCPUsesCodebaseSQLiteGraphWhenStoreHasNoCounts(t *testing.T) {
	dwytHome := t.TempDir()
	projectPath := t.TempDir()
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.TouchProject(projectPath); err != nil {
		t.Fatal(err)
	}

	writeCodebaseGraphDB(t, dwytHome, projectPath, 100, 300)
	dwytBin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(dwytBin, 0755); err != nil {
		t.Fatal(err)
	}
	// Use the platform-correct launcher name: on Windows DWYTLauncherPath
	// resolves to "codebase-memory-mcp.exe" and detailCBMCP bails out early
	// when the file is missing, which zeroes the graph counts.
	if err := os.WriteFile(filepath.Join(dwytBin, platform.DWYTLauncherName("codebase-memory-mcp")), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	ds := &DashboardServer{
		DwytHome:       dwytHome,
		DwytBin:        dwytBin,
		DefaultProject: projectPath,
		Store:          store,
		ProcMan:        procman.New(dwytHome),
	}
	// Before any MCP call, an indexed-but-unused graph reports no savings.
	detail := ds.detailCBMCP(projectPath)
	if detail.TokensSaved != 0 {
		t.Fatalf("expected no savings before any MCP call, got %#v", detail)
	}
	if detail.IndexedNodes != 100 || detail.IndexedEdges != 300 {
		t.Fatalf("expected graph counts to be surfaced, got nodes=%d edges=%d", detail.IndexedNodes, detail.IndexedEdges)
	}

	// After a real codebase MCP interaction, savings accrue from the ledger.
	// recordMCPCall is the same crediting path the proxy-observed usage API
	// uses; a dashboard reindex intentionally does not credit savings.
	ds.recordMCPCall("codebase", "search_graph")
	detail = ds.detailCBMCP(projectPath)
	if detail.TokensSaved <= 0 {
		t.Fatalf("expected codebase token savings after a call, got %#v", detail)
	}
	pj, err := store.GetProjectByPath(projectPath)
	if err != nil {
		t.Fatal(err)
	}
	if pj.IndexedAt == nil || pj.Nodes != 100 || pj.Edges != 300 {
		t.Fatalf("expected store to be healed from graph DB, got %#v", pj)
	}
}

func TestAPIHealthIncludesDaemonVersion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ds := &DashboardServer{ReleaseVersion: "v4.8.0"}

	ds.apiHealth(ctx)

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["version"] != "v4.8.0" {
		t.Fatalf("expected health version v4.8.0, got %#v", payload["version"])
	}
}

func writeCodebaseGraphDB(t *testing.T, dwytHome, projectPath string, nodes, edges int) {
	t.Helper()
	codebaseDir := filepath.Join(dwytHome, "codebase")
	if err := os.MkdirAll(codebaseDir, 0755); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", filepath.Join(codebaseDir, codebaseProjectName(projectPath)+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	_, err = conn.Exec(`
		CREATE TABLE projects (name TEXT PRIMARY KEY, indexed_at TEXT NOT NULL, root_path TEXT NOT NULL);
		CREATE TABLE nodes (id INTEGER PRIMARY KEY AUTOINCREMENT, project TEXT NOT NULL);
		CREATE TABLE edges (id INTEGER PRIMARY KEY AUTOINCREMENT, project TEXT NOT NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}
	projectName := codebaseProjectName(projectPath)
	if _, err := conn.Exec(`INSERT INTO projects (name, indexed_at, root_path) VALUES (?, ?, ?)`, projectName, time.Now().UTC().Format(time.RFC3339), projectPath); err != nil {
		t.Fatal(err)
	}

	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	nodeStmt, err := tx.Prepare(`INSERT INTO nodes (project) VALUES (?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < nodes; i++ {
		if _, err := nodeStmt.Exec(projectName); err != nil {
			t.Fatal(err)
		}
	}
	nodeStmt.Close()
	edgeStmt, err := tx.Prepare(`INSERT INTO edges (project) VALUES (?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < edges; i++ {
		if _, err := edgeStmt.Exec(projectName); err != nil {
			t.Fatal(err)
		}
	}
	edgeStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
