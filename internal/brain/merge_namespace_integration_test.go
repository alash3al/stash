package brain

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"
)

func TestCreateNamespaceNormalizedCollisionIntegration(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	live := fmt.Sprintf("/merge-collision-live-%d", stamp)
	twin := fmt.Sprintf("/merge-collision-live_%d", stamp) // same normalized key as hyphen variant

	liveRes, err := b.CreateNamespace(ctx, live, "live", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = $1", liveRes.ID) })

	twinRes, err := b.CreateNamespace(ctx, twin, "twin", "test")
	if err != nil {
		t.Fatal(err)
	}
	if twinRes.Created {
		t.Fatal("expected normalized collision to refuse new namespace")
	}
	if twinRes.Slug != live {
		t.Fatalf("expected canonical slug %q, got %q", live, twinRes.Slug)
	}
	if twinRes.ID != liveRes.ID {
		t.Fatalf("expected same id %d, got %d", liveRes.ID, twinRes.ID)
	}
}

func TestAdminMergeNamespaceIntegration(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	from := fmt.Sprintf("/merge-from-%d", stamp)
	into := fmt.Sprintf("/merge-into-%d", stamp)

	fromRes, err := b.CreateNamespace(ctx, from, "from", "test")
	if err != nil {
		t.Fatal(err)
	}
	intoRes, err := b.CreateNamespace(ctx, into, "into", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM namespace_merge_log WHERE from_namespace_id = $1", fromRes.ID)
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = ANY($1)", []int64{fromRes.ID, intoRes.ID})
	})

	vec := pgvector.NewVector([]float32{1, 0, 0})
	var epID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO episodes (namespace_id, content, embedding, embedding_model) VALUES ($1, 'ep', $2, 'test-embedding') RETURNING id`,
		fromRes.ID, vec,
	).Scan(&epID); err != nil {
		t.Fatal(err)
	}

	dry, err := b.AdminMergeNamespace(ctx, from, into, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Counts.Episodes != 1 {
		t.Fatalf("dry-run episodes=%d want 1", dry.Counts.Episodes)
	}

	var still int
	if err := b.pool.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE namespace_id = $1`, fromRes.ID).Scan(&still); err != nil {
		t.Fatal(err)
	}
	if still != 1 {
		t.Fatal("dry-run must not move rows")
	}

	applied, err := b.AdminMergeNamespace(ctx, from, into, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Counts.Episodes != 1 || len(applied.Moved.EpisodeIDs) != 1 {
		t.Fatalf("apply move episodes: %+v", applied)
	}
	if applied.MergeLogID == 0 {
		t.Fatal("expected merge log id")
	}

	canonical, err := b.resolveNamespaceID(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	if canonical != intoRes.ID {
		t.Fatalf("merged slug should resolve to into id %d, got %d", intoRes.ID, canonical)
	}

	var onInto int
	if err := b.pool.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE namespace_id = $1 AND id = $2`, intoRes.ID, epID).Scan(&onInto); err != nil {
		t.Fatal(err)
	}
	if onInto != 1 {
		t.Fatal("episode should live on target namespace after merge")
	}

	epID2, err := b.Remember(ctx, from, "after merge", nil)
	if err != nil {
		t.Fatal(err)
	}
	var wrote int
	if err := b.pool.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE id = $1 AND namespace_id = $2`, epID2, intoRes.ID).Scan(&wrote); err != nil {
		t.Fatal(err)
	}
	if wrote != 1 {
		t.Fatal("write via merged slug should land on canonical namespace")
	}
}
