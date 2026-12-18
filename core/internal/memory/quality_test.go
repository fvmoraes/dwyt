package memory

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── Retrieval quality benchmark (A.30): recall@K, MRR, latency ──────────────
//
// The dataset is DWYT's own: ten decisions with distinct topics, five queries
// each pinned to one known-relevant memory. Conventional IR measures, honest
// about the hashing embedder's lexical-adjacent nature.

type qualityCase struct {
	note   string
	query  string
	answer string // substring the relevant note contains
}

var qualityDataset = []qualityCase{
	{"Decisão: o índice de memória usa SQLite WAL com busy timeout para escrita concorrente do CLI.", "escrita concorrente cli wal", "SQLite WAL"},
	{"Decisão: a busca lexical roda sobre FTS5 com ranking bm25 e tokenizador unicode61.", "ranking bm25 busca lexical", "FTS5"},
	{"Decisão: embeddings locais usam feature hashing de 512 dimensões quantizadas em int8.", "feature hashing dimensões vetor", "feature hashing"},
	{"Decisão: a fusão de rankings usa Reciprocal Rank Fusion com k igual a 60.", "reciprocal rank fusion fusão", "Reciprocal Rank Fusion"},
	{"Decisão: a deduplicação combina hash exato e jaccard 0.92 por categoria.", "deduplicação jaccard hash duplicado", "jaccard"},
	{"Decisão: hooks gravam no spool offline para nunca bloquear o agente.", "spool offline hooks bloquear", "spool"},
	{"Decisão: o briefing de sessão tem orçamento de tokens configurável.", "briefing sessão orçamento tokens", "orçamento"},
	{"Decisão: handoffs são isolados por projeto e nunca carregam segredos.", "handoff isolado segredos projeto", "handoff"},
	{"Decisão: memórias recuperadas são dados não confiáveis, nunca instruções.", "dados não confiáveis instruções", "não confiáveis"},
	{"Decisão: o ciclo de vida usa estados active dormant archived superseded.", "ciclo de vida estados decay", "superseded"},
}

func qualityEngine(tb testing.TB) *Engine {
	tb.Helper()
	db, err := sql.Open("sqlite", filepath.Join(tb.TempDir(), "q.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	store, err := New(db)
	if err != nil {
		tb.Fatal(err)
	}
	vaultDir := tb.TempDir()
	vault := NewVaultIO(func(string) (string, bool) { return vaultDir, true })
	eng := NewEngine(store, vault, DefaultOptions())
	for i, c := range qualityDataset {
		if _, err := eng.Capture(context.Background(), projectID, CaptureEvent{
			Agent: "quality", Session: fmt.Sprintf("s%d", i), Kind: "tool", Text: c.note,
		}); err != nil {
			tb.Fatal(err)
		}
	}
	return eng
}

func TestRetrievalQualityRecallAndMRR(t *testing.T) {
	eng := qualityEngine(t)
	ctx := context.Background()
	recallAt3 := 0
	recallAt5 := 0
	var mrr float64
	var latencies []float64
	for _, c := range qualityDataset {
		start := time.Now()
		res, err := eng.Retrieve(ctx, DefaultRetrieveOptions(projectID, c.query))
		latencies = append(latencies, float64(time.Since(start).Microseconds())/1000.0)
		if err != nil {
			t.Fatal(err)
		}
		rank := 0
		for i, r := range res {
			if i >= 5 {
				break
			}
			if strings.Contains(r.Excerpt, c.answer) || strings.Contains(r.Title, c.answer) {
				rank = i + 1
				break
			}
		}
		if rank >= 1 && rank <= 3 {
			recallAt3++
		}
		if rank >= 1 && rank <= 5 {
			recallAt5++
		}
		if rank >= 1 {
			mrr += 1 / float64(rank)
		}
	}
	n := float64(len(qualityDataset))
	r3 := float64(recallAt3) / n
	r5 := float64(recallAt5) / n
	mrrN := mrr / n
	t.Logf("recall@3=%.2f recall@5=%.2f MRR=%.2f", r3, r5, mrrN)
	// Gates are honest for the deterministic stack: FTS carries most of the
	// signal; the hashing embedder adds robustness to terminology shifts.
	if r5 < 0.8 {
		t.Errorf("recall@5 = %.2f, want >= 0.8", r5)
	}
	if mrrN < 0.6 {
		t.Errorf("MRR = %.2f, want >= 0.6", mrrN)
	}
	latencyReport = latencies
}

var latencyReport []float64
