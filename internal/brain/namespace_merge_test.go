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

func newNamespaceTestBrain(t *testing.T) (*Brain, context.Context, func(string) int) {
	t.Helper()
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
	t.Cleanup(pool.Close)
	q, _ := queries.New()
	b, err := New(pool, &embedder.Fake{Dimensions: dim}, stubReasoner{}, q, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	count := func(slug string) int {
		var n int
		pool.QueryRow(ctx, "SELECT count(*) FROM episodes e JOIN namespaces n ON n.id=e.namespace_id WHERE n.slug=$1", slug).Scan(&n)
		return n
	}
	return b, ctx, count
}

func TestRenameNamespaceReprefixesDescendantsAndRejectsCollision(t *testing.T) {
	b, ctx, count := newNamespaceTestBrain(t)
	base := fmt.Sprintf("/test/rename-%d", time.Now().UnixNano())
	parent, child, other := base+"/p", base+"/p/c", base+"/other"
	for _, s := range []string{parent, child, other} {
		if _, err := b.CreateNamespace(ctx, s, s, "d"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Remember(ctx, child, "child memory", nil); err != nil {
		t.Fatal(err)
	}

	// Collision: target exists. Must fail and leave both namespaces untouched.
	if err := b.RenameNamespace(ctx, parent, other); err == nil {
		t.Fatal("expected rename onto an existing slug to fail")
	}
	if _, err := b.GetNamespace(ctx, parent); err != nil {
		t.Fatalf("parent must survive failed rename: %v", err)
	}
	if _, err := b.GetNamespace(ctx, child); err != nil {
		t.Fatalf("child must survive failed rename: %v", err)
	}

	// Success: descendants move with the parent and keep their memories.
	renamed := base + "/q"
	if err := b.RenameNamespace(ctx, parent, renamed); err != nil {
		t.Fatal(err)
	}
	if _, err := b.GetNamespace(ctx, parent); err != ErrNamespaceNotFound {
		t.Fatalf("old parent slug should be gone, err=%v", err)
	}
	if _, err := b.GetNamespace(ctx, renamed); err != nil {
		t.Fatal(err)
	}
	if got := count(renamed + "/c"); got != 1 {
		t.Fatalf("descendant episodes after rename = %d, want 1", got)
	}

	if err := b.RenameNamespace(ctx, base+"/missing", base+"/x"); err != ErrNamespaceNotFound {
		t.Fatalf("missing source: err=%v", err)
	}
	if err := b.RenameNamespace(ctx, "/", base+"/x"); err == nil {
		t.Fatal("renaming root must fail")
	}
}

func TestUpdateNamespaceDescriptionPartialAndClear(t *testing.T) {
	b, ctx, _ := newNamespaceTestBrain(t)
	slug := fmt.Sprintf("/test/edit-%d", time.Now().UnixNano())
	if _, err := b.CreateNamespace(ctx, slug, "orig name", "orig desc"); err != nil {
		t.Fatal(err)
	}
	newName := "new name"
	if err := b.UpdateNamespaceDescription(ctx, slug, &newName, nil); err != nil {
		t.Fatal(err)
	}
	ns, _ := b.GetNamespace(ctx, slug)
	if ns.Name != "new name" || ns.Description != "orig desc" {
		t.Fatalf("name-only edit changed description: %+v", ns)
	}
	empty := ""
	if err := b.UpdateNamespaceDescription(ctx, slug, nil, &empty); err != nil {
		t.Fatal(err)
	}
	ns, _ = b.GetNamespace(ctx, slug)
	if ns.Description != "" || ns.Name != "new name" {
		t.Fatalf("clear description failed: %+v", ns)
	}
	if err := b.UpdateNamespaceDescription(ctx, slug+"-nope", &newName, nil); err != ErrNamespaceNotFound {
		t.Fatalf("missing slug: err=%v", err)
	}
}
