package brain

import (
	"context"
	"strings"
	"testing"
)

func int64Ptr(v int64) *int64 { return &v }

func TestWalkMergedIntoChain(t *testing.T) {
	t.Run("unmerged returns start id", func(t *testing.T) {
		got, err := walkMergedIntoChain(10, func(id int64) (*int64, error) {
			return nil, nil
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != 10 {
			t.Fatalf("got %d, want 10", got)
		}
	})

	t.Run("follows chain to canonical", func(t *testing.T) {
		links := map[int64]*int64{
			1: int64Ptr(2),
			2: int64Ptr(3),
			3: nil,
		}
		got, err := walkMergedIntoChain(1, func(id int64) (*int64, error) {
			return links[id], nil
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != 3 {
			t.Fatalf("got %d, want 3", got)
		}
	})

	t.Run("detects two-node cycle", func(t *testing.T) {
		links := map[int64]*int64{
			1: int64Ptr(2),
			2: int64Ptr(1),
		}
		_, err := walkMergedIntoChain(1, func(id int64) (*int64, error) {
			return links[id], nil
		})
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("expected cycle error, got %v", err)
		}
	})

	t.Run("detects self loop", func(t *testing.T) {
		_, err := walkMergedIntoChain(7, func(id int64) (*int64, error) {
			return int64Ptr(7), nil
		})
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("expected cycle error, got %v", err)
		}
	})

	t.Run("caps excessive chain depth", func(t *testing.T) {
		_, err := walkMergedIntoChain(1, func(id int64) (*int64, error) {
			return int64Ptr(id + 1), nil
		})
		if err == nil || !strings.Contains(err.Error(), "exceeded") {
			t.Fatalf("expected depth error, got %v", err)
		}
	})
}

func TestAdminMergeNamespace_Validation(t *testing.T) {
	var b Brain
	ctx := context.Background()
	if _, err := b.AdminMergeNamespace(ctx, "/a", "/a", true); err == nil {
		t.Fatal("expected error when from == into")
	}
	if _, err := b.AdminMergeNamespace(ctx, "/", "/a", true); err == nil {
		t.Fatal("expected error when merging root")
	}
	if _, err := b.AdminMergeNamespace(ctx, "/a", "/", true); err == nil {
		t.Fatal("expected error when merging into root")
	}
	if _, err := b.AdminMergeNamespace(ctx, "invalid", "/a", true); err == nil {
		t.Fatal("expected error for invalid path")
	}
}
