package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/alash3al/stash/internal/bootstrap"
	"github.com/alash3al/stash/internal/brain"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/urfave/cli/v3"
)

// recallInvoke is swapped in tests to exercise CLI/MCP handlers without a database.
var recallInvoke = func(ctx context.Context, bc *bootstrap.Context, namespaces []string, query string, limit int, opts brain.RecallOptions) (brain.RecallResponse, error) {
	return bc.Brain.RecallWithOptions(ctx, namespaces, query, limit, opts)
}

func encodeRecallCLI(resp brain.RecallResponse, cmd *cli.Command) ([]byte, error) {
	return marshalRecallResponse(resp, "", cmd.Bool("v2-json"))
}

func recallCmdBytes(ctx context.Context, cmd *cli.Command) ([]byte, error) {
	args := cmd.Args()
	if args.Len() == 0 {
		return nil, fmt.Errorf("query argument is required")
	}
	query := args.First()
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("query cannot be empty")
	}
	bc := getBootstrap(cmd)
	resp, err := recallInvoke(ctx, bc, cmd.StringSlice("namespaces"), query, cmd.Int("limit"), brain.RecallOptions{
		RecordOutcome: !cmd.Bool("no-learning"),
		Caller:        "cli",
	})
	if err != nil {
		return nil, err
	}
	return encodeRecallCLI(resp, cmd)
}

func handleRecallMCPTool(ctx context.Context, bc *bootstrap.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	query := request.GetString("query", "")
	nsRaw := request.GetString("namespaces", "/")
	limit := request.GetInt("limit", 10)
	learn := request.GetBool("learn", true)

	var namespaces []string
	for _, ns := range strings.Split(nsRaw, ",") {
		if ns = strings.TrimSpace(ns); ns != "" {
			namespaces = append(namespaces, ns)
		}
	}

	resp, err := recallInvoke(ctx, bc, namespaces, query, limit, brain.RecallOptions{
		RecordOutcome: learn,
		Caller:        "mcp",
	})
	if err != nil {
		return nil, err
	}
	b, err := marshalRecallResponse(resp, request.GetString("response_format", ""), false)
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{mcp.TextContent{Type: "text", Text: string(b)}}}, nil
}

func writeRecallCLIOutput(w io.Writer, cmd *cli.Command, b []byte) error {
	_, err := fmt.Fprintln(w, string(b))
	return err
}

func recallSubcommand() *cli.Command {
	return &cli.Command{
		Name:    "recall",
		Aliases: []string{"search"},
		Usage:   "Search for relevant memories",
		Action:  recallCmd,
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "namespaces", Aliases: []string{"n"}, Usage: "Namespace paths to search (each includes descendants)"},
			&cli.IntFlag{Name: "limit", Value: 10, Usage: "Max results"},
			&cli.BoolFlag{Name: "no-learning", Usage: "Do not record this recall or apply learned utility"},
			&cli.BoolFlag{Name: "v2-json", Usage: "Marshal recall as v2 object {results, duplicates_collapsed, below_threshold} (default is bare array)"},
		},
	}
}

func recallCmdToWriter(ctx context.Context, cmd *cli.Command, w io.Writer) error {
	b, err := recallCmdBytes(ctx, cmd)
	if err != nil {
		return err
	}
	return writeRecallCLIOutput(w, cmd, b)
}
