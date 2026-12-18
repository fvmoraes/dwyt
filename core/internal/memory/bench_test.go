package memory

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// Benchmarks for the memory engine (A.16/A.30): embedder throughput, FTS and
// hybrid retrieval latency against a populated index.
func benchEngine(b *testing.B, notes int) *Engine {
	b.Helper()
	db, err := sqlOpenTemp(b)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	store, err := New(db)
	if err != nil {
		b.Fatal(err)
	}
	vaultDir := b.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return vaultDir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	ctx := context.Background()
	for i := 0; i < notes; i++ {
		if _, err := eng.Capture(ctx, projectID, CaptureEvent{
			Agent: "bench", Session: fmt.Sprintf("s%d", i), Kind: "tool",
			Text: fmt.Sprintf("Decisão %d: o componente %d do motor usa cache na camada de índice e reindexação incremental para manter a busca rápida.", i, i),
		}); err != nil {
			b.Fatal(err)
		}
	}
	return eng
}

func BenchmarkHashEmbed(b *testing.B) {
	e := NewHashEmbedder(512)
	text := Normalize("decisão arquitetural sobre o índice de memória com cache incremental e busca híbrida fts5")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if v := e.Embed(text); len(v) != 512 {
			b.Fatal("bad vector")
		}
	}
}

func BenchmarkRetrieveFTS(b *testing.B) {
	eng := benchEngine(b, 200)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "cache incremental busca"))
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no results")
		}
	}
}

func BenchmarkRetrieveHybrid(b *testing.B) {
	eng := benchEngine(b, 200)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, "reindexação incremental do índice de memória"))
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no results")
		}
	}
}

func BenchmarkVaultSync(b *testing.B) {
	eng := benchEngine(b, 100)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Sync(ctx, projectID); err != nil {
			b.Fatal(err)
		}
	}
}

func sqlOpenTemp(b *testing.B) (*sql.DB, error) {
	return sql.Open("sqlite", filepath.Join(b.TempDir(), "bench.db")+"?_journal_mode=WAL&_busy_timeout=5000")
}
