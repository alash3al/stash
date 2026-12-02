package brain

import (
	"context"
	"fmt"
	"strings"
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

	createAgain, err := b.CreateNamespace(ctx, from, "from", "retry")
	if err != nil {
		t.Fatal(err)
	}
	if createAgain.Created || createAgain.ID != intoRes.ID || createAgain.Slug != into {
		t.Fatalf("create_namespace on merged slug should return canonical %+v", createAgain)
	}
	gotNS, err := b.GetNamespace(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	if gotNS.ID != intoRes.ID || gotNS.Slug != into {
		t.Fatalf("GetNamespace on merged slug should return canonical %+v", gotNS)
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

	// Recall & descendant resolution path must resolve merged slug (and preserve loser's child namespaces).
	var factID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from)
		 VALUES ($1, 'canonical fact after merge', $2, 'test-embedding', 0.9, now()) RETURNING id`,
		intoRes.ID, vec,
	).Scan(&factID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM facts WHERE id = $1", factID)
	})

	childSlug := from + "/child"
	childRes, err := b.CreateNamespace(ctx, childSlug, "child", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = $1", childRes.ID)
	})

	descIDs, err := b.resolveNamespaceIDWithDescendants(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	hasInto, hasChild := false, false
	for _, id := range descIDs {
		if id == intoRes.ID {
			hasInto = true
		}
		if id == childRes.ID {
			hasChild = true
		}
	}
	if !hasInto || !hasChild {
		t.Fatalf("resolveNamespaceIDWithDescendants(%q) = %v, want both canonical %d and child %d", from, descIDs, intoRes.ID, childRes.ID)
	}

	recalled, err := b.Recall(ctx, []string{from}, "canonical fact after merge", 5)
	if err != nil {
		t.Fatal(err)
	}
	foundFact := false
	for _, r := range recalled {
		if r.ID == factID && r.Type == "fact" {
			foundFact = true
			break
		}
	}
	if !foundFact {
		t.Fatalf("Recall via merged slug %q did not return canonical fact %d: %+v", from, factID, recalled)
	}

	// Already-merged source must be rejected.
	if _, err := b.AdminMergeNamespace(ctx, from, into, false); err == nil {
		t.Fatal("expected already-merged source to be rejected")
	}

	// Reverse merge (cycle) must be rejected.
	if _, err := b.AdminMergeNamespace(ctx, into, from, false); err == nil {
		t.Fatal("expected reverse merge cycle into merged target to be rejected")
	}

	// Merging a third namespace into an already-merged target must be rejected.
	third := fmt.Sprintf("/merge-third-%d", stamp)
	thirdRes, err := b.CreateNamespace(ctx, third, "third", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = $1", thirdRes.ID)
	})
	if _, err := b.AdminMergeNamespace(ctx, third, from, false); err == nil {
		t.Fatal("expected merge into already-merged target to be rejected")
	}
}

func TestAdminMergeNamespace_AllEntityTypesMoved(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	from := fmt.Sprintf("/merge-all-from-%d", stamp)
	into := fmt.Sprintf("/merge-all-into-%d", stamp)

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
	var causeID, effectID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from) VALUES ($1, 'cause fact', $2, 'test-embedding', 0.9, now()) RETURNING id`,
		fromRes.ID, vec,
	).Scan(&causeID); err != nil {
		t.Fatal(err)
	}
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO facts (namespace_id, content, embedding, embedding_model, confidence, valid_from) VALUES ($1, 'effect fact', $2, 'test-embedding', 0.9, now()) RETURNING id`,
		fromRes.ID, vec,
	).Scan(&effectID); err != nil {
		t.Fatal(err)
	}
	var causalID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO causal_links (namespace_id, cause_fact_id, effect_fact_id, confidence, method) VALUES ($1, $2, $3, 0.8, 'test') RETURNING id`,
		fromRes.ID, causeID, effectID,
	).Scan(&causalID); err != nil {
		t.Fatal(err)
	}
	var relID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO relationships (namespace_id, from_entity, relation_type, to_entity) VALUES ($1, 'a', 'relates', 'b') RETURNING id`,
		fromRes.ID,
	).Scan(&relID); err != nil {
		t.Fatal(err)
	}
	var goalID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO goals (namespace_id, content, priority) VALUES ($1, 'merge goal', 1) RETURNING id`,
		fromRes.ID,
	).Scan(&goalID); err != nil {
		t.Fatal(err)
	}
	var epID int64
	if err := b.pool.QueryRow(ctx,
		`INSERT INTO episodes (namespace_id, content, embedding, embedding_model) VALUES ($1, 'ep', $2, 'test-embedding') RETURNING id`,
		fromRes.ID, vec,
	).Scan(&epID); err != nil {
		t.Fatal(err)
	}
	if err := b.SetContext(ctx, from, "focus", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	dry, err := b.AdminMergeNamespace(ctx, from, into, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Counts.Episodes != 1 || dry.Counts.Facts != 2 || dry.Counts.Relationships != 1 ||
		dry.Counts.CausalLinks != 1 || dry.Counts.Contexts != 1 || dry.Counts.Goals != 1 {
		t.Fatalf("dry-run counts: %+v", dry.Counts)
	}

	applied, err := b.AdminMergeNamespace(ctx, from, into, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Moved.EpisodeIDs) != 1 || len(applied.Moved.FactIDs) != 2 ||
		len(applied.Moved.RelationshipIDs) != 1 || len(applied.Moved.CausalLinkIDs) != 1 ||
		len(applied.Moved.GoalIDs) != 1 || len(applied.Moved.ContextIDs) != 1 {
		t.Fatalf("moved ids: %+v", applied.Moved)
	}
	if applied.Moved.ContextIDs[0] != fromRes.ID {
		t.Fatalf("context undo id should be source namespace_id %d, got %d", fromRes.ID, applied.Moved.ContextIDs[0])
	}

	assertOnInto := func(table string, id int64) {
		t.Helper()
		var nsID int64
		if err := b.pool.QueryRow(ctx,
			fmt.Sprintf(`SELECT namespace_id FROM %s WHERE id = $1`, table), id,
		).Scan(&nsID); err != nil {
			t.Fatal(err)
		}
		if nsID != intoRes.ID {
			t.Fatalf("%s id %d on namespace %d, want %d", table, id, nsID, intoRes.ID)
		}
	}
	assertOnInto("episodes", epID)
	assertOnInto("relationships", relID)
	assertOnInto("causal_links", causalID)
	assertOnInto("goals", goalID)
	var ctxNS int64
	if err := b.pool.QueryRow(ctx, `SELECT namespace_id FROM contexts WHERE namespace_id = $1`, intoRes.ID).Scan(&ctxNS); err != nil {
		t.Fatal(err)
	}
	var factCount int
	if err := b.pool.QueryRow(ctx, `SELECT COUNT(*) FROM facts WHERE namespace_id = $1`, intoRes.ID).Scan(&factCount); err != nil {
		t.Fatal(err)
	}
	if factCount != 2 {
		t.Fatalf("facts on target=%d want 2", factCount)
	}
}

func TestAdminMergeNamespace_ContextsConflictAborts(t *testing.T) {
	b, ctx := openEpisodeOnlyTestBrain(t, DefaultConfig())
	stamp := time.Now().UnixNano()
	from := fmt.Sprintf("/merge-ctx-from-%d", stamp)
	into := fmt.Sprintf("/merge-ctx-into-%d", stamp)

	fromRes, err := b.CreateNamespace(ctx, from, "from", "test")
	if err != nil {
		t.Fatal(err)
	}
	intoRes, err := b.CreateNamespace(ctx, into, "into", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM contexts WHERE namespace_id = ANY($1)", []int64{fromRes.ID, intoRes.ID})
		_, _ = b.pool.Exec(context.Background(), "DELETE FROM namespaces WHERE id = ANY($1)", []int64{fromRes.ID, intoRes.ID})
	})

	if err := b.SetContext(ctx, from, "from focus", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := b.SetContext(ctx, into, "into focus", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.pool.Exec(ctx,
		`INSERT INTO episodes (namespace_id, content, embedding, embedding_model) VALUES ($1, 'ep-before-abort', $2, 'test-embedding')`,
		fromRes.ID, pgvector.NewVector([]float32{1, 0, 0}),
	); err != nil {
		t.Fatal(err)
	}

	_, err = b.AdminMergeNamespace(ctx, from, into, false)
	if err == nil || !strings.Contains(err.Error(), "both namespaces have context rows") {
		t.Fatalf("expected contexts conflict error, got %v", err)
	}

	// Verify transaction rolled back: episode stays on from and merged_into remains NULL.
	var onFrom int
	if err := b.pool.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE namespace_id = $1`, fromRes.ID).Scan(&onFrom); err != nil {
		t.Fatal(err)
	}
	if onFrom != 1 {
		t.Fatalf("expected rollback to keep episode on source, got count=%d", onFrom)
	}
	var mergedInto *int64
	if err := b.pool.QueryRow(ctx, `SELECT merged_into FROM namespaces WHERE id = $1`, fromRes.ID).Scan(&mergedInto); err != nil {
		t.Fatal(err)
	}
	if mergedInto != nil {
		t.Fatalf("expected merged_into to remain NULL after rollback, got %d", *mergedInto)
	}
}
