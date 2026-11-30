package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// DedupeManifest is the SHOP-102 duplicate-namespace plan: merges (src into dst,
// no memory deletion) plus optional description replacements.
type DedupeManifest struct {
	Merges []struct {
		Src string `json:"src"`
		Dst string `json:"dst"`
	} `json:"merges"`
	DescriptionPatches []struct {
		Slug        string `json:"slug"`
		Description string `json:"description"`
	} `json:"description_patches"`
	ScrubDescriptions []string `json:"scrub_descriptions"`
}

// MemoryRowCounts aggregates row counts across memory-bearing tables.
type MemoryRowCounts struct {
	Episodes      int64 `json:"episodes"`
	Facts         int64 `json:"facts"`
	Relationships int64 `json:"relationships"`
}

func (m MemoryRowCounts) Total() int64 {
	return m.Episodes + m.Facts + m.Relationships
}

// mergeDestinationMemoryCountOK is the per-merge row preservation check used by
// ApplyDedupeManifest after each MergeNamespace call.
func mergeDestinationMemoryCountOK(srcBefore, dstBefore, dstAfter MemoryRowCounts) bool {
	want := srcBefore.Total() + dstBefore.Total()
	return dstAfter.Total() == want
}

// globalMemoryCountOK is the post-manifest global total check in apply mode.
func globalMemoryCountOK(before, after MemoryRowCounts) bool {
	return before.Total() == after.Total()
}

// CountMemoryRows returns global memory row totals used to verify merge safety.
func (b *Brain) CountMemoryRows(ctx context.Context) (MemoryRowCounts, error) {
	var c MemoryRowCounts
	for table, dest := range map[string]*int64{
		"episodes":      &c.Episodes,
		"facts":         &c.Facts,
		"relationships": &c.Relationships,
	} {
		if err := b.pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(dest); err != nil {
			return c, fmt.Errorf("count %s: %w", table, err)
		}
	}
	return c, nil
}

// CountNamespaceMemoryRows returns memory row totals for one namespace (exact slug).
func (b *Brain) CountNamespaceMemoryRows(ctx context.Context, slug string) (MemoryRowCounts, error) {
	var c MemoryRowCounts
	for table, dest := range map[string]*int64{
		"episodes":      &c.Episodes,
		"facts":         &c.Facts,
		"relationships": &c.Relationships,
	} {
		q := fmt.Sprintf("SELECT count(*) FROM %s t JOIN namespaces n ON n.id = t.namespace_id WHERE n.slug = $1", table)
		if err := b.pool.QueryRow(ctx, q, slug).Scan(dest); err != nil {
			return c, fmt.Errorf("count %s: %w", table, err)
		}
	}
	return c, nil
}

// DedupeReport is the result of ApplyDedupeManifest.
type DedupeReport struct {
	DryRun           bool            `json:"dry_run"`
	Before           MemoryRowCounts `json:"before"`
	After            MemoryRowCounts `json:"after"`
	Merges           []*MergeResult  `json:"merges,omitempty"`
	PlannedMerges    []string        `json:"planned_merges,omitempty"`
	DescriptionEdits []string        `json:"description_edits,omitempty"`
}

func LoadDedupeManifest(path string) (*DedupeManifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m DedupeManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ApplyDedupeManifest performs manifest merges and description updates. When
// dryRun is true, no database writes occur and merges are only listed under
// PlannedMerges. In apply mode it enforces memory preservation itself (so the
// CLI and any other caller get it): each merge must leave dst with src+dst rows,
// and the global total must be unchanged.
func (b *Brain) ApplyDedupeManifest(ctx context.Context, m *DedupeManifest, dryRun bool) (*DedupeReport, error) {
	before, err := b.CountMemoryRows(ctx)
	if err != nil {
		return nil, err
	}
	report := &DedupeReport{DryRun: dryRun, Before: before}

	for _, pair := range m.Merges {
		if dryRun {
			report.PlannedMerges = append(report.PlannedMerges, fmt.Sprintf("%s -> %s", pair.Src, pair.Dst))
			continue
		}
		srcBefore, err := b.CountNamespaceMemoryRows(ctx, pair.Src)
		if err != nil {
			return report, fmt.Errorf("count %s: %w", pair.Src, err)
		}
		dstBefore, err := b.CountNamespaceMemoryRows(ctx, pair.Dst)
		if err != nil {
			return report, fmt.Errorf("count %s: %w", pair.Dst, err)
		}
		res, err := b.MergeNamespace(ctx, pair.Src, pair.Dst)
		if err != nil {
			return report, fmt.Errorf("merge %s into %s: %w", pair.Src, pair.Dst, err)
		}
		dstAfter, err := b.CountNamespaceMemoryRows(ctx, pair.Dst)
		if err != nil {
			return report, fmt.Errorf("count %s: %w", pair.Dst, err)
		}
		if !mergeDestinationMemoryCountOK(srcBefore, dstBefore, dstAfter) {
			want := srcBefore.Total() + dstBefore.Total()
			return report, fmt.Errorf("merge %s into %s: destination rows %d, want %d (src %d + dst %d)",
				pair.Src, pair.Dst, dstAfter.Total(), want, srcBefore.Total(), dstBefore.Total())
		}
		report.Merges = append(report.Merges, res)
	}

	for _, slug := range m.ScrubDescriptions {
		ns, err := b.GetNamespace(ctx, slug)
		if err != nil {
			if errors.Is(err, ErrNamespaceNotFound) {
				continue
			}
			return report, err
		}
		scrubbed := ScrubStaleHostingNotes(ns.Description)
		if scrubbed == ns.Description {
			continue
		}
		if dryRun {
			report.DescriptionEdits = append(report.DescriptionEdits, fmt.Sprintf("%s (scrub)", slug))
			continue
		}
		if err := b.UpdateNamespaceDescription(ctx, slug, nil, &scrubbed); err != nil {
			return report, err
		}
		report.DescriptionEdits = append(report.DescriptionEdits, slug)
	}

	for _, patch := range m.DescriptionPatches {
		if dryRun {
			report.DescriptionEdits = append(report.DescriptionEdits, fmt.Sprintf("%s (patch)", patch.Slug))
			continue
		}
		desc := patch.Description
		if err := b.UpdateNamespaceDescription(ctx, patch.Slug, nil, &desc); err != nil {
			return report, err
		}
		report.DescriptionEdits = append(report.DescriptionEdits, patch.Slug)
	}

	after, err := b.CountMemoryRows(ctx)
	if err != nil {
		return nil, err
	}
	report.After = after
	if !dryRun && !globalMemoryCountOK(report.Before, report.After) {
		return report, fmt.Errorf("memory row total changed: before=%d after=%d", report.Before.Total(), report.After.Total())
	}
	return report, nil
}
