package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/telemetry"
	"github.com/gin-gonic/gin"
)

// statsTestServer is the minimal server for the stats-reset handler: a real
// store, a telemetry store over the same DB, and a temp DWYT home.
func statsTestServer(t *testing.T) (*DashboardServer, *db.Store, *telemetry.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dwytHome := t.TempDir()
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	tel, err := telemetry.New(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	ds := &DashboardServer{DwytHome: dwytHome, Store: store, Telemetry: tel}
	return ds, store, tel
}

func callStatsReset(t *testing.T, ds *DashboardServer, body string) map[string]interface{} {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/stats/reset", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	ds.apiStatsReset(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return out
}

func seedStats(t *testing.T, store *db.Store, tel *telemetry.Store, path string) {
	t.Helper()
	p, err := store.UpsertProject(path)
	if err != nil {
		t.Fatal(err)
	}
	pid := p.ID
	if err := store.AddMCPUsage(pid, "rtk", 3, 900, 1200); err != nil {
		t.Fatal(err)
	}
	if err := store.AddHeadroomSavings(pid, 250); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMetricDeltas(pid, "rtk", map[string]int64{"saved": 900, "without": 1200}); err != nil {
		t.Fatal(err)
	}
	in, out := 100, 50
	if err := tel.RecordRequest(telemetry.RequestEvent{
		ID:           pid + "-req1",
		ProjectID:    pid,
		InputTokens:  &in,
		OutputTokens: &out,
		Timestamp:    time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// TestStatsResetScopedToProject clears one project's ledgers and leaves the
// other project's numbers untouched — the dashboard button's exact contract.
func TestStatsResetScopedToProject(t *testing.T) {
	ds, store, tel := statsTestServer(t)
	alpha := "/workspaces/alpha"
	beta := "/workspaces/beta"
	seedStats(t, store, tel, alpha)
	seedStats(t, store, tel, beta)

	out := callStatsReset(t, ds, `{"project":"`+alpha+`"}`)
	if out["scope"] != "project" {
		t.Fatalf("expected scope=project, got %v", out["scope"])
	}

	// Alpha is clean; beta keeps its savings.
	calls, saved, _, err := store.GetMCPUsage(db.HashPath(alpha), "rtk")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 || saved != 0 {
		t.Fatalf("alpha usage not cleared: calls=%d saved=%d", calls, saved)
	}
	_, savedBeta, _, err := store.GetMCPUsage(db.HashPath(beta), "rtk")
	if err != nil {
		t.Fatal(err)
	}
	if savedBeta != 900 {
		t.Fatalf("beta usage must survive a scoped reset, got saved=%d", savedBeta)
	}
	if hs, err := store.GetHeadroomSavings(db.HashPath(beta)); err != nil || hs != 250 {
		t.Fatalf("beta headroom savings must survive: %d %v", hs, err)
	}
}

// TestStatsResetGlobal clears every project — the `dwyt stats reset` scope.
func TestStatsResetGlobal(t *testing.T) {
	ds, store, tel := statsTestServer(t)
	seedStats(t, store, tel, "/workspaces/alpha")
	seedStats(t, store, tel, "/workspaces/beta")

	out := callStatsReset(t, ds, `{}`)
	if out["scope"] != "all" {
		t.Fatalf("expected scope=all, got %v", out["scope"])
	}

	// Both telemetry ledgers must be empty: sessions and task summaries
	// derive from them, so a leftover row would resurrect old numbers.
	events, err := tel.RecentRequests("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("telemetry events survived a global reset: %d", len(events))
	}
	saved, err := store.SavedSeries(db.HashPath("/workspaces/alpha"), 0, timeNowUnix()+60, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) > 0 && saved[0] != 0 {
		t.Fatalf("metric events survived a global reset: %v", saved)
	}
}

// TestStatsResetPreservesProjects checks the hard guarantee of the feature:
// a reset only removes usage numbers. The project registry, including index
// metadata, must remain exactly as before.
func TestStatsResetPreservesProjects(t *testing.T) {
	ds, store, tel := statsTestServer(t)
	path := "/workspaces/alpha"
	seedStats(t, store, tel, path)
	if err := store.MarkIndexed(path, 42, 97); err != nil {
		t.Fatal(err)
	}

	callStatsReset(t, ds, `{}`)

	p, err := store.GetProjectByPath(path)
	if err != nil || p == nil {
		t.Fatalf("project must survive the reset: %v", err)
	}
	if p.Nodes != 42 || p.Edges != 97 {
		t.Fatalf("index metadata must survive: nodes=%d edges=%d", p.Nodes, p.Edges)
	}
}

func timeNowUnix() int64 {
	return time.Now().Unix()
}
