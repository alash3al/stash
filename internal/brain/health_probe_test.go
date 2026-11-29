package brain

import "testing"

func TestHealthProbeContent(t *testing.T) {
	cases := []struct {
		content string
		want    bool
	}{
		{
			"MotionOS memory spine canary mc-canary-1-abc. Ephemeral health probe — safe to forget.",
			true,
		},
		{
			"2026-09-04 Stash health probe: steward write round-trip. Safe to forget.",
			true,
		},
		{
			"On 2026-09-04, a Stash health probe verified the steward write round-trip, confirming it is safe to forget.",
			true,
		},
		{"real decision about pricing", false},
		{"mc-canary-episode-unique-/test/foo", false},
		{"Something safe to forget about lunch", false},
	}
	for _, tc := range cases {
		if got := HealthProbeContent(tc.content); got != tc.want {
			t.Errorf("HealthProbeContent(%q) = %v, want %v", tc.content, got, tc.want)
		}
	}
}