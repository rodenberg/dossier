// Package workspace opens dossiers: it inspects a folder without writing,
// sets it up after review, switches between dossiers and backs up the catalog.
package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Device preference keys.
const (
	deviceIDKey     = "device.id"
	lastRootKey     = "roots.last"
	recentRootsKey  = "roots.recent"
	rootPathKey     = "root.path"
	baseDigestKey   = "publication.baseDigest"
	baseGenerationK = "publication.baseGeneration"
	dirtyKey        = "publication.dirty"
)

const (
	maximumRecentRoots  = 8
	readOnlyPrefix      = "readonly-"
	workspaceIDHashSize = 8
)

// Hooks let the application start and stop the background work of the
// other features around a dossier, without this feature importing them.
type Hooks struct {
	// Opened runs after a dossier became the open one. Setup is the
	// reviewed request when the dossier was just set up, nil otherwise.
	Opened func(current *session.Session, setup *SetupRequest)
	// Closing runs before a dossier stops being the open one: watchers
	// are disposed and writes finished or safely paused.
	Closing func(previous *session.Session)
	// RulesChanged runs after the visibility rules or mapped folders of
	// the open dossier changed.
	RulesChanged func(current *session.Session)
}

// Service is bound to the frontend as Workspace.
type Service struct {
	paths     applicationpaths.Paths
	device    *preferences.DeviceStore
	holder    *session.Holder
	publisher eventbus.Publisher
	home      string
	hooks     Hooks

	// switching serialises opening, closing and publishing.
	switching sync.Mutex

	publicationMutex sync.Mutex
	publication      Publication
	// backupEvery is the least time between two rolling backups.
	backupEvery  time.Duration
	publishTimer *time.Timer
}

// NewService returns the workspace service.
func NewService(paths applicationpaths.Paths, device *preferences.DeviceStore, holder *session.Holder, publisher eventbus.Publisher, home string) *Service {
	return &Service{paths: paths, device: device, holder: holder, publisher: publisher, home: home,
		publication: Publication{State: PublicationNone}, backupEvery: backupInterval}
}

// SetHooks wires the background work of the other features.
//
//wails:ignore
func (service *Service) SetHooks(hooks Hooks) {
	service.hooks = hooks
}

// RecentRoot is a dossier opened on this device before.
type RecentRoot struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	OpenedAt  time.Time `json:"openedAt"`
	Available bool      `json:"available"`
}

// State describes the open dossier, or the lack of one.
type State struct {
	Open        bool   `json:"open"`
	WorkspaceID string `json:"workspaceId"`
	Sequence    uint64 `json:"sequence"`
	// Root is the absolute folder; Name is its basename.
	Root string `json:"root"`
	Name string `json:"name"`
	// Mode is readOnly or readWrite.
	Mode           string        `json:"mode"`
	ReadOnlyReason string        `json:"readOnlyReason"`
	Paths          session.Paths `json:"paths"`
	DatabaseName   string        `json:"databaseName"`
	Publication    Publication   `json:"publication"`
	// LastRoot is the dossier to offer when none is open, with whether
	// its folder is there now.
	LastRoot          string `json:"lastRoot"`
	LastRootAvailable bool   `json:"lastRootAvailable"`
}

// State returns the open dossier for the window.
func (service *Service) State() State {
	state := State{LastRoot: preferences.Text(service.device, lastRootKey, "")}
	if state.LastRoot != "" {
		information, err := os.Stat(state.LastRoot)
		state.LastRootAvailable = err == nil && information.IsDir()
	}
	current := service.holder.Peek()
	if current == nil {
		return state
	}
	state.Open = true
	state.WorkspaceID, state.Sequence = current.WorkspaceID, current.Sequence
	state.Root, state.Name = current.Root, filepath.Base(current.Root)
	state.Mode, state.ReadOnlyReason = string(current.Mode), current.ReadOnlyReason
	state.Paths, state.DatabaseName = current.Paths(), current.DatabaseName
	state.Publication = service.Publication()
	return state
}

