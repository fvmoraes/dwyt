package memory

import (
	"fmt"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDebugBench(t *testing.T) {
	db, _ := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	store, _ := New(db)
	vault := NewVaultIO(func(string) (string, bool) { return t.TempDir(), true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		id, err := eng.Capture(ctx, projectID, CaptureEvent{
			Agent: "bench", Session: fmt.Sprintf("s%d", i), Kind: "tool",
			Text: fmt.Sprintf("Decisão %d: o componente %d do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida.", i, i),
		})
		t.Logf("capture %d -> %q err=%v", i, id, err)
	}
	var n int
	store.db.QueryRow(`SELECT COUNT(*) FROM memory_meta`).Scan(&n)
	t.Logf("meta rows=%d", n)
	store.db.QueryRow(`SELECT COUNT(*) FROM memory_fts`).Scan(&n)
	t.Logf("fts rows=%d", n)
	res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "cache incremental busca"))
	t.Logf("res=%d err=%v", len(res), err)
}

func TestDebugBench2(t *testing.T) {
	db, _ := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	store, _ := New(db)
	dir := t.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return dir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	eng.Capture(ctx, projectID, CaptureEvent{Agent: "b", Session: "s0", Kind: "tool",
		Text: "Decisão 0: o componente 0 do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida."})
	q := ftsQuery("cache incremental busca")
	t.Logf("q=%q", q)
	lex, err := eng.searchFTS(projectID, q, 16)
	t.Logf("lexical=%d err=%v", len(lex), err)
	if len(lex) > 0 {
		m, _ := eng.store.Get(lex[0].id)
		t.Logf("hit=%s path=%s state=%s", m.ID, m.Path, m.State)
		body, _ := eng.readNote(projectID, m.Path)
		t.Logf("body len=%d words=%d", len(body), countWords(body))
	}
	sem, err := eng.searchVector(projectID, eng.embedder.Embed(Normalize("cache incremental busca")), 16)
	t.Logf("semantic=%d err=%v", len(sem), err)
}

func TestDebugBench3(t *testing.T) {
	db, _ := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	store, _ := New(db)
	dir := t.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return dir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	eng.Capture(ctx, projectID, CaptureEvent{Agent: "b", Session: "s0", Kind: "tool",
		Text: "Decisão 0: o componente 0 do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida."})
	lex, _ := eng.searchFTS(projectID, ftsQuery("cache incremental busca"), 16)
	sem, _ := eng.searchVector(projectID, eng.embedder.Embed(Normalize("cache incremental busca")), 16)
	fused := fuse(map[string][]scored{"fts": lex, "vec": sem}, 8)
	t.Logf("fused=%d first=%s", len(fused), fusedIDs(fused))
	priors := eng.priors(projectID)
	t.Logf("priors=%v", priors)
	m, err := eng.store.Get(fusedIDs(fused)[0])
	t.Logf("get err=%v state=%s project=%s path=%s", err, m.State, m.ProjectID, m.Path)
	body, rerr := eng.readNote(m.ProjectID, m.Path)
	t.Logf("body len=%d err=%v selectable=%v", len(body), rerr, stateSelectable(m.State))
}

func TestDebugBench4(t *testing.T) {
	db, _ := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	store, _ := New(db)
	dir := t.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return dir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		eng.Capture(ctx, projectID, CaptureEvent{Agent: "b", Session: fmt.Sprintf("s%d", i), Kind: "tool",
			Text: fmt.Sprintf("Decisão %d: o componente %d do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida.", i, i)})
	}
	lex, err := eng.searchFTS(projectID, ftsQuery("cache incremental busca"), 16)
	t.Logf("lex=%d err=%v", len(lex), err)
	sem, err := eng.searchVector(projectID, eng.embedder.Embed(Normalize("cache incremental busca")), 16)
	t.Logf("sem=%d err=%v", len(sem), err)
	priors := eng.priors(projectID)
	t.Logf("priors=%d", len(priors))
	fused := fuse(map[string][]scored{"fts": lex, "vec": sem}, 8)
	t.Logf("fused=%d", len(fused))
	nb, err := eng.expandGraph(fusedIDs(fused), 8)
	t.Logf("expand err=%v n=%d", err, len(nb))
	if len(fused) > 0 {
		m, gerr := eng.store.Get(fusedIDs(fused)[0])
		t.Logf("get err=%v", gerr)
		body, _ := eng.readNote(m.ProjectID, m.Path)
		t.Logf("body=%d state=%s", len(body), m.State)
	}
}

func TestDebugRetrieveClone(t *testing.T) {
	db, _ := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	store, _ := New(db)
	dir := t.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return dir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		eng.Capture(ctx, projectID, CaptureEvent{Agent: "b", Session: fmt.Sprintf("s%d", i), Kind: "tool",
			Text: fmt.Sprintf("Decisão %d: o componente %d do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida.", i, i)})
	}
	opt := DefaultRetrieveOptions(projectID, "cache incremental busca")
	lexical, _ := eng.searchFTS(opt.ProjectID, ftsQuery(opt.Query), opt.Limit*2)
	semantic, _ := eng.searchVector(opt.ProjectID, eng.embedder.Embed(Normalize(opt.Query)), opt.Limit*2)
	priors := eng.priors(opt.ProjectID)
	fused := fuse(map[string][]scored{"fts": lexical, "vec": semantic}, opt.Limit)
	neighbors, nerr := eng.expandGraph(fusedIDs(fused), opt.Limit)
	t.Logf("lex=%d sem=%d fused=%d nb err=%v n=%d", len(lexical), len(semantic), len(fused), nerr, len(neighbors))
	budget := opt.BudgetWords
	for i, id := range fusedIDs(fused) {
		m, err := eng.store.Get(id)
		if err != nil {
			t.Logf("add %d: get err %v", i, err)
			continue
		}
		if !stateSelectable(m.State) {
			t.Logf("add %d: state %s", i, m.State)
			continue
		}
		body, _ := eng.readNote(m.ProjectID, m.Path)
		if body == "" {
			t.Logf("add %d: empty body", i)
			continue
		}
		t.Logf("add %d: ok words=%d", i, countWords(body))
		_ = priors
		_ = budget
	}
}
