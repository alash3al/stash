package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// HealthProbeBackupRow is one soft-deleted row written to the backup file.
type HealthProbeBackupRow struct {
	Kind          string     `json:"kind"`
	ID            int64      `json:"id"`
	NamespaceSlug string     `json:"namespace_slug"`
	Content       string     `json:"content"`
	CreatedAt     *time.Time `json:"created_at,omitempty"`
	OccurredAt    *time.Time `json:"occurred_at,omitempty"`
}

// PurgeHealthProbesResult describes a purge-health-probes run.
type PurgeHealthProbesResult struct {
	NamespacePrefix string `json:"namespace_prefix"`
	Matched         int    `json:"matched"`
	Forgotten       int    `json:"forgotten"`
	DryRun          bool   `json:"dry_run"`
	BackupPath      string `json:"backup_path,omitempty"`
}

type healthProbeCandidate struct {
	kind          string
	id            int64
	namespaceSlug string
	content       string
	createdAt     *time.Time
	occurredAt    *time.Time
}

// PurgeHealthProbes soft-deletes health-check probe episodes and facts under
// namespacePrefix (and descendants). When dryRun is false, matching rows are
// written to backupPath as JSON before forget.
func (b *Brain) PurgeHealthProbes(ctx context.Context, namespacePrefix, backupPath string, dryRun bool) (PurgeHealthProbesResult, error) {
	if err := validatePath(namespacePrefix); err != nil {
		return PurgeHealthProbesResult{}, err
	}
	if namespacePrefix == "/" {
		return PurgeHealthProbesResult{}, fmt.Errorf("brain: purge-health-probes requires a specific namespace prefix, not /")
	}

	result := PurgeHealthProbesResult{
		NamespacePrefix: namespacePrefix,
		DryRun:          dryRun,
	}

	nsIDs, err := b.resolveNamespaceIDs(ctx, []string{namespacePrefix})
	if err != nil {
		return result, err
	}

	candidates, err := b.listHealthProbeRows(ctx, nsIDs)
	if err != nil {
		return result, err
	}
	result.Matched = len(candidates)

	if dryRun || len(candidates) == 0 {
		return result, nil
	}

	if backupPath == "" {
		return result, fmt.Errorf("brain: backup path is required when applying purge-health-probes")
	}

	backupRows := make([]HealthProbeBackupRow, 0, len(candidates))
	var episodeIDs, factIDs []int64
	for _, c := range candidates {
		backupRows = append(backupRows, HealthProbeBackupRow{
			Kind:          c.kind,
			ID:            c.id,
			NamespaceSlug: c.namespaceSlug,
			Content:       c.content,
			CreatedAt:     c.createdAt,
			OccurredAt:    c.occurredAt,
		})
		switch c.kind {
		case "episode":
			episodeIDs = append(episodeIDs, c.id)
		case "fact":
			factIDs = append(factIDs, c.id)
		default:
			return result, fmt.Errorf("brain: unknown probe row kind %q", c.kind)
		}
	}

	f, err := os.Create(backupPath)
	if err != nil {
		return result, fmt.Errorf("open backup: %w", err)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(backupRows); err != nil {
		_ = f.Close()
		return result, fmt.Errorf("write backup: %w", err)
	}
	if err := f.Close(); err != nil {
		return result, fmt.Errorf("close backup: %w", err)
	}
	result.BackupPath = backupPath

	var forgotten int
	if len(episodeIDs) > 0 {
		part, err := b.forgetByIDs(ctx, ForgetTargetEpisode, episodeIDs)
		if err != nil {
			return result, err
		}
		forgotten += int(part.RowsAffected)
	}
	if len(factIDs) > 0 {
		part, err := b.forgetByIDs(ctx, ForgetTargetFact, factIDs)
		if err != nil {
			return result, err
		}
		forgotten += int(part.RowsAffected)
	}
	result.Forgotten = forgotten
	return result, nil
}

func (b *Brain) listHealthProbeRows(ctx context.Context, nsIDs []int64) ([]healthProbeCandidate, error) {
	episodes, err := b.fetchProbeEpisodes(ctx, nsIDs)
	if err != nil {
		return nil, err
	}
	facts, err := b.fetchProbeFacts(ctx, nsIDs)
	if err != nil {
		return nil, err
	}
	out := append(episodes, facts...)
	return out, nil
}

func (b *Brain) fetchProbeEpisodes(ctx context.Context, nsIDs []int64) ([]healthProbeCandidate, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT e.id, n.slug, e.content, e.created_at, e.occurred_at
		FROM episodes e
		INNER JOIN namespaces n ON n.id = e.namespace_id
		WHERE e.namespace_id = ANY($1) AND e.deleted_at IS NULL`,
		nsIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list episodes: %w", err)
	}
	defer rows.Close()

	var out []healthProbeCandidate
	for rows.Next() {
		var c healthProbeCandidate
		c.kind = "episode"
		if err := rows.Scan(&c.id, &c.namespaceSlug, &c.content, &c.createdAt, &c.occurredAt); err != nil {
			return nil, fmt.Errorf("scan episode: %w", err)
		}
		if HealthProbeContent(c.content) {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (b *Brain) fetchProbeFacts(ctx context.Context, nsIDs []int64) ([]healthProbeCandidate, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT f.id, n.slug, f.content, f.created_at, NULL::timestamptz
		FROM facts f
		INNER JOIN namespaces n ON n.id = f.namespace_id
		WHERE f.namespace_id = ANY($1) AND f.deleted_at IS NULL`,
		nsIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list facts: %w", err)
	}
	defer rows.Close()

	var out []healthProbeCandidate
	for rows.Next() {
		var c healthProbeCandidate
		c.kind = "fact"
		if err := rows.Scan(&c.id, &c.namespaceSlug, &c.content, &c.createdAt, &c.occurredAt); err != nil {
			return nil, fmt.Errorf("scan fact: %w", err)
		}
		if HealthProbeContent(c.content) {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}