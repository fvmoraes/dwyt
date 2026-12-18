package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "m.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	vaultDir := t.TempDir()
	vault := NewVaultIO(func(projectID string) (string, bool) {
		if projectID == "p1" {
			return vaultDir, true
		}
		return "", false
	})
	eng := NewEngine(store, vault, DefaultOptions())
	return eng, vaultDir
}

const projectID = "p1"

func TestSchemaIsIdempotent(t *testing.T) {
	eng, _ := testEngine(t)
	// Reopen the same handle: the migration must not fail or duplicate rows.
	again, err := New(eng.store.db)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = again
	var n int
	if err := eng.store.db.QueryRow(`SELECT COUNT(*) FROM memory_events WHERE kind='schema'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("schema marker duplicated: %d", n)
	}
}

func TestSanitizerRedactsSecrets(t *testing.T) {
	eng, _ := testEngine(t)
	cases := map[string]string{
		"AKIAIOSFODNN7EXAMPLE key": "aws_key",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----": "private_key",
		"token: eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc123def456ghi":         "jwt",
		"github_pat_11ABCDEFGabcdefghij12345":                                 "github_fine_grained",
		"Authorization: bearer abcdef1234567890abcdef":                        "bearer",
		"api_key = supersecretvalue123":                                       "credential_assignment",
	}
	for text, want := range cases {
		clean, found := eng.sanitizer.Sanitize(text)
		if !strings.Contains(clean, "[REDACTED:"+want+"]") {
			t.Errorf("%q: want %s redacted, got %q", text, want, clean)
		}
		if len(found) == 0 {
			t.Errorf("%q: no patterns reported", text)
		}
		if strings.Contains(clean, "AKIAIOSFODNN7EXAMPLE") {
			t.Errorf("%q: secret survived", text)
		}
	}
}

func TestClassifyMapsEvidence(t *testing.T) {
	cases := []struct{ text, cat, cls string }{
		{"Decidido: vamos usar SQLite WAL para o índice", CatDecision, ClassDecision},
		{"Sempre use go test -race antes de commitar", CatPreference, ClassPreference},
		{"Erro resolvido: o timeout era do pip, fix: aumentar para 10min", CatErrorSolution, ClassFact},
		{"Não pode subir a porta 2737 — restrição do ambiente", CatConstraint, ClassFact},
		{"Pendente: revisar o diff do sync", CatPending, ClassTemporary},
		{"Como fazer deploy: rode o instalador e depois o daemon", CatProcedure, ClassFact},
	}
	for _, c := range cases {
		cat, cls := Classify(c.text)
		if cat != c.cat || cls != c.cls {
			t.Errorf("%q: got %s/%s, want %s/%s", c.text, cat, cls, c.cat, c.cls)
		}
	}
}

func TestCapturePipelineEndToEnd(t *testing.T) {
	eng, vault := testEngine(t)
	ctx := context.Background()

	id, err := eng.Capture(ctx, projectID, CaptureEvent{
		Agent: "claude", Session: "s1", Kind: "tool",
		Text: "Decisão: o índice de memória usa SQLite WAL com busy timeout de 5s para permitir escrita concorrente do CLI.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("capture dropped a classified decision")
	}

	// The vault note exists and carries provenance frontmatter.
	body, err := os.ReadFile(filepath.Join(vault, "captures", "decision-*.md"))
	if err != nil {
		// path has timestamp; find it
		matches, _ := filepath.Glob(filepath.Join(vault, "captures", "decision-*.md"))
		if len(matches) != 1 {
			t.Fatalf("capture note missing")
		}
		body, err = os.ReadFile(matches[0])
		if err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(string(body), "origin: hook:tool:claude") {
		t.Errorf("provenance missing in note: %s", body)
	}

	// Exact duplicate bumps instead of adding a second note.
	before := notesCount(t, vault, "captures")
	id2, err := eng.Capture(ctx, projectID, CaptureEvent{
		Agent: "claude", Session: "s1", Kind: "tool",
		Text: "Decisão: o índice de memória usa SQLite WAL com busy timeout de 5s para permitir escrita concorrente do CLI.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id {
		t.Fatalf("duplicate got new id %s != %s", id2, id)
	}
	if after := notesCount(t, vault, "captures"); after != before {
		t.Fatalf("duplicate created a second note")
	}

	// Unclassified chatter is not stored (no indiscriminate capture).
	dropped, err := eng.Capture(ctx, projectID, CaptureEvent{
		Agent: "claude", Session: "s1", Kind: "prompt", Text: "qualquer texto sem sinal de conhecimento reutilizável aqui",
	})
	if err != nil {
		t.Fatal(err)
	}
	if dropped != "" {
		t.Fatalf("unclassified prompt stored: %s", dropped)
	}
}

func notesCount(t *testing.T, root, sub string) int {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(root, sub, "*.md"))
	return len(matches)
}

func TestCaptureRedactsBeforePersisting(t *testing.T) {
	eng, vault := testEngine(t)
	_, err := eng.Capture(context.Background(), projectID, CaptureEvent{
		Agent: "codex", Session: "s2", Kind: "error",
		Text: "Erro resolvido: a chave api_key = sk-abcdef1234567890abcdef1234 estava expirada no ambiente de teste.",
	})
	if err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(vault, "captures", "error_solution-*.md"))
	if len(matches) == 0 {
		t.Fatal("error solution not captured")
	}
	body, _ := os.ReadFile(matches[0])
	if strings.Contains(string(body), "sk-abcdef") {
		t.Fatalf("secret leaked into the vault note: %s", body)
	}
	if !strings.Contains(string(body), "[REDACTED:") {
		t.Fatalf("redaction marker missing: %s", body)
	}
}

func TestCaptureSanitizesBeforeTruncating(t *testing.T) {
	eng, _ := testEngine(t)
	const material = "private-material-for-regression-test"
	text := "Decisão: manter a configuração privada.\n-----BEGIN PRIVATE KEY-----\n" +
		strings.Repeat(material+"\n", 40) + "-----END PRIVATE KEY-----"
	id, err := eng.Capture(context.Background(), projectID, CaptureEvent{
		Agent: "test", Session: "s", Kind: "tool", Text: text,
	})
	if err != nil || id == "" {
		t.Fatalf("capture: id=%q err=%v", id, err)
	}
	m, err := eng.store.Get(id)
	if err != nil || m == nil {
		t.Fatalf("get: %v", err)
	}
	body, err := eng.ReadNote(projectID, m.Path)
	if err != nil || strings.Contains(body, material) || !strings.Contains(body, "[REDACTED:private_key]") {
		t.Fatalf("secret block was truncated before sanitization: err=%v", err)
	}
}

func TestSpoolSanitizesBeforePersistence(t *testing.T) {
	eng, _ := testEngine(t)
	secret := "sk-abcdefghijklmnopqrstuvwxyz123456"
	ev := CaptureEvent{
		Agent: "agent " + secret, Session: "session " + secret,
		Project: "/tmp/test-project", Kind: "tool", At: 1,
		Text: "Decisão: usar configuração local sem expor " + secret,
	}
	if _, err := eng.store.EnqueueSpoolDirect(ev); err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := eng.store.db.QueryRow(`SELECT payload FROM memory_spool`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, secret) || !strings.Contains(payload, "[REDACTED:") {
		t.Fatalf("spool payload was not sanitized: %s", payload)
	}
	ev.Project = "/tmp/" + secret
	if _, err := eng.EnqueueSpool(ev); err == nil {
		t.Fatal("sensitive project path must be rejected, not persisted or silently changed")
	}
}

func TestSpoolProcessesWithBackoffAndDedup(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	ev := CaptureEvent{Agent: "claude", Project: "/tmp/unknown-project", Session: "s", Kind: "tool",
		Text: "Decisão: spool processa depois quando o projeto não está registrado ainda."}
	for i := 0; i < 3; i++ { // same event three times → one spool entry
		if _, err := eng.EnqueueSpool(ev); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := eng.store.db.QueryRow(`SELECT COUNT(*) FROM memory_spool`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("spool dedup failed: n=%d err=%v", n, err)
	}
	// Unknown project → backoff, no loss.
	processed, err := eng.ProcessSpool(ctx, func(string) string { return "" }, 10)
	if err != nil || processed != 0 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	var attempts int
	var nextAt int64
	if err := eng.store.db.QueryRow(`SELECT attempts, next_at FROM memory_spool`).Scan(&attempts, &nextAt); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || nextAt <= time.Now().Unix() {
		t.Fatalf("backoff not applied: attempts=%d next=%d", attempts, nextAt)
	}
	// Force the queued item due again and drain with the project registered.
	if _, err := eng.store.db.Exec(`UPDATE memory_spool SET next_at = 0`); err != nil {
		t.Fatal(err)
	}
	processed, err = eng.ProcessSpool(ctx, func(string) string { return projectID }, 10)
	if err != nil || processed != 1 {
		t.Fatalf("drain: processed=%d err=%v", processed, err)
	}
	if err := eng.store.db.QueryRow(`SELECT COUNT(*) FROM memory_spool`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("spool not drained: %d", n)
	}
}

func TestVaultIORejectsPathsOutsideVault(t *testing.T) {
	vaultDir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	vault := NewVaultIO(func(string) (string, bool) { return vaultDir, true })
	check := func(t *testing.T, path string) {
		t.Helper()
		if _, err := vault.Read(projectID, path); err == nil {
			t.Errorf("read outside vault accepted: %s", path)
		}
		if err := vault.Write(projectID, path, "changed"); err == nil {
			t.Errorf("write outside vault accepted: %s", path)
		}
	}
	t.Run("parent traversal", func(t *testing.T) { check(t, "../secret.md") })
	t.Run("absolute path", func(t *testing.T) { check(t, filepath.Join(outside, "secret.md")) })
	t.Run("external symlink", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(vaultDir, "escape")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		check(t, "escape/secret.md")
	})
	body, err := os.ReadFile(filepath.Join(outside, "secret.md"))
	if err != nil || string(body) != "outside" {
		t.Fatalf("outside file modified: %q, %v", body, err)
	}
}

func TestVaultSyncAbsorbsManualEdits(t *testing.T) {
	eng, vault := testEngine(t)
	ctx := context.Background()

	// Seed a user-written note (as Obsidian would).
	note := filepath.Join(vault, "20-decisions", "index.md")
	if err := os.MkdirAll(filepath.Dir(note), 0700); err != nil {
		t.Fatal(err)
	}
	userBody := "# Decisions\n\nUsar WAL no índice de memória para escrita concorrente.\n"
	if err := os.WriteFile(note, []byte(userBody), 0600); err != nil {
		t.Fatal(err)
	}
	stats, err := eng.Sync(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Added != 1 {
		t.Fatalf("sync added %d, want 1", stats.Added)
	}
	m, err := eng.store.ByPath(projectID, "20-decisions/index.md")
	if err != nil || m == nil {
		t.Fatal("note not indexed")
	}
	if m.Category != CatDecision {
		t.Fatalf("area classification wrong: %s", m.Category)
	}

	// Manual edit in Obsidian: content hash changes, index follows, file untouched.
	time.Sleep(1100 * time.Millisecond) // mtime resolution
	edited := "# Decisions\n\nUsar WAL no índice de memória e FTS5 para busca lexical.\n"
	if err := os.WriteFile(note, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(note, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	stats, err = eng.Sync(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Updated != 1 || stats.ManualEdit != 1 {
		t.Fatalf("manual edit not absorbed: %+v", stats)
	}
	m, _ = eng.store.ByPath(projectID, "20-decisions/index.md")
	if m.Hash == "" || m.Words == 0 {
		t.Fatal("index not refreshed")
	}
	// The file was never rewritten by the engine.
	current, _ := os.ReadFile(note)
	if string(current) != edited {
		t.Fatal("engine modified a user file")
	}

	// Removed note leaves the index.
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	stats, err = eng.Sync(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("removal not tracked: %+v", stats)
	}
}

func TestFTSAndHybridRetrieval(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	cases := []CaptureEvent{
		{Agent: "claude", Session: "s", Kind: "tool", Text: "Decisão: a busca textual usa FTS5 com bm25 e tokenizador unicode61."},
		{Agent: "claude", Session: "s", Kind: "tool", Text: "Decisão: embeddings locais usam feature hashing com 512 dimensões quantizadas."},
		{Agent: "codex", Session: "s", Kind: "error", Text: "Erro resolvido: o caminho do vault escapava da raiz; corrigido com validação de prefixo."},
	}
	for _, ev := range cases {
		if _, err := eng.Capture(ctx, projectID, ev); err != nil {
			t.Fatal(err)
		}
	}
	res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "fts5 bm25 busca"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 {
		t.Fatal("fts retrieval empty")
	}
	if !strings.Contains(res[0].Excerpt, "FTS5") {
		t.Fatalf("wrong top hit: %s", res[0].Excerpt)
	}
	for _, r := range res {
		if !r.Untrusted {
			t.Fatal("retrieved memory must be flagged untrusted")
		}
		if len(r.Sources) == 0 || r.Sources[0] == "" {
			t.Fatal("retrieved memory missing source note")
		}
	}
	// Semantic path answers with different terminology (hashing embedder).
	res2, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "vetores quantizados dimensões"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res2) == 0 {
		t.Fatal("semantic retrieval empty")
	}
}

func TestBudgetBoundsBriefing(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	long := strings.Repeat("Decisão arquitetural importante sobre o motor de memória nativo. ", 60)
	for i := 0; i < 6; i++ {
		if _, err := eng.Capture(ctx, projectID, CaptureEvent{
			Agent: "claude", Session: fmt.Sprintf("s%d", i), Kind: "tool", Text: long,
		}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := eng.Briefing(ctx, projectID, "continuar o trabalho no motor de memória", 300)
	if err != nil {
		t.Fatal(err)
	}
	if b.WordsUsed > 300+50 {
		t.Fatalf("briefing blew the budget: %d words", b.WordsUsed)
	}
	if len(b.Items) == 0 {
		t.Fatal("briefing empty")
	}
}

func TestHandoffRoundTrip(t *testing.T) {
	eng, vault := testEngine(t)
	m, err := eng.SaveHandoff(projectID, Handoff{
		Goal:      "Concluir o motor de memória nativo",
		State:     "captura e busca prontas; dreaming pendente",
		Decisions: []string{"WAL para spool", "FTS5 para lexical"},
		Files:     []string{"internal/memory/engine.go"},
		Pending:   []string{"validar benchmarks"},
		FromAgent: "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(vault, m.Path))
	if !strings.Contains(string(body), "## Goal") || !strings.Contains(string(body), "motor de memória") {
		t.Fatalf("handoff body wrong: %s", body)
	}
	latest, err := eng.LatestHandoff(projectID)
	if err != nil || latest.ID != m.ID {
		t.Fatalf("latest handoff: %v", err)
	}
	// Sanitized: a secret in a field never reaches the note.
	_, err = eng.SaveHandoff(projectID, Handoff{
		Goal:  "entregar credenciais",
		State: "api_key = sk-supersecretvalue12345",
	})
	if err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(vault, "handoffs", "*.md"))
	for _, f := range matches {
		data, _ := os.ReadFile(f)
		if strings.Contains(string(data), "sk-supersecret") {
			t.Fatalf("handoff leaked a secret: %s", data)
		}
	}
}

func TestCheckpointAndCompactionRecovery(t *testing.T) {
	eng, _ := testEngine(t)
	m, err := eng.SaveCheckpoint(projectID, "claude", "s9", "refatorar o sync", "pendente: revisar testes de dedup")
	if err != nil || m == nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if TokenEstimate(m.Body) > 560 {
		t.Fatalf("checkpoint over budget")
	}
	res, err := eng.Retrieve(context.Background(), DefaultRetrieveOptions(projectID, "refatorar sync pendente"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 {
		t.Fatal("checkpoint not retrievable after compaction")
	}
}

func TestLifecycleDecayAndRestore(t *testing.T) {
	eng, vault := testEngine(t)
	ctx := context.Background()
	// A pending note older than 30d decays; a decision never does.
	eng.writeNote(projectID, "captures/pending-1.md", "# P\n\nPendente antigo\n")
	eng.writeNote(projectID, "captures/decision-1.md", "# D\n\nDecisão permanente sobre o motor\n")
	old := time.Now().AddDate(0, 0, -40)
	for _, p := range []string{"captures/pending-1.md", "captures/decision-1.md"} {
		full := filepath.Join(vault, p)
		if err := os.Chtimes(full, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.Sync(ctx, projectID); err != nil {
		t.Fatal(err)
	}
	n, err := eng.RunDecay(projectID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("decay count = %d, want 1", n)
	}
	var states []string
	rows, _ := eng.store.db.Query(`SELECT state FROM memory_meta WHERE category='pending'`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		states = append(states, s)
	}
	_ = rows.Close()
	if len(states) != 1 || states[0] != StateDormant {
		t.Fatalf("pending state = %v", states)
	}
	rows, _ = eng.store.db.Query(`SELECT state FROM memory_meta WHERE category='decision'`)
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil && s != StateActive {
			t.Fatalf("decision decayed: %s", s)
		}
	}
	_ = rows.Close()

	// Consolidation archives members, creates summary, restore brings back.
	m1, _ := eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "a", Kind: "tool",
		Text: "Decisão: dedupe usa jaccard 0.92 dentro da mesma categoria."})
	m2, _ := eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "a", Kind: "tool",
		Text: "Decisão: dedupe também soma relevance no original em vez de duplicar."})
	summaryID, err := eng.Consolidate(projectID, ConsolidationGroup{
		Category: CatDecision, Entities: []string{"dedupe"}, IDs: []string{m1, m2},
	}, "A deduplicação combina hash exato e jaccard 0.92 por categoria; duplicatas aumentam relevância.")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{m1, m2} {
		m, _ := eng.store.Get(id)
		if m.State != StateSuperseded || m.Superseded != summaryID {
			t.Fatalf("member not superseded: %+v", m)
		}
	}
	if err := eng.Restore(m1); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.store.Get(m1)
	if m.State != StateActive {
		t.Fatal("restore failed")
	}
}

func TestLintFindsBrokenLinksAndDuplicates(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	// A note with a broken wikilink and a duplicate pair.
	eng.writeNote(projectID, "notes/a.md", "# A\n\nVeja [[nota inexistente]] para detalhes #grafos\n")
	eng.writeNote(projectID, "notes/b.md", "# B\n\nConteúdo idêntico do teste de duplicatas do motor de memória.\n")
	eng.writeNote(projectID, "notes/c.md", "# B\n\nConteúdo idêntico do teste de duplicatas do motor de memória.\n")
	if _, err := eng.Sync(ctx, projectID); err != nil {
		t.Fatal(err)
	}
	findings, err := eng.Lint(projectID)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, f := range findings {
		kinds[f.Kind] = true
	}
	if !kinds["broken_link"] {
		t.Fatalf("broken link not flagged: %+v", findings)
	}
	if !kinds["duplicate"] {
		t.Fatalf("duplicate not flagged: %+v", findings)
	}
	// A duplicate under the double threshold stays (complementarity).
	eng.writeNote(projectID, "notes/d.md", "# D\n\nConteúdo similar mas com detalhe adicional real sobre o motor de memória nativo e o spool.\n")
	findings, _ = eng.Lint(projectID)
	dups := 0
	for _, f := range findings {
		if f.Kind == "duplicate" {
			dups++
		}
	}
	if dups > 1 {
		t.Fatalf("distinct note flagged as duplicate: %+v", findings)
	}
}

func TestVersionsAndRestore(t *testing.T) {
	eng, vault := testEngine(t)
	ctx := context.Background()
	note := filepath.Join(vault, "20-decisions", "index.md")
	if err := os.MkdirAll(filepath.Dir(note), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("# Decisions\n\nprimeira versão do registro\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Sync(ctx, projectID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := os.WriteFile(note, []byte("# Decisions\n\nsegunda versão revisada do registro\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Sync(ctx, projectID); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.store.ByPath(projectID, "20-decisions/index.md")
	versions, err := eng.Versions(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) == 0 {
		t.Fatal("no version history")
	}
	if err := eng.RestoreVersion(projectID, m.ID, versions[len(versions)-1].Version); err != nil {
		t.Fatal(err)
	}
	current, _ := os.ReadFile(note)
	if !strings.Contains(string(current), "primeira versão") {
		t.Fatalf("restore did not rewrite the note: %s", current)
	}
}

func TestMessagesAndFeedback(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	id, err := eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "s", Kind: "tool",
		Text: "Decisão: o feedback de memória ajusta relevância de forma determinística."})
	if err != nil || id == "" {
		t.Fatal("capture failed")
	}
	if err := eng.Feedback(Feedback{MemoryID: id, Useful: true}); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.store.Get(id)
	if m.UseCount == 0 || m.Relevance <= 50 {
		t.Fatalf("feedback not applied: %+v", m)
	}
	if err := eng.Feedback(Feedback{MemoryID: id, Useful: false, Correct: true}); err != nil {
		t.Fatal(err)
	}
	m, _ = eng.store.Get(id)
	if m.Confidence != "confirmed" {
		t.Fatalf("correction not applied: %+v", m)
	}
	mid, err := eng.SendMessage(projectID, Message{FromAgent: "claude", Kind: "blocker", Body: "porta ocupada"})
	if err != nil {
		t.Fatal(err)
	}
	open, err := eng.OpenMessages(projectID, 10)
	if err != nil || len(open) != 1 {
		t.Fatalf("messages: %v", err)
	}
	if err := eng.ResolveMessage(mid); err != nil {
		t.Fatal(err)
	}
	if open, _ = eng.OpenMessages(projectID, 10); len(open) != 0 {
		t.Fatal("resolve failed")
	}
}

func TestScopesIsolateProjects(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	// The vault resolver only serves p1: a p2 capture fails loudly (vault
	// unavailable) instead of cross-contaminating p1's vault.
	if _, err := eng.Capture(ctx, "p2", CaptureEvent{Agent: "claude", Session: "s", Kind: "tool",
		Text: "Decisão: memória do projeto dois permanece isolada do projeto um."}); err == nil {
		t.Fatal("p2 capture should fail without a vault")
	}
	res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "memória isolada projeto"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.ProjectID != projectID {
			t.Fatalf("cross-project leak: %+v", r)
		}
	}
}

func TestBootstrapSynthesizesFromBuildFiles(t *testing.T) {
	eng, _ := testEngine(t)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"build":"tsc","test":"vitest run"}}`), 0600)
	n, err := eng.Bootstrap(context.Background(), projectID, BootstrapInput{ProjectRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("bootstrap produced nothing")
	}
	body, _ := eng.readNote(projectID, "00-project/build-and-test.md")
	if !strings.Contains(body, "npm run build") {
		t.Fatalf("bootstrap body wrong: %s", body)
	}
	// Idempotent: second run with unchanged files creates nothing.
	n2, err := eng.Bootstrap(context.Background(), projectID, BootstrapInput{ProjectRoot: root})
	if err != nil || n2 != 0 {
		t.Fatalf("bootstrap not idempotent: %d %v", n2, err)
	}
}

