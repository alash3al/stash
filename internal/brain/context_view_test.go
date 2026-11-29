package brain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/alash3al/stash/internal/brain"
	"github.com/alash3al/stash/internal/models"
)

func TestBuildContextView_nilContext(t *testing.T) {
	view := brain.BuildContextView(nil, false, time.Now())
	if view.Focus != "" || view.ExpiresAt != nil || view.Expired != nil {
		t.Fatalf("unexpected view: %+v", view)
	}
}

func TestBuildContextView_liveContext(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	c := &models.Context{Focus: "in progress", ExpiresAt: expires}

	view := brain.BuildContextView(c, false, now)
	if view.Focus != "in progress" {
		t.Fatalf("focus = %q", view.Focus)
	}
	if view.ExpiresAt == nil || !view.ExpiresAt.Equal(expires.UTC()) {
		t.Fatalf("expires_at = %v", view.ExpiresAt)
	}
	if view.Expired == nil || *view.Expired {
		t.Fatalf("expired = %v, want false", view.Expired)
	}
}

func TestBuildContextView_expiredHiddenByDefault(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	c := &models.Context{
		Focus:     "stale focus",
		ExpiresAt: now.Add(-time.Minute),
	}

	view := brain.BuildContextView(c, false, now)
	if view.Focus != "" {
		t.Fatalf("focus = %q, want hidden empty", view.Focus)
	}
	if view.ExpiresAt != nil || view.Expired != nil {
		t.Fatalf("staleness fields should be omitted when hidden: %+v", view)
	}

	b, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"focus":""}` {
		t.Fatalf("json = %s", b)
	}
}

func TestBuildContextView_expiredIncludedWhenAsked(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	expires := now.Add(-2 * time.Hour)
	c := &models.Context{Focus: "old task", ExpiresAt: expires}

	view := brain.BuildContextView(c, true, now)
	if view.Focus != "old task" {
		t.Fatalf("focus = %q", view.Focus)
	}
	if view.Expired == nil || !*view.Expired {
		t.Fatalf("expired = %v, want true", view.Expired)
	}

	var raw map[string]any
	b, _ := json.Marshal(view)
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["expired"] != true {
		t.Fatalf("expired in json = %v", raw["expired"])
	}
	if raw["expires_at"] == nil {
		t.Fatal("expected expires_at in json")
	}
}
