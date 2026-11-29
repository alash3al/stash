package brain

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/alash3al/stash/internal/embedder"
	"github.com/alash3al/stash/internal/observability"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
)

// RecallResult is a unified result from semantic search across episodes and facts.
type RecallResult struct {
	ID                  int64   `json:"id"`
	NamespaceID         int64   `json:"namespace_id"`
	Content             string  `json:"content"`
	Confidence          float32 `json:"confidence,omitempty"`
	Score               float32 `json:"score"`
	SemanticScore       float32 `json:"semantic_score,omitempty"`
	UtilityScore        float32 `json:"utility_score,omitempty"`
	ImpressionID        int64   `json:"impression_id,omitempty"`
	Type                string  `json:"type"`
	OccurredAt          string  `json:"occurred_at,omitempty"`
	ValidFrom           string  `json:"valid_from,omitempty"`
	CreatedAt           string  `json:"created_at"`
	RetrievalMode       string  `json:"retrieval_mode,omitempty"`
	ProviderRerankScore float32 `json:"provider_rerank_score,omitempty"`
	// SupersessionDates lists valid_from timestamps for both sides of a subject
	// conflict when a newer fact supersedes or contradicts an older one.
	SupersessionDates []string `json:"supersession_dates,omitempty"`
	// LexicalMatch is true when full-text search surfaced this hit. Survives
	// hybrid merge and provider rerank so the cosine floor does not drop it.
	LexicalMatch bool `json:"lexical_match,omitempty"`
}

// RecallOptions controls the additive learning ledger. Zero-value options keep
// callers private and do not change ranking unless the Brain config enables it.
type RecallOptions struct {
	RecordOutcome bool
	Caller        string
}

type FeedbackResult struct {
	Recorded     bool    `json:"recorded"`
	UtilityScore float32 `json:"utility_score"`
	HelpfulCount int64   `json:"helpful_count"`
	HarmfulCount int64   `json:"harmful_count"`
	NeutralCount int64   `json:"neutral_count"`
}

var (
	ErrInvalidFeedbackSignal = fmt.Errorf("brain: feedback signal must be helpful, harmful, or neutral")
	ErrInvalidMemoryType     = fmt.Errorf("brain: memory type must be fact or episode")
	ErrIdempotencyRequired   = fmt.Errorf("brain: feedback idempotency key is required")
	ErrIdempotencyKeyReuse   = fmt.Errorf("brain: feedback idempotency key was already used for a different result")
)

// Recall searches episodes and facts by semantic similarity across the given namespaces.
// Each namespace path matches itself and all descendants. Namespaces is required.
func (b *Brain) Recall(ctx context.Context, namespaces []string, query string, limit int) ([]RecallResult, error) {
	resp, err := b.RecallWithOptions(ctx, namespaces, query, limit, RecallOptions{
		RecordOutcome: b.config.RetrievalLearningEnabled,
		Caller:        "brain",
	})
	if err != nil {
		return nil, err
	}
	return resp.Results, nil
}

// RecallWithOptions searches facts and episodes, optionally recording a
// privacy-preserving impression and applying bounded utility reranking.
func (b *Brain) RecallWithOptions(ctx context.Context, namespaces []string, query string, limit int, opts RecallOptions) (RecallResponse, error) {
	if err := validateContent(query); err != nil {
		return RecallResponse{}, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	nsIDs, err := b.resolveNamespaceIDs(ctx, namespaces)
	if err != nil {
		return RecallResponse{}, err
	}

	vec, err := b.embedder.Embed(ctx, embedder.QueryTextFor(b.embedder, query))
	if err != nil {
		lexical, lerr := b.recallLexical(ctx, nsIDs, query, limit)
		if lerr != nil {
			return RecallResponse{}, lerr
		}
		return b.applyRecallTrust(ctx, lexical, false)
	}

	pgVec := pgvector.NewVector(vec)

	learningEnabled := b.config.RetrievalLearningEnabled && opts.RecordOutcome
	providerRerankEnabled := b.config.ProviderReranker != nil
	rerankCap := rerankCandidateCap(limit, b.config.ProviderRerankCandidateLimit)
	candidateLimit := limit
	if providerRerankEnabled && candidateLimit < rerankCap {
		candidateLimit = rerankCap
	}
	if learningEnabled {
		overfetch := limit * b.config.RetrievalOverfetchFactor
		if overfetch > candidateLimit {
			candidateLimit = overfetch
		}
		if candidateLimit > 300 {
			candidateLimit = 300
		}
	}
	// Trust post-processing (supersession, dedupe) needs a multi-fact pool even when
	// limit=1; final truncation happens after ranking.
	minTrustCandidates := rerankCandidateCap(limit, b.config.ProviderRerankCandidateLimit)
	if candidateLimit < minTrustCandidates {
		candidateLimit = minTrustCandidates
	}

	// In learning mode both types are over-fetched before the unified rerank.
	// With the feature disabled, preserve the legacy facts-first behavior.
	factLimit := candidateLimit
	factSQL, factArgs, err := b.queries.RecallFacts(nsIDs, pgVec, factLimit)
	if err != nil {
		return RecallResponse{}, fmt.Errorf("build fact query: %w", err)
	}

	factRows, err := b.pool.Query(ctx, factSQL, factArgs...)
	if err != nil {
		return RecallResponse{}, fmt.Errorf("query facts: %w", err)
	}
	defer factRows.Close()

	var results []RecallResult
	for factRows.Next() {
		var id int64
		var namespaceID int64
		var content string
		var confidence float32
		var validFrom *time.Time
		var score float32
		var createdAt time.Time

		if err := factRows.Scan(&id, &namespaceID, &content, &confidence, &validFrom, &createdAt, &score); err != nil {
			return RecallResponse{}, fmt.Errorf("scan fact: %w", err)
		}
		results = append(results, RecallResult{
			ID:            id,
			NamespaceID:   namespaceID,
			Content:       content,
			Confidence:    confidence,
			Score:         score,
			SemanticScore: score,
			Type:          "fact",
			RetrievalMode: "semantic",
			CreatedAt:     createdAt.Format(time.RFC3339),
		})
		if validFrom != nil {
			results[len(results)-1].ValidFrom = validFrom.Format(time.RFC3339)
		}
	}
	if err := factRows.Err(); err != nil {
		return RecallResponse{}, fmt.Errorf("fact rows: %w", err)
	}

	// Search episodes for remaining slots. On the legacy path (no learning /
	// provider rerank), weak facts are dropped before budgeting so episodes are
	// still searched when every fact is below the cosine floor.
	episodeLimit := episodeFetchLimit(limit, candidateLimit, results, b.config.RecallMinScore, learningEnabled, providerRerankEnabled)
	if episodeLimit > 0 {
		epSQL, epArgs, err := b.queries.RecallEpisodes(nsIDs, pgVec, episodeLimit)
		if err != nil {
			return RecallResponse{}, fmt.Errorf("build episode query: %w", err)
		}

		epRows, err := b.pool.Query(ctx, epSQL, epArgs...)
		if err != nil {
			return RecallResponse{}, fmt.Errorf("query episodes: %w", err)
		}
		defer epRows.Close()

		for epRows.Next() {
			var id int64
			var namespaceID int64
			var content string
			var score float32
			var occurredAt time.Time
			var createdAt time.Time

			if err := epRows.Scan(&id, &namespaceID, &content, &occurredAt, &createdAt, &score); err != nil {
				return RecallResponse{}, fmt.Errorf("scan episode: %w", err)
			}
			results = append(results, RecallResult{
				ID:            id,
				NamespaceID:   namespaceID,
				Content:       content,
				Score:         score,
				SemanticScore: score,
				Type:          "episode",
				RetrievalMode: "semantic",
				OccurredAt:    occurredAt.Format(time.RFC3339),
				CreatedAt:     createdAt.Format(time.RFC3339),
			})
		}
		if err := epRows.Err(); err != nil {
			return RecallResponse{}, fmt.Errorf("episode rows: %w", err)
		}
	}

	// Hybrid lexical augmentation: merge full-text matches (e.g. exact ticket IDs
	// like TOL-3942, env vars, hostnames) into the candidate pool before reranking.
	// Best-effort: never fails semantic recall if FTS errors.
	lexResults, lexErr := b.recallLexicalCandidates(ctx, nsIDs, query, candidateLimit)
	if lexErr != nil {
		reportHybridLexicalError(lexErr)
	} else if len(lexResults) > 0 {
		results = mergeHybridCandidates(results, lexResults)
	}

	if providerRerankEnabled && len(results) > 0 {
		// Sort by pre-rerank score and bound the total payload sent to the
		// cross-encoder (instead of sending up to 2*ProviderRerankCandidateLimit).
		sortRecallResults(results)
		if len(results) > rerankCap {
			results = results[:rerankCap]
		}
		documents := make([]string, len(results))
		for i := range results {
			documents[i] = results[i].Content
		}
		scores, err := b.config.ProviderReranker.Rerank(ctx, query, documents)
		if err != nil {
			// Provider ranking is an optimization, never an availability dependency.
			// Preserve BGE-M3 semantic ranking and make the fallback visible.
			for i := range results {
				results[i].RetrievalMode = "semantic+provider_rerank_unavailable"
			}
		} else {
			for i := range results {
				results[i].ProviderRerankScore = scores[i]
				results[i].Score = scores[i]
				results[i].RetrievalMode = "semantic+provider_rerank"
			}
		}
	}

	// Apply bounded utility learning AFTER provider reranking so the utility
	// delta adjusts the active ranking score instead of being overwritten by it.
	if learningEnabled && len(results) > 0 {
		utilities, err := b.loadUtilities(ctx, results)
		if err != nil {
			// Utility is an optimization, not an availability dependency. Preserve
			// semantic/provider ranking when its side table is temporarily unavailable.
			observability.RecordRecallLearningError("load_utility")
		} else {
			rerankResults(results, utilities, b.config.RetrievalUtilityWeight, b.config.RetrievalMaxUtilityDelta)
		}
	}

	sortRecallResults(results)

	results, err = b.augmentSupersessionCandidates(ctx, nsIDs, pgVec, results)
	if err != nil {
		return RecallResponse{}, err
	}
	sortRecallResults(results)

	trust, err := b.applyRecallTrust(ctx, results, true)
	if err != nil {
		return RecallResponse{}, err
	}
	results = trust.Results

	if len(results) > limit {
		results = results[:limit]
	}
	trust.Results = results

	if learningEnabled && len(results) > 0 {
		impressionID, err := b.recordRecallImpression(ctx, nsIDs, query, opts.Caller, results)
		if err != nil {
			observability.RecordRecallLearningError("record_impression")
		} else {
			for i := range results {
				results[i].ImpressionID = impressionID
			}
			trust.Results = results
		}
	}

	observability.RecordRecall(len(results), learningEnabled)
	return trust, nil
}

const (
	defaultRerankCandidateLimit = 50
	hybridRRFConstant           = 60.0
	// Highest possible 2-list RRF score is 2/(60+1) ~= 0.0328; scaling by 30
	// keeps pre-rerank hybrid scores in a familiar [0, 1] range.
	hybridRRFScoreScale = 30.0
)

// reportHybridLexicalError makes best-effort FTS degradation observable.
func reportHybridLexicalError(err error) {
	observability.RecordRecallLearningError("hybrid_lexical")
	log.Printf("recall: hybrid lexical augmentation failed, continuing semantic-only: %v", err)
}

// episodeFetchLimit decides how many episode rows to retrieve alongside facts.
func episodeFetchLimit(limit, candidateLimit int, facts []RecallResult, minScore float64, learningEnabled, providerRerankEnabled bool) int {
	if learningEnabled || providerRerankEnabled {
		return candidateLimit
	}
	kept := facts
	if minScore > 0 {
		kept, _ = applyRecallMinScore(facts, minScore)
	}
	episodeLimit := limit - len(kept)
	if episodeLimit < 0 {
		return 0
	}
	return episodeLimit
}

func rerankCandidateCap(limit, configured int) int {
	if configured <= 0 {
		configured = defaultRerankCandidateLimit
	}
	target := limit * 4
	if target < 24 {
		target = 24
	}
	if target > configured {
		target = configured
	}
	return target
}

// recallLexicalCandidates runs a best-effort full-text lookup using the GIN
// tsvector indexes to pull exact identifiers (ticket IDs, hostnames, flags)
// into the hybrid candidate pool before reranking.
func (b *Brain) recallLexicalCandidates(ctx context.Context, nsIDs []int64, query string, limit int) ([]RecallResult, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := b.pool.Query(ctx, `
		WITH q AS (SELECT websearch_to_tsquery('english', $1) AS value), candidates AS (
			SELECT f.id, f.namespace_id, f.content, f.confidence,
			       NULL::timestamptz AS occurred_at, f.valid_from, f.created_at,
			       ts_rank_cd(to_tsvector('english', f.content), q.value) AS score,
			       'fact'::text AS memory_type
			FROM facts f, q
			WHERE f.namespace_id = ANY($2) AND f.deleted_at IS NULL
			  AND (f.valid_until IS NULL OR f.valid_until > now())
			  AND to_tsvector('english', f.content) @@ q.value
			UNION ALL
			SELECT e.id, e.namespace_id, e.content, NULL::real AS confidence,
			       e.occurred_at, NULL::timestamptz AS valid_from, e.created_at,
			       ts_rank_cd(to_tsvector('english', e.content), q.value) AS score,
			       'episode'::text AS memory_type
			FROM episodes e, q
			WHERE e.namespace_id = ANY($2) AND e.deleted_at IS NULL
			  AND to_tsvector('english', e.content) @@ q.value
		)
		SELECT id, namespace_id, content, confidence, occurred_at, valid_from, created_at, score, memory_type
		FROM candidates ORDER BY score DESC, created_at DESC LIMIT $3`, query, nsIDs, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]RecallResult, 0, limit)
	for rows.Next() {
		var result RecallResult
		var confidence *float32
		var occurredAt, validFrom *time.Time
		var createdAt time.Time
		if err := rows.Scan(&result.ID, &result.NamespaceID, &result.Content, &confidence, &occurredAt, &validFrom, &createdAt, &result.Score, &result.Type); err != nil {
			return nil, err
		}
		if confidence != nil {
			result.Confidence = *confidence
		}
		if occurredAt != nil {
			result.OccurredAt = occurredAt.Format(time.RFC3339)
		}
		if validFrom != nil {
			result.ValidFrom = validFrom.Format(time.RFC3339)
		}
		result.CreatedAt = createdAt.Format(time.RFC3339)
		result.RetrievalMode = "hybrid_lexical"
		result.LexicalMatch = true
		results = append(results, result)
	}
	return results, rows.Err()
}

// mergeHybridCandidates merges dense semantic candidates with lexical FTS
// candidates using Reciprocal Rank Fusion (k=60) so exact-token matches
// (e.g. TOL-3942) survive candidate capping and reach the cross-encoder.
func mergeHybridCandidates(dense, lexical []RecallResult) []RecallResult {
	if len(lexical) == 0 {
		return dense
	}
	const rrfK = hybridRRFConstant
	sortRecallResults(dense)

	byRef := make(map[memoryRef]int, len(dense)+len(lexical))
	rrfScore := make(map[memoryRef]float64, len(dense)+len(lexical))
	merged := make([]RecallResult, 0, len(dense)+len(lexical))

	for i, r := range dense {
		ref := memoryRef{Type: r.Type, ID: r.ID}
		if _, exists := byRef[ref]; exists {
			continue
		}
		byRef[ref] = len(merged)
		rrfScore[ref] += 1.0 / (rrfK + float64(i+1))
		merged = append(merged, r)
	}

	for i, r := range lexical {
		ref := memoryRef{Type: r.Type, ID: r.ID}
		rrfScore[ref] += 1.0 / (rrfK + float64(i+1))
		if idx, exists := byRef[ref]; exists {
			if merged[idx].RetrievalMode == "semantic" {
				merged[idx].RetrievalMode = "semantic+hybrid"
			}
			merged[idx].LexicalMatch = true
			continue
		}
		r.LexicalMatch = true
		byRef[ref] = len(merged)
		merged = append(merged, r)
	}

	for i := range merged {
		ref := memoryRef{Type: merged[i].Type, ID: merged[i].ID}
		merged[i].Score = float32(rrfScore[ref] * hybridRRFScoreScale)
	}
	return merged
}

// recallLexical is the availability fallback for provider outages. It uses
// PostgreSQL full-text ranking and therefore keeps recall useful without an
// embedding call. The retrieval_mode field makes degradation explicit.
func (b *Brain) recallLexical(ctx context.Context, nsIDs []int64, query string, limit int) ([]RecallResult, error) {
	rows, err := b.pool.Query(ctx, `
		WITH q AS (SELECT websearch_to_tsquery('english', $1) AS value), candidates AS (
			SELECT f.id, f.namespace_id, f.content, f.confidence,
			       NULL::timestamptz AS occurred_at, f.valid_from, f.created_at,
			       ts_rank_cd(to_tsvector('english', f.content), q.value) AS score,
			       'fact'::text AS memory_type
			FROM facts f, q
			WHERE f.namespace_id = ANY($2) AND f.deleted_at IS NULL
			  AND (f.valid_until IS NULL OR f.valid_until > now())
			  AND to_tsvector('english', f.content) @@ q.value
			UNION ALL
			SELECT e.id, e.namespace_id, e.content, NULL::real AS confidence,
			       e.occurred_at, NULL::timestamptz AS valid_from, e.created_at,
			       ts_rank_cd(to_tsvector('english', e.content), q.value) AS score,
			       'episode'::text AS memory_type
			FROM episodes e, q
			WHERE e.namespace_id = ANY($2) AND e.deleted_at IS NULL
			  AND to_tsvector('english', e.content) @@ q.value
		)
		SELECT id, namespace_id, content, confidence, occurred_at, valid_from, created_at, score, memory_type
		FROM candidates ORDER BY score DESC, created_at DESC LIMIT $3`, query, nsIDs, limit)
	if err != nil {
		return nil, fmt.Errorf("lexical recall: %w", err)
	}
	defer rows.Close()

	results := make([]RecallResult, 0, limit)
	for rows.Next() {
		var result RecallResult
		var confidence *float32
		var occurredAt, validFrom *time.Time
		var createdAt time.Time
		if err := rows.Scan(&result.ID, &result.NamespaceID, &result.Content, &confidence, &occurredAt, &validFrom, &createdAt, &result.Score, &result.Type); err != nil {
			return nil, fmt.Errorf("scan lexical recall: %w", err)
		}
		if confidence != nil {
			result.Confidence = *confidence
		}
		if occurredAt != nil {
			result.OccurredAt = occurredAt.Format(time.RFC3339)
		}
		if validFrom != nil {
			result.ValidFrom = validFrom.Format(time.RFC3339)
		}
		result.CreatedAt = createdAt.Format(time.RFC3339)
		result.RetrievalMode = "lexical_degraded"
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lexical recall rows: %w", err)
	}
	observability.RecordDegradedRecall(len(results))
	observability.RecordRecall(len(results), false)
	return results, nil
}

