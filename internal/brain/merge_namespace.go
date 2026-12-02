package brain

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// MergeNamespaceCounts holds row counts that would move or did move during merge.
type MergeNamespaceCounts struct {
	Episodes      int `json:"episodes"`
	Facts         int `json:"facts"`
	Relationships int `json:"relationships"`
	CausalLinks   int `json:"causal_links"`
	Contexts      int `json:"contexts"`
	Goals         int `json:"goals"`
}

// MergeNamespaceResult is returned by AdminMergeNamespace.
type MergeNamespaceResult struct {
	From       string               `json:"from"`
	Into       string               `json:"into"`
	DryRun     bool                 `json:"dry_run"`
	Counts     MergeNamespaceCounts `json:"counts"`
	MergeLogID int64                `json:"merge_log_id,omitempty"`
	Moved      MergeNamespaceMoved  `json:"moved,omitempty"`
}

// MergeNamespaceMoved lists row ids updated for undo (apply only).
type MergeNamespaceMoved struct {
	EpisodeIDs      []int64 `json:"episode_ids,omitempty"`
	FactIDs         []int64 `json:"fact_ids,omitempty"`
	RelationshipIDs []int64 `json:"relationship_ids,omitempty"`
	CausalLinkIDs   []int64 `json:"causal_link_ids,omitempty"`
	ContextIDs      []int64 `json:"context_ids,omitempty"`
	GoalIDs         []int64 `json:"goal_ids,omitempty"`
}

type mergeTableSpec struct {
	table   string
	idCol   string
	count   *int
	idSlice *[]int64
}

// AdminMergeNamespace moves memory rows from one namespace into another, then
// marks the source namespace merged (merged_into). dryRun only counts rows.
func (b *Brain) AdminMergeNamespace(ctx context.Context, fromSlug, intoSlug string, dryRun bool) (MergeNamespaceResult, error) {
	if err := validatePath(fromSlug); err != nil {
		return MergeNamespaceResult{}, err
	}
	if err := validatePath(intoSlug); err != nil {
		return MergeNamespaceResult{}, err
	}
	if fromSlug == intoSlug {
		return MergeNamespaceResult{}, fmt.Errorf("brain: --from and --into must differ")
	}
	if fromSlug == "/" || intoSlug == "/" {
		return MergeNamespaceResult{}, fmt.Errorf("brain: cannot merge root namespace")
	}

	fromID, err := b.lookupNamespaceRowID(ctx, fromSlug)
	if err != nil {
		return MergeNamespaceResult{}, err
	}
	intoID, err := b.lookupNamespaceRowID(ctx, intoSlug)
	if err != nil {
		return MergeNamespaceResult{}, err
	}

	if err := b.validateMergeEndpoints(ctx, b.pool, fromID, fromSlug, intoID, intoSlug); err != nil {
		return MergeNamespaceResult{}, err
	}

	result := MergeNamespaceResult{From: fromSlug, Into: intoSlug, DryRun: dryRun}

	specs := []mergeTableSpec{
		{"episodes", "id", &result.Counts.Episodes, &result.Moved.EpisodeIDs},
		{"facts", "id", &result.Counts.Facts, &result.Moved.FactIDs},
		{"relationships", "id", &result.Counts.Relationships, &result.Moved.RelationshipIDs},
		{"causal_links", "id", &result.Counts.CausalLinks, &result.Moved.CausalLinkIDs},
		{"contexts", "namespace_id", &result.Counts.Contexts, &result.Moved.ContextIDs},
		{"goals", "id", &result.Counts.Goals, &result.Moved.GoalIDs},
	}

	for _, sp := range specs {
		var n int
		if err := b.pool.QueryRow(ctx,
			fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE namespace_id = $1`, sp.table),
			fromID,
		).Scan(&n); err != nil {
			return result, fmt.Errorf("merge: count %s: %w", sp.table, err)
		}
		*sp.count = n
	}

	if dryRun {
		return result, nil
	}

	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("merge: begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Re-verify under row locks so concurrent merges cannot form a cycle or merge an already-merged endpoint.
	firstID, secondID := fromID, intoID
	if secondID < firstID {
		firstID, secondID = secondID, firstID
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM namespaces WHERE id = ANY($1) ORDER BY id FOR UPDATE`, []int64{firstID, secondID}); err != nil {
		return result, fmt.Errorf("merge: lock namespaces: %w", err)
	}
	if err := b.validateMergeEndpoints(ctx, tx, fromID, fromSlug, intoID, intoSlug); err != nil {
		return result, err
	}

	for _, sp := range specs {
		ids, err := b.mergeTableRows(ctx, tx, sp.table, sp.idCol, fromID, intoID)
		if err != nil {
			return result, err
		}
		*sp.idSlice = ids
	}

	if _, err := tx.Exec(ctx,
		`UPDATE namespaces SET merged_into = $2, updated_at = now() WHERE id = $1`,
		fromID, intoID,
	); err != nil {
		return result, fmt.Errorf("merge: set merged_into: %w", err)
	}

	var logID int64
	err = tx.QueryRow(ctx,
		`INSERT INTO namespace_merge_log (
			from_namespace_id, into_namespace_id, dry_run,
			moved_episode_ids, moved_fact_ids, moved_relationship_ids,
			moved_causal_link_ids, moved_context_ids, moved_goal_ids
		) VALUES ($1, $2, false, $3, $4, $5, $6, $7, $8) RETURNING id`,
		fromID, intoID,
		nonNilIDSlice(result.Moved.EpisodeIDs),
		nonNilIDSlice(result.Moved.FactIDs),
		nonNilIDSlice(result.Moved.RelationshipIDs),
		nonNilIDSlice(result.Moved.CausalLinkIDs),
		nonNilIDSlice(result.Moved.ContextIDs),
		nonNilIDSlice(result.Moved.GoalIDs),
	).Scan(&logID)
	if err != nil {
		return result, fmt.Errorf("merge: write log: %w", err)
	}
	result.MergeLogID = logID

	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("merge: commit: %w", err)
	}
	return result, nil
}

