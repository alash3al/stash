package main

import (
	"strings"

	"github.com/alash3al/stash/internal/brain"
)

// marshalRecallResponse selects JSON shape for CLI and MCP recall entry points.
// Default is the legacy bare array; v2 object is opt-in.
func marshalRecallResponse(resp brain.RecallResponse, responseFormat string, cliV2 bool) ([]byte, error) {
	v2 := cliV2 || strings.EqualFold(responseFormat, "v2")
	return brain.MarshalRecallJSON(resp, v2)
}
