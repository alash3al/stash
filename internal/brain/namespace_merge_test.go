package brain

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/db"
	"github.com/alash3al/stash/internal/embedder"
	"github.com/alash3al/stash/internal/queries"
)

func TestMergeRenameEditNamespaceIntegration(t *testing.T) {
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
	base := fmt.Sprintf("/test/merge-%d", time.Now().UnixNano())
	a, c := base+"/a", base+"/b"
	for _, s := range []string{a, c} {
		if _, err := b.CreateNamespace(ctx, s, s, "cloudflare"); err != nil {
			t.Fatal(err)
		}
	}
	for i, s := range []string{a, a, c} {
		if _, err := b.Remember(ctx, s, fmt.Sprintf("memory %d", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	count := func(slug string) int {
		var n int
		pool.QueryRow(ctx, "SELECT count(*) FROM episodes e JOIN namespaces n ON n.id=e.namespace_id WHERE n.slug=$1", slug).Scan(&n)
		return n
	}
	if _, err := b.MergeNamespace(ctx, a, c); err != nil {
		t.Fatal(err)
	}
	if got := count(c); got != 3 {
		t.Fatalf("dst episodes = %d, want 3", got)
	}
	if _, err := b.GetNamespace(ctx, a); err != ErrNamespaceNotFound {
		t.Fatalf("src should be gone, err=%v", err)
	}
	d := "no stale infra"
	if err := b.UpdateNamespaceDescription(ctx, c, nil, &d); err != nil {
		t.Fatal(err)
	}
	if err := b.RenameNamespace(ctx, c, base+"/renamed"); err != nil {
		t.Fatal(err)
	}
	ns, err := b.GetNamespace(ctx, base+"/renamed")
	if err != nil || ns.Description != d || count(base+"/renamed") != 3 {
		t.Fatalf("rename/edit failed: %v %+v", err, ns)
	}
}
