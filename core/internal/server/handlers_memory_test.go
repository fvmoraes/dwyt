package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fvmoraes/dwyt/internal/memory"
)

func TestMemoryStatsEndpointRealCounters(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/memory/stats", nil)
	rec, result := do(t, ds, ds.apiMemoryStats, req)
	if rec.Code != http.StatusOK || result["available"] != true {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	stats := result["stats"].(map[string]any)
	if stats["total"] != float64(0) {
		t.Fatalf("empty project must report a real zero, got %v", stats["total"])
	}
	if stats["semantic_enabled"] != true || stats["dreaming"] != "off" {
		t.Fatalf("level flags wrong: %v", stats)
	}
}

func TestMemoryStatsEndpointUsesSelectedProject(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := store.TouchProject(other); err != nil {
		t.Fatal(err)
	}
	engine := ds.MemoryEngine()
	if _, err := engine.Capture(context.Background(), ds.projectHashForPath(other), memory.CaptureEvent{
		Agent: "test", Session: "s", Kind: "tool", Text: "Decisão: esta memória pertence somente ao segundo projeto.",
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/memory/stats?project="+url.QueryEscape(other), nil)
	rec, result := do(t, ds, ds.apiMemoryStats, req)
	if rec.Code != http.StatusOK || result["available"] != true {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	if total := result["stats"].(map[string]any)["total"]; total != float64(1) {
		t.Fatalf("selected project total = %v, want 1", total)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/memory/stats?project="+url.QueryEscape(filepath.Join(other, "missing")), nil)
	_, result = do(t, ds, ds.apiMemoryStats, req)
	if result["available"] != false {
		t.Fatalf("unknown project must not fall back: %v", result)
	}
}

func TestMemoryEventIngestRequiresRegisteredProject(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	body := `{"agent":"claude","kind":"tool","text":"Decisão: evento de teste para o spool de memória."}`
	post := func() (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/memory/events", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return do(t, ds, ds.apiMemoryEvent, req)
	}
	rec, _ := post()
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unregistered project: %d %s", rec.Code, rec.Body)
	}

	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	// Agents send their cwd; the handler resolves it to the registered hash.
	body = `{"agent":"claude","kind":"tool","project":` + quoteJSON(ds.DefaultProject) +
		`,"text":"Decisão: evento de teste para o spool de memória."}`
	rec2, result := post()
	if rec2.Code != http.StatusOK || result["status"] != "queued" {
		t.Fatalf("ingest: %d %s", rec2.Code, rec2.Body)
	}
	engine := ds.MemoryEngine()
	if engine == nil {
		t.Fatal("engine not constructed")
	}
	stats, err := engine.Stats(ds.projectHashForPath(ds.DefaultProject))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 1 || stats.Captures != 1 {
		t.Fatalf("capture not processed: %+v", stats)
	}
}

func TestMemoryBriefingAndLintEndpoints(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	engine := ds.MemoryEngine()
	if engine == nil {
		t.Fatal("engine nil")
	}
	if _, err := engine.Capture(context.Background(), ds.projectHashForPath(ds.DefaultProject), memory.CaptureEvent{
		Agent: "claude", Session: "s1", Kind: "tool",
		Text: "Pendente: revisar o relatório de memória antes de encerrar a sessão.",
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/memory/briefing?goal=revisar%20relat%C3%B3rio", nil)
	rec, result := do(t, ds, ds.apiMemoryBriefing, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("briefing: %d %s", rec.Code, rec.Body)
	}
	if result["available"] == false {
		t.Fatalf("briefing unavailable: %s", rec.Body)
	}
	items := result["items"].([]any)
	if len(items) == 0 {
		t.Fatal("briefing empty with pending work")
	}

	lintReq := httptest.NewRequest(http.MethodGet, "/api/memory/lint", nil)
	lintRec, lintResult := do(t, ds, ds.apiMemoryLint, lintReq)
	if lintRec.Code != http.StatusOK || lintResult["available"] != true {
		t.Fatalf("lint: %d %s", lintRec.Code, lintRec.Body)
	}
	if lintResult["findings"] == nil {
		t.Fatal("lint findings missing")
	}
}

func TestMemoryDreamingOffByDefault(t *testing.T) {
	ds, _, _ := sessionTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/memory/dream", nil)
	rec, result := do(t, ds, ds.apiMemoryDream, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dream status: %d", rec.Code)
	}
	cfg := result["config"].(map[string]any)
	if cfg["enabled"] != false {
		t.Fatalf("dreaming must default to disabled: %v", cfg)
	}
	runReq := httptest.NewRequest(http.MethodPost, "/api/memory/dream?action=run", strings.NewReader(`{"kind":"summarize","topic":"motor"}`))
	runReq.Header.Set("Content-Type", "application/json")
	runRec, _ := do(t, ds, ds.apiMemoryDream, runReq)
	if runRec.Code != http.StatusBadRequest {
		t.Fatalf("dream run without opt-in: %d %s", runRec.Code, runRec.Body)
	}
}

func TestMemorySyncAbsorbsManualVaultEdits(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	engine := ds.MemoryEngine()
	pid := ds.projectHashForPath(ds.DefaultProject)
	dir, ok := memoryVaultDir(ds, pid)
	if !ok || dir == "" {
		t.Fatal("vault dir not resolved for registered project")
	}
	// Simulate a manual Obsidian edit.
	note := filepath.Join(dir, "20-decisions", "index.md")
	if err := os.MkdirAll(filepath.Dir(note), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("# Decisions\n\nDecisão manual escrita direto no Obsidian sobre o motor.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Sync(context.Background(), pid); err != nil {
		t.Fatal(err)
	}
	m, err := engine.ByPathPublic(pid, "20-decisions/index.md")
	if err != nil || m == nil {
		t.Fatal("manual note not indexed")
	}
	// The dashboard stats reflect the real index.
	req := httptest.NewRequest(http.MethodGet, "/api/memory/stats", nil)
	rec, result := do(t, ds, ds.apiMemoryStats, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats: %d", rec.Code)
	}
	stats := result["stats"].(map[string]any)
	total := stats["total"].(float64)
	if total < 1 {
		t.Fatalf("stats total = %v, want the seeded vault plus the manual note", stats["total"])
	}
	// Handoff endpoint: save + latest round trip.
	create := httptest.NewRequest(http.MethodPost, "/api/memory/handoff?action=create",
		strings.NewReader(`{"goal":"concluir a fase A","state":"em validação","from_agent":"claude","pending":["relatório"]}`))
	create.Header.Set("Content-Type", "application/json")
	createRec, createResult := do(t, ds, ds.apiMemoryHandoff, create)
	if createRec.Code != http.StatusOK || createResult["status"] != "saved" {
		t.Fatalf("handoff create: %d %s", createRec.Code, createRec.Body)
	}
	latestReq := httptest.NewRequest(http.MethodGet, "/api/memory/handoff?action=latest", nil)
	latestRec, latestResult := do(t, ds, ds.apiMemoryHandoff, latestReq)
	if latestRec.Code != http.StatusOK || latestResult["available"] != true {
		t.Fatalf("handoff latest: %d %s", latestRec.Code, latestRec.Body)
	}
	if !strings.Contains(latestResult["body"].(string), "fase A") {
		t.Fatal("handoff body missing the goal")
	}
}

func quoteJSON(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}
