package brain

// CreateNamespaceResult describes the outcome of create_namespace.
type CreateNamespaceResult struct {
	ID      int64  `json:"id"`
	Slug    string `json:"slug"`
	Created bool   `json:"created"`
}
