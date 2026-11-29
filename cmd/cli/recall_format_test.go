package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/alash3al/stash/internal/bootstrap"
	"github.com/alash3al/stash/internal/brain"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/urfave/cli/v3"
)

func TestRecallCLIHandlerJSONShape(t *testing.T) {
	stubResp := brain.RecallResponse{
		Results:             []brain.RecallResult{{ID: 1}},
		DuplicatesCollapsed: 1,
		BelowThreshold:      true,
	}
	orig := recallInvoke
	recallInvoke = func(context.Context, *bootstrap.Context, []string, string, int, brain.RecallOptions) (brain.RecallResponse, error) {
		return stubResp, nil
	}
	t.Cleanup(func() { recallInvoke = orig })

	root := &cli.Command{
		Name:     "stash",
		Metadata: map[string]any{"bootstrapCtx": &bootstrap.Context{}},
		Commands: []*cli.Command{recallSubcommand()},
	}
	root.Commands[0].Action = func(ctx context.Context, cmd *cli.Command) error {
		var buf bytes.Buffer
		if err := recallCmdToWriter(ctx, cmd, &buf); err != nil {
			return err
		}
		assertJSONShape(t, bytes.TrimSpace(buf.Bytes()), cmd.Bool("v2-json") == false)
		return nil
	}

	if err := root.Run(context.Background(), []string{"stash", "recall", "pricing"}); err != nil {
		t.Fatalf("default array CLI recall: %v", err)
	}
	if err := root.Run(context.Background(), []string{"stash", "recall", "--v2-json", "pricing"}); err != nil {
		t.Fatalf("v2 CLI recall: %v", err)
	}
}

func TestRecallMCPToolHandlerJSONShape(t *testing.T) {
	stubResp := brain.RecallResponse{Results: []brain.RecallResult{{ID: 1}}}
	orig := recallInvoke
	recallInvoke = func(context.Context, *bootstrap.Context, []string, string, int, brain.RecallOptions) (brain.RecallResponse, error) {
		return stubResp, nil
	}
	t.Cleanup(func() { recallInvoke = orig })

	bc := &bootstrap.Context{}
	for _, format := range []struct {
		name  string
		value string
		array bool
	}{
		{"default", "", true},
		{"legacy", "legacy", true},
		{"v2", "v2", false},
	} {
		t.Run(format.name, func(t *testing.T) {
			req := mcp.CallToolRequest{}
			req.Params.Arguments = map[string]any{"query": "pricing", "response_format": format.value}
			res, err := handleRecallMCPTool(context.Background(), bc, req)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Content) != 1 {
				t.Fatalf("unexpected content: %+v", res.Content)
			}
			text, ok := res.Content[0].(mcp.TextContent)
			if !ok {
				t.Fatalf("expected TextContent, got %T", res.Content[0])
			}
			assertJSONShape(t, []byte(text.Text), format.array)
		})
	}
}

func assertJSONShape(t *testing.T, body []byte, wantArray bool) {
	t.Helper()
	var probe map[string]json.RawMessage
	isObject := json.Unmarshal(body, &probe) == nil
	if wantArray && isObject {
		t.Fatalf("expected bare array, got object %s", body)
	}
	if !wantArray && !isObject {
		t.Fatalf("expected v2 object, got %s", body)
	}
}