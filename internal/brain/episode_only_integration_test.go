package brain

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/queries"
	"github.com/pgvector/pgvector-go"
)

type episodeOnlyTestEmbedder struct{}

func (episodeOnlyTestEmbedder) Embed(context.Context, string) ([]float32, error) {
	return []float32{1, 0, 0}, nil
}
func (episodeOnlyTestEmbedder) Model() string { return "test-embedding" }
func (episodeOnlyTestEmbedder) Dims() int     { return 3 }

func openEpisodeOnlyTestBrain(t *testing.T, cfg Config) (*Brain, context.Context) {
	t.Helper()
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
	b, err := New(pool, episodeOnlyTestEmbedder{}, &countingReasoner{}, q, cfg)
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, ctx
}

func createTestNamespace(t *testing.T, b *Brain, ctx context.Context, slug string) int64 {
	t.Helper()
	res, err := b.CreateNamespace(ctx, slug, "test", "integration test")
	if err != nil {
		t.Fatal(err)
	}
	id := res.ID
	t.Cleanup(func() { _, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = $1", id) })
	return id
}

// TestExpireFactsIntegration pins the admin command's contract: dry-run is
// read-only, apply only sets valid_until on matching active rows in the target
// namespace, nothing is ever deleted, and LIKE wildcards in --match are literal.
func TestExpireFactsIntegration(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	slug := fmt.Sprintf("/expire-facts-test-%d", stamp)
	other := fmt.Sprintf("/expire-facts-other-%d", stamp)
	nsID := createTestNamespace(t, b, ctx, slug)
	otherID := createTestNamespace(t, b, ctx, other)

	insert := func(ns int64, content string, validUntil *time.Time, deleted bool) int64 {
		t.Helper()
		var deletedAt *time.Time
		if deleted {
			now := time.Now()
			deletedAt = &now
		}
		var id int64
		if err := b.pool.QueryRow(ctx,
			`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from, valid_until, deleted_at)
			 VALUES ($1, $2, $3, 'test-embedding', 0.9, now(), $4, $5) RETURNING id`,
			ns, content, pgvector.NewVector([]float32{1, 0, 0}), validUntil, deletedAt,
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)

	target := insert(nsID, "healthcheck canary 50% ok", nil, false)
	nonMatch := insert(nsID, "real decision about pricing", nil, false)
	alreadyExpired := insert(nsID, "healthcheck canary 50% ok (old)", &past, false)
	softDeleted := insert(nsID, "healthcheck canary 50% ok (deleted)", nil, true)
	otherNS := insert(otherID, "healthcheck canary 50% ok", nil, false)
	wildcardBait := insert(nsID, "healthcheck canary 500 ok", nil, false)

	countRows := func() int {
		var n int
		if err := b.pool.QueryRow(ctx, "SELECT count(*) FROM facts WHERE namespace_id = ANY($1)", []int64{nsID, otherID}).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	validUntil := func(id int64) *time.Time {
		var v *time.Time
		if err := b.pool.QueryRow(ctx, "SELECT valid_until FROM facts WHERE id = $1", id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := countRows()

	dry, err := b.ExpireFacts(ctx, slug, "50%", true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.Matched != 1 || dry.Expired != 0 {
		t.Fatalf("dry run = %+v, want matched=1 expired=0 (the %% must be literal)", dry)
	}
	if validUntil(target) != nil {
		t.Fatal("dry run mutated a row")
	}

	applied, err := b.ExpireFacts(ctx, slug, "50%", false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Matched != 1 || applied.Expired != 1 {
		t.Fatalf("apply = %+v, want matched=1 expired=1", applied)
	}
	if validUntil(target) == nil {
		t.Fatal("matching active fact was not expired")
	}
	if len(applied.ExpiredIDs) != 1 || applied.ExpiredIDs[0] != target {
		t.Fatalf("ExpiredIDs = %v, want [%d]", applied.ExpiredIDs, target)
	}
	if _, err := b.pool.Exec(ctx, `UPDATE facts SET valid_until = NULL WHERE id = ANY($1)`, applied.ExpiredIDs); err != nil {
		t.Fatal(err)
	}
	if validUntil(target) != nil {
		t.Fatal("undo did not restore target")
	}
	if got := validUntil(alreadyExpired); got == nil || !got.Equal(past) {
		t.Fatalf("undo touched alreadyExpired: %v", got)
	}
	if _, err := b.ExpireFacts(ctx, slug, "50%", false); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"non-match": nonMatch, "soft-deleted": softDeleted, "other namespace": otherNS, "wildcard bait": wildcardBait} {
		if validUntil(id) != nil {
			t.Fatalf("%s fact %d was expired but must not be", name, id)
		}
	}
	if got := validUntil(alreadyExpired); got == nil || !got.Equal(past) {
		t.Fatalf("already-expired fact had valid_until rewritten: got %v want %v", got, past)
	}
	if after := countRows(); after != before {
		t.Fatalf("row count changed %d -> %d; expire-facts must never delete", before, after)
	}

	if _, err := b.ExpireFacts(ctx, "/", "", false); err == nil {
		t.Fatal("expire-facts on / must be refused")
	}
}

// TestEpisodeOnlyNamespaceAdvancesPersistedCheckpointIntegration proves an
// episode-only namespace moves its persisted cursor past every fetched episode
// (including one with a NULL embedding) without creating facts, so the next
// cycle does not re-read the same batch forever.
func TestEpisodeOnlyNamespaceAdvancesPersistedCheckpointIntegration(t *testing.T) {
	stamp := time.Now().UnixNano()
	slug := fmt.Sprintf("/episode-only-test-%d", stamp)
	cfg := DefaultConfig()
	cfg.EpisodeOnlyNamespacePrefixes = []string{slug}
	b, ctx := openEpisodeOnlyTestBrain(t, cfg)
	nsID := createTestNamespace(t, b, ctx, slug)

	vec := pgvector.NewVector([]float32{1, 0, 0})
	episodes := []struct {
		content string
		vec     any
		model   any
	}{
		{"healthcheck ping 0", vec, "test-embedding"},
		{"healthcheck ping 1 (null embedding)", nil, nil},
		{"healthcheck ping 2 (null embedding_model)", vec, nil},
		{"healthcheck ping 3 (trailing embedded)", vec, "test-embedding"},
	}

	var maxID int64
	for _, ep := range episodes {
		var id int64
		if err := b.pool.QueryRow(ctx,
			`INSERT INTO episodes (namespace_id, content, embedding, embedding_model, occurred_at)
			 VALUES ($1, $2, $3, $4, now()) RETURNING id`,
			nsID, ep.content, ep.vec, ep.model,
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id > maxID {
			maxID = id
		}
	}

	result, err := b.ConsolidateByID(ctx, nsID)
	if err != nil {
		t.Fatal(err)
	}
	if result.EpisodesRead != len(episodes) {
		t.Fatalf("episodes_read = %d, want %d (errors: %v)", result.EpisodesRead, len(episodes), result.Errors)
	}
	if result.FactsCreated != 0 {
		t.Fatalf("episode-only namespace created %d facts", result.FactsCreated)
	}

	var persisted int64
	if err := b.pool.QueryRow(ctx, "SELECT last_episode_id FROM consolidation_progress WHERE namespace_id = $1", nsID).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if persisted != maxID {
		t.Fatalf("persisted last_episode_id = %d, want %d", persisted, maxID)
	}

	again, err := b.ConsolidateByID(ctx, nsID)
	if err != nil {
		t.Fatal(err)
	}
	if again.EpisodesRead != 0 {
		t.Fatalf("second cycle re-read %d episodes; checkpoint did not hold", again.EpisodesRead)
	}

	var facts int
	if err := b.pool.QueryRow(ctx, "SELECT count(*) FROM facts WHERE namespace_id = $1", nsID).Scan(&facts); err != nil {
		t.Fatal(err)
	}
	if facts != 0 {
		t.Fatalf("facts in episode-only namespace = %d, want 0", facts)
	}
}
