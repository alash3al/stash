package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/queries"
	"github.com/pgvector/pgvector-go"
)

// TestForgetExactContentHealthProbe documents SHOP-104: forgetting by the exact
// canary string must remove that episode even when similar probes share a namespace.
func TestForgetExactContentHealthProbe(t *testing.T) {
	dsn := os.Getenv("STASH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STASH_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn, "test-embedding", 3)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q, err := queries.New()
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(pool, episodeOnlyTestEmbedder{}, &countingReasoner{}, q, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	stamp := time.Now().UnixNano()
	slug := fmt.Sprintf("%s/shop-104-%d", HealthProbeNamespacePrefix, stamp)
	nsID := createTestNamespace(t, b, ctx, slug)

	insertEpisode := func(content string) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO episodes (namespace_id, content, embedding, embedding_model, occurred_at)
			 VALUES ($1, $2, $3, 'test-embedding', now()) RETURNING id`,
			nsID, content, pgvector.NewVector([]float32{1, 0, 0}),
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	older := "MotionOS memory spine canary mc-canary-old. Ephemeral health probe — safe to forget."
	target := fmt.Sprintf("MotionOS memory spine canary mc-canary-%d. Ephemeral health probe — safe to forget.", stamp)
	olderID := insertEpisode(older)
	targetID := insertEpisode(target)

	got, err := b.Forget(ctx, []string{slug}, ForgetInput{About: target})
	if err != nil {
		t.Fatal(err)
	}
	if got.EpisodesAffected != 1 {
		t.Fatalf("forget = %+v, want 1 episode affected", got)
	}

	var targetDeleted bool
	if err := pool.QueryRow(ctx, "SELECT deleted_at IS NOT NULL FROM episodes WHERE id = $1", targetID).Scan(&targetDeleted); err != nil || !targetDeleted {
		t.Fatalf("target episode %d should be deleted", targetID)
	}
	var olderDeleted bool
	if err := pool.QueryRow(ctx, "SELECT deleted_at IS NOT NULL FROM episodes WHERE id = $1", olderID).Scan(&olderDeleted); err != nil || olderDeleted {
		t.Fatalf("older probe episode %d must remain", olderID)
	}
}

func TestPurgeHealthProbesIntegration(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	slug := fmt.Sprintf("%s/purge-%d", HealthProbeNamespacePrefix, stamp)
	nsID := createTestNamespace(t, b, ctx, slug)

	insertEpisode := func(content string) {
		t.Helper()
		if _, err := b.pool.Exec(ctx,
			`INSERT INTO episodes (namespace_id, content, embedding, embedding_model, occurred_at)
			 VALUES ($1, $2, $3, 'test-embedding', now())`,
			nsID, content, pgvector.NewVector([]float32{1, 0, 0}),
		); err != nil {
			t.Fatal(err)
		}
	}
	insertFact := func(content string) {
		t.Helper()
		if _, err := b.pool.Exec(ctx,
			`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from)
			 VALUES ($1, $2, $3, 'test-embedding', 0.9, now())`,
			nsID, content, pgvector.NewVector([]float32{1, 0, 0}),
		); err != nil {
			t.Fatal(err)
		}
	}

	probe := "MotionOS memory spine canary mc-canary-purge. Ephemeral health probe — safe to forget."
	insertEpisode(probe)
	insertFact(probe)
	insertEpisode("permanent product note")

	dry, err := b.PurgeHealthProbes(ctx, slug, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Matched != 2 {
		t.Fatalf("dry run matched = %d, want 2", dry.Matched)
	}

	backup := filepath.Join(t.TempDir(), "health-probes-backup.json")
	applied, err := b.PurgeHealthProbes(ctx, slug, backup, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Matched != 2 || applied.Forgotten < 2 {
		t.Fatalf("apply = %+v, want matched=2 forgotten>=2", applied)
	}

	raw, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	var rows []HealthProbeBackupRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("backup rows = %d, want 2", len(rows))
	}

	var remaining int
	if err := b.pool.QueryRow(ctx,
		`SELECT count(*) FROM episodes WHERE namespace_id = $1 AND deleted_at IS NULL`,
		nsID,
	).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("active episodes after purge = %d, want 1 (non-probe left)", remaining)
	}

	again, err := b.PurgeHealthProbes(ctx, slug, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if again.Matched != 0 {
		t.Fatalf("probe count after purge = %d, want 0", again.Matched)
	}
}