package main

import (
	"context"
	"fmt"

	"github.com/alash3al/stash/internal/brain"
	"github.com/urfave/cli/v3"
)

func namespaceApplyDedupeCmd(ctx context.Context, cmd *cli.Command) error {
	path := cmd.String("manifest")
	if path == "" {
		return fmt.Errorf("--manifest is required")
	}
	m, err := brain.LoadDedupeManifest(path)
	if err != nil {
		return err
	}
	dryRun := resolveDryRun(cmd.Bool("dry-run"), cmd.Bool("apply"))
	bc := getBootstrap(cmd)
	report, err := bc.Brain.ApplyDedupeManifest(ctx, m, dryRun)
	if err != nil {
		return err
	}
	return printJSON(report)
}
