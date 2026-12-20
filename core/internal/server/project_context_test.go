package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fvmoraes/dwyt/internal/brain"
	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/optimizer"
	"github.com/gin-gonic/gin"
)

// ctxWithProject builds a gin context for a request optionally bound to a project
// via the X-Dwyt-Project header.
func ctxWithProject(req *http.Request, project string) *gin.Context {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	if project != "" {
		req.Header.Set(projectHeader, project)
	}
	c.Request = req
	return c
}

func TestRequestProjectPathResolution(t *testing.T) {
	ds, _, _ := sessionTestServer(t)

	// No header/query -> viewing default (legacy/UI behavior).
	c := ctxWithProject(httptest.NewRequest(http.MethodGet, "/api/x", nil), "")
	if got := ds.requestProjectPath(c); got != ds.DefaultProject {
		t.Fatalf("no binding: got %q, want default %q", got, ds.DefaultProject)
	}
	// Query parameter binds a project.
	c = ctxWithProject(httptest.NewRequest(http.MethodGet, "/api/x?project=/some/proj", nil), "")
	if got := ds.requestProjectPath(c); got != "/some/proj" {
		t.Fatalf("query: got %q", got)
	}
	// Header wins over query.
	req := httptest.NewRequest(http.MethodGet, "/api/x?project=/from-query", nil)
	c = ctxWithProject(req, "/from-header")
	if got := ds.requestProjectPath(c); got != "/from-header" {
		t.Fatalf("header must win over query: got %q", got)
	}
}

// TestRequestObsidianRejectsInvalidProject proves the fail-open guardrail: an
// explicit but invalid/unregistered project rejects only that operation and never
// falls back to the viewing (or any other) project's vault.
func TestRequestObsidianRejectsInvalidProject(t *testing.T) {
	ds, store, _ := sessionTestServer(t)
	if err := store.TouchProject(ds.DefaultProject); err != nil {
		t.Fatal(err)
	}
	vault, err := brain.NewProjectObsidian(ds.DwytHome, ds.DefaultProject)
	if err != nil {
		t.Fatal(err)
	}
	ds.ProjectObsidian = vault

	// Non-existent path -> explicit error, not the viewing vault.
	c := ctxWithProject(httptest.NewRequest(http.MethodGet, "/api/x", nil), "/no/such/dir/anywhere")
	if pb, err := ds.requestObsidian(c); err == nil || pb != nil {
		t.Fatalf("non-existent project must be rejected, got pb=%v err=%v", pb, err)
	}

	// Existing but unregistered directory -> explicit error (anti-ghost-vault).
	unregistered := t.TempDir()
	c = ctxWithProject(httptest.NewRequest(http.MethodGet, "/api/x", nil), unregistered)
	if pb, err := ds.requestObsidian(c); err == nil || pb != nil {
		t.Fatalf("unregistered project must be rejected, got pb=%v err=%v", pb, err)
	}

	// No binding still returns the viewing vault (backward compatible).
	c = ctxWithProject(httptest.NewRequest(http.MethodGet, "/api/x", nil), "")
	pb, err := ds.requestObsidian(c)
	if err != nil || pb != vault {
		t.Fatalf("no binding must return the viewing vault: pb=%v err=%v", pb, err)
	}
}

// setupTwoProjects returns a server whose viewing project is A (vault loaded) and
// a second registered project B with no loaded vault.
func setupTwoProjects(t *testing.T) (ds *DashboardServer, a, b string) {
	t.Helper()
	ds, store, _ := sessionTestServer(t)
	a = ds.DefaultProject
	b = t.TempDir()
	for _, p := range []string{a, b} {
		if err := store.TouchProject(p); err != nil {
			t.Fatal(err)
		}
	}
	vaultA, err := brain.NewProjectObsidian(ds.DwytHome, a)
	if err != nil {
		t.Fatal(err)
	}
	ds.ProjectObsidian = vaultA
	return ds, a, b
}

func vaultContains(pb *brain.ProjectObsidian, marker string) bool {
	if pb == nil {
		return false
	}
	found := false
	_ = filepath.WalkDir(pb.GetBrainDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr == nil && strings.Contains(string(data), marker) {
			found = true
		}
		return nil
	})
	return found
}

