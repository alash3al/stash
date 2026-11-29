package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/models"
)

func TestMarshalGetContextResult_mcpShape(t *testing.T) {
	now := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	expires := now.Add(-time.Hour)
	c := &models.Context{Focus: "was working on auth", ExpiresAt: expires}

	defaultBody, err := marshalGetContextResult(c, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if defaultBody != `{"focus":""}` {
		t.Fatalf("default body = %s", defaultBody)
	}

	includedBody, err := marshalGetContextResult(c, true, now)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(includedBody), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["focus"] != "was working on auth" {
		t.Fatalf("focus = %v", payload["focus"])
	}
	if payload["expired"] != true {
		t.Fatalf("expired = %v", payload["expired"])
	}
	if payload["expires_at"] == nil {
		t.Fatal("missing expires_at")
	}
}

func TestMarshalGetContextResult_noContext(t *testing.T) {
	body, err := marshalGetContextResult(nil, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if body != `{"focus":""}` {
		t.Fatalf("body = %s", body)
	}
}