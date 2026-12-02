package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"
)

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

func adminMergeNamespaceCommand() *cli.Command {
	return &cli.Command{
		Name:   "merge-namespace",
		Usage:  "Merge memory from one namespace into another (dry-run unless --apply)",
		Action: adminMergeNamespaceCmd,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "Source namespace slug", Required: true},
			&cli.StringFlag{Name: "into", Usage: "Target namespace slug", Required: true},
			&cli.BoolFlag{Name: "dry-run", Value: true, Usage: "Only count rows (default true)"},
			&cli.BoolFlag{Name: "apply", Usage: "Apply merge (overrides --dry-run)"},
		},
	}
}

func adminMergeNamespaceCmd(ctx context.Context, cmd *cli.Command) error {
	from := cmd.String("from")
	into := cmd.String("into")
	dryRun := resolveDryRun(cmd.Bool("dry-run"), cmd.Bool("apply"))

	bc := getBootstrap(cmd)
	result, err := bc.Brain.AdminMergeNamespace(ctx, from, into, dryRun)
	if err != nil {
		return err
	}

	if dryRun {
		fmt.Printf("dry-run merge %s -> %s: episodes=%d facts=%d relationships=%d causal_links=%d contexts=%d goals=%d\n",
			from, into,
			result.Counts.Episodes, result.Counts.Facts, result.Counts.Relationships,
			result.Counts.CausalLinks, result.Counts.Contexts, result.Counts.Goals,
		)
	} else {
		fmt.Printf("merged %s -> %s (log id %d)\n", from, into, result.MergeLogID)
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
