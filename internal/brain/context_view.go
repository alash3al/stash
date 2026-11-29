package brain

import (
	"time"

	"github.com/alash3al/stash/internal/models"
)

// ContextView is the client-facing working-context payload (MCP get_context).
type ContextView struct {
	Focus     string     `json:"focus"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Expired   *bool      `json:"expired,omitempty"`
}

// ContextIsExpired reports whether a working context's TTL has elapsed at now.
func ContextIsExpired(c *models.Context, now time.Time) bool {
	if c == nil {
		return false
	}
	return !c.ExpiresAt.After(now)
}

// BuildContextView shapes stored context for clients. When includeExpired is false,
// expired contexts are omitted (empty focus, no staleness fields) so agents are not
// misled by stale focus text.
func BuildContextView(c *models.Context, includeExpired bool, now time.Time) ContextView {
	if c == nil {
		return ContextView{Focus: ""}
	}
	expired := ContextIsExpired(c, now)
	if expired && !includeExpired {
		return ContextView{Focus: ""}
	}
	exp := expired
	expiresAt := c.ExpiresAt.UTC()
	return ContextView{
		Focus:     c.Focus,
		ExpiresAt: &expiresAt,
		Expired:   &exp,
	}
}
