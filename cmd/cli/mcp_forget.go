package main

import (
	"strings"

	"github.com/alash3al/stash/internal/brain"
	"github.com/mark3labs/mcp-go/mcp"
)

func parseMCPForgetRequest(request mcp.CallToolRequest) ([]string, brain.ForgetInput, error) {
	about := request.GetString("about", "")
	nsRaw := request.GetString("namespaces", "/")
	targetType := brain.ForgetTarget(request.GetString("type", ""))
	id := int64(request.GetInt("id", 0))

	ids, err := brain.ParseForgetIDs(request.GetString("ids", ""))
	if err != nil {
		return nil, brain.ForgetInput{}, err
	}

	var namespaces []string
	for _, ns := range strings.Split(nsRaw, ",") {
		if ns = strings.TrimSpace(ns); ns != "" {
			namespaces = append(namespaces, ns)
		}
	}

	return namespaces, brain.ForgetInput{
		About:      about,
		TargetType: targetType,
		ID:         id,
		IDs:        ids,
	}, nil
}
