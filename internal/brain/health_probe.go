package brain

import "strings"

const (
	// HealthProbeNamespacePrefix is where memory-core and Stash write canaries.
	HealthProbeNamespacePrefix = "/system/healthcheck"
)

// HealthProbeContent reports whether content matches documented health-check probe
// templates (memory-core beacon and legacy steward round-trip probes).
// Intentionally narrow: unrelated "safe to forget" text must not match.
func HealthProbeContent(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "ephemeral health probe") && strings.Contains(lower, "safe to forget") {
		return true
	}
	if strings.Contains(lower, "stash health probe") &&
		strings.Contains(lower, "steward write") &&
		strings.Contains(lower, "safe to forget") {
		return true
	}
	if strings.Contains(content, "MotionOS memory spine canary mc-canary-") {
		return true
	}
	return false
}