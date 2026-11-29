package main

import (
	"context"
	"fmt"

	"github.com/alash3al/stash/internal/brain"
	"github.com/urfave/cli/v3"
)

func namespaceCreateCmd(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args()
	if args.Len() == 0 {
		return fmt.Errorf("namespace slug is required")
	}
	slug := args.First()
	name := cmd.String("name")
	if name == "" {
		name = slug
	}
	description := cmd.String("description")

	bc := getBootstrap(cmd)
	id, err := bc.Brain.CreateNamespace(ctx, slug, name, description)
	if err != nil {
		return err
	}
	return printJSON(map[string]any{"id": id, "slug": slug})
}

func namespaceListCmd(ctx context.Context, cmd *cli.Command) error {
	patterns := cmd.StringSlice("namespaces")
	page := brain.Pagination{
		Offset: cmd.Int("offset"),
		Limit:  cmd.Int("limit"),
	}
	bc := getBootstrap(cmd)
	namespaces, err := bc.Brain.ListNamespaces(ctx, patterns, page)
	if err != nil {
		return err
	}
	return printJSON(namespaces)
}

func namespaceRenameCmd(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 2 {
		return fmt.Errorf("usage: namespace rename <old-slug> <new-slug>")
	}
	bc := getBootstrap(cmd)
	if err := bc.Brain.RenameNamespace(ctx, cmd.Args().Get(0), cmd.Args().Get(1)); err != nil {
		return err
	}
	return printJSON(map[string]any{"renamed": cmd.Args().Get(0), "to": cmd.Args().Get(1)})
}

func namespaceEditCmd(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 1 {
		return fmt.Errorf("usage: namespace edit <slug> [--name N] [--description D]")
	}
	var name, desc *string
	if cmd.IsSet("name") {
		v := cmd.String("name")
		name = &v
	}
	if cmd.IsSet("description") {
		v := cmd.String("description")
		desc = &v
	}
	if name == nil && desc == nil {
		return fmt.Errorf("nothing to change: pass --name and/or --description")
	}
	bc := getBootstrap(cmd)
	if err := bc.Brain.UpdateNamespaceDescription(ctx, cmd.Args().First(), name, desc); err != nil {
		return err
	}
	return printJSON(map[string]any{"updated": cmd.Args().First()})
}

// namespaceMergeCmd moves all records from <src> into <dst>. Take a backup first
// (pg_dump); the merge deletes no memories.
func namespaceMergeCmd(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 2 {
		return fmt.Errorf("usage: namespace merge <src-slug> <dst-slug>")
	}
	bc := getBootstrap(cmd)
	res, err := bc.Brain.MergeNamespace(ctx, cmd.Args().Get(0), cmd.Args().Get(1))
	if err != nil {
		return err
	}
	return printJSON(res)
}
