package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/alash3al/stash/internal/brain"
	"github.com/urfave/cli/v3"
)

func adminPurgeHealthProbesCommand() *cli.Command {
	return &cli.Command{
		Name:   "purge-health-probes",
		Usage:  "Soft-delete documented health-check probe episodes and facts (backup required unless --dry-run)",
		Action: adminPurgeHealthProbesCmd,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "namespace",
				Aliases: []string{"n"},
				Value:   brain.HealthProbeNamespacePrefix,
				Usage:   "Namespace prefix to scan (includes descendants)",
			},
			&cli.StringFlag{Name: "backup", Usage: "JSON backup file path (required with --apply)"},
			&cli.BoolFlag{Name: "dry-run", Value: true, Usage: "Only count matches (default true)"},
			&cli.BoolFlag{Name: "apply", Usage: "Apply purge (overrides --dry-run)"},
		},
	}
}

func adminPurgeHealthProbesCmd(ctx context.Context, cmd *cli.Command) error {
	namespace := cmd.String("namespace")
	dryRun := resolveDryRun(cmd.Bool("dry-run"), cmd.Bool("apply"))
	backup := cmd.String("backup")
	if !dryRun && backup == "" {
		return fmt.Errorf("--backup is required when applying purge-health-probes")
	}

	bc := getBootstrap(cmd)
	result, err := bc.Brain.PurgeHealthProbes(ctx, namespace, backup, dryRun)
	if err != nil {
		return err
	}

	if dryRun {
		fmt.Printf("matched %d health probe row(s) under %s (dry-run; pass --apply --backup <file> to purge)\n", result.Matched, namespace)
	} else {
		fmt.Printf("purged %d of %d matched probe row(s) under %s; backup %s\n", result.Forgotten, result.Matched, namespace, result.BackupPath)
	}
	return printJSON(result)
}

func adminExpireFactsCommand() *cli.Command {
	return &cli.Command{
		Name:   "expire-facts",
		Usage:  "Set valid_until on matching facts (does not delete rows; dry-run unless --apply)",
		Action: adminExpireFactsCmd,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "namespace", Aliases: []string{"n"}, Usage: "Namespace path (required)", Required: true},
			&cli.StringFlag{Name: "match", Usage: "Substring match on fact content"},
			&cli.BoolFlag{Name: "dry-run", Value: true, Usage: "Only count matches (default true)"},
			&cli.BoolFlag{Name: "apply", Usage: "Apply expiry (overrides --dry-run)"},
		},
	}
}

// resolveDryRun: --apply or --dry-run=false turns dry-run off.
func resolveDryRun(dryRunFlag, apply bool) bool {
	return dryRunFlag && !apply
}

func adminExpireFactsCmd(ctx context.Context, cmd *cli.Command) error {
	namespace := cmd.String("namespace")
	if namespace == "" {
		return fmt.Errorf("--namespace is required")
	}

	match := cmd.String("match")
	dryRun := resolveDryRun(cmd.Bool("dry-run"), cmd.Bool("apply"))

	bc := getBootstrap(cmd)
	result, err := bc.Brain.ExpireFacts(ctx, namespace, match, dryRun)
	if err != nil {
		return err
	}

	if dryRun {
		fmt.Printf("matched %d fact(s) in %s (dry-run; pass --apply to set valid_until)\n", result.Matched, namespace)
	} else {
		fmt.Printf("expired %d of %d matched fact(s) in %s\n", result.Expired, result.Matched, namespace)
	}

	if len(result.ExpiredIDs) > 0 {
		fmt.Printf("expired ids (undo: UPDATE facts SET valid_until = NULL WHERE id = ANY('{%s}')): %v\n", joinIDs(result.ExpiredIDs), result.ExpiredIDs)
	}

	return printJSON(result)
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}