func TestDreamingDisabledByDefault(t *testing.T) {
	eng, _ := testEngine(t)
	_, err := eng.Dream(context.Background(), projectID, DreamAction{Kind: "summarize", Topic: "motor"})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("dreaming must be opt-in, got %v", err)
	}
}

func TestDreamingProducesProposalNotEdit(t *testing.T) {
	eng, vault := testEngine(t)
	ctx := context.Background()
	if _, err := eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "s", Kind: "tool",
		Text: "Decisão: o dreaming gera propostas na fila de revisão, nunca aplica direto."}); err != nil {
		t.Fatal(err)
	}
	// Fake OpenAI-compatible provider.
	var received string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		received, _ = in["model"].(string)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"proposta de consolidação"}}]}`))
	}))
	defer srv.Close()
	if err := eng.ConfigureDreaming(DreamConfig{
		Enabled: true, ProviderURL: srv.URL, Model: "test-model", MaxTokens: 100, TimeoutSecs: 2, MaxConc: 1,
	}); err != nil {
		t.Fatal(err)
	}
	before := notesCount(t, vault, "00-project")
	prop, err := eng.Dream(ctx, projectID, DreamAction{Kind: "consolidate", Topic: "dreaming revisão"})
	if err != nil {
		t.Fatal(err)
	}
	if prop.Status != "proposed" || !strings.Contains(prop.Proposal, "proposta") {
		t.Fatalf("proposal wrong: %+v", prop)
	}
	if received != "test-model" {
		t.Fatalf("model not sent: %s", received)
	}
	if after := notesCount(t, vault, "00-project"); after != before {
		t.Fatal("dreaming mutated the vault")
	}
	open, _ := eng.OpenMessages(projectID, 10)
	if len(open) != 1 {
		t.Fatal("proposal not queued for review")
	}
	// Concurrency limit blocks the second in-flight run.
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer slow.Close()
	defer close(block)
	_ = eng.ConfigureDreaming(DreamConfig{Enabled: true, ProviderURL: slow.URL, MaxConc: 1, TimeoutSecs: 5})
	done := make(chan struct{})
	go func() {
		_, _ = eng.Dream(ctx, projectID, DreamAction{Kind: "summarize", Topic: "motor"})
		close(done)
	}()
	time.Sleep(150 * time.Millisecond)
	if _, err := eng.Dream(ctx, projectID, DreamAction{Kind: "summarize", Topic: "motor"}); err == nil {
		t.Fatal("concurrency limit not enforced")
	}
}

func TestExportIsPortableJSONL(t *testing.T) {
	eng, _ := testEngine(t)
	if _, err := eng.Capture(context.Background(), projectID, CaptureEvent{Agent: "claude", Session: "s",
		Kind: "tool", Text: "Decisão: o export é opt-in e carrega apenas metadados."}); err != nil {
		t.Fatal(err)
	}
	out, err := eng.Export(projectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("export line not JSON: %v", err)
		}
	}
	if !strings.Contains(out, "opt-in") {
		t.Fatal("export missing content")
	}
}

func TestEngineStatsRealNumbers(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "s", Kind: "tool",
		Text: "Decisão: as estatísticas do painel vêm das tabelas reais do motor."})
	eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "estatísticas do painel"))
	stats, err := eng.Stats(projectID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 1 || stats.ByCategory["decision"] != 1 || stats.Captures != 1 {
		t.Fatalf("stats wrong: %+v", stats)
	}
	if stats.SemanticEnabled != true || stats.EmbedModel != ModelVersion {
		t.Fatalf("semantic metadata wrong: %+v", stats)
	}
}

func TestBriefingSkipsBootstrapAndRecordsCost(t *testing.T) {
	eng, _ := testEngine(t)
	ctx := context.Background()
	// Bootstrap notes duplicate what dwyt_codebase already provides live.
	eng.writeNote(projectID, "00-project/architecture-summary.md", "# Architecture summary\n\nGo module com CLI e daemon Gin.\n")
	eng.indexNote(projectID, MemoryID(projectID, "00-project/architecture-summary.md"),
		NoteFile{Path: "00-project/architecture-summary.md", Title: "Architecture summary", MTime: time.Now().Unix(), Size: 50},
		"# Architecture summary\n\nGo module com CLI e daemon Gin.\n")
	// A real decision the briefing should surface instead.
	eng.Capture(ctx, projectID, CaptureEvent{Agent: "claude", Session: "s", Kind: "tool",
		Text: "Decisão: o briefing exclui conhecimento bootstrap que o codebase já entrega ao vivo."})

	b, err := eng.Briefing(ctx, projectID, "arquitetura do projeto", 800)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range b.Items {
		if item.Origin == "bootstrap" {
			t.Fatalf("bootstrap note leaked into the briefing: %+v", item)
		}
	}
	found := false
	for _, item := range b.Items {
		if strings.Contains(item.Title, "briefing exclui") {
			found = true
		}
	}
	if !found {
		t.Fatalf("decision missing from briefing: %+v", b.Items)
	}
	if b.WordsUsed <= 0 {
		t.Fatal("briefing words not measured")
	}
	stats, err := eng.Stats(projectID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.LastBriefingTokens <= 0 {
		t.Fatalf("briefing token cost not recorded: %+v", stats)
	}
}
