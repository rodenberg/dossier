// Package failures defines errors the frontend reacts to by cause. A Failure
// serialises its kind in the error message so the frontend can read it from a
// rejected binding call.
package failures

import (
	"encoding/json"
	"errors"
)

// Kind identifies the cause of a failure.
type Kind string

// Failure kinds the frontend knows. Each one maps to a specific recovery
// action in the interface.
const (
	KindNotFound     Kind = "NOT_FOUND"
	KindInvalidInput Kind = "INVALID_INPUT"
	KindConflict     Kind = "CONFLICT"
	// KindNotSupported is something Dossier cannot do.
	KindNotSupported Kind = "NOT_SUPPORTED"
	// KindCancelled is work the user stopped.
	KindCancelled Kind = "CANCELLED"

	// KindNoDossier tells no dossier folder is open.
	KindNoDossier Kind = "NO_DOSSIER"
	// KindRootOffline tells the dossier folder is not reachable, such as a
	// missing Dropbox mount.
	KindRootOffline Kind = "ROOT_OFFLINE"
	// KindReadOnly tells the dossier is open read-only.
	KindReadOnly Kind = "READ_ONLY"
	// KindStaleSession tells the request was made for a dossier that is no
	// longer the open one.
	KindStaleSession Kind = "STALE_SESSION"
	// KindNameTaken tells another item already has the name, after case and
	// Unicode comparison.
	KindNameTaken Kind = "NAME_TAKEN"
	// KindNameInvalid tells a name cannot be used for a file or folder.
	KindNameInvalid Kind = "NAME_INVALID"
	// KindSourceChanged tells a file changed on disk since it was read.
	KindSourceChanged Kind = "SOURCE_CHANGED"
	// KindTargetProtected tells the path is hidden, internal or outside the
	// dossier.
	KindTargetProtected Kind = "TARGET_PROTECTED"
	// KindPlanExpired tells a previewed operation no longer matches the disk.
	KindPlanExpired Kind = "PLAN_EXPIRED"
	// KindRevisionConflict tells a record changed since it was loaded.
	KindRevisionConflict Kind = "REVISION_CONFLICT"
	// KindUnavailable tells a file cannot be read now: a cloud placeholder,
	// a permission problem or a file still being written.
	KindUnavailable Kind = "UNAVAILABLE"
	// KindForeignDatabase tells a database file belongs to another tool.
	KindForeignDatabase Kind = "FOREIGN_DATABASE"
	// KindPublicationPaused tells the dossier database in the folder cannot
	// be updated until a conflict is resolved.
	KindPublicationPaused Kind = "PUBLICATION_PAUSED"
	// KindInUse tells a record is still referenced and cannot be deleted.
	KindInUse Kind = "IN_USE"
)

// Failure is an error with a kind and a message meant for the user.
type Failure struct {
	Kind    Kind   `json:"kind"`
	Message string `json:"message"`
	cause   error
}

// New returns a failure without an underlying cause.
func New(kind Kind, message string) *Failure {
	return &Failure{Kind: kind, Message: message}
}

// Wrap returns a failure that keeps its cause for logs and errors.Is.
func Wrap(kind Kind, message string, cause error) *Failure {
	return &Failure{Kind: kind, Message: message, cause: cause}
}

// Error returns the failure as JSON, which the frontend parses.
func (failure *Failure) Error() string {
	encoded, err := json.Marshal(failure)
	if err != nil {
		return failure.Message
	}
	return string(encoded)
}

// Unwrap returns the underlying cause.
func (failure *Failure) Unwrap() error {
	return failure.cause
}

// Is reports whether err is a failure of the given kind.
func Is(err error, kind Kind) bool {
	var failure *Failure
	return errors.As(err, &failure) && failure.Kind == kind
}

// KindOf returns the kind of a failure, or an empty kind for another error.
func KindOf(err error) Kind {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Kind
	}
	return ""
}

// MessageOf returns the message meant for the user: the failure message, or
// the error text.
func MessageOf(err error) string {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Message
	}
	if err == nil {
		return ""
	}
	return err.Error()
}