// Recent lists the dossiers opened on this device, latest first.
func (service *Service) Recent() []RecentRoot {
	recents := []RecentRoot{}
	preferences.JSON(service.device, recentRootsKey, &recents)
	for index := range recents {
		information, err := os.Stat(recents[index].Path)
		recents[index].Available = err == nil && information.IsDir()
	}
	return recents
}

func (service *Service) remember(root string) {
	recents := []RecentRoot{{Path: root, Name: filepath.Base(root), OpenedAt: time.Now()}}
	previous := []RecentRoot{}
	preferences.JSON(service.device, recentRootsKey, &previous)
	for _, recent := range previous {
		if recent.Path != root && len(recents) < maximumRecentRoots {
			recents = append(recents, recent)
		}
	}
	_ = preferences.SetJSON(service.device, recentRootsKey, recents)
	_ = service.device.Set(lastRootKey, root)
}

// deviceID identifies this device as a writer; it is created once.
func (service *Service) deviceID() string {
	if identifier := preferences.Text(service.device, deviceIDKey, ""); identifier != "" {
		return identifier
	}
	identifier := domain.NewIdentifier()
	_ = service.device.Set(deviceIDKey, identifier)
	return identifier
}

// identity is what a catalog says about itself.
type identity struct {
	WorkspaceID string
	Generation  int
	WriterID    string
}

// readIdentity copies a database file to a private staging path and reads
// the workspace row from the copy. The original is never opened by SQLite,
// so it gets no journal, lock or timestamp change.
func (service *Service) readIdentity(path string) (identity, error) {
	staging := filepath.Join(service.paths.Root, atomicfile.StagingName()+".db")
	defer os.Remove(staging)
	if err := copyFile(path, staging); err != nil {
		return identity{}, err
	}
	return readIdentityFrom(staging)
}

func readIdentityFrom(path string) (identity, error) {
	connection, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return identity{}, err
	}
	defer connection.Close()
	found := identity{}
	err = connection.QueryRow(`SELECT id, generation, writer_id FROM workspace`).Scan(&found.WorkspaceID, &found.Generation, &found.WriterID)
	return found, err
}

func copyFile(source string, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyError := io.Copy(output, input)
	syncError := output.Sync()
	closeError := output.Close()
	return errors.Join(copyError, syncError, closeError)
}

// SetupRequest is the reviewed setup of a dossier.
type SetupRequest struct {
	Path string `json:"path"`
	// ProjectsPath, InboxPath and MeetingsPath are relative to the root.
	// An empty MeetingsPath leaves the central meetings folder off.
	ProjectsPath string `json:"projectsPath"`
	InboxPath    string `json:"inboxPath"`
	MeetingsPath string `json:"meetingsPath"`
	// DatabaseName is the proposed basename, or a validated alternate.
	DatabaseName string `json:"databaseName"`
	// Projects are the candidate paths left selected in the checklist.
	Projects []string `json:"projects"`
	// Orgs are the org note keys to import as entities.
	Orgs []string `json:"orgs"`
	// Patterns are the reviewed exclusions; nil keeps the defaults.
	Patterns []string `json:"patterns"`
}

// Open opens a folder that is already a dossier: read-write when this
// device is its writer, read-only otherwise. A folder that is not set up
// yet fails with NOT_FOUND so the window shows the setup review.
func (service *Service) Open(path string) (State, error) {
	root, err := resolveRoot(path, service.home)
	if err != nil {
		return State{}, err
	}
	service.switching.Lock()
	defer service.switching.Unlock()

	preview, err := service.inspect(root, nil)
	if err != nil {
		return State{}, err
	}
	if !preview.Available {
		return State{}, failures.New(failures.KindRootOffline, "This folder is not available. Retry, or choose another folder.")
	}
	if !preview.Database.Owned {
		return State{}, failures.New(failures.KindNotFound, "This folder is not set up as a dossier yet.")
	}
	if preview.Database.NewerSchema {
		return service.openReadOnly(root, preview, "This dossier was written by a newer version of Dossier. Update the app to change it.")
	}
	if preview.Database.ForeignWriter && !service.hasCatalog(preview.Database.WorkspaceID) {
		return service.openReadOnly(root, preview, "Another Mac writes to this dossier, so it is open read-only here.")
	}
	if !preview.Writable {
		return service.openReadOnly(root, preview, "This folder is read-only.")
	}
	next, err := service.openOwned(root, preview)
	if err != nil {
		return State{}, err
	}
	service.activate(next, nil)
	return service.State(), nil
}

