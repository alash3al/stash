package brain

import (
	"context"
	"fmt"
	"time"

	"github.com/alash3al/stash/internal/models"
	"github.com/jackc/pgx/v5"
)

// CreateNamespace creates a new namespace with the given slug, name, and description.
// Parent namespaces are auto-created with slug as name if they don't exist.
// If the normalized slug collides with an existing namespace, returns that namespace's id and slug.
func (b *Brain) CreateNamespace(ctx context.Context, slug, name, description string) (CreateNamespaceResult, error) {
	if err := validatePath(slug); err != nil {
		return CreateNamespaceResult{}, err
	}

	if existingID, err := b.lookupNamespaceRowID(ctx, slug); err == nil {
		return b.resolveCanonicalNamespace(ctx, existingID)
	} else if err != ErrNamespaceNotFound {
		return CreateNamespaceResult{}, err
	}

	if existing, found, err := b.findNamespaceByNormalizedKey(ctx, slug); err != nil {
		return CreateNamespaceResult{}, err
	} else if found && existing.Slug != slug {
		return CreateNamespaceResult{ID: existing.ID, Slug: existing.Slug, Created: false}, nil
	}

	segments := splitPath(slug)
	if len(segments) == 0 {
		var id int64
		err := b.pool.QueryRow(ctx,
			"INSERT INTO namespaces (slug, name) VALUES ('/', '/') ON CONFLICT (slug) DO UPDATE SET updated_at = now() RETURNING id",
		).Scan(&id)
		if err != nil {
			return CreateNamespaceResult{}, fmt.Errorf("create root namespace: %w", err)
		}
		return CreateNamespaceResult{ID: id, Slug: slug, Created: true}, nil
	}

	currentPath := ""
	for i, seg := range segments {
		currentPath += "/" + seg
		if i < len(segments)-1 {
			var id int64
			_ = b.pool.QueryRow(ctx,
				"INSERT INTO namespaces (slug, name) VALUES ($1, $1) ON CONFLICT (slug) DO UPDATE SET updated_at = now() RETURNING id",
				currentPath,
			).Scan(&id)
		}
	}

	var id int64
	err := b.pool.QueryRow(ctx,
		`INSERT INTO namespaces (slug, name, description) VALUES ($1, $2, $3)
		 ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description, updated_at = now()
		 RETURNING id`,
		slug, name, description,
	).Scan(&id)
	if err != nil {
		return CreateNamespaceResult{}, fmt.Errorf("create namespace: %w", err)
	}
	return CreateNamespaceResult{ID: id, Slug: slug, Created: true}, nil
}

func (b *Brain) findNamespaceByNormalizedKey(ctx context.Context, slug string) (CreateNamespaceResult, bool, error) {
	key := NormalizeNamespaceKey(slug)
	if key == "" {
		return CreateNamespaceResult{}, false, nil
	}
	rows, err := b.pool.Query(ctx, `SELECT id, slug FROM namespaces WHERE merged_into IS NULL`)
	if err != nil {
		return CreateNamespaceResult{}, false, fmt.Errorf("list namespaces for normalized key: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var existingSlug string
		if err := rows.Scan(&id, &existingSlug); err != nil {
			return CreateNamespaceResult{}, false, fmt.Errorf("scan namespace: %w", err)
		}
		if NormalizeNamespaceKey(existingSlug) == key {
			return CreateNamespaceResult{ID: id, Slug: existingSlug}, true, nil
		}
	}
	return CreateNamespaceResult{}, false, rows.Err()
}

// GetNamespace returns the canonical namespace for a slug (follows merged_into).
func (b *Brain) GetNamespace(ctx context.Context, slug string) (*models.Namespace, error) {
	rowID, err := b.lookupNamespaceRowID(ctx, slug)
	if err != nil {
		return nil, err
	}
	canonicalID, err := b.resolveMergedIntoChain(ctx, rowID)
	if err != nil {
		return nil, err
	}
	return b.getNamespaceByID(ctx, canonicalID)
}

func (b *Brain) getNamespaceByID(ctx context.Context, id int64) (*models.Namespace, error) {
	var ns models.Namespace
	err := b.pool.QueryRow(ctx,
		"SELECT id, slug, name, description, merged_into, created_at, updated_at FROM namespaces WHERE id = $1",
		id,
	).Scan(&ns.ID, &ns.Slug, &ns.Name, &ns.Description, &ns.MergedInto, &ns.CreatedAt, &ns.UpdatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNamespaceNotFound
		}
		return nil, fmt.Errorf("get namespace: %w", err)
	}
	return &ns, nil
}