func (b *Brain) mergeTableRows(ctx context.Context, tx pgx.Tx, table, idCol string, fromID, intoID int64) ([]int64, error) {
	// contexts uses namespace_id as PK — skip if target already has a context row.
	if table == "contexts" {
		var intoHas int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM contexts WHERE namespace_id = $1`, intoID).Scan(&intoHas); err != nil {
			return nil, fmt.Errorf("merge contexts: check target: %w", err)
		}
		if intoHas > 0 {
			var fromHas int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM contexts WHERE namespace_id = $1`, fromID).Scan(&fromHas); err != nil {
				return nil, fmt.Errorf("merge contexts: check source: %w", err)
			}
			if fromHas > 0 {
				return nil, fmt.Errorf("merge contexts: both namespaces have context rows; merge manually")
			}
			return []int64{}, nil
		}
		tag, err := tx.Exec(ctx, `UPDATE contexts SET namespace_id = $2 WHERE namespace_id = $1`, fromID, intoID)
		if err != nil {
			return nil, fmt.Errorf("merge contexts: %w", err)
		}
		if tag.RowsAffected() > 0 {
			// Log the pre-merge source namespace_id for undo (PK becomes intoID after update).
			return []int64{fromID}, nil
		}
		return []int64{}, nil
	}

	q := fmt.Sprintf(
		`UPDATE %s SET namespace_id = $2 WHERE namespace_id = $1 RETURNING %s`,
		table, idCol,
	)
	rows, err := tx.Query(ctx, q, fromID, intoID)
	if err != nil {
		return nil, fmt.Errorf("merge %s: %w", table, err)
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("merge %s: scan: %w", table, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("merge %s: %w", table, err)
	}
	return ids, nil
}

type namespaceQueryRow interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (b *Brain) validateMergeEndpoints(ctx context.Context, q namespaceQueryRow, fromID int64, fromSlug string, intoID int64, intoSlug string) error {
	var fromMergedInto *int64
	if err := q.QueryRow(ctx,
		`SELECT merged_into FROM namespaces WHERE id = $1`, fromID,
	).Scan(&fromMergedInto); err != nil {
		return fmt.Errorf("merge: load from namespace: %w", err)
	}
	if fromMergedInto != nil {
		return fmt.Errorf("brain: namespace %q was already merged", fromSlug)
	}

	var intoMergedInto *int64
	if err := q.QueryRow(ctx,
		`SELECT merged_into FROM namespaces WHERE id = $1`, intoID,
	).Scan(&intoMergedInto); err != nil {
		return fmt.Errorf("merge: load into namespace: %w", err)
	}
	if intoMergedInto != nil {
		return fmt.Errorf("brain: target namespace %q was already merged; merge into its canonical target instead", intoSlug)
	}
	return nil
}

// resolveCanonicalNamespace maps a row id (possibly merged) to the live canonical slug/id.
func (b *Brain) resolveCanonicalNamespace(ctx context.Context, rowID int64) (CreateNamespaceResult, error) {
	canonicalID, err := b.resolveMergedIntoChain(ctx, rowID)
	if err != nil {
		return CreateNamespaceResult{}, err
	}
	slug, err := b.lookupNamespaceSlugByID(ctx, canonicalID)
	if err != nil {
		return CreateNamespaceResult{}, err
	}
	return CreateNamespaceResult{ID: canonicalID, Slug: slug, Created: false}, nil
}

func (b *Brain) lookupNamespaceSlugByID(ctx context.Context, id int64) (string, error) {
	var slug string
	err := b.pool.QueryRow(ctx, `SELECT slug FROM namespaces WHERE id = $1`, id).Scan(&slug)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", ErrNamespaceNotFound
		}
		return "", fmt.Errorf("lookup namespace slug: %w", err)
	}
	return slug, nil
}

// lookupNamespaceRowID returns the namespaces.id for an exact slug (not merged_into redirect).
func (b *Brain) lookupNamespaceRowID(ctx context.Context, slug string) (int64, error) {
	var id int64
	err := b.pool.QueryRow(ctx, `SELECT id FROM namespaces WHERE slug = $1`, slug).Scan(&id)
	if err != nil {
		if err == pgx.ErrNoRows {
			return 0, ErrNamespaceNotFound
		}
		return 0, fmt.Errorf("lookup namespace: %w", err)
	}
	return id, nil
}

// nonNilIDSlice ensures pgx encodes an empty PostgreSQL array as '{}' not NULL.
func nonNilIDSlice(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
