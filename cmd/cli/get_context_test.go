package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/models"
	"github.com/mark3labs/mcp-go/mcp"
)

type stubContextReader struct {
	ctx *models.Context
	err error
	got string
}

func (s *stubContextReader) GetContext(_ context.Context, namespaceSlug string) (*models.Context, error) {
	s.got = namespaceSlug
	return s.ctx, s.err
}

func TestGetContextMCPHandler_includeExpired(t *testing.T) {
	now := time.Now().UTC()
	expiredCtx := &models.Context{
		Focus:     "was working on auth",
		ExpiresAt: now.Add(-1 * time.Hour),
	}
	activeCtx := &models.Context{
		Focus:     "active sprint work",
		ExpiresAt: now.Add(1 * time.Hour),
	}

	callTool := func(t *testing.T, reader mcpContextReader, args map[string]any) (string, error) {
		t.Helper()
		srv := newMCPServerWithContextReader(nil, reader)
		tool := srv.GetTool("get_context")
		if tool == nil {
			t.Fatal("get_context tool not registered")
		}
		prop, ok := tool.Tool.InputSchema.Properties["include_expired"].(map[string]any)
		if !ok {
			t.Fatalf("include_expired schema property missing or unexpected type: %T", tool.Tool.InputSchema.Properties["include_expired"])
		}
		if def, _ := prop["default"].(bool); def {
			t.Fatalf("include_expired schema default = %v, want false", prop["default"])
		}

		req := mcp.CallToolRequest{}
		req.Params.Name = "get_context"
		req.Params.Arguments = args
		res, err := tool.Handler(context.Background(), req)
		if err != nil {
			return "", err
		}
		if len(res.Content) != 1 {
			t.Fatalf("unexpected content len: %d", len(res.Content))
		}
		tc, ok := res.Content[0].(mcp.TextContent)
		if !ok {
			t.Fatalf("unexpected content type: %T", res.Content[0])
		}
		return tc.Text, nil
	}

	t.Run("expired context hidden when include_expired omitted", func(t *testing.T) {
		reader := &stubContextReader{ctx: expiredCtx}
		body, err := callTool(t, reader, map[string]any{"namespace": "/projects/alpha"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reader.got != "/projects/alpha" {
			t.Fatalf("namespace passed = %q, want /projects/alpha", reader.got)
		}
		if body != `{"focus":""}` {
			t.Fatalf("body = %s, want {\"focus\":\"\"}", body)
		}
	})

	t.Run("expired context hidden when include_expired false", func(t *testing.T) {
		reader := &stubContextReader{ctx: expiredCtx}
		body, err := callTool(t, reader, map[string]any{
			"namespace":       "/projects/alpha",
			"include_expired": false,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if body != `{"focus":""}` {
			t.Fatalf("body = %s, want {\"focus\":\"\"}", body)
		}
	})

	t.Run("expired context returned when include_expired true", func(t *testing.T) {
		reader := &stubContextReader{ctx: expiredCtx}
		body, err := callTool(t, reader, map[string]any{
			"namespace":       "/projects/alpha",
			"include_expired": true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatal(err)
		}
		if payload["focus"] != "was working on auth" {
			t.Fatalf("focus = %v, want %q", payload["focus"], "was working on auth")
		}
		if payload["expired"] != true {
			t.Fatalf("expired = %v, want true", payload["expired"])
		}
		if payload["expires_at"] == nil {
			t.Fatal("missing expires_at")
		}
	})

	t.Run("active context returned by default", func(t *testing.T) {
		reader := &stubContextReader{ctx: activeCtx}
		body, err := callTool(t, reader, map[string]any{"namespace": "/projects/alpha"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatal(err)
		}
		if payload["focus"] != "active sprint work" {
			t.Fatalf("focus = %v", payload["focus"])
		}
		if payload["expired"] != false {
			t.Fatalf("expired = %v, want false", payload["expired"])
		}
	})

	t.Run("nil context returns empty focus", func(t *testing.T) {
		reader := &stubContextReader{ctx: nil}
		body, err := callTool(t, reader, map[string]any{"namespace": "/projects/alpha"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if body != `{"focus":""}` {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("missing namespace errors", func(t *testing.T) {
		reader := &stubContextReader{ctx: activeCtx}
		if _, err := callTool(t, reader, map[string]any{}); err == nil {
			t.Fatal("expected error for missing namespace")
		}
	})

	t.Run("reader error propagates", func(t *testing.T) {
		wantErr := errors.New("boom")
		reader := &stubContextReader{err: wantErr}
		if _, err := callTool(t, reader, map[string]any{"namespace": "/projects/alpha"}); !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
	})
}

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
