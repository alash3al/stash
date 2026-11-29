package brain

import (
	"strings"
	"testing"
)

func TestScrubStaleHostingNotes(t *testing.T) {
	in := `T-IV DevCo site: t4devco.com. Vercel project: prj_x. DNS still on Webflow — cutover to Vercel is pending. Stack: Next.js 16 / Sanity.`
	want := `T-IV DevCo site: t4devco.com. Stack: Next.js 16 / Sanity.`
	if got := ScrubStaleHostingNotes(in); got != want {
		t.Fatalf("got %q want %q", got, want)
	}

	gallery := `Tolowa Gallery storefront. Runtime is leaving Cloudflare Workers/OpenNext/R2 for Cloud Run + GCS. WIP, not a live shop.`
	got := ScrubStaleHostingNotes(gallery)
	if got != "Tolowa Gallery storefront. WIP, not a live shop." || strings.Contains(strings.ToLower(got), "cloudflare") || strings.Contains(got, "Runtime is") {
		t.Fatalf("expected gallery scrub without Cloudflare migration note or dangling fragment, got %q", got)
	}

	cloudRun := `App live on Cloud Run; leaving Cloudflare Workers/OpenNext/R2 for Cloud Run + GCS.`
	if got := ScrubStaleHostingNotes(cloudRun); got != "App live on Cloud Run." {
		t.Fatalf("semicolon after stripped clause must not become ';.', got %q", got)
	}

	gke := `Spokane stack notes. Sole active GCP workload (GKE) per the GTM Stack Reference — kept on GCP for Kubernetes-level orchestration; not migrating to Railway. Live site on Cloud Run.`
	if got := ScrubStaleHostingNotes(gke); got != "Spokane stack notes. Live site on Cloud Run." {
		t.Fatalf("GKE stale boilerplate must be removed, got %q", got)
	}
}
