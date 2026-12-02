package brain_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/brain"
	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/queries"
)

func TestGetContextExpiryIntegration(t *testing.T) {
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
	cfg := brain.DefaultConfig()
	br, err := brain.New(pool, fixedEmbedder{vector: []float32{1, 0, 0}}, noopReasoner{}, q, cfg)
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	defer br.Close()

	now := time.Now().UTC()
	slug := fmt.Sprintf("/context-expiry-test-%d", now.UnixNano())
	nsRes, err := br.CreateNamespace(ctx, slug, "context expiry", "integration")
	if err != nil {
		t.Fatal(err)
	}
	nsID := nsRes.ID
	defer func() { _, _ = pool.Exec(ctx, "DELETE FROM namespaces WHERE id = $1", nsID) }()
	past := now.Add(-time.Hour)
	if _, err := pool.Exec(ctx,
		`INSERT INTO contexts (namespace_id, focus, expires_at) VALUES ($1, $2, $3)`,
		nsID, "expired focus", past,
	); err != nil {
		t.Fatal(err)
	}

	stored, err := br.GetContext(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.Focus != "expired focus" {
		t.Fatalf("stored context = %+v", stored)
	}

	hidden := brain.BuildContextView(stored, false, now)
	if hidden.Focus != "" {
		t.Fatalf("default view should hide expired focus, got %q", hidden.Focus)
	}

	shown := brain.BuildContextView(stored, true, now)
	if shown.Focus != "expired focus" || shown.Expired == nil || !*shown.Expired {
		t.Fatalf("include_expired view = %+v", shown)
	}

	future := now.Add(time.Hour)
	if err := br.SetContext(ctx, slug, "live focus", future); err != nil {
		t.Fatal(err)
	}
	live, err := br.GetContext(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	liveView := brain.BuildContextView(live, false, now)
	if liveView.Expired == nil || *liveView.Expired {
		t.Fatalf("live view expired = %v", liveView.Expired)
	}
	if liveView.Focus != "live focus" {
		t.Fatalf("live focus = %q", liveView.Focus)
	}
}