// ListNamespaces returns namespaces, optionally filtered by slug paths.
// If slugs is empty, returns all namespaces.
// Each path matches itself and all descendants.
func (b *Brain) ListNamespaces(ctx context.Context, slugs []string, page Pagination) ([]models.Namespace, error) {
	page = page.Sanitize()

	if len(slugs) == 0 {
		rows, err := b.pool.Query(ctx,
			"SELECT id, slug, name, description, merged_into, created_at, updated_at FROM namespaces ORDER BY slug LIMIT $1 OFFSET $2",
			page.Limit, page.Offset,
		)
		if err != nil {
			return nil, fmt.Errorf("list namespaces: %w", err)
		}
		defer rows.Close()

		var result []models.Namespace
		for rows.Next() {
			var ns models.Namespace
			if err := rows.Scan(&ns.ID, &ns.Slug, &ns.Name, &ns.Description, &ns.MergedInto, &ns.CreatedAt, &ns.UpdatedAt); err != nil {
				return nil, fmt.Errorf("scan namespace: %w", err)
			}
			result = append(result, ns)
		}
		return result, rows.Err()
	}

	ids, err := b.resolveNamespaceIDs(ctx, slugs)
	if err != nil {
		return nil, err
	}

	rows, err := b.pool.Query(ctx,
		"SELECT id, slug, name, description, merged_into, created_at, updated_at FROM namespaces WHERE id = ANY($1) ORDER BY slug LIMIT $2 OFFSET $3",
		ids, page.Limit, page.Offset,
	)
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	defer rows.Close()

	var result []models.Namespace
	for rows.Next() {
		var ns models.Namespace
		if err := rows.Scan(&ns.ID, &ns.Slug, &ns.Name, &ns.Description, &ns.MergedInto, &ns.CreatedAt, &ns.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan namespace: %w", err)
		}
		result = append(result, ns)
	}
	return result, rows.Err()
}

// GetOrCreateConsolidationProgress returns progress for a namespace, creating a row if needed.
func (b *Brain) GetOrCreateConsolidationProgress(ctx context.Context, namespaceID int64) (*models.ConsolidationProgress, error) {
	var cp models.ConsolidationProgress
	err := b.pool.QueryRow(ctx,
		`INSERT INTO consolidation_progress (namespace_id) VALUES ($1)
		 ON CONFLICT (namespace_id) DO UPDATE SET updated_at = consolidation_progress.updated_at
		 RETURNING namespace_id, last_episode_id, last_fact_id, last_relationship_id, last_pattern_fact_id, last_pattern_rel_id, last_goal_progress_fact_id, last_failure_id, last_failure_episode_id, last_hypothesis_fact_id, last_causal_fact_id, last_decay_run, last_run, updated_at`,
		namespaceID,
	).Scan(&cp.NamespaceID, &cp.LastEpisodeID, &cp.LastFactID, &cp.LastRelationshipID, &cp.LastPatternFactID, &cp.LastPatternRelID, &cp.LastGoalProgressFactID, &cp.LastFailureID, &cp.LastFailureEpisodeID, &cp.LastHypothesisFactID, &cp.LastCausalFactID, &cp.LastDecayRun, &cp.LastRun, &cp.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("get consolidation progress: %w", err)
	}
	return &cp, nil
}

// SaveConsolidationProgress updates the checkpoint for a namespace.
func (b *Brain) SaveConsolidationProgress(ctx context.Context, cp models.ConsolidationProgress) error {
	now := time.Now().UTC()
	_, err := b.pool.Exec(ctx,
		`UPDATE consolidation_progress SET
			last_episode_id = $2, last_fact_id = $3, last_relationship_id = $4,
			last_pattern_fact_id = $5, last_pattern_rel_id = $6,
			last_goal_progress_fact_id = $7, last_failure_id = $8, last_failure_episode_id = $9, last_hypothesis_fact_id = $10,
			last_causal_fact_id = $11, last_decay_run = $12, last_run = $13, updated_at = $14
		 WHERE namespace_id = $1`,
		cp.NamespaceID, cp.LastEpisodeID, cp.LastFactID, cp.LastRelationshipID,
		cp.LastPatternFactID, cp.LastPatternRelID,
		cp.LastGoalProgressFactID, cp.LastFailureID, cp.LastFailureEpisodeID, cp.LastHypothesisFactID,
		cp.LastCausalFactID, cp.LastDecayRun, now, now,
	)
	if err != nil {
		return fmt.Errorf("save consolidation progress: %w", err)
	}
	return nil
}

// namespaceTables are tables with a plain (non-key) namespace_id column that move on merge.
var namespaceTables = []string{
	"episodes", "facts", "relationships", "patterns", "failures", "causal_links",
	"contradictions", "hypotheses", "goals", "recall_impression_results", "memory_utility",
}

