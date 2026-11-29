package main

// CLI usage for destructive namespace operations. Wording must not imply the tool
// runs pg_dump; operators take backups before --apply (see GLM review SHOP-258).
const (
	namespaceMergeUsage       = "Merge <src> into <dst> (no memory deletion; run pg_dump yourself before applying)"
	namespaceApplyDedupeUsage = "Apply a merge manifest JSON (dry-run default; run pg_dump yourself before --apply)"
)