// OpenReadOnly browses a folder without initializing anything in it: no
// database, sidecar or folder is created, and no file is moved.
func (service *Service) OpenReadOnly(path string) (State, error) {
	root, err := resolveRoot(path, service.home)
	if err != nil {
		return State{}, err
	}
	service.switching.Lock()
	defer service.switching.Unlock()
	preview, err := service.inspect(root, nil)
	if err != nil {
		return State{}, err
	}
	if !preview.Available || !preview.Readable {
		return State{}, failures.New(failures.KindRootOffline, "This folder is not available. Retry, or choose another folder.")
	}
	return service.openReadOnly(root, preview, "This dossier is open read-only. Set it up to create and move files.")
}

// Reopen opens the last dossier at startup. A missing folder is reported
// in the state, never replaced.
func (service *Service) Reopen() State {
	last := preferences.Text(service.device, lastRootKey, "")
	if last == "" || service.holder.Peek() != nil {
		return service.State()
	}
	if _, err := service.Open(last); err != nil {
		slog.Warn("reopening the last dossier", "kind", failures.KindOf(err))
	}
	return service.State()
}

// Close closes the open dossier and returns to the chooser.
func (service *Service) Close() State {
	service.switching.Lock()
	defer service.switching.Unlock()
	service.deactivate()
	_ = service.device.Set(lastRootKey, "")
	return service.State()
}

// Initialize applies the reviewed setup: it creates the dossier database
// and the missing folders, then opens the dossier read-write. The other
// features enroll the selected projects and start the baseline scan from
// the Opened hook. Cancelling before this call leaves the folder unchanged.
func (service *Service) Initialize(request SetupRequest) (State, error) {
	root, err := resolveRoot(request.Path, service.home)
	if err != nil {
		return State{}, err
	}
	service.switching.Lock()
	defer service.switching.Unlock()

	preview, err := service.inspect(root, &request)
	if err != nil {
		return State{}, err
	}
	if !preview.Available {
		return State{}, failures.New(failures.KindRootOffline, "This folder is not available. Retry, or choose another folder.")
	}
	if !preview.Writable {
		return State{}, failures.New(failures.KindReadOnly, "This folder is read-only, so it cannot be set up. Open it read-only instead.")
	}
	if preview.Database.Owned {
		return State{}, failures.New(failures.KindConflict, "This folder is already a dossier. Open it instead.")
	}
	if err := validateRequest(root, preview, &request); err != nil {
		return State{}, err
	}

	workspaceID := domain.NewIdentifier()
	files, err := service.paths.Workspace(workspaceID)
	if err != nil {
		return State{}, err
	}
	next, err := service.newSession(root, workspaceID, files, request.DatabaseName, session.ModeReadWrite, "")
	if err != nil {
		_ = os.RemoveAll(files.Root)
		return State{}, err
	}
	fail := func(cause error) (State, error) {
		next.Close()
		if !preview.Database.ExistingIndex {
			_ = os.Remove(filepath.Join(root, request.DatabaseName))
		}
		_ = os.RemoveAll(files.Root)
		return State{}, cause
	}
	if _, err := next.Catalog.Exec(`INSERT INTO workspace (id, schema_version, generation, created_at, writer_id) VALUES (?, ?, 0, ?, ?)`,
		workspaceID, database.SchemaVersion(database.SchemaCatalog), database.FormatTime(time.Now()), service.deviceID()); err != nil {
		return fail(fmt.Errorf("creating the dossier catalog: %w", err))
	}
	settings := map[string]any{
		session.SettingProjectsPath:   pathkeys.Normalize(request.ProjectsPath),
		session.SettingInboxPath:      pathkeys.Normalize(request.InboxPath),
		session.SettingMeetingsPath:   pathkeys.Normalize(request.MeetingsPath),
		session.SettingIgnorePatterns: preview.Patterns,
		session.SettingPDFMarkdown:    session.DefaultPDFMarkdown,
		session.SettingAutoFile:       session.DefaultAutoFile,
	}
	for key, value := range settings {
		if err := preferences.SetJSON(next.Settings, key, value); err != nil {
			return fail(err)
		}
	}
	next.Reload()

	// Missing infrastructure only: nothing that exists is moved or merged.
	for _, folder := range []string{next.Paths().Projects, next.Paths().Unknown()} {
		if folder == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(folder)), 0o755); err != nil {
			return fail(failures.Wrap(failures.KindUnavailable, "The dossier folders could not be created.", err))
		}
	}
	service.activate(next, &request)
	if _, err := service.publish(next, false); err != nil {
		slog.Warn("backing up the new catalog", "kind", failures.KindOf(err))
	}
	return service.State(), nil
}

