package main

import (
	"testing"

	"github.com/alash3al/stash/internal/brain"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestParseMCPForgetRequestByIDWithoutAbout(t *testing.T) {
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"id":         float64(42),
		"type":       "fact",
		"namespaces": "/projects/stash, /tools",
	}

	namespaces, input, err := parseMCPForgetRequest(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if input.ID != 42 || input.TargetType != brain.ForgetTargetFact || input.About != "" {
		t.Fatalf("unexpected input: %+v", input)
	}
	if len(namespaces) != 2 || namespaces[0] != "/projects/stash" || namespaces[1] != "/tools" {
		t.Fatalf("unexpected namespaces: %v", namespaces)
	}
}

func TestParseMCPForgetRequestByIDsAndInvalidIDs(t *testing.T) {
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"ids":  "10, 20, 30",
		"type": "episode",
	}
	namespaces, input, err := parseMCPForgetRequest(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(input.IDs) != 3 || input.IDs[0] != 10 || input.IDs[2] != 30 {
		t.Fatalf("unexpected IDs: %v", input.IDs)
	}
	if len(namespaces) != 1 || namespaces[0] != "/" {
		t.Fatalf("expected default root namespace, got %v", namespaces)
	}

	bad := mcp.CallToolRequest{}
	bad.Params.Arguments = map[string]any{"ids": "1,notanumber"}
	if _, _, err := parseMCPForgetRequest(bad); err == nil {
		t.Fatal("expected error for invalid ids")
	}
}
