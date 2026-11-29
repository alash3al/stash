package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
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

	for _, tc := range []struct {
		name      string
		args      []string
		wantArray bool
	}{
		{"default", []string{"stash", "recall", "pricing"}, true},
		{"v2", []string{"stash", "recall", "--v2-json", "pricing"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := captureCLIStdout(t, func() error {
				return root.Run(context.Background(), tc.args)
			})
			assertJSONShape(t, body, tc.wantArray)
		})
	}
}

func captureCLIStdout(t *testing.T, run func() error) []byte {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := run()
	if closeErr := w.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	os.Stdout = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	return bytes.TrimSpace(buf.Bytes())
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
	var asArray []json.RawMessage
	isArray := json.Unmarshal(body, &asArray) == nil
	var asObject map[string]json.RawMessage
	isObject := json.Unmarshal(body, &asObject) == nil
	if wantArray {
		if !isArray || isObject {
			t.Fatalf("expected bare JSON array, got %s", body)
		}
		return
	}
	if !isObject || isArray {
		t.Fatalf("expected v2 JSON object, got %s", body)
	}
}
