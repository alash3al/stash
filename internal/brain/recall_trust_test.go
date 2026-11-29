package brain

import (
	"testing"
	"time"
)

func TestApplyRecallMinScoreHybridPathUsesCosineNotRRF(t *testing.T) {
	// Default recall always runs hybrid FTS when it matches; mergeHybridCandidates
	// replaces Score with RRF (~0.08+). The floor must still drop weak cosines.
	dense := []RecallResult{
		{ID: 1, Type: "fact", SemanticScore: 0.012, Score: 0.012, RetrievalMode: "semantic", Content: "weak neighbor"},
	}
	lexical := []RecallResult{
		{ID: 99, Type: "fact", Score: 0.25, RetrievalMode: "hybrid_lexical", LexicalMatch: true, Content: "TOL-3942"},
	}
	merged := mergeHybridCandidates(dense, lexical)
	if merged[0].Score < 0.05 {
		t.Fatalf("precondition: hybrid RRF score should exceed the floor, got %f", merged[0].Score)
	}
	for _, r := range merged {
		if r.ID == 1 && r.SemanticScore >= float32(DefaultRecallMinScore) {
			t.Fatalf("precondition: weak hit must stay below floor on cosine, got %f", r.SemanticScore)
		}
	}
	out, below := applyRecallMinScore(merged, DefaultRecallMinScore, nil)
	if below {
		t.Fatal("lexical-only hit must exempt the response from below_threshold")
	}
	if len(out) != 1 || out[0].ID != 99 {
		t.Fatalf("weak cosine neighbor must be dropped despite RRF score, got below=%v %+v", below, out)
	}

	noiseOnly := mergeHybridCandidates(
		[]RecallResult{{ID: 2, Type: "fact", SemanticScore: 0.012, Score: 0.012, RetrievalMode: "semantic"}},
		[]RecallResult{{ID: 3, Type: "fact", Score: 0.1, RetrievalMode: "hybrid_lexical", LexicalMatch: true}},
	)
	out, below = applyRecallMinScore(noiseOnly, DefaultRecallMinScore, nil)
	if below || len(out) != 1 || out[0].ID != 3 {
		t.Fatalf("only lexical survivor expected (below=false), got below=%v %+v", below, out)
	}
}

func TestApplyRecallMinScoreDropsNoiseAndSignalsEmpty(t *testing.T) {
	// Regression for TS-3963: without a floor, nonsense queries return 0.0002–0.014
	// cosine hits that agents treat as knowledge.
	in := []RecallResult{
		{ID: 1, Score: 0.012, Content: "noise"},
		{ID: 2, Score: 0.009, Content: "more noise"},
	}
	out, below := applyRecallMinScore(in, DefaultRecallMinScore, nil)
	if !below || len(out) != 0 {
		t.Fatalf("expected below_threshold with empty results, got below=%v len=%d", below, len(out))
	}

	kept, below := applyRecallMinScore([]RecallResult{{ID: 3, Score: 0.9}}, DefaultRecallMinScore, nil)
	if below || len(kept) != 1 {
		t.Fatalf("expected strong hit to survive floor, got below=%v %+v", below, kept)
	}

	passThrough, below := applyRecallMinScore(in, 0, nil)
	if below || len(passThrough) != 2 {
		t.Fatalf("STASH_RECALL_MIN_SCORE=0 must disable the floor, got below=%v len=%d", below, len(passThrough))
	}
}

func TestDedupeRecallByEmbeddingKeepsNewestParaphrase(t *testing.T) {
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	results := []RecallResult{
		{ID: 1, Type: "fact", Score: 0.99, ValidFrom: base.Format(time.RFC3339), Content: "old tiers"},
		{ID: 2, Type: "fact", Score: 0.98, ValidFrom: newer.Format(time.RFC3339), Content: "plan v2 tiers"},
	}
	embeddings := map[memoryRef][]float32{
		{Type: "fact", ID: 1}: {1, 0, 0},
		{Type: "fact", ID: 2}: {0.99, 0.01, 0},
	}
	out, collapsed := dedupeRecallByEmbedding(results, embeddings, nil)
	if collapsed != 1 || len(out) != 1 {
		t.Fatalf("expected one collapsed duplicate, collapsed=%d len=%d", collapsed, len(out))
	}
	if out[0].ID != 2 {
		t.Fatalf("expected newer fact to survive dedupe, got %+v", out[0])
	}
}

