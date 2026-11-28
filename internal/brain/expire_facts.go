package brain

import (
	"context"
	"fmt"
)

// ExpireFactsResult describes matching and expiry updates for admin expire-facts.
type ExpireFactsResult struct {
	Namespace string `json:"namespace"`
	Match     string `json:"match,omitempty"`
	Matched   int    `json:"matched"`
	Expired   int    `json:"expired"`
	DryRun    bool   `json:"dry_run"`
	// ExpiredIDs lists affected fact ids so the expiry can be undone.
	ExpiredIDs []int64 `json:"expired_ids,omitempty"`
}

// ExpireFacts sets valid_until to now() on active facts in namespace, optionally filtered by content substring.
// Rows are never deleted; dryRun only counts matches.
func (b *Brain) ExpireFacts(ctx context.Context, namespaceSlug, contentSubstring string, dryRun bool) (ExpireFactsResult, error) {
	if err := validatePath(namespaceSlug); err != nil {
		return ExpireFactsResult{}, err
	}
	if namespaceSlug == "/" {
		return ExpireFactsResult{}, fmt.Errorf("brain: expire-facts requires a specific namespace, not /")
	}

	nsID, err := b.resolveNamespaceID(ctx, namespaceSlug)
	if err != nil {
		return ExpireFactsResult{}, err
	}

	result := ExpireFactsResult{
		Namespace: namespaceSlug,
		Match:     contentSubstring,
		DryRun:    dryRun,
	}

	var matched int
	countSQL := `SELECT COUNT(*) FROM facts
		WHERE namespace_id = $1 AND deleted_at IS NULL AND valid_until IS NULL`
	countArgs := []any{nsID}
	if contentSubstring != "" {
		countSQL += ` AND content ILIKE '%' || $2 || '%' ESCAPE '\'`
		countArgs = append(countArgs, escapeLikePattern(contentSubstring))
	}
	if err := b.pool.QueryRow(ctx, countSQL, countArgs...).Scan(&matched); err != nil {
		return result, fmt.Errorf("count facts: %w", err)
	}
	result.Matched = matched

	if dryRun || matched == 0 {
		return result, nil
	}

	updateSQL := `UPDATE facts SET valid_until = now(), updated_at = now()
		WHERE namespace_id = $1 AND deleted_at IS NULL AND valid_until IS NULL`
	updateArgs := []any{nsID}
	if contentSubstring != "" {
		updateSQL += ` AND content ILIKE '%' || $2 || '%' ESCAPE '\'`
		updateArgs = append(updateArgs, escapeLikePattern(contentSubstring))
	}
	updateSQL += ` RETURNING id`
	rows, err := b.pool.Query(ctx, updateSQL, updateArgs...)
	if err != nil {
		return result, fmt.Errorf("expire facts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return result, fmt.Errorf("expire facts: scan id: %w", err)
		}
		result.ExpiredIDs = append(result.ExpiredIDs, id)
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("expire facts: %w", err)
	}
	result.Expired = len(result.ExpiredIDs)
	return result, nil
}
