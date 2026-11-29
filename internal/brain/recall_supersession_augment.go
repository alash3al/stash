package brain

import (
	"context"
	"fmt"
	"time"

	"github.com/pgvector/pgvector-go"
)

const supersessionAugmentLimit = 50

// augmentSupersessionCandidates pulls contradiction-linked and same-subject facts
// that semantic top-k missed so supersession can promote the newest before limit.
func (b *Brain) augmentSupersessionCandidates(ctx context.Context, nsIDs []int64, vector pgvector.Vector, results []RecallResult) ([]RecallResult, error) {
	present := make(map[int64]bool)
	for _, r := range results {
		if r.Type == "fact" {
			present[r.ID] = true
		}
	}
	if len(present) == 0 {
		return results, nil
	}
	factIDs := make([]int64, 0, len(present))
	for id := range present {
		factIDs = append(factIDs, id)
	}
	rows, err := b.pool.Query(ctx, `
		SELECT f.id, f.namespace_id, f.content, f.confidence, f.valid_from, f.created_at,
		       1 - (f.embedding <=> $2) AS score
		FROM facts f
		WHERE f.namespace_id = ANY($1)
		  AND f.deleted_at IS NULL
		  AND (f.valid_until IS NULL OR f.valid_until > now())
		  AND f.embedding IS NOT NULL
		  AND f.id <> ALL($3)
		  AND (
		    f.id IN (
		      SELECT new_fact_id FROM contradictions WHERE old_fact_id = ANY($3)
		      UNION
		      SELECT old_fact_id FROM contradictions WHERE new_fact_id = ANY($3)
		    )
		    OR EXISTS (
		      SELECT 1 FROM facts anchor
		      WHERE anchor.id = ANY($3)
		        AND anchor.namespace_id = f.namespace_id
		        AND COALESCE(anchor.entity, '') <> ''
		        AND COALESCE(anchor.property, '') <> ''
		        AND f.entity = anchor.entity
		        AND f.property = anchor.property
		    )
		  )
		ORDER BY score DESC
		LIMIT $4`, nsIDs, vector, factIDs, supersessionAugmentLimit)
	if err != nil {
		return nil, fmt.Errorf("augment supersession candidates: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, namespaceID int64
		var content string
		var confidence float32
		var validFrom *time.Time
		var score float32
		var createdAt time.Time
		if err := rows.Scan(&id, &namespaceID, &content, &confidence, &validFrom, &createdAt, &score); err != nil {
			return nil, fmt.Errorf("scan augmented fact: %w", err)
		}
		if present[id] {
			continue
		}
		present[id] = true
		r := RecallResult{
			ID:            id,
			NamespaceID:   namespaceID,
			Content:       content,
			Confidence:    confidence,
			Score:         score,
			SemanticScore: score,
			Type:          "fact",
			RetrievalMode: "semantic",
			CreatedAt:     createdAt.Format(time.RFC3339),
		}
		if validFrom != nil {
			r.ValidFrom = validFrom.Format(time.RFC3339)
		}
		results = append(results, r)
	}
	return results, rows.Err()
}