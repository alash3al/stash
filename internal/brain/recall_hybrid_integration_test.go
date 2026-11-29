package brain_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/brain"
	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/queries"
	"github.com/pgvector/pgvector-go"
)

// capturingEmbedder records the exact text it was asked to embed and
// implements embedder.QueryTransformer so the live recall path must route the
// query through QueryTextFor before embedding.
type capturingEmbedder struct {
	mu     sync.Mutex
	vector []float32
	inputs []string
}

func (e *capturingEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.inputs = append(e.inputs, text)
	return e.vector, nil
}
func (e *capturingEmbedder) Model() string { return "test-embedding" }
func (e *capturingEmbedder) Dims() int     { return len(e.vector) }
func (e *capturingEmbedder) QueryText(query string) string {
	return "Instruct: test\nQuery: " + query
}
func (e *capturingEmbedder) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.inputs...)
}

// TestHybridRecallSurfacesExactIdentifierIntegration proves the headline fix
// end to end against real Postgres: the 00025 FTS indexes exist, the lexical
// SQL runs, and a fact whose only link to the query is an exact identifier is
// returned even though dense search ranks it last.
func TestHybridRecallSurfacesExactIdentifierIntegration(t *testing.T) {
	dsn := os.Getenv("STASH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STASH_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn, "test-embedding", 3)
	if err != nil {
		t.Fatal(err)
	}
	q, err := queries.New()
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	emb := &capturingEmbedder{vector: []float32{1, 0, 0}}
	br, err := brain.New(pool, emb, noopReasoner{}, q, brain.DefaultConfig())
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	defer br.Close()

	for _, idx := range []string{"facts_content_fts_gin_idx", "episodes_content_fts_gin_idx"} {
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = $1)", idx).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("migration 00025 did not create %s", idx)
		}
	}

	slug := fmt.Sprintf("/hybrid-recall-test-%d", time.Now().UnixNano())
	nsRes, err := br.CreateNamespace(ctx, slug, "Hybrid recall test", "integration test")
	if err != nil {
		t.Fatal(err)
	}
	namespaceID := nsRes.ID
	defer func() { _, _ = pool.Exec(ctx, "DELETE FROM namespaces WHERE id = $1", namespaceID) }()

	insertFact := func(content string, vector []float32) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from)
			 VALUES ($1, $2, $3, 'test-embedding', 0.9, now()) RETURNING id`,
			namespaceID, content, pgvector.NewVector(vector),
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// Ten dense neighbours that share no tokens with the query.
	for i := 0; i < 10; i++ {
		insertFact(fmt.Sprintf("filler memory %d about gardening and compost", i), []float32{1, 0.001 * float32(i), 0})
	}
	// The target is orthogonal to the query vector: dense search alone ranks it last.
	targetID := insertFact("Ticket TOL-3942 shipped the read-only stats tool", []float32{0, 1, 0})

	const query = "TOL-3942"
	results, err := br.Recall(ctx, []string{slug}, query, 3)
	if err != nil {
		t.Fatal(err)
	}
	var found *brain.RecallResult
	for i := range results {
		if results[i].ID == targetID {
			found = &results[i]
		}
	}
	if found == nil {
		t.Fatalf("exact-identifier fact %d missing from hybrid recall top 3: %+v", targetID, results)
	}
	if found.RetrievalMode != "hybrid_lexical" {
		t.Fatalf("retrieval_mode = %q, want hybrid_lexical", found.RetrievalMode)
	}

	inputs := emb.seen()
	if len(inputs) == 0 || inputs[0] != "Instruct: test\nQuery: "+query {
		t.Fatalf("live recall must embed QueryTextFor(query); embedder saw %q", inputs)
	}
}