// validateRequest checks the reviewed paths and the database name.
func validateRequest(root string, preview Preview, request *SetupRequest) error {
	for label, relative := range map[string]string{"projects": request.ProjectsPath, "inbox": request.InboxPath, "meetings": request.MeetingsPath} {
		if pathkeys.Escapes(relative) {
			return failures.New(failures.KindTargetProtected, "The "+label+" folder must be inside the dossier.")
		}
	}
	if pathkeys.Normalize(request.ProjectsPath) == "" {
		return failures.New(failures.KindInvalidInput, "Choose the folder that holds your projects.")
	}
	if pathkeys.Normalize(request.InboxPath) == "" {
		return failures.New(failures.KindInvalidInput, "Choose an inbox folder.")
	}
	if pathkeys.Within(pathkeys.Normalize(request.ProjectsPath), pathkeys.Normalize(request.InboxPath)) ||
		pathkeys.Within(pathkeys.Normalize(request.InboxPath), pathkeys.Normalize(request.ProjectsPath)) {
		return failures.New(failures.KindInvalidInput, "The inbox and the projects folder cannot contain each other.")
	}
	name := strings.TrimSpace(request.DatabaseName)
	if name == "" {
		name = preview.Database.Name
	}
	if name == "" {
		return failures.New(failures.KindForeignDatabase, "Choose a name for the dossier database: index.db and dossier-index.db are taken.")
	}
	if err := pathkeys.ValidateName(name); err != nil {
		return err
	}
	if !strings.HasSuffix(strings.ToLower(name), ".db") {
		return failures.New(failures.KindNameInvalid, "The dossier database name must end with .db.")
	}
	for _, occupied := range preview.Database.Occupied {
		if strings.EqualFold(occupied.Name, name) {
			return failures.New(failures.KindForeignDatabase, name+" belongs to something else: "+occupied.Reason+".")
		}
	}
	if strings.EqualFold(name, "content.db") {
		return failures.New(failures.KindForeignDatabase, "content.db belongs to another tool.")
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if preview.Database.ExistingIndex && name == preview.Database.Name {
			break
		}
		if _, err := os.Lstat(filepath.Join(root, name+suffix)); err == nil {
			return failures.New(failures.KindForeignDatabase, "A file named "+name+suffix+" already exists. It is never repurposed.")
		}
	}
	request.DatabaseName = name
	if request.Patterns != nil {
		if problems := visibility.ValidatePatterns(request.Patterns, atomicfile.CaseSensitive(root)); len(problems) > 0 {
			return failures.New(failures.KindInvalidInput, "Ignore pattern on "+problems[0].Error())
		}
	}
	return nil
}

// hasCatalog tells this Mac holds a catalog of the dossier, or a copy it can
// be brought back from.
func (service *Service) hasCatalog(workspaceID string) bool {
	if workspaceID == "" || workspaceID != filepath.Base(workspaceID) {
		return false
	}
	directory := filepath.Join(service.paths.WorkspacesDirectory(), workspaceID)
	for _, pattern := range []string{"dossier.db", "catalog.db", "local.db", "backups/*.db"} {
		if found, _ := filepath.Glob(filepath.Join(directory, pattern)); len(found) > 0 {
			return true
		}
	}
	return false
}