func saveNote(t *testing.T, ds *DashboardServer, project, content string) {
	t.Helper()
	payload := fmt.Sprintf(`{"type":"note","content":%q}`, content)
	req := httptest.NewRequest(http.MethodPost, "/api/obsidian/save", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if project != "" {
		req.Header.Set(projectHeader, project)
	}
	rec, _ := do(t, ds, ds.apiObsidianSave, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save note (project=%q): %d %s", project, rec.Code, rec.Body)
	}
}

// TestRequestBoundWriteDoesNotContaminateViewingProject is the core regression
// test for the observed bug: a session bound to project B must write to B's vault
// even though the UI/viewing project is A.
func TestRequestBoundWriteDoesNotContaminateViewingProject(t *testing.T) {
	ds, _, b := setupTwoProjects(t)

	// A request bound to B writes a note.
	saveNote(t, ds, b, "B-SECRET-MARKER")

	vaultB, err := ds.obsidianForProject(b)
	if err != nil {
		t.Fatal(err)
	}
	if vaultB == ds.ProjectObsidian {
		t.Fatal("B must have its own vault, not the viewing vault")
	}
	if !vaultContains(vaultB, "B-SECRET-MARKER") {
		t.Fatal("B vault missing the B-bound note")
	}
	if vaultContains(ds.ProjectObsidian, "B-SECRET-MARKER") {
		t.Fatal("viewing project A was contaminated by a B-bound write")
	}
	if ds.ProjectObsidian.GetBrainDir() == vaultB.GetBrainDir() {
		t.Fatal("A and B must resolve to distinct vault directories")
	}

	// A request with no binding still writes to the viewing project A.
	saveNote(t, ds, "", "A-SECRET-MARKER")
	if !vaultContains(ds.ProjectObsidian, "A-SECRET-MARKER") {
		t.Fatal("unbound write must land in the viewing project")
	}
	if vaultContains(vaultB, "A-SECRET-MARKER") {
		t.Fatal("B vault was contaminated by an unbound (viewing) write")
	}
}

// TestConcurrentWritesToDistinctVaults exercises simultaneous writes to two
// projects (run with -race). Neither vault may receive the other's markers.
func TestConcurrentWritesToDistinctVaults(t *testing.T) {
	ds, _, b := setupTwoProjects(t)

	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			saveNote(t, ds, b, fmt.Sprintf("B-MARKER-%d", i))
		}(i)
		go func(i int) {
			defer wg.Done()
			saveNote(t, ds, "", fmt.Sprintf("A-MARKER-%d", i))
		}(i)
	}
	wg.Wait()

	vaultB, err := ds.obsidianForProject(b)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if !vaultContains(ds.ProjectObsidian, fmt.Sprintf("A-MARKER-%d", i)) {
			t.Fatalf("viewing vault missing A-MARKER-%d", i)
		}
		if !vaultContains(vaultB, fmt.Sprintf("B-MARKER-%d", i)) {
			t.Fatalf("B vault missing B-MARKER-%d", i)
		}
		if vaultContains(ds.ProjectObsidian, fmt.Sprintf("B-MARKER-%d", i)) {
			t.Fatalf("viewing vault contaminated with B-MARKER-%d", i)
		}
		if vaultContains(vaultB, fmt.Sprintf("A-MARKER-%d", i)) {
			t.Fatalf("B vault contaminated with A-MARKER-%d", i)
		}
	}
}

// TestUsageAttributedToRequestProjectNotViewing proves telemetry follows the
// request-bound project, not the UI selection: a report carrying B's project id
// lands in B's ledger, while an unbound report keeps the legacy viewing project.
func TestUsageAttributedToRequestProjectNotViewing(t *testing.T) {
	ds, a, b := setupTwoProjects(t)

	if err := ds.RecordUsage(optimizer.Usage{ProjectID: db.HashPath(b), TaskID: "tB", Provider: "p", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := ds.RecordUsage(optimizer.Usage{TaskID: "tA", Provider: "p", Model: "m"}); err != nil {
		t.Fatal(err)
	}

	bReqs, err := ds.Telemetry.RecentRequests(db.HashPath(b), 10)
	if err != nil {
		t.Fatal(err)
	}
	aReqs, err := ds.Telemetry.RecentRequests(db.HashPath(a), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(bReqs) != 1 || bReqs[0].TaskID != "tB" {
		t.Fatalf("B ledger must hold only tB, got %+v", bReqs)
	}
	if len(aReqs) != 1 || aReqs[0].TaskID != "tA" {
		t.Fatalf("viewing ledger must hold only tA, got %+v", aReqs)
	}
}

// TestUISwitchDoesNotAffectBoundSession proves the core acceptance criterion: a
// background session bound to project B keeps writing to B even while the UI
// constantly switches the viewing project. The UI is a consumer, never the
// authority for a session's execution context.
func TestUISwitchDoesNotAffectBoundSession(t *testing.T) {
	ds, _, b := setupTwoProjects(t)

	for i := 0; i < 5; i++ {
		// Simulate the UI switching the viewing project (and loading its vault).
		viewing := t.TempDir()
		if err := ds.Store.TouchProject(viewing); err != nil {
			t.Fatal(err)
		}
		vault, err := brain.NewProjectObsidian(ds.DwytHome, viewing)
		if err != nil {
			t.Fatal(err)
		}
		ds.projectMu.Lock()
		ds.DefaultProject = viewing
		ds.ProjectObsidian = vault
		ds.projectMu.Unlock()

		// The B-bound session is unaffected by the switch.
		saveNote(t, ds, b, fmt.Sprintf("B-SWITCH-%d", i))
	}

	vaultB, err := ds.obsidianForProject(b)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if !vaultContains(vaultB, fmt.Sprintf("B-SWITCH-%d", i)) {
			t.Fatalf("B vault missing B-SWITCH-%d after UI switches", i)
		}
	}
	if vaultContains(ds.ProjectObsidian, "B-SWITCH-") {
		t.Fatal("viewing vault contaminated by a B-bound session during UI switches")
	}
}
