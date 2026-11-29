package main

import (
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func editReq(args map[string]any) mcp.CallToolRequest {
	r := mcp.CallToolRequest{}
	r.Params.Arguments = args
	return r
}

func TestParseMCPEditNamespaceRequest(t *testing.T) {
	slug, name, desc, err := parseMCPEditNamespaceRequest(editReq(map[string]any{"slug": "/a", "name": "A"}))
	if err != nil || slug != "/a" || name == nil || *name != "A" || desc != nil {
		t.Fatalf("name only: %v %q %v %v", err, slug, name, desc)
	}

	// An empty description is applied (clears it), not treated as omitted.
	_, name, desc, err = parseMCPEditNamespaceRequest(editReq(map[string]any{"slug": "/a", "description": ""}))
	if err != nil || name != nil || desc == nil || *desc != "" {
		t.Fatalf("clear description: %v %v %v", err, name, desc)
	}

	for label, args := range map[string]map[string]any{
		"nothing to change": {"slug": "/a"},
		"missing slug":      {"description": "x"},
		"empty name":        {"slug": "/a", "name": ""},
	} {
		if _, _, _, err := parseMCPEditNamespaceRequest(editReq(args)); err == nil {
			t.Fatalf("%s: expected error", label)
		}
	}
}
