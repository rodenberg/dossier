// Package session holds the dossier that is open: its folder, its catalog,
// its visibility rules and its mapped paths. Every feature reads the current
// session through the holder, and a request made for a previous dossier is
// refused once another one is open.
package session

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/visibility"
)

// Mode tells what the session may do to the dossier folder.
type Mode string

// Session modes.
const (
	// ModeReadOnly browses and searches; nothing is written to the folder.
	ModeReadOnly Mode = "readOnly"
	// ModeReadWrite is a dossier this device set up and writes to.
	ModeReadWrite Mode = "readWrite"
)

// Paths are the folders with a role, relative to the dossier root.
type Paths struct {
	// Projects holds the project folders as direct children.
	Projects string `json:"projects"`
	// Inbox is the intake folder; unresolved files go to its "unknown".
	Inbox string `json:"inbox"`
	// Meetings is the central meetings folder, empty when it is off.
	Meetings string `json:"meetings"`
}

// UnknownFolder is the folder of the inbox that holds files waiting for a
// decision.
const UnknownFolder = "unknown"

// Unknown returns the relative path of the review folder.
func (paths Paths) Unknown() string {
	if paths.Inbox == "" {
		return ""
	}
	return pathkeys.Join(paths.Inbox, UnknownFolder)
}

// Session is one open dossier.
type Session struct {
	// Sequence grows with every dossier opened; a stale request shows an
	// older one.
	Sequence uint64
	// WorkspaceID identifies the dossier across renames and moves.
	WorkspaceID string
	// Root is the absolute path of the dossier folder.
	Root string
	// Mode tells whether the folder may be written.
	Mode Mode
	// ReadOnlyReason explains a read-only session to the user.
	ReadOnlyReason string
	// Catalog is the catalog of the dossier, kept on this Mac.
	Catalog *sql.DB
	// Index is the content index in the dossier folder, rebuildable from the
	// files.
	Index *sql.DB
	// Local holds the derived and device-local tables of the dossier.
	Local *sql.DB
	// Settings are the shared settings stored in the catalog.
	Settings *preferences.CatalogStore
	// DatabaseName is the basename of the content index in the dossier folder.
	DatabaseName string
	// CaseSensitive follows the volume of the dossier.
	CaseSensitive bool
	// Files locates the device-local files of the dossier.
	Files applicationpaths.WorkspacePaths

	mutex       sync.RWMutex
	rules       *visibility.Rules
	paths       Paths
	idempotency map[string]any
	order       []string
	// inFlight holds the keys whose mutation is running, each with the
	// channel closed when it ends.
	inFlight map[string]chan struct{}
}

// Rules returns the visibility rules in force.
func (session *Session) Rules() *visibility.Rules {
	session.mutex.RLock()
	defer session.mutex.RUnlock()
	return session.rules
}

// Paths returns the mapped folders.
func (session *Session) Paths() Paths {
	session.mutex.RLock()
	defer session.mutex.RUnlock()
	return session.paths
}

// Configure replaces the rules and the mapped folders.
func (session *Session) Configure(rules *visibility.Rules, paths Paths) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	session.rules, session.paths = rules, paths
}

// Key returns the comparison key of a relative path on this volume.
func (session *Session) Key(relativePath string) string {
	return pathkeys.Key(relativePath, session.CaseSensitive)
}

// Writable reports whether the session may change the dossier folder.
func (session *Session) Writable() bool {
	return session.Mode == ModeReadWrite
}

// RequireWritable fails with READ_ONLY on a read-only session.
func (session *Session) RequireWritable() error {
	if session.Writable() {
		return nil
	}
	message := "This dossier is open read-only."
	if session.ReadOnlyReason != "" {
		message = session.ReadOnlyReason
	}
	return failures.New(failures.KindReadOnly, message)
}

// Online fails with ROOT_OFFLINE when the dossier folder is not reachable,
// such as a Dropbox folder that is not mounted.
func (session *Session) Online() error {
	information, err := os.Stat(session.Root)
	if err != nil || !information.IsDir() {
		return failures.New(failures.KindRootOffline, "The dossier folder is not available right now.")
	}
	return nil
}

// Absolute turns a relative dossier path into an absolute one. It refuses
// traversal out of the root; it does not touch the disk.
func (session *Session) Absolute(relativePath string) (string, error) {
	if pathkeys.Escapes(relativePath) {
		return "", failures.New(failures.KindTargetProtected, "This path is outside the dossier.")
	}
	normalized := pathkeys.Normalize(relativePath)
	if normalized == "" {
		return session.Root, nil
	}
	return filepath.Join(session.Root, filepath.FromSlash(normalized)), nil
}

// Locate resolves a relative path on disk and checks every element on the
// way: no symbolic link, no special file, nothing outside the root. It
// returns the absolute path and what is there now.
func (session *Session) Locate(relativePath string) (string, fs.FileInfo, error) {
	absolute, err := session.Absolute(relativePath)
	if err != nil {
		return "", nil, err
	}
	current := session.Root
	normalized := pathkeys.Normalize(relativePath)
	var information fs.FileInfo
	if normalized == "" {
		information, err = os.Lstat(current)
		if err != nil {
			return "", nil, failures.New(failures.KindRootOffline, "The dossier folder is not available right now.")
		}
		return absolute, information, nil
	}
	elements := strings.Split(normalized, "/")
	for index, element := range elements {
		current = filepath.Join(current, element)
		information, err = os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return absolute, nil, failures.Wrap(failures.KindNotFound, "This item is no longer in the dossier.", err)
			}
			return absolute, nil, failures.Wrap(failures.KindUnavailable, "This item cannot be read right now.", err)
		}
		if !visibility.AllowedMode(information.Mode()) {
			return absolute, nil, failures.New(failures.KindTargetProtected, "Links and special files are not opened.")
		}
		if index < len(elements)-1 && !information.IsDir() {
			return absolute, nil, failures.New(failures.KindNotFound, "This item is no longer in the dossier.")
		}
	}
	return absolute, information, nil
}

// Relative returns the dossier path of an absolute path inside the root.
func (session *Session) Relative(absolutePath string) (string, bool) {
	relative, err := filepath.Rel(session.Root, absolutePath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	if relative == "." {
		return "", true
	}
	return pathkeys.Normalize(filepath.ToSlash(relative)), true
}

const idempotencyCapacity = 256

// Once runs a mutation once per idempotency key: a repeated request with
// the same key gets the first result instead of running again. A repeat that
// arrives while the first is still running waits for it. A failure is not
// kept: the next request with the key runs again.
func Once[Result any](session *Session, key string, run func() (Result, error)) (Result, error) {
	if key == "" {
		return run()
	}
	finished := make(chan struct{})
	for {
		session.mutex.Lock()
		if stored, found := session.idempotency[key]; found {
			session.mutex.Unlock()
			if result, sameType := stored.(Result); sameType {
				return result, nil
			}
			var zero Result
			return zero, failures.New(failures.KindConflict, "This request was already used for something else.")
		}
		running, busy := session.inFlight[key]
		if !busy {
			if session.inFlight == nil {
				session.inFlight = map[string]chan struct{}{}
			}
			session.inFlight[key] = finished
			session.mutex.Unlock()
			break
		}
		session.mutex.Unlock()
		<-running
	}
	// Released on every way out, a panic included, so a waiting repeat is
	// never left behind.
	defer func() {
		session.mutex.Lock()
		delete(session.inFlight, key)
		session.mutex.Unlock()
		close(finished)
	}()

	result, err := run()
	if err != nil {
		return result, err
	}
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.idempotency == nil {
		session.idempotency = map[string]any{}
	}
	session.idempotency[key] = result
	session.order = append(session.order, key)
	if len(session.order) > idempotencyCapacity {
		delete(session.idempotency, session.order[0])
		session.order = session.order[1:]
	}
	return result, nil
}

// Holder gives the features the dossier that is open now.
type Holder struct {
	mutex    sync.RWMutex
	current  *Session
	sequence uint64
}

// NewHolder returns a holder with no dossier open.
func NewHolder() *Holder {
	return &Holder{}
}

// Current returns the open dossier, or NO_DOSSIER.
func (holder *Holder) Current() (*Session, error) {
	holder.mutex.RLock()
	defer holder.mutex.RUnlock()
	if holder.current == nil {
		return nil, failures.New(failures.KindNoDossier, "Choose a dossier folder first.")
	}
	return holder.current, nil
}

// Peek returns the open dossier or nil.
func (holder *Holder) Peek() *Session {
	holder.mutex.RLock()
	defer holder.mutex.RUnlock()
	return holder.current
}

// For returns the open dossier when it is the one a request was made for,
// and STALE_SESSION otherwise.
func (holder *Holder) For(workspaceID string) (*Session, error) {
	current, err := holder.Current()
	if err != nil {
		return nil, err
	}
	if workspaceID != "" && workspaceID != current.WorkspaceID {
		return nil, failures.New(failures.KindStaleSession, "This dossier is no longer the one that is open.")
	}
	return current, nil
}

// Writable returns the open dossier for a mutation: the right dossier,
// writable and reachable.
func (holder *Holder) Writable(workspaceID string) (*Session, error) {
	current, err := holder.For(workspaceID)
	if err != nil {
		return nil, err
	}
	if err := current.RequireWritable(); err != nil {
		return nil, err
	}
	if err := current.Online(); err != nil {
		return nil, err
	}
	return current, nil
}

// Swap makes next the open dossier and returns the previous one, which the
// caller closes. The new session gets the next sequence number.
func (holder *Holder) Swap(next *Session) *Session {
	holder.mutex.Lock()
	defer holder.mutex.Unlock()
	previous := holder.current
	if next != nil {
		holder.sequence++
		next.Sequence = holder.sequence
	}
	holder.current = next
	return previous
}

// Close closes the databases of a session.
func (session *Session) Close() {
	if session == nil {
		return
	}
	if session.Catalog != nil {
		_ = session.Catalog.Close()
	}
	if session.Index != nil {
		_ = session.Index.Close()
	}
	if session.Local != nil {
		_ = session.Local.Close()
	}
}