func TestSupersessionDatesStableAcrossPairOrder(t *testing.T) {
	oldT := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	midT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	meta := map[int64]factRecallMeta{
		1: {ValidFrom: &oldT},
		2: {ValidFrom: &midT},
		3: {ValidFrom: &newT},
	}
	run := func(pairOrder []supersessionPair) []string {
		results := []RecallResult{
			{ID: 1, Type: "fact", ValidFrom: oldT.Format(time.RFC3339)},
			{ID: 2, Type: "fact", ValidFrom: midT.Format(time.RFC3339)},
			{ID: 3, Type: "fact", ValidFrom: newT.Format(time.RFC3339)},
		}
		applySupersessionRanking(results, pairOrder, meta)
		return append([]string(nil), results[1].SupersessionDates...)
	}
	a := run([]supersessionPair{{OlderID: 1, NewerID: 2}, {OlderID: 2, NewerID: 3}})
	b := run([]supersessionPair{{OlderID: 2, NewerID: 3}, {OlderID: 1, NewerID: 2}})
	if len(a) != 3 || len(b) != 3 {
		t.Fatalf("middle fact should expose all three dates, a=%v b=%v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("supersession_dates must not depend on pair order, a=%v b=%v", a, b)
		}
	}
}

func TestApplySupersessionRankingChainNewestFirst(t *testing.T) {
	oldT := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	midT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	results := []RecallResult{
		{ID: 1, Type: "fact", ValidFrom: oldT.Format(time.RFC3339), Score: 0.99},
		{ID: 2, Type: "fact", ValidFrom: midT.Format(time.RFC3339), Score: 0.98},
		{ID: 3, Type: "fact", ValidFrom: newT.Format(time.RFC3339), Score: 0.97},
	}
	meta := map[int64]factRecallMeta{
		1: {ValidFrom: &oldT},
		2: {ValidFrom: &midT},
		3: {ValidFrom: &newT},
	}
	pairs := []supersessionPair{{OlderID: 1, NewerID: 2}, {OlderID: 2, NewerID: 3}}
	applySupersessionRanking(results, pairs, meta)
	if results[0].ID != 3 || results[1].ID != 2 || results[2].ID != 1 {
		t.Fatalf("newest must lead chain regardless of pair order, got %+v", results)
	}
	// Reverse pair slice order must not change outcome.
	results2 := []RecallResult{
		{ID: 1, Type: "fact", ValidFrom: oldT.Format(time.RFC3339), Score: 0.99},
		{ID: 2, Type: "fact", ValidFrom: midT.Format(time.RFC3339), Score: 0.98},
		{ID: 3, Type: "fact", ValidFrom: newT.Format(time.RFC3339), Score: 0.97},
	}
	reversed := []supersessionPair{{OlderID: 2, NewerID: 3}, {OlderID: 1, NewerID: 2}}
	applySupersessionRanking(results2, reversed, meta)
	if results2[0].ID != 3 {
		t.Fatalf("reversed pair iteration must still rank newest first, got %+v", results2)
	}
}

func TestApplySupersessionRankingPromotesNewerFact(t *testing.T) {
	oldT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	results := []RecallResult{
		{ID: 10, Type: "fact", ValidFrom: oldT.Format(time.RFC3339), Score: 0.99},
		{ID: 20, Type: "fact", ValidFrom: newT.Format(time.RFC3339), Score: 0.98},
	}
	meta := map[int64]factRecallMeta{
		10: {ValidFrom: &oldT},
		20: {ValidFrom: &newT},
	}
	applySupersessionRanking(results, []supersessionPair{{OlderID: 10, NewerID: 20}}, meta)
	if results[0].ID != 20 {
		t.Fatalf("newer superseding fact should rank first, order=%+v", results)
	}
	if len(results[0].SupersessionDates) != 2 || len(results[1].SupersessionDates) != 2 {
		t.Fatalf("both results must expose supersession_dates, got %+v", results)
	}
}

