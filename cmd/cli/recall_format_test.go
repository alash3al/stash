package main

import (
	"encoding/json"
	"testing"

	"github.com/alash3al/stash/internal/brain"
)

func TestMarshalRecallResponseEntryPointWiring(t *testing.T) {
	resp := brain.RecallResponse{
		Results:             []brain.RecallResult{{ID: 1}},
		DuplicatesCollapsed: 1,
		BelowThreshold:      true,
	}
	for _, tc := range []struct {
		name   string
		format string
		cliV2  bool
		array  bool
	}{
		{"mcp default empty", "", false, true},
		{"mcp legacy", "legacy", false, true},
		{"mcp v2", "v2", false, false},
		{"cli default", "", false, true},
		{"cli v2 flag", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := marshalRecallResponse(resp, tc.format, tc.cliV2)
			if err != nil {
				t.Fatal(err)
			}
			var raw json.RawMessage = b
			var probe map[string]json.RawMessage
			isObject := json.Unmarshal(raw, &probe) == nil
			if tc.array && isObject {
				t.Fatalf("expected bare array from entry point, got object %s", b)
			}
			if !tc.array && !isObject {
				t.Fatalf("expected v2 object from entry point, got %s", b)
			}
		})
	}
}