package brain

import (
	"regexp"
	"strings"
)

// staleHostingPatterns matches legacy stack callouts that the 2026-11 Stash sweep
// marked outdated when the wording described a migration pending rather than live infra.
var staleHostingPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\s*Vercel project:[^.]*\.`),
	regexp.MustCompile(`(?i)\s*DNS still on Webflow — cutover to Vercel is pending\.`),
	regexp.MustCompile(`(?i)(?:Runtime is )?leaving Cloudflare Workers/OpenNext/R2 for Cloud Run \+ GCS\.`),
	regexp.MustCompile(`(?i)\s*Sole active GCP workload \(GKE\) per the GTM Stack Reference — kept on GCP for Kubernetes-level orchestration; not migrating to Railway\.`),
}

// ScrubStaleHostingNotes removes stale Cloudflare/R2/Vercel/GKE migration boilerplate
// from a namespace description. It does not strip live hosting facts (e.g. a site
// that still runs on Cloudflare Workers).
func ScrubStaleHostingNotes(description string) string {
	out := description
	for _, re := range staleHostingPatterns {
		out = re.ReplaceAllString(out, "")
	}
	out = strings.TrimSpace(out)
	for strings.Contains(out, "  ") {
		out = strings.ReplaceAll(out, "  ", " ")
	}
	out = strings.TrimRight(out, " \t;,:")
	if out != "" && !strings.HasSuffix(out, ".") {
		out += "."
	}
	return out
}