func TestBuildSupersessionPairsOrdersByTimeNotRowOrder(t *testing.T) {
	oldT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	meta := map[int64]factRecallMeta{
		1: {NamespaceID: 1, ValidFrom: &oldT, Entity: "pricing", Property: "tiers"},
		2: {NamespaceID: 1, ValidFrom: &newT, Entity: "pricing", Property: "tiers"},
		3: {NamespaceID: 2, ValidFrom: &newT, Entity: "pricing", Property: "tiers"},
	}

	// Contradiction row recorded with inverted columns (old_fact_id is the
	// NEWER fact): effective time must still decide which side is older.
	pairs := buildSupersessionPairs([]int64{1, 3}, []contradictionRow{{OldID: 3, NewID: 1}}, meta)
	if len(pairs) != 1 || pairs[0].OlderID != 1 || pairs[0].NewerID != 3 {
		t.Fatalf("contradiction pair must order by time, got %+v", pairs)
	}

	// Same entity+property with no contradiction row; duplicate sources
	// (row + property match) must yield exactly one pair.
	pairs = buildSupersessionPairs([]int64{2, 1}, []contradictionRow{{OldID: 1, NewID: 2}}, meta)
	if len(pairs) != 1 || pairs[0].OlderID != 1 || pairs[0].NewerID != 2 {
		t.Fatalf("expected single deduped pair 1->2, got %+v", pairs)
	}
	pairs = buildSupersessionPairs([]int64{2, 1}, nil, meta)
	if len(pairs) != 1 || pairs[0].OlderID != 1 || pairs[0].NewerID != 2 {
		t.Fatalf("same entity+property must pair, got %+v", pairs)
	}

	// Unrelated facts (different entity/property, no row) produce no pair.
	if got := buildSupersessionPairs([]int64{2, 3}, nil, meta); len(got) != 0 {
		t.Fatalf("same entity/property in different namespaces must not pair, got %+v", got)
	}
	// Empty entity/property is not a subject.
	blank := map[int64]factRecallMeta{5: {ValidFrom: &oldT}, 6: {ValidFrom: &newT}}
	if got := buildSupersessionPairs([]int64{5, 6}, nil, blank); len(got) != 0 {
		t.Fatalf("blank entity/property must not pair, got %+v", got)
	}
}

func TestApplyRecallMinScoreExemptsSupersessionNewer(t *testing.T) {
	exempt := map[int64]bool{2: true}
	in := []RecallResult{
		{ID: 1, Type: "fact", Score: 0.9, SemanticScore: 0.9, RetrievalMode: "semantic"},
		{ID: 2, Type: "fact", Score: 0.01, SemanticScore: 0.01, RetrievalMode: "semantic"},
	}
	out, below := applyRecallMinScore(in, DefaultRecallMinScore, exempt)
	if below || len(out) != 2 || out[1].ID != 2 {
		t.Fatalf("newer in supersession pair must survive floor, got below=%v %+v", below, out)
	}
}

func TestApplyRecallMinScorePreservesLexicalMatchAfterProviderRerank(t *testing.T) {
	// Provider rerank overwrites retrieval_mode; lexical provenance must survive.
	hit := []RecallResult{{
		ID: 1, SemanticScore: 0.01, RetrievalMode: "semantic+provider_rerank", LexicalMatch: true,
	}}
	out, below := applyRecallMinScore(hit, DefaultRecallMinScore, nil)
	if below || len(out) != 1 {
		t.Fatalf("lexical match must exempt floor after rerank, got below=%v %+v", below, out)
	}
}

func TestApplyRecallMinScoreDoesNotMutateCallerSlice(t *testing.T) {
	original := []RecallResult{
		{ID: 1, Score: 0.01, SemanticScore: 0.01, RetrievalMode: "semantic"},
		{ID: 2, Score: 0.9, SemanticScore: 0.9, RetrievalMode: "semantic"},
	}
	snapshot := append([]RecallResult(nil), original...)
	kept, _ := applyRecallMinScore(original, DefaultRecallMinScore, nil)
	if len(kept) != 1 || kept[0].ID != 2 {
		t.Fatalf("expected only strong fact kept, got %+v", kept)
	}
	if len(original) != len(snapshot) {
		t.Fatalf("applyRecallMinScore must not shrink caller len, got %d want %d", len(original), len(snapshot))
	}
	for i := range snapshot {
		if original[i].ID != snapshot[i].ID || original[i].Score != snapshot[i].Score {
			t.Fatalf("caller slice mutated at %d: was %+v now %+v", i, snapshot[i], original[i])
		}
	}
}