// newSession opens the databases of a dossier and builds its session; the
// caller fills the catalog and activates it.
func (service *Service) newSession(root string, workspaceID string, files applicationpaths.WorkspacePaths, databaseName string, mode session.Mode, reason string) (*session.Session, error) {
	catalog, err := database.Open(files.CatalogFile(), database.SchemaCatalog)
	if err != nil {
		return nil, err
	}
	// A read-only session writes nothing to the folder.
	indexFile := files.ReadOnlyIndexFile()
	if mode == session.ModeReadWrite {
		indexFile = filepath.Join(root, databaseName)
	}
	index, err := database.OpenIndex(indexFile)
	if err != nil {
		_ = catalog.Close()
		return nil, err
	}
	local, err := database.Open(files.LocalFile(), database.SchemaLocal)
	if err == nil && mode == session.ModeReadWrite {
		err = claimIndex(index, workspaceID, service.deviceID())
	}
	if err != nil {
		_ = catalog.Close()
		_ = index.Close()
		return nil, err
	}
	next := &session.Session{
		WorkspaceID: workspaceID, Root: root, Mode: mode, ReadOnlyReason: reason,
		Catalog: catalog, Index: index, Local: local, Settings: preferences.NewCatalogStore(catalog),
		DatabaseName: databaseName, CaseSensitive: atomicfile.CaseSensitive(root), Files: files,
	}
	next.Reload()
	return next, nil
}

// claimIndex empties an index built for another dossier or by another Mac.
func claimIndex(index *sql.DB, workspaceID string, writerID string) error {
	var owned int
	if err := index.QueryRow(`SELECT COUNT(*) FROM dossier WHERE workspace_id = ? AND writer_id = ?`, workspaceID, writerID).Scan(&owned); err != nil || owned > 0 {
		return err
	}
	if err := database.ClearIndex(index); err != nil {
		return err
	}
	if _, err := index.Exec(`DELETE FROM dossier`); err != nil {
		return err
	}
	_, err := index.Exec(`INSERT INTO dossier (workspace_id, writer_id) VALUES (?, ?)`, workspaceID, writerID)
	return err
}

// openOwned opens a dossier this device may write.
func (service *Service) openOwned(root string, preview Preview) (*session.Session, error) {
	workspaceID := preview.Database.WorkspaceID
	if workspaceID == "" {
		return nil, failures.New(failures.KindUnavailable, "The dossier database in this folder cannot be read right now.")
	}
	files, err := service.paths.Workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	if err := service.prepareCatalog(root, preview, files); err != nil {
		return nil, err
	}
	next, err := service.newSession(root, workspaceID, files, preview.Database.Name, session.ModeReadWrite, "")
	if errors.Is(err, database.ErrNewerSchema) {
		return nil, failures.New(failures.KindNotSupported, "This dossier was written by a newer version of Dossier.")
	}
	if err != nil {
		return nil, err
	}
	// A deliberate writer handoff: this device has a verified copy.
	if _, err := next.Catalog.Exec(`UPDATE workspace SET writer_id = ? WHERE writer_id <> ?`,
		service.deviceID(), service.deviceID()); err != nil {
		next.Close()
		return nil, err
	}
	var generation int
	_ = next.Catalog.QueryRow(`SELECT generation FROM workspace`).Scan(&generation)
	service.setPublication(Publication{State: PublicationCurrent, Generation: generation})
	if preferences.Bool(service.device.For(workspaceID), dirtyKey, false) {
		service.setPublication(Publication{State: PublicationPending, Message: pendingMessage, Generation: generation})
	}
	return next, nil
}

// openReadOnly builds a throwaway catalog and index outside the dossier and
// opens the folder for browsing and search. A catalog this Mac can read seeds
// it, so projects, entities and tags show.
func (service *Service) openReadOnly(root string, preview Preview, reason string) (State, error) {
	digest := sha256.Sum256([]byte(root))
	workspaceID := readOnlyPrefix + hex.EncodeToString(digest[:workspaceIDHashSize])
	directory := filepath.Join(service.paths.WorkspacesDirectory(), workspaceID)
	// The previous throwaway catalog of this folder is discarded first.
	if previous := service.holder.Peek(); previous == nil || previous.WorkspaceID != workspaceID {
		_ = os.RemoveAll(directory)
	}
	files, err := service.paths.Workspace(workspaceID)
	if err != nil {
		return State{}, err
	}
	if preview.Database.Owned && !preview.Database.NewerSchema {
		source := ""
		if preview.Database.LegacyName != "" {
			source = filepath.Join(root, preview.Database.LegacyName)
		} else if found, err := service.paths.Workspace(preview.Database.WorkspaceID); err == nil {
			source = found.CatalogFile()
		}
		if source != "" {
			if err := copyFile(source, files.CatalogFile()); err != nil {
				slog.Warn("seeding the read-only catalog", "error", err.Error())
			}
		}
	}
	next, err := service.newSession(root, workspaceID, files, preview.Database.Name, session.ModeReadOnly, reason)
	if err != nil {
		// A snapshot that cannot be opened is left out; browsing still works.
		_ = os.Remove(files.CatalogFile())
		next, err = service.newSession(root, workspaceID, files, preview.Database.Name, session.ModeReadOnly, reason)
		if err != nil {
			return State{}, err
		}
	}
	if !preview.Database.Owned {
		// Not set up: use the proposed paths so the tree and the inbox rule
		// match what setup would do. They live in the throwaway catalog only.
		_ = preferences.SetString(next.Settings, session.SettingProjectsPath, existing(preview.Projects))
		_ = preferences.SetString(next.Settings, session.SettingInboxPath, existing(preview.Inbox))
		next.Reload()
	}
	service.setPublication(Publication{State: PublicationNone})
	service.activate(next, nil)
	return service.State(), nil
}

func existing(choice PathChoice) string {
	if choice.Exists {
		return choice.Suggested
	}
	return ""
}

// activate makes a session the open dossier. The previous one is closed
// only now, so a failed switch keeps the prior session.
func (service *Service) activate(next *session.Session, setup *SetupRequest) {
	service.deactivate()
	service.holder.Swap(next)
	service.remember(next.Root)
	if next.Writable() {
		_ = service.device.For(next.WorkspaceID).Set(rootPathKey, next.Root)
	}
	service.publisher.Publish(domain.EventWorkspaceChanged, domain.WorkspaceChangedEvent{
		WorkspaceID: next.WorkspaceID, Sequence: next.Sequence, Open: true})
	if service.hooks.Opened != nil {
		service.hooks.Opened(next, setup)
	}
}

// deactivate closes the open dossier, if any: background work stops, a
// pending snapshot is flushed, then the databases close.
func (service *Service) deactivate() {
	previous := service.holder.Peek()
	if previous == nil {
		return
	}
	if service.hooks.Closing != nil {
		service.hooks.Closing(previous)
	}
	service.cancelScheduledPublish()
	if previous.Writable() && preferences.Bool(service.device.For(previous.WorkspaceID), dirtyKey, false) {
		if _, err := service.publish(previous, false); err != nil {
			slog.Warn("publishing before closing the dossier", "kind", failures.KindOf(err))
		}
	}
	service.holder.Swap(nil)
	previous.Close()
	service.setPublication(Publication{State: PublicationNone})
	service.publisher.Publish(domain.EventWorkspaceChanged, domain.WorkspaceChangedEvent{Open: false})
}

// Shutdown flushes and closes the open dossier when the app quits.
//
//wails:ignore
func (service *Service) Shutdown() {
	service.switching.Lock()
	defer service.switching.Unlock()
	last := preferences.Text(service.device, lastRootKey, "")
	service.deactivate()
	// Quitting is not closing: the same dossier reopens at next launch.
	_ = service.device.Set(lastRootKey, last)
}
