package main

import (
	"strings"
	"testing"
)

func TestNamespaceDestructiveUsageDoesNotImplyAutomaticBackup(t *testing.T) {
	for name, usage := range map[string]string{
		"merge":        namespaceMergeUsage,
		"apply-dedupe": namespaceApplyDedupeUsage,
	} {
		if strings.Contains(usage, "(pg_dump first)") {
			t.Errorf("%s usage implies automatic pg_dump: %q", name, usage)
		}
		if !strings.Contains(usage, "run pg_dump yourself") {
			t.Errorf("%s usage should tell the operator to run pg_dump: %q", name, usage)
		}
	}
}
