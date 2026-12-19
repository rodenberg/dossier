package domain

// Mutation is carried by every request that changes the dossier. The
// workspace identifier rejects a request made for a dossier that is no
// longer open, the expected revision rejects an edit of a record that
// changed since it was loaded, and the idempotency key makes a repeated
// request return the first result instead of running twice.
type Mutation struct {
	WorkspaceID      string `json:"workspaceId"`
	ExpectedRevision int    `json:"expectedRevision"`
	IdempotencyKey   string `json:"idempotencyKey"`
}