type memoryRef struct {
	Type string
	ID   int64
}

func (b *Brain) loadUtilities(ctx context.Context, results []RecallResult) (map[memoryRef]float32, error) {
	var factIDs, episodeIDs []int64
	for _, result := range results {
		if result.Type == "fact" {
			factIDs = append(factIDs, result.ID)
		} else if result.Type == "episode" {
			episodeIDs = append(episodeIDs, result.ID)
		}
	}
	rows, err := b.pool.Query(ctx,
		`SELECT memory_type, memory_id, utility_score FROM memory_utility
		 WHERE (memory_type = 'fact' AND memory_id = ANY($1))
		    OR (memory_type = 'episode' AND memory_id = ANY($2))`,
		factIDs, episodeIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("load memory utility: %w", err)
	}
	defer rows.Close()
	utilities := make(map[memoryRef]float32)
	for rows.Next() {
		var ref memoryRef
		var score float32
		if err := rows.Scan(&ref.Type, &ref.ID, &score); err != nil {
			return nil, fmt.Errorf("scan memory utility: %w", err)
		}
		utilities[ref] = score
	}
	return utilities, rows.Err()
}

func rerankResults(results []RecallResult, utilities map[memoryRef]float32, weight, maxDelta float64) {
	for i := range results {
		utility := float64(utilities[memoryRef{Type: results[i].Type, ID: results[i].ID}])
		utility = clamp(utility, -1, 1)
		delta := clamp(utility*weight, -maxDelta, maxDelta)
		results[i].UtilityScore = float32(utility)
		// Score is always the active ranking score at this point: the provider
		// rerank score when reranking ran, the RRF-fused score after hybrid merge,
		// or the semantic score otherwise. Every caller sets it explicitly, so it is
		// used as the base unconditionally — no sentinel inference, because a
		// provider score of exactly 0 is a valid cross-encoder output. Do not clamp
		// back to cosine's [-1,1] range so learning stays expressive.
		results[i].Score = float32(float64(results[i].Score) + delta)
	}
}

