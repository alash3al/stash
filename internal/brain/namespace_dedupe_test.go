package brain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/embedder"
	"github.com/alash3al/stash/internal/queries"
	"github.com/pgvector/pgvector-go"
)

func TestMergeDestinationMemoryCountGuard(t *testing.T) {
	src := MemoryRowCounts{Episodes: 2, Facts: 1, Relationships: 0}
	dst := MemoryRowCounts{Episodes: 1, Facts: 0, Relationships: 3}
	afterOK := MemoryRowCounts{Episodes: 3, Facts: 1, Relationships: 3}
	if !mergeDestinationMemoryCountOK(src, dst, afterOK) {
		t.Fatal("expected preserved counts to pass guard")
	}
	afterBad := MemoryRowCounts{Episodes: 2, Facts: 1, Relationships: 3}
	if mergeDestinationMemoryCountOK(src, dst, afterBad) {
		t.Fatal("guard must fail when destination totals drop rows")
	}
}

func TestGlobalMemoryCountGuard(t *testing.T) {
	before := MemoryRowCounts{Episodes: 5, Facts: 2, Relationships: 1}
	afterOK := before
	if !globalMemoryCountOK(before, afterOK) {
		t.Fatal("expected unchanged global total to pass")
	}
	afterBad := MemoryRowCounts{Episodes: 4, Facts: 2, Relationships: 1}
	if globalMemoryCountOK(before, afterBad) {
		t.Fatal("guard must fail when global total changes")
	}
}

func TestCINamespaceAdminTestsRequirePostgresDSN(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("CI guard only runs in GitHub Actions")
	}
	if os.Getenv("STASH_TEST_POSTGRES_DSN") == "" {
		t.Fatal("STASH_TEST_POSTGRES_DSN must be set in CI so namespace dedupe/merge integration tests execute")
	}
}

func TestLoadDedupeManifest_SHOP102Valid(t *testing.T) {
	_, mpath, _, _ := runtime.Caller(0)
	manifest := filepath.Join(filepath.Dir(mpath), "..", "..", "data", "namespace-dedupe-shop102.json")
	m, err := LoadDedupeManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Merges) != 10 {
		t.Fatalf("expected 10 merge pairs, got %d", len(m.Merges))
	}
	srcs := map[string]bool{}
	for _, pair := range m.Merges {
		if pair.Src == "" || pair.Dst == "" || pair.Src == pair.Dst {
			t.Fatalf("invalid merge pair: %+v", pair)
		}
		if srcs[pair.Src] {
			t.Fatalf("duplicate src %q", pair.Src)
		}
		srcs[pair.Src] = true
	}
	for _, pair := range m.Merges {
		if srcs[pair.Dst] {
			t.Fatalf("merge destination %q is also a merge source", pair.Dst)
		}
	}
	counts := MemoryRowCounts{Episodes: 2, Facts: 3, Relationships: 4}
	if counts.Total() != 9 {
		t.Fatalf("Total() = %d, want 9", counts.Total())
	}
}

