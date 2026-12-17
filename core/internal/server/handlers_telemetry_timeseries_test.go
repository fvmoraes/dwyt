package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/telemetry"
)

func TestTelemetryTimeseriesBucketsRealLedger(t *testing.T) {
	ds, store, tel := sessionTestServer(t)
	now := time.Now().Truncate(time.Second)
	// Two requests this hour: one with reported input, one without any token
	// fields (still counts as a request, adds zero tokens).
	if err := tel.RecordRequest(telemetry.RequestEvent{
		ProjectID: db.HashPath(ds.DefaultProject), InputTokens: ptrInt(1500),
		Timestamp: now.Add(-30 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := tel.RecordRequest(telemetry.RequestEvent{
		ProjectID: db.HashPath(ds.DefaultProject), Timestamp: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	// Savings deltas land in the metric ledger through the status poll: the
	// first poll only seeds the cursor, growth becomes an event.
	if err := store.RecordMetricDeltas(db.HashPath(ds.DefaultProject), "rtk",
		map[string]int64{"saved": 0, "without": 0}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMetricDeltas(db.HashPath(ds.DefaultProject), "rtk",
		map[string]int64{"saved": 420, "without": 0}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/telemetry/timeseries?window=1h", nil)
	rec, payload := do(t, ds, ds.apiTelemetryTimeseries, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("timeseries: %d %s", rec.Code, rec.Body)
	}
	if payload["buckets"] != float64(timeseriesBuckets) {
		t.Fatalf("buckets = %v", payload["buckets"])
	}
	points := payload["points"].([]any)
	if len(points) != timeseriesBuckets {
		t.Fatalf("points = %d", len(points))
	}
	var input, saved int64
	var requests int
	for _, raw := range points {
		p := raw.(map[string]any)
		input += int64(p["input"].(float64))
		saved += int64(p["saved"].(float64))
		requests += int(p["requests"].(float64))
	}
	if input != 1500 {
		t.Errorf("input sum = %d, want 1500 (unreported event adds no tokens)", input)
	}
	if saved != 420 {
		t.Errorf("saved sum = %d, want 420 (both deltas)", saved)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}

func TestTelemetryTimeseriesWithoutLedgersIsHonest(t *testing.T) {
	ds, _, _ := sessionTestServer(t)
	ds.Telemetry = nil
	ds.Store = nil
	req := httptest.NewRequest(http.MethodGet, "/api/telemetry/timeseries?window=6h&path="+url.QueryEscape(t.TempDir()), nil)
	rec, payload := do(t, ds, ds.apiTelemetryTimeseries, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("timeseries: %d %s", rec.Code, rec.Body)
	}
	points := payload["points"].([]any)
	for _, raw := range points {
		p := raw.(map[string]any)
		if p["input"].(float64) != 0 || p["saved"].(float64) != 0 {
			t.Fatal("empty ledgers must produce zero buckets, not data")
		}
		if p["note"] == "" {
			t.Fatal("missing ledgers must be explained")
		}
	}
}