func sortRecallResults(results []RecallResult) {
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].SemanticScore != results[j].SemanticScore {
			return results[i].SemanticScore > results[j].SemanticScore
		}
		if results[i].Confidence != results[j].Confidence {
			return results[i].Confidence > results[j].Confidence
		}
		if results[i].CreatedAt != results[j].CreatedAt {
			return results[i].CreatedAt > results[j].CreatedAt
		}
		if results[i].Type != results[j].Type {
			return results[i].Type == "fact"
		}
		return results[i].ID < results[j].ID
	})
}

func clamp(value, low, high float64) float64 {
	return math.Max(low, math.Min(high, value))
}

func (b *Brain) recordRecallImpression(ctx context.Context, namespaceIDs []int64, query, caller string, results []RecallResult) (int64, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(query)))
	caller = strings.TrimSpace(caller)
	if caller == "" {
		caller = "unknown"
	}
	if len(caller) > 64 {
		caller = caller[:64]
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin recall impression: %w", err)
	}
	defer tx.Rollback(ctx)

	var impressionID int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO recall_impressions (namespace_ids, query_hash, caller, result_count)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		namespaceIDs, hash, caller, len(results),
	).Scan(&impressionID); err != nil {
		return 0, fmt.Errorf("insert recall impression: %w", err)
	}

	batch := &pgx.Batch{}
	for rank, result := range results {
		batch.Queue(
			`INSERT INTO recall_impression_results
			 (impression_id, memory_type, memory_id, namespace_id, rank, semantic_score, utility_score, final_score)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			impressionID, result.Type, result.ID, result.NamespaceID, rank+1,
			result.SemanticScore, result.UtilityScore, result.Score,
		)
		batch.Queue(
			`INSERT INTO memory_utility
			 (memory_type, memory_id, namespace_id, recall_count, last_recalled_at)
			 VALUES ($1, $2, $3, 1, now())
			 ON CONFLICT (memory_type, memory_id) DO UPDATE SET
			   recall_count = memory_utility.recall_count + 1,
			   last_recalled_at = now(), updated_at = now()`,
			result.Type, result.ID, result.NamespaceID,
		)
	}
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return 0, fmt.Errorf("batch recall impression write %d: %w", i, err)
		}
	}
	if err := br.Close(); err != nil {
		return 0, fmt.Errorf("close recall impression batch: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit recall impression: %w", err)
	}
	return impressionID, nil
}

// RecordRecallFeedback appends one idempotent outcome and updates retrieval
// utility. It never updates facts.confidence, validity, contradictions, or any
// canonical lifecycle field.
func (b *Brain) RecordRecallFeedback(ctx context.Context, impressionID int64, memoryType string, memoryID int64, signal, idempotencyKey, reason string) (FeedbackResult, error) {
	if memoryType != "fact" && memoryType != "episode" {
		return FeedbackResult{}, ErrInvalidMemoryType
	}
	if signal != "helpful" && signal != "harmful" && signal != "neutral" {
		return FeedbackResult{}, ErrInvalidFeedbackSignal
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if idempotencyKey == "" {
		return FeedbackResult{}, ErrIdempotencyRequired
	}
	if len(idempotencyKey) > 200 {
		return FeedbackResult{}, fmt.Errorf("brain: feedback idempotency key exceeds 200 characters")
	}
	if len(reason) > 1000 {
		return FeedbackResult{}, fmt.Errorf("brain: feedback reason exceeds 1000 characters")
	}

	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return FeedbackResult{}, fmt.Errorf("begin recall feedback: %w", err)
	}
	defer tx.Rollback(ctx)

	var feedbackID int64
	err = tx.QueryRow(ctx,
		`INSERT INTO recall_feedback
		 (impression_id, memory_type, memory_id, signal, idempotency_key, reason)
		 VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))
		 ON CONFLICT (idempotency_key) DO NOTHING RETURNING id`,
		impressionID, memoryType, memoryID, signal, idempotencyKey, reason,
	).Scan(&feedbackID)
	if err != nil && err != pgx.ErrNoRows {
		return FeedbackResult{}, fmt.Errorf("insert recall feedback: %w", err)
	}
	if err == pgx.ErrNoRows {
		var existingImpressionID, existingMemoryID int64
		var existingMemoryType string
		if lookupErr := tx.QueryRow(ctx,
			`SELECT impression_id, memory_type, memory_id FROM recall_feedback
			 WHERE idempotency_key = $1`, idempotencyKey,
		).Scan(&existingImpressionID, &existingMemoryType, &existingMemoryID); lookupErr != nil {
			return FeedbackResult{}, fmt.Errorf("query existing feedback idempotency key: %w", lookupErr)
		}
		if existingImpressionID != impressionID || existingMemoryType != memoryType || existingMemoryID != memoryID {
			return FeedbackResult{}, ErrIdempotencyKeyReuse
		}
		result, queryErr := queryFeedbackResult(ctx, tx, memoryType, memoryID)
		if queryErr != nil {
			return FeedbackResult{}, queryErr
		}
		result.Recorded = false
		return result, nil
	}

	helpful, harmful, neutral := 0, 0, 0
	switch signal {
	case "helpful":
		helpful = 1
	case "harmful":
		harmful = 1
	case "neutral":
		neutral = 1
	}
	var result FeedbackResult
	err = tx.QueryRow(ctx,
		`INSERT INTO memory_utility
		 (memory_type, memory_id, namespace_id, helpful_count, harmful_count, neutral_count, last_feedback_at)
		 SELECT $2, $3, namespace_id, $4, $5, $6, now()
		 FROM recall_impression_results
		 WHERE impression_id = $1 AND memory_type = $2 AND memory_id = $3
		 ON CONFLICT (memory_type, memory_id) DO UPDATE SET
		   helpful_count = memory_utility.helpful_count + EXCLUDED.helpful_count,
		   harmful_count = memory_utility.harmful_count + EXCLUDED.harmful_count,
		   neutral_count = memory_utility.neutral_count + EXCLUDED.neutral_count,
		   utility_score = (
		     (memory_utility.helpful_count + EXCLUDED.helpful_count)::REAL -
		     (memory_utility.harmful_count + EXCLUDED.harmful_count)::REAL
		   ) / (
		     memory_utility.helpful_count + EXCLUDED.helpful_count +
		     memory_utility.harmful_count + EXCLUDED.harmful_count + 4
		   ),
		   last_feedback_at = now(), updated_at = now()
		 RETURNING utility_score, helpful_count, harmful_count, neutral_count`,
		impressionID, memoryType, memoryID, helpful, harmful, neutral,
	).Scan(&result.UtilityScore, &result.HelpfulCount, &result.HarmfulCount, &result.NeutralCount)
	if err != nil {
		return FeedbackResult{}, fmt.Errorf("update memory utility: %w", err)
	}
	result.Recorded = true
	if err := tx.Commit(ctx); err != nil {
		return FeedbackResult{}, fmt.Errorf("commit recall feedback: %w", err)
	}
	observability.RecordRecallFeedback(signal)
	return result, nil
}

func queryFeedbackResult(ctx context.Context, tx pgx.Tx, memoryType string, memoryID int64) (FeedbackResult, error) {
	var result FeedbackResult
	err := tx.QueryRow(ctx,
		`SELECT utility_score, helpful_count, harmful_count, neutral_count
		 FROM memory_utility WHERE memory_type = $1 AND memory_id = $2`,
		memoryType, memoryID,
	).Scan(&result.UtilityScore, &result.HelpfulCount, &result.HarmfulCount, &result.NeutralCount)
	if err != nil {
		return FeedbackResult{}, fmt.Errorf("query memory utility: %w", err)
	}
	return result, nil
}

// PruneRecallHistory bounds the append-only impression ledger. Aggregated
// utility survives pruning, while individual feedback and candidates cascade.
func (b *Brain) PruneRecallHistory(ctx context.Context) (int64, error) {
	cutoff := time.Now().UTC().Add(-b.config.RecallHistoryRetention)
	result, err := b.pool.Exec(ctx, "DELETE FROM recall_impressions WHERE created_at < $1", cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune recall history: %w", err)
	}
	return result.RowsAffected(), nil
}