func TestApplyDedupeManifestDryRunPlansWithoutWriting(t *testing.T) {
	dsn := os.Getenv("STASH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STASH_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	const dim = 3
	pool, err := db.Open(ctx, dsn, "test-embedding", dim)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q, _ := queries.New()
	b, err := New(pool, &embedder.Fake{Dimensions: dim}, stubReasoner{}, q, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}

	_, mpath, _, _ := runtime.Caller(0)
	manifest := filepath.Join(filepath.Dir(mpath), "..", "..", "data", "namespace-dedupe-shop102.json")
	m, err := LoadDedupeManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	report, err := b.ApplyDedupeManifest(ctx, m, true)
	if err != nil {
		t.Fatal(err)
	}
	if !report.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if len(report.Merges) != 0 {
		t.Fatalf("expected 0 executed merges in dry-run, got %d", len(report.Merges))
	}
	if len(report.PlannedMerges) != len(m.Merges) {
		t.Fatalf("expected %d planned merges, got %d", len(m.Merges), len(report.PlannedMerges))
	}
}

func TestApplyDedupeManifestApplyPreservesCountsIntegration(t *testing.T) {
	dsn := os.Getenv("STASH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STASH_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	const dim = 3
	pool, err := db.Open(ctx, dsn, "test-embedding", dim)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q, _ := queries.New()
	b, err := New(pool, &embedder.Fake{Dimensions: dim}, stubReasoner{}, q, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}

	stamp := time.Now().UnixNano()
	srcSlug := fmt.Sprintf("/test-dedupe-src-%d", stamp)
	dstSlug := fmt.Sprintf("/test-dedupe-dst-%d", stamp)
	scrubSlug := fmt.Sprintf("/test-dedupe-scrub-%d", stamp)

	srcRes, err := b.CreateNamespace(ctx, srcSlug, "src", "source namespace")
	if err != nil {
		t.Fatal(err)
	}
	dstRes, err := b.CreateNamespace(ctx, dstSlug, "dst", "dest namespace")
	if err != nil {
		t.Fatal(err)
	}
	scrubRes, err := b.CreateNamespace(ctx, scrubSlug, "scrub", "App live on Cloud Run; leaving Cloudflare Workers/OpenNext/R2 for Cloud Run + GCS.")
	if err != nil {
		t.Fatal(err)
	}
	srcID := srcRes.ID
	dstID := dstRes.ID
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = ANY($1)", []int64{srcID, dstID, scrubRes.ID})
	})

	vec := pgvector.NewVector([]float32{1, 0, 0})
	if _, err := pool.Exec(ctx,
		`INSERT INTO episodes (namespace_id, content, embedding, embedding_model) VALUES ($1, 'src-ep', $2, 'test-embedding'), ($3, 'dst-ep', $2, 'test-embedding')`,
		srcID, vec, dstID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from) VALUES ($1, 'src-fact', $2, 'test-embedding', 0.9, now()), ($3, 'dst-fact', $2, 'test-embedding', 0.9, now())`,
		srcID, vec, dstID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO relationships (namespace_id, from_entity, relation_type, to_entity, confidence) VALUES ($1, 'a', 'uses', 'b', 0.9)`,
		srcID,
	); err != nil {
		t.Fatal(err)
	}

	m := &DedupeManifest{
		Merges: []struct {
			Src string `json:"src"`
			Dst string `json:"dst"`
		}{
			{Src: srcSlug, Dst: dstSlug},
		},
		ScrubDescriptions: []string{scrubSlug},
	}

	dry, err := b.ApplyDedupeManifest(ctx, m, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.PlannedMerges) != 1 || len(dry.Merges) != 0 {
		t.Fatalf("dry-run report unexpected: %+v", dry)
	}
	if _, err := b.GetNamespace(ctx, srcSlug); err != nil {
		t.Fatalf("dry-run must not delete src namespace: %v", err)
	}

	applied, err := b.ApplyDedupeManifest(ctx, m, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Merges) != 1 {
		t.Fatalf("expected 1 executed merge, got %d", len(applied.Merges))
	}
	if applied.Before != applied.After || applied.Before.Total() != applied.After.Total() {
		t.Fatalf("apply changed memory counts: before=%+v after=%+v", applied.Before, applied.After)
	}

	if _, err := b.GetNamespace(ctx, srcSlug); err == nil {
		t.Fatal("expected src namespace to be removed after apply")
	}

	var dstEpisodes, dstFacts, dstRels int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE namespace_id = $1`, dstID).Scan(&dstEpisodes); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM facts WHERE namespace_id = $1`, dstID).Scan(&dstFacts); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM relationships WHERE namespace_id = $1`, dstID).Scan(&dstRels); err != nil {
		t.Fatal(err)
	}
	if dstEpisodes != 2 || dstFacts != 2 || dstRels != 1 {
		t.Fatalf("dst counts mismatch after merge: episodes=%d facts=%d rels=%d", dstEpisodes, dstFacts, dstRels)
	}

	scrubbedNS, err := b.GetNamespace(ctx, scrubSlug)
	if err != nil {
		t.Fatal(err)
	}
	if scrubbedNS.Description != "App live on Cloud Run." {
		t.Fatalf("expected exact scrubbed description, got %q", scrubbedNS.Description)
	}
}