func TestEpisodeFetchLimitDoesNotMutateFactCandidates(t *testing.T) {
	original := []RecallResult{
		{ID: 1, SemanticScore: 0.01, Score: 0.01, RetrievalMode: "semantic"},
		{ID: 2, SemanticScore: 0.9, Score: 0.9, RetrievalMode: "semantic"},
	}
	snapshot := append([]RecallResult(nil), original...)
	got := episodeFetchLimit(10, 50, original, DefaultRecallMinScore, false, false)
	if got != 9 {
		t.Fatalf("expected episode budget 9, got %d", got)
	}
	for i := range snapshot {
		if original[i].ID != snapshot[i].ID {
			t.Fatalf("episodeFetchLimit mutated facts at %d", i)
		}
	}
}

func TestSupersessionPairKeysUseFactIDOrder(t *testing.T) {
	// Older by valid_from has the larger fact id (backdated insert).
	preserved := supersessionPairKeys([]supersessionPair{{OlderID: 20, NewerID: 10}})
	if !pairIsPreserved(10, 20, preserved) {
		t.Fatal("pair lookup must use fact id order, not effective-date column order")
	}
}

func TestDedupePreservesContradictionWithThirdNearDuplicate(t *testing.T) {
	oldT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	midT := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	results := []RecallResult{
		{ID: 10, Type: "fact", ValidFrom: oldT.Format(time.RFC3339), Score: 0.99},
		{ID: 20, Type: "fact", ValidFrom: midT.Format(time.RFC3339), Score: 0.98},
		{ID: 30, Type: "episode", OccurredAt: newT.Format(time.RFC3339), Score: 0.97},
	}
	embeddings := map[memoryRef][]float32{
		{Type: "fact", ID: 10}:    {1, 0, 0},
		{Type: "fact", ID: 20}:    {0.99, 0.05, 0},
		{Type: "episode", ID: 30}: {0.98, 0.06, 0},
	}
	preserved := supersessionPairKeys([]supersessionPair{{OlderID: 10, NewerID: 20}})
	out, _ := dedupeRecallByEmbedding(results, embeddings, preserved)
	seen := map[int64]bool{}
	for _, r := range out {
		seen[r.ID] = true
	}
	if !seen[10] || !seen[20] {
		t.Fatalf("protected contradiction must survive third near-duplicate, got %+v", out)
	}
}

func TestDedupePreservesKnownContradictionPair(t *testing.T) {
	oldT := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	newT := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	results := []RecallResult{
		{ID: 10, Type: "fact", Score: 0.99, ValidFrom: oldT.Format(time.RFC3339)},
		{ID: 20, Type: "fact", Score: 0.98, ValidFrom: newT.Format(time.RFC3339)},
	}
	embeddings := map[memoryRef][]float32{
		{Type: "fact", ID: 10}: {1, 0, 0},
		{Type: "fact", ID: 20}: {0.99, 0.01, 0},
	}
	preserved := supersessionPairKeys([]supersessionPair{{OlderID: 20, NewerID: 10}})
	out, collapsed := dedupeRecallByEmbedding(results, embeddings, preserved)
	if collapsed != 0 || len(out) != 2 {
		t.Fatalf("contradiction pair must survive dedupe (inverted id vs date order), collapsed=%d len=%d", collapsed, len(out))
	}
}

func TestEpisodeFetchLimitUsesFlooredFactCount(t *testing.T) {
	weakFacts := []RecallResult{
		{ID: 1, SemanticScore: 0.01, Score: 0.01, RetrievalMode: "semantic"},
		{ID: 2, SemanticScore: 0.02, Score: 0.02, RetrievalMode: "semantic"},
	}
	got := episodeFetchLimit(10, 50, weakFacts, DefaultRecallMinScore, false, false)
	if got != 10 {
		t.Fatalf("all weak facts dropped: episode budget should be full limit, got %d", got)
	}
	strongFacts := []RecallResult{{ID: 3, SemanticScore: 0.9, Score: 0.9, RetrievalMode: "semantic"}}
	got = episodeFetchLimit(10, 50, append(weakFacts, strongFacts...), DefaultRecallMinScore, false, false)
	if got != 9 {
		t.Fatalf("one fact survives floor: episode budget should be limit-1, got %d", got)
	}
}
