package brain

import (
	"context"
	"fmt"
	"time"

	"github.com/pgvector/pgvector-go"
)

// augmentSupersessionCandidates pulls every contradiction-linked and same-subject
// fact for anchors already in the pool (by ID/link, not similarity rank).
// Augmented rows inherit the anchor's active Score so they do not outrank unrelated
// hits that went through hybrid/rerank/utility; SemanticScore stays embedding cosine.
func (b *Brain) augmentSupersessionCandidates(ctx context.Context, nsIDs []int64, vector *pgvector.Vector, results []RecallResult) ([]RecallResult, error) {
	present := make(map[int64]bool)
	anchorByID := make(map[int64]RecallResult)
	for _, r := range results {
		if r.Type != "fact" {
			continue
		}
		present[r.ID] = true
		anchorByID[r.ID] = r
	}
	if len(present) == 0 {
		return results, nil
	}
	factIDs := make([]int64, 0, len(present))
	for id := range present {
		factIDs = append(factIDs, id)
	}

	var rows interface {
		Next() bool
		Scan(dest ...any) error
		Err() error
		Close()
	}
	var err error
	if vector != nil {
		rows, err = b.pool.Query(ctx, `
			SELECT f.id, f.namespace_id, f.content, f.confidence, f.valid_from, f.created_at,
			       1 - (f.embedding <=> $2) AS semantic_score, link.anchor_id
			FROM facts f
			INNER JOIN (
				SELECT new_fact_id AS fact_id, old_fact_id AS anchor_id
				FROM contradictions WHERE old_fact_id = ANY($3)
				UNION
				SELECT old_fact_id, new_fact_id
				FROM contradictions WHERE new_fact_id = ANY($3)
				UNION
				SELECT f2.id, anchor.id
				FROM facts f2
				INNER JOIN facts anchor ON anchor.id = ANY($3)
				  AND f2.namespace_id = anchor.namespace_id
				  AND COALESCE(anchor.entity, '') <> ''
				  AND COALESCE(anchor.property, '') <> ''
				  AND f2.entity = anchor.entity
				  AND f2.property = anchor.property
			) link ON f.id = link.fact_id
			WHERE f.namespace_id = ANY($1)
			  AND f.deleted_at IS NULL
			  AND (f.valid_until IS NULL OR f.valid_until > now())
			  AND f.embedding IS NOT NULL
			  AND f.id <> ALL($3)`, nsIDs, *vector, factIDs)
	} else {
		rows, err = b.pool.Query(ctx, `
			SELECT f.id, f.namespace_id, f.content, f.confidence, f.valid_from, f.created_at,
			       0::real AS semantic_score, link.anchor_id
			FROM facts f
			INNER JOIN (
				SELECT new_fact_id AS fact_id, old_fact_id AS anchor_id
				FROM contradictions WHERE old_fact_id = ANY($2)
				UNION
				SELECT old_fact_id, new_fact_id
				FROM contradictions WHERE new_fact_id = ANY($2)
				UNION
				SELECT f2.id, anchor.id
				FROM facts f2
				INNER JOIN facts anchor ON anchor.id = ANY($2)
				  AND f2.namespace_id = anchor.namespace_id
				  AND COALESCE(anchor.entity, '') <> ''
				  AND COALESCE(anchor.property, '') <> ''
				  AND f2.entity = anchor.entity
				  AND f2.property = anchor.property
			) link ON f.id = link.fact_id
			WHERE f.namespace_id = ANY($1)
			  AND f.deleted_at IS NULL
			  AND (f.valid_until IS NULL OR f.valid_until > now())
			  AND f.id <> ALL($2)`, nsIDs, factIDs)
	}
	if err != nil {
		return nil, fmt.Errorf("augment supersession candidates: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, namespaceID, anchorID int64
		var content string
		var confidence float32
		var validFrom *time.Time
		var semanticScore float32
		var createdAt time.Time
		if err := rows.Scan(&id, &namespaceID, &content, &confidence, &validFrom, &createdAt, &semanticScore, &anchorID); err != nil {
			return nil, fmt.Errorf("scan augmented fact: %w", err)
		}
		if present[id] {
			continue
		}
		anchor, ok := anchorByID[anchorID]
		if !ok {
			continue
		}
		present[id] = true
		r := RecallResult{
			ID:                  id,
			NamespaceID:         namespaceID,
			Content:             content,
			Confidence:          confidence,
			Score:               anchor.Score,
			SemanticScore:       semanticScore,
			Type:                "fact",
			RetrievalMode:       anchor.RetrievalMode,
			SupersessionAugment: true,
			CreatedAt:           createdAt.Format(time.RFC3339),
		}
		if validFrom != nil {
			r.ValidFrom = validFrom.Format(time.RFC3339)
		}
		results = append(results, r)
	}
	return results, rows.Err()
}
