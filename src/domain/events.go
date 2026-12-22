package domain

// Event names, forwarded to the window under the same name.
const (
	EventWorkspaceChanged   = "workspace:changed"
	EventTreeChanged        = "tree:changed"
	EventCatalogChanged     = "catalog:changed"
	EventReviewCountChanged = "review:count-changed"
	EventScanProgress       = "scan:progress"
	EventPublicationChanged = "publication:changed"
	EventSettingsChanged    = "settings:changed"
	EventFilesDropped       = "files:dropped"
	EventNotice             = "activity:notice"
	EventNavigate           = "app:navigate"
	EventInboxChanged       = "inbox:changed"
	EventTodosChanged       = "todos:changed"
)

// WorkspaceChangedEvent tells another dossier is open, or none: every view
// of the previous one is invalid.
type WorkspaceChangedEvent struct {
	WorkspaceID string `json:"workspaceId"`
	Sequence    uint64 `json:"sequence"`
	Open        bool   `json:"open"`
}

// TreeChangedEvent names the folders whose children changed and the files
// whose content changed, by dossier path. All tells everything may have
// changed, as after a rule change.
type TreeChangedEvent struct {
	Folders []string `json:"folders"`
	Files   []string `json:"files"`
	All     bool     `json:"all"`
}

// CatalogChangedEvent tells entities, tags or projects changed, so chips,
// aliases and filters are refreshed.
type CatalogChangedEvent struct {
	// Kind is "entities", "tags" or "projects".
	Kind string `json:"kind"`
}

// ReviewCountChangedEvent carries the number of files waiting for review.
type ReviewCountChangedEvent struct {
	Count int `json:"count"`
}

// ScanProgressEvent tells the state of the index changed; the window reads
// the details from the indexing service.
type ScanProgressEvent struct {
	State   string `json:"state"`
	Scanned int    `json:"scanned"`
}

// PublicationChangedEvent tells the state of the dossier database in the
// folder changed: current, pending or paused.
type PublicationChangedEvent struct {
	State   string `json:"state"`
	Message string `json:"message"`
}

// SettingsChangedEvent tells settings of a section changed.
type SettingsChangedEvent struct {
	Section string `json:"section"`
}

// FilesDroppedEvent carries files dropped from the Finder and the folder of
// the tree they were dropped on.
type FilesDroppedEvent struct {
	Folder string   `json:"folder"`
	Paths  []string `json:"paths"`
}

// NoticeEvent is a message from background work, such as a filed transcript,
// with what the user can do about it.
type NoticeEvent struct {
	Message string `json:"message"`
	// Tone is information, success, warning or error.
	Tone string `json:"tone"`
	// OperationID offers Undo when set.
	OperationID string `json:"operationId"`
	// Path offers Reveal when set.
	Path string `json:"path"`
}

// NavigateEvent asks the window to show a screen or a dossier path.
type NavigateEvent struct {
	Screen string `json:"screen"`
	Target string `json:"target"`
}

// InboxChangedEvent tells the inbox, its history or its rules changed.
type InboxChangedEvent struct{}

// TodosChangedEvent tells the todo list changed; New counts the items not
// shown yet.
type TodosChangedEvent struct {
	New int `json:"new"`
}
