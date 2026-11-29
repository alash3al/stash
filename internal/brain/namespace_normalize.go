package brain

import (
	"strings"
)

// NormalizeNamespaceKey lowercases the slug and strips hyphens, underscores,
// slashes, and the literal ".com" so hyphen/slash twins collide at create time.
func NormalizeNamespaceKey(slug string) string {
	s := strings.ToLower(slug)
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "/", "")
	s = strings.ReplaceAll(s, ".com", "")
	return s
}
