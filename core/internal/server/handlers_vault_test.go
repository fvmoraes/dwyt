package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/fvmoraes/dwyt/internal/brain"
	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/gin-gonic/gin"
)

// TestRunVaultMigrationWithStore reproduces the startup migration pass
// against a real SQLite store: several legacy hash-only vault directories,
// each associated with a project row, must be renamed to the canonical
// "<hash>_<name>" layout on the next run. This is the explicit upgrade
// scenario from the acceptance criteria.
func TestRunVaultMigrationWithStore(t *testing.T) {
	home := t.TempDir()
	dwytHome := filepath.Join(home, ".dwyt")
	if err := os.MkdirAll(dwytHome, 0755); err != nil {
		t.Fatal(err)
	}
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Seed projects in the DB (registry of hash -> path/name). Hashes are
	// computed from the fixture paths, mirroring what a real install has.
	paths := []string{"/workspaces/alpha", "/workspaces/beta"}
	for _, path := range paths {
		if _, err := store.UpsertProject(path); err != nil {
			t.Fatal(err)
		}
	}
	// An orphan vault with no DB association must stay untouched. Pick a
	// hash that is guaranteed not to belong to any seeded project.
	orphanHash := "deadbeefcafe"
	for _, path := range paths {
		if db.HashPath(path) == orphanHash {
			t.Skip("orphan fixture hash collision (astronomically unlikely)")
		}
	}

	// Seed legacy hash-only vault directories with content.
	for _, path := range paths {
		hash := db.HashPath(path)
		dir := filepath.Join(dwytHome, "projects", hash)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		note := filepath.Join(dir, "keep.md")
		if err := os.WriteFile(note, []byte("# keep "+hash), 0644); err != nil {
			t.Fatal(err)
		}
	}
	orphan := filepath.Join(dwytHome, "projects", orphanHash)
	if err := os.MkdirAll(orphan, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "keep.md"), []byte("# orphan"), 0644); err != nil {
		t.Fatal(err)
	}

	// The startup migration pass (same call server.New makes).
	runVaultMigration(dwytHome, store)

	// Known projects must be renamed and keep their content.
	for _, path := range paths {
		hash := db.HashPath(path)
		want := filepath.Join(dwytHome, "projects", brain.VaultDirectoryName(hash, filepath.Base(path)))
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("expected canonical dir %s: %v", want, err)
		}
		if _, err := os.Stat(filepath.Join(want, "keep.md")); err != nil {
			t.Fatalf("content lost for %s: %v", hash, err)
		}
		if _, err := os.Stat(filepath.Join(dwytHome, "projects", hash)); err == nil {
			t.Fatalf("legacy dir %s still present", hash)
		}
	}

	// The orphan must remain untouched (no reliable association).
	if _, err := os.Stat(filepath.Join(orphan, "keep.md")); err != nil {
		t.Fatalf("orphan content must be preserved: %v", err)
	}
}

// TestRunVaultMigrationIdempotentWithStore runs the migration twice and
// verifies the second pass is a no-op that preserves everything.
func TestRunVaultMigrationIdempotentWithStore(t *testing.T) {
	home := t.TempDir()
	dwytHome := filepath.Join(home, ".dwyt")
	if err := os.MkdirAll(dwytHome, 0755); err != nil {
		t.Fatal(err)
	}
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	path := "/workspaces/delta"
	if _, err := store.UpsertProject(path); err != nil {
		t.Fatal(err)
	}
	hash := db.HashPath(path)
	legacy := filepath.Join(dwytHome, "projects", hash)
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "note.md"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	runVaultMigration(dwytHome, store)
	canonical := filepath.Join(dwytHome, "projects", brain.VaultDirectoryName(hash, "delta"))
	if _, err := os.Stat(canonical); err != nil {
		t.Fatalf("expected canonical dir after first pass: %v", err)
	}
	content1 := mtimeOf(t, canonical)

	// Second pass: no renames, no rewrites of untouched content.
	runVaultMigration(dwytHome, store)
	content2 := mtimeOf(t, canonical)
	if content1 != content2 {
		t.Fatal("second migration pass must not touch the canonical directory")
	}
}

func mtimeOf(t *testing.T, path string) (ts int64) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		sum += info.ModTime().UnixNano()
	}
	return sum
}

// seedGhostVault creates a scaffold-only ghost vault: the exact shape older
// DWYT versions left behind for directories that never became projects.
func seedGhostVault(t *testing.T, dwytHome, hash string) string {
	t.Helper()
	dir := filepath.Join(dwytHome, "projects", hash)
	for _, sub := range []string{".dwyt", ".obsidian", "decisions"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"index.md", filepath.Join("decisions", "index.md")} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("# scaffold"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// callVaultMigrationReport runs GET /api/vault/migration-report against a
// hand-rolled server and decodes the aggregate counts the UI card uses.
func callVaultMigrationReport(t *testing.T, ds *DashboardServer) (brain.MigrationReport, brain.VaultGCReport) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/vault/migration-report", nil)
	ds.apiVaultMigrationReport(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Report brain.MigrationReport `json:"report"`
		GC     brain.VaultGCReport   `json:"gc"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	return payload.Report, payload.GC
}

// TestVaultMigrationReportTreatsGhostsAsGCWork is the regression test for the
// ever-present migration card: a scaffold-only hash-only vault with no
// registered project is GC work, so the dry-run report must stay silent
// (migrated=0, unidentifiable=0) and the sweep reports it under gc. A ghost
// holding real content still surfaces as unidentifiable — that one genuinely
// needs a human decision — and a known project's legacy vault is still
// predicted as a rename.
func TestVaultMigrationReportTreatsGhostsAsGCWork(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dwytHome := t.TempDir()
	store, err := db.New(filepath.Join(dwytHome, "dwyt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	knownPath := "/workspaces/alpha"
	if _, err := store.UpsertProject(knownPath); err != nil {
		t.Fatal(err)
	}
	knownHash := db.HashPath(knownPath)

	ghostHash := "deadbeefcafe"
	if ghostHash == knownHash {
		t.Skip("fixture hash collision")
	}

	// 1. Pure scaffolding ghost: the card must not see it.
	seedGhostVault(t, dwytHome, ghostHash)
	// 2. Known project still in the legacy layout: the card predicts a rename.
	legacyKnown := filepath.Join(dwytHome, "projects", knownHash)
	if err := os.MkdirAll(legacyKnown, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyKnown, "note.md"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	ds := &DashboardServer{DwytHome: dwytHome, Store: store}
	report, gc := callVaultMigrationReport(t, ds)
	if report.Migrated != 1 || report.Unidentifiable != 0 {
		t.Fatalf("expected only the known rename: migrated=%d unidentifiable=%d", report.Migrated, report.Unidentifiable)
	}
	if gc.Removed != 1 {
		t.Fatalf("expected the ghost reported as GC work, removed=%d", gc.Removed)
	}

	// 3. Ghost WITH content: no auto-action is honest here — the card must
	// surface it as pending manual work and the sweep must keep it.
	contentHash := "cafedeadbeef"
	contentDir := filepath.Join(dwytHome, "projects", contentHash)
	if err := os.MkdirAll(contentDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contentDir, "keep.md"), []byte("# mine"), 0644); err != nil {
		t.Fatal(err)
	}

	report, gc = callVaultMigrationReport(t, ds)
	if report.Unidentifiable != 1 {
		t.Fatalf("content-ful ghost must stay pending: unidentifiable=%d", report.Unidentifiable)
	}
	if gc.KeptWithContent != 1 {
		t.Fatalf("content-ful ghost must be kept: kept=%d", gc.KeptWithContent)
	}
}
