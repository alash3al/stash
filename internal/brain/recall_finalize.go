package brain

import (
	"context"

	"github.com/alash3al/stash/internal/observability"
	"github.com/pgvector/pgvector-go"
)

func (b *Brain) finishRecall(
	ctx context.Context,
	nsIDs []int64,
	vector *pgvector.Vector,
	results []RecallResult,
	limit int,
	applyFloor bool,
	learningEnabled bool,
	query string,
	opts RecallOptions,
) (RecallResponse, error) {
	var err error
	results, err = b.augmentSupersessionCandidates(ctx, nsIDs, vector, results)
	if err != nil {
		return RecallResponse{}, err
	}
	sortRecallResults(results)

	trust, err := b.applyRecallTrust(ctx, results, applyFloor)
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
