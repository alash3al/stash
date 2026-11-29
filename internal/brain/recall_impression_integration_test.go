package brain

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/queries"
)

type zeroEmbedder struct{}

func (zeroEmbedder) Embed(context.Context, string) ([]float32, error) { return []float32{1, 0, 0}, nil }
func (zeroEmbedder) Model() string                                    { return "test-embedding" }
func (zeroEmbedder) Dims() int                                        { return 3 }

// TestRecordRecallImpressionBatchIntegration covers the pgx.Batch rewrite:
// every result row and utility upsert lands with a synchronous impression id,
// repeat recalls increment recall_count, and a failure mid-batch rolls the
// whole transaction back.
func TestRecordRecallImpressionBatchIntegration(t *testing.T) {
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
	b, err := New(pool, zeroEmbedder{}, &countingReasoner{}, q, DefaultConfig())
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	defer b.Close()

	slug := fmt.Sprintf("/impression-batch-test-%d", time.Now().UnixNano())
	nsRes, err := b.CreateNamespace(ctx, slug, "Impression batch test", "integration test")
	if err != nil {
		t.Fatal(err)
	}
	nsID := nsRes.ID
	defer func() { _, _ = pool.Exec(ctx, "DELETE FROM namespaces WHERE id = $1", nsID) }()

	// Unique synthetic memory ids so memory_utility rows cannot collide with
	// other tests sharing the CI database.
	base := time.Now().UnixNano() % 1_000_000_000
	results := []RecallResult{
		{ID: base + 1, NamespaceID: nsID, Type: "fact", SemanticScore: 0.9, Score: 0.9},
		{ID: base + 2, NamespaceID: nsID, Type: "fact", SemanticScore: 0.8, Score: 0.8},
		{ID: base + 3, NamespaceID: nsID, Type: "episode", SemanticScore: 0.7, Score: 0.7},
	}

	impressionID, err := b.recordRecallImpression(ctx, []int64{nsID}, "batch query", "test", results)
	if err != nil {
		t.Fatal(err)
	}
	if impressionID <= 0 {
		t.Fatalf("impression id = %d, want synchronous positive id", impressionID)
	}
	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM recall_impression_results WHERE impression_id = $1", impressionID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != len(results) {
		t.Fatalf("impression result rows = %d, want %d", rows, len(results))
	}

	if _, err := b.recordRecallImpression(ctx, []int64{nsID}, "batch query", "test", results); err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		var count int64
		if err := pool.QueryRow(ctx,
			"SELECT recall_count FROM memory_utility WHERE memory_type = $1 AND memory_id = $2",
			r.Type, r.ID,
		).Scan(&count); err != nil {
			t.Fatalf("utility row for %s %d: %v", r.Type, r.ID, err)
		}
		if count != 2 {
			t.Fatalf("recall_count for %s %d = %d, want 2", r.Type, r.ID, count)
		}
	}

	// Mid-batch failure: the second row references a namespace that does not
	// exist, violating the FK. Nothing from this call may persist.
	poison := []RecallResult{
		{ID: base + 10, NamespaceID: nsID, Type: "fact", SemanticScore: 0.9, Score: 0.9},
		{ID: base + 11, NamespaceID: -1, Type: "fact", SemanticScore: 0.8, Score: 0.8},
	}
	const poisonQuery = "poison batch query"
	if _, err := b.recordRecallImpression(ctx, []int64{nsID}, poisonQuery, "test", poison); err == nil {
		t.Fatal("expected FK violation mid-batch")
	}
	var leaked int
	if err := pool.QueryRow(ctx,
		"SELECT count(*) FROM memory_utility WHERE memory_type = 'fact' AND memory_id = $1", base+10,
	).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatal("utility upsert from a failed batch persisted; transaction did not roll back")
	}
}