// UpdateNamespaceDescription sets the name and/or description of a namespace.
// A nil pointer leaves that field unchanged.
func (b *Brain) UpdateNamespaceDescription(ctx context.Context, slug string, name, description *string) error {
	tag, err := b.pool.Exec(ctx,
		"UPDATE namespaces SET name = COALESCE($2, name), description = COALESCE($3, description), updated_at = now() WHERE slug = $1",
		slug, name, description)
	if err != nil {
		return fmt.Errorf("update namespace: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNamespaceNotFound
	}
	return nil
}

// RenameNamespace changes a namespace slug and re-prefixes its descendants.
// It fails if the target slug (or any re-prefixed descendant) already exists.
func (b *Brain) RenameNamespace(ctx context.Context, oldSlug, newSlug string) error {
	if err := validatePath(newSlug); err != nil {
		return err
	}
	if oldSlug == "/" || newSlug == "/" {
		return fmt.Errorf("cannot rename the root namespace")
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`UPDATE namespaces SET slug = $2 || substr(slug, length($1)+1), updated_at = now()
		 WHERE slug = $1 OR slug LIKE $1 || '/%'`, oldSlug, newSlug)
	if err != nil {
		return fmt.Errorf("rename namespace: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNamespaceNotFound
	}
	return tx.Commit(ctx)
}

// MergeResult reports row counts moved by MergeNamespace.
type MergeResult struct {
	Moved map[string]int64 `json:"moved"`
}

// MergeNamespace moves every record from src into dst in one transaction and
// then removes the (now empty) src namespace row. No memories are deleted.
// Per-namespace singleton rows (contexts, consolidation progress/quarantine)
// move only when dst has none; otherwise dst's are kept and src's discarded,
// since those are derived/checkpoint state, not memories.
func (b *Brain) MergeNamespace(ctx context.Context, src, dst string) (*MergeResult, error) {
	if src == dst {
		return nil, fmt.Errorf("source and destination are the same")
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var srcID, dstID int64
	for _, p := range []struct {
		slug string
		id   *int64
	}{{src, &srcID}, {dst, &dstID}} {
		if err := tx.QueryRow(ctx, "SELECT id FROM namespaces WHERE slug = $1", p.slug).Scan(p.id); err != nil {
			if err == pgx.ErrNoRows {
				return nil, fmt.Errorf("%w: %s", ErrNamespaceNotFound, p.slug)
			}
			return nil, err
		}
	}
	var children int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM namespaces WHERE slug LIKE $1 || '/%'", src).Scan(&children); err != nil {
		return nil, err
	}
	if children > 0 {
		return nil, fmt.Errorf("source namespace %s has %d descendants; merge or rename them first", src, children)
	}

	res := &MergeResult{Moved: map[string]int64{}}
	for _, t := range namespaceTables {
		tag, err := tx.Exec(ctx, fmt.Sprintf("UPDATE %s SET namespace_id = $2 WHERE namespace_id = $1", t), srcID, dstID)
		if err != nil {
			return nil, fmt.Errorf("merge %s: %w", t, err)
		}
		res.Moved[t] = tag.RowsAffected()
	}
	if _, err := tx.Exec(ctx,
		"UPDATE consolidation_quarantine SET namespace_id = $2 WHERE namespace_id = $1 AND NOT EXISTS (SELECT 1 FROM consolidation_quarantine q WHERE q.namespace_id = $2 AND q.stage = consolidation_quarantine.stage AND q.record_id = consolidation_quarantine.record_id)",
		srcID, dstID); err != nil {
		return nil, fmt.Errorf("merge quarantine: %w", err)
	}
	if _, err := tx.Exec(ctx,
		"UPDATE contexts SET namespace_id = $2 WHERE namespace_id = $1 AND NOT EXISTS (SELECT 1 FROM contexts c WHERE c.namespace_id = $2)",
		srcID, dstID); err != nil {
		return nil, fmt.Errorf("merge contexts: %w", err)
	}
	if _, err := tx.Exec(ctx,
		"UPDATE recall_impressions SET namespace_ids = array_replace(namespace_ids, $1::bigint, $2::bigint) WHERE $1 = ANY(namespace_ids)",
		srcID, dstID); err != nil {
		return nil, fmt.Errorf("merge impressions: %w", err)
	}
	// Facts/episodes moved with their rows, so force re-consolidation checkpoint reset is unnecessary:
	// dst's checkpoint stays; moved rows with lower ids may be re-read, which consolidation tolerates.
	// Deleting src cascades only its leftover singleton/checkpoint rows.
	if _, err := tx.Exec(ctx, "DELETE FROM namespaces WHERE id = $1", srcID); err != nil {
		return nil, fmt.Errorf("remove source namespace: %w", err)
	}
	return res, tx.Commit(ctx)
}
