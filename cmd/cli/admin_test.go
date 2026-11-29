package main

import (
	"context"
	"testing"
)

func TestAdminPurgeHealthProbesFlags(t *testing.T) {
	c := adminPurgeHealthProbesCommand()
	have := map[string]bool{}
	for _, f := range c.Flags {
		for _, n := range f.Names() {
			have[n] = true
		}
	}
	for _, n := range []string{"namespace", "backup", "dry-run", "apply"} {
		if !have[n] {
			t.Errorf("flag --%s not registered", n)
		}
	}
}

func TestAdminExpireFactsFlags(t *testing.T) {
	c := adminExpireFactsCommand()
	have := map[string]bool{}
	for _, f := range c.Flags {
		for _, n := range f.Names() {
			have[n] = true
		}
	}
	for _, n := range []string{"namespace", "match", "dry-run", "apply"} {
		if !have[n] {
			t.Errorf("flag --%s not registered", n)
		}
	}
}

func TestAdminExpireFactsRequiresNamespace(t *testing.T) {
	c := adminExpireFactsCommand()
	if err := c.Run(context.Background(), []string{"expire-facts"}); err == nil {
		t.Fatal("expected error without --namespace")
	}
}

func TestResolveDryRun(t *testing.T) {
	cases := []struct{ dry, apply, want bool }{
		{true, false, true},
		{true, true, false},
		{false, false, false},
		{false, true, false},
	}
	for _, c := range cases {
		if got := resolveDryRun(c.dry, c.apply); got != c.want {
			t.Errorf("resolveDryRun(%v,%v)=%v want %v", c.dry, c.apply, got, c.want)
		}
	}
}
