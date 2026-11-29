package brain

import (
	"bytes"
	"errors"
	"log"
	"math"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestRerankResultsBoundsAndTruthSeparation(t *testing.T) {
	results := []RecallResult{
		{ID: 1, Type: "fact", SemanticScore: 0.95, Score: 0.95, Confidence: 0.2},
		{ID: 2, Type: "fact", SemanticScore: 0.60, Score: 0.60, Confidence: 1.0},
	}
	utilities := map[memoryRef]float32{
		{Type: "fact", ID: 1}: -1,
		{Type: "fact", ID: 2}: 1,
	}

	rerankResults(results, utilities, 0.50, 0.10)

	for _, result := range results {
		delta := math.Abs(float64(result.Score - result.SemanticScore))
		if delta > 0.100001 {
			t.Fatalf("utility delta exceeded cap: got %.6f", delta)
		}
	}
	if results[0].Confidence != 0.2 || results[1].Confidence != 1.0 {
		t.Fatal("reranking mutated epistemic confidence")
	}
	if results[0].Score <= results[1].Score {
		t.Fatal("bounded utility displaced a substantially more relevant result")
	}
}

func TestRerankResultsZeroUtilityPreservesSemanticScores(t *testing.T) {
	results := []RecallResult{
		{ID: 1, Type: "episode", SemanticScore: 0.8, Score: 0.8},
		{ID: 2, Type: "fact", SemanticScore: 0.7, Score: 0.7},
	}
	rerankResults(results, nil, 0.08, 0.10)
	for _, result := range results {
		if result.Score != result.SemanticScore {
			t.Fatalf("zero utility changed semantic score: %+v", result)
		}
	}
}

func TestSortRecallResultsDeterministic(t *testing.T) {
	results := []RecallResult{
		{ID: 3, Type: "episode", Score: 0.8, SemanticScore: 0.8, CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: 2, Type: "fact", Score: 0.8, SemanticScore: 0.8, CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: 1, Type: "fact", Score: 0.9, SemanticScore: 0.9},
	}
	sortRecallResults(results)
	if results[0].ID != 1 || results[1].ID != 2 || results[2].ID != 3 {
		t.Fatalf("unexpected deterministic order: %+v", results)
	}
}

func TestRerankResultsPreservesProviderRerankBaseScore(t *testing.T) {
	results := []RecallResult{
		{ID: 1, Type: "fact", SemanticScore: 0.50, ProviderRerankScore: 0.90, Score: 0.90},
		{ID: 2, Type: "fact", SemanticScore: 0.80, ProviderRerankScore: 0.40, Score: 0.40},
	}
	utilities := map[memoryRef]float32{
		{Type: "fact", ID: 1}: 1.0,
		{Type: "fact", ID: 2}: -1.0,
	}
	rerankResults(results, utilities, 0.08, 0.10)
	if math.Abs(float64(results[0].Score-0.98)) > 1e-5 {
		t.Fatalf("expected provider score + utility delta = 0.98, got %f", results[0].Score)
	}
	if math.Abs(float64(results[1].Score-0.32)) > 1e-5 {
		t.Fatalf("expected provider score - utility delta = 0.32, got %f", results[1].Score)
	}
}

// A provider score of exactly 0 is a valid cross-encoder output; the utility
// delta must apply to it, not silently fall back to the semantic score.
func TestRerankResultsZeroProviderScoreIsNotTreatedAsMissing(t *testing.T) {
	results := []RecallResult{
		{ID: 1, Type: "fact", SemanticScore: 0.80, ProviderRerankScore: 0, Score: 0},
	}
	utilities := map[memoryRef]float32{{Type: "fact", ID: 1}: -1.0}
	rerankResults(results, utilities, 0.08, 0.10)
	if math.Abs(float64(results[0].Score-(-0.08))) > 1e-5 {
		t.Fatalf("expected 0 + (-0.08) = -0.08 on the provider base, got %f", results[0].Score)
	}
}

func TestRerankCandidateCapBoundsFanout(t *testing.T) {
	if got := rerankCandidateCap(1, 50); got != 24 {
		t.Fatalf("limit=1 cap = %d, want 24", got)
	}
	if got := rerankCandidateCap(6, 50); got != 24 {
		t.Fatalf("limit=6 cap = %d, want 24", got)
	}
	if got := rerankCandidateCap(10, 50); got != 40 {
		t.Fatalf("limit=10 cap = %d, want 40", got)
	}
	if got := rerankCandidateCap(100, 50); got != 50 {
		t.Fatalf("limit=100 cap = %d, want 50", got)
	}
	if got := rerankCandidateCap(20, 50); got != 50 {
		t.Fatalf("limit=20 cap = %d, want 50", got)
	}
}

func TestMergeHybridCandidatesDeduplicatesAndPreservesLexicalExactHits(t *testing.T) {
	dense := []RecallResult{
		{ID: 10, Type: "fact", SemanticScore: 0.80, Score: 0.80, RetrievalMode: "semantic"},
		{ID: 11, Type: "fact", SemanticScore: 0.70, Score: 0.70, RetrievalMode: "semantic"},
	}
	lexical := []RecallResult{
		{ID: 99, Type: "fact", Score: 0.50, RetrievalMode: "hybrid_lexical", LexicalMatch: true},
		{ID: 11, Type: "fact", Score: 0.25, RetrievalMode: "hybrid_lexical", LexicalMatch: true},
	}
	merged := mergeHybridCandidates(dense, lexical)
	if len(merged) != 3 {
		t.Fatalf("expected 3 unique candidates, got %d", len(merged))
	}
	sortRecallResults(merged)
	// ID 11 appeared in both dense and lexical so it should rank highest by RRF.
	if merged[0].ID != 11 || merged[0].RetrievalMode != "semantic+hybrid" {
		t.Fatalf("expected overlapping hit ID 11 first with semantic+hybrid mode, got %+v", merged[0])
	}
	found99 := false
	for _, r := range merged {
		if r.ID == 99 {
			found99 = true
		}
	}
	if !found99 {
		t.Fatal("expected lexical-only exact hit ID 99 to be preserved in merged pool")
	}
}

func hybridLexicalErrorCount(t *testing.T) float64 {
	t.Helper()
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "stash_recall_learning_errors_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "stage" && l.GetValue() == "hybrid_lexical" {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func TestReportHybridLexicalErrorLogsAndCounts(t *testing.T) {
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()

	before := hybridLexicalErrorCount(t)
	reportHybridLexicalError(errors.New("fts boom"))
	if got := hybridLexicalErrorCount(t) - before; got != 1 {
		t.Fatalf("hybrid_lexical counter delta = %v, want 1", got)
	}
	out := buf.String()
	if !strings.Contains(out, "hybrid lexical augmentation failed") || !strings.Contains(out, "fts boom") {
		t.Fatalf("log output missing expected text: %q", out)
	}
}
