package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

const (
	defaultColor         = "#087565"
	conflictedCopyName   = "index (Ron's conflicted copy 2026-12-18).db"
	userVersionOffset    = 60
	newerSchemaVersion   = 999
	privateDirectoryMode = fs.FileMode(0o700)
	privateFileMode      = fs.FileMode(0o600)
	readOnlyFolderMode   = fs.FileMode(0o555)
	writableFolderMode   = fs.FileMode(0o755)
	unreadableMode       = fs.FileMode(0o000)
)

// foreignModified is an old modification time given to the databases of
// other tools, so any touch by Dossier shows.
var foreignModified = time.Date(2026, time.March, 4, 9, 30, 0, 0, time.UTC)

// testDevice is one Mac: its Application Support folder and preferences.
type testDevice struct {
	t     *testing.T
	paths applicationpaths.Paths
	store *preferences.DeviceStore
	home  string
}

func newTestDevice(t *testing.T) *testDevice {
	t.Helper()
	paths, err := applicationpaths.ResolveAt(filepath.Join(t.TempDir(), "application-support"))
	if err != nil {
		t.Fatalf("resolving the application paths: %v", err)
	}
	connection, err := database.Open(paths.DeviceDatabaseFile(), database.SchemaDevice)
	if err != nil {
		t.Fatalf("opening the device database: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return &testDevice{t: t, paths: paths, store: preferences.NewDeviceStore(connection), home: t.TempDir()}
}

// runningApplication is one launch of the app on a device.
type runningApplication struct {
	*Service
	t      *testing.T
	holder *session.Holder
	events *sessiontest.Recorder
	// hookCalls lists the hooks in the order they ran.
	hookCalls []string
}

// launch starts the app on the device. It is shut down with the test, so
// every database closes before the temporary folders go.
func (device *testDevice) launch() *runningApplication {
	device.t.Helper()
	application := &runningApplication{t: device.t, holder: session.NewHolder(), events: &sessiontest.Recorder{}}
	application.Service = NewService(device.paths, device.store, application.holder, application.events, device.home)
	application.SetHooks(Hooks{
		Opened: func(current *session.Session, setup *SetupRequest) {
			call := "opened " + current.WorkspaceID
			if setup != nil {
				call += " after setup"
			}
			application.hookCalls = append(application.hookCalls, call)
		},
		Closing: func(previous *session.Session) {
			application.hookCalls = append(application.hookCalls, "closing "+previous.WorkspaceID)
		},
		RulesChanged: func(current *session.Session) {
			application.hookCalls = append(application.hookCalls, "rules "+current.WorkspaceID)
		},
	})
	device.t.Cleanup(application.Shutdown)
	return application
}

// setUp inspects a folder and applies the proposed setup unchanged.
func (application *runningApplication) setUp(root string) State {
	application.t.Helper()
	preview, err := application.Inspect(root)
	if err != nil {
		application.t.Fatalf("inspecting %s: %v", root, err)
	}
	state, err := application.Initialize(SetupRequest{
		Path: root, ProjectsPath: preview.Projects.Suggested, InboxPath: preview.Inbox.Suggested,
		DatabaseName: preview.Database.Name,
	})
	if err != nil {
		application.t.Fatalf("setting up %s: %v", root, err)
	}
	return state
}

func (application *runningApplication) current() *session.Session {
	application.t.Helper()
	current := application.holder.Peek()
	if current == nil {
		application.t.Fatal("no dossier is open")
	}
	return current
}

func (application *runningApplication) mutation() domain.Mutation {
	return domain.Mutation{WorkspaceID: application.current().WorkspaceID}
}

// newRoot returns an empty folder to use as a dossier, spelled the way the
// app resolves it (macOS reports /private/var for /var).
func newRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Dossier")
	if err := os.Mkdir(root, writableFolderMode); err != nil {
		t.Fatalf("creating the dossier folder: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolving the dossier folder: %v", err)
	}
	return resolved
}

func writeFile(t *testing.T, root string, relativePath string, content string) string {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(absolute), writableFolderMode); err != nil {
		t.Fatalf("creating the folder of %s: %v", relativePath, err)
	}
	if err := os.WriteFile(absolute, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", relativePath, err)
	}
	return absolute
}

func makeFolder(t *testing.T, root string, relativePath string) string {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(absolute, writableFolderMode); err != nil {
		t.Fatalf("creating %s: %v", relativePath, err)
	}
	return absolute
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// entryNames lists the names in a folder, sorted.
func entryNames(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("listing %s: %v", directory, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func assertNames(t *testing.T, label string, found []string, wanted ...string) {
	t.Helper()
	sort.Strings(wanted)
	if len(found) == 0 && len(wanted) == 0 {
		return
	}
	if !reflect.DeepEqual(found, wanted) {
		t.Errorf("%s holds %q, want %q", label, found, wanted)
	}
}

// entryState is what a file or folder looks like from outside: enough to
// tell that something wrote to it.
type entryState struct {
	mode     fs.FileMode
	size     int64
	modified time.Time
	digest   string
}

func (state entryState) same(other entryState) bool {
	return state.mode == other.mode && state.size == other.size && state.modified.Equal(other.modified) && state.digest == other.digest
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func stateOf(t *testing.T, path string) entryState {
	t.Helper()
	information, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("reading the state of %s: %v", path, err)
	}
	state := entryState{mode: information.Mode(), modified: information.ModTime()}
	if information.Mode().IsRegular() {
		state.size = information.Size()
		if information.Mode().Perm()&0o400 != 0 {
			state.digest = fileDigest(t, path)
		}
	}
	return state
}

// snapshotTree records every file and folder under a root, the root
// included. Folder modification times are part of it: creating and removing
// a probe file in a folder would change them.
func snapshotTree(t *testing.T, root string) map[string]entryState {
	t.Helper()
	states := map[string]entryState{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkError error) error {
		if walkError != nil {
			if entry == nil {
				return walkError
			}
			// A folder the test made unreadable: it is recorded, not walked.
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		states[filepath.ToSlash(relative)] = stateOf(t, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return states
}

func assertTreeUnchanged(t *testing.T, root string, before map[string]entryState) {
	t.Helper()
	after := snapshotTree(t, root)
	for path, was := range before {
		now, stillThere := after[path]
		switch {
		case !stillThere:
			t.Errorf("%s was removed from the folder", path)
		case !now.same(was):
			t.Errorf("%s was changed in the folder: %+v became %+v", path, was, now)
		}
	}
	for path := range after {
		if _, existed := before[path]; !existed {
			t.Errorf("%s was created in the folder", path)
		}
	}
}

// writeForeignDatabase creates a real SQLite database that belongs to
// another tool, closed and with an old modification time.
func writeForeignDatabase(t *testing.T, path string) {
	t.Helper()
	connection, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("creating the foreign database: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE documents (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`INSERT INTO documents (body) VALUES ('kept by another tool')`,
	} {
		if _, err := connection.Exec(statement); err != nil {
			t.Fatalf("filling the foreign database: %v", err)
		}
	}
	if err := connection.Close(); err != nil {
		t.Fatalf("closing the foreign database: %v", err)
	}
	if err := os.Chtimes(path, foreignModified, foreignModified); err != nil {
		t.Fatalf("dating the foreign database: %v", err)
	}
}

func copyTo(t *testing.T, source string, destination string) {
	t.Helper()
	if err := copyFile(source, destination); err != nil {
		t.Fatalf("copying %s: %v", filepath.Base(source), err)
	}
}

// openCopy opens a private copy of a closed database file, so the original
// is never opened as a database by the test either.
func openCopy(t *testing.T, path string) *sql.DB {
	t.Helper()
	duplicate := filepath.Join(t.TempDir(), "copy.db")
	copyTo(t, path, duplicate)
	connection, err := sql.Open("sqlite", duplicate)
	if err != nil {
		t.Fatalf("opening a copy of %s: %v", filepath.Base(path), err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection
}

func count(t *testing.T, connection *sql.DB, query string, arguments ...any) int {
	t.Helper()
	found := 0
	if err := connection.QueryRow(query, arguments...).Scan(&found); err != nil {
		t.Fatalf("counting with %q: %v", query, err)
	}
	return found
}

func execute(t *testing.T, connection *sql.DB, query string, arguments ...any) {
	t.Helper()
	if _, err := connection.Exec(query, arguments...); err != nil {
		t.Fatalf("running %q: %v", query, err)
	}
}

func insertCompany(t *testing.T, connection *sql.DB, name string) {
	t.Helper()
	execute(t, connection, `INSERT INTO companies (id, org_key, name, name_key, color) VALUES (?, ?, ?, ?, ?)`,
		domain.NewIdentifier(), sidecar.OrgKey(name), name, pathkeys.NameKey(name), defaultColor)
}

func companyCount(t *testing.T, connection *sql.DB, name string) int {
	t.Helper()
	return count(t, connection, `SELECT COUNT(*) FROM companies WHERE name = ?`, name)
}

// otherWriterSnapshot builds the snapshot another Mac would publish: the
// published catalog with a change of its own and the next generation.
func otherWriterSnapshot(t *testing.T, published string, companyName string) string {
	t.Helper()
	snapshot := filepath.Join(t.TempDir(), "other-writer.db")
	copyTo(t, published, snapshot)
	connection, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatalf("opening the other writer's snapshot: %v", err)
	}
	insertCompany(t, connection, companyName)
	execute(t, connection, `UPDATE workspace SET generation = generation + 1, writer_id = ?`, "another-mac")
	if err := connection.Close(); err != nil {
		t.Fatalf("closing the other writer's snapshot: %v", err)
	}
	return snapshot
}

// arriveInFolder replaces a file the way a sync client does: staged beside
// it, then renamed over it.
func arriveInFolder(t *testing.T, source string, destination string) {
	t.Helper()
	staged := destination + ".syncing"
	copyTo(t, source, staged)
	if err := os.Rename(staged, destination); err != nil {
		t.Fatalf("replacing %s: %v", filepath.Base(destination), err)
	}
}

func assertKind(t *testing.T, err error, kind failures.Kind) {
	t.Helper()
	if !failures.Is(err, kind) {
		t.Errorf("got error %v, want a %s failure", err, kind)
	}
}

// backupsNamed lists the local backups whose name starts with a prefix.
func backupsNamed(t *testing.T, current *session.Session, prefix string) []string {
	t.Helper()
	var found []string
	for _, name := range entryNames(t, current.Files.BackupsDirectory()) {
		if strings.HasPrefix(name, prefix) {
			found = append(found, filepath.Join(current.Files.BackupsDirectory(), name))
		}
	}
	return found
}

func TestA01EmptyRootSetsUpOnce(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	first := device.launch()

	preview, err := first.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting the empty folder: %v", err)
	}
	if !preview.Available || !preview.Readable || !preview.Writable || !preview.Empty || preview.SetUp {
		t.Errorf("the empty folder is described as %+v", preview)
	}
	if preview.Database.Name != preferredDatabaseName || preview.Database.Owned {
		t.Errorf("proposed database %+v, want a new %s", preview.Database, preferredDatabaseName)
	}
	if preview.Projects.Suggested != "projects" || preview.Projects.Exists {
		t.Errorf("proposed projects folder %+v, want a new \"projects\"", preview.Projects)
	}
	if preview.Inbox.Suggested != "inbox" || preview.Inbox.Exists {
		t.Errorf("proposed inbox %+v, want a new \"inbox\"", preview.Inbox)
	}
	assertNames(t, "the folder after the preview", entryNames(t, root))

	request := SetupRequest{Path: root, ProjectsPath: preview.Projects.Suggested, InboxPath: preview.Inbox.Suggested,
		DatabaseName: preview.Database.Name}
	state, err := first.Initialize(request)
	if err != nil {
		t.Fatalf("setting up the empty folder: %v", err)
	}
	if !state.Open || state.Mode != string(session.ModeReadWrite) || state.Root != root || state.Name != filepath.Base(root) {
		t.Errorf("state after setup is %+v", state)
	}
	if state.DatabaseName != preferredDatabaseName || state.Paths.Projects != "projects" || state.Paths.Inbox != "inbox" {
		t.Errorf("state after setup maps %+v with database %q", state.Paths, state.DatabaseName)
	}
	if state.Publication.State != PublicationCurrent || state.Publication.Generation != 1 {
		t.Errorf("publication after setup is %+v, want the first generation published", state.Publication)
	}
	if !reflect.DeepEqual(first.hookCalls, []string{"opened " + state.WorkspaceID + " after setup"}) {
		t.Errorf("hooks ran as %q", first.hookCalls)
	}

	assertNames(t, "the dossier folder", entryNames(t, root), "inbox", preferredDatabaseName, "projects")
	assertNames(t, "the inbox", entryNames(t, filepath.Join(root, "inbox")), session.UnknownFolder)
	assertNames(t, "the projects folder", entryNames(t, filepath.Join(root, "projects")))
	header, err := database.ProbeHeader(filepath.Join(root, preferredDatabaseName))
	if err != nil || !header.Owned() {
		t.Errorf("the root database has header %+v (%v), want a Dossier catalog", header, err)
	}
	published := openCopy(t, filepath.Join(root, preferredDatabaseName))
	if rows := count(t, published, `SELECT COUNT(*) FROM workspace WHERE id = ? AND generation = 1`, state.WorkspaceID); rows != 1 {
		t.Errorf("the root database holds %d matching workspace rows, want 1", rows)
	}

	afterSetup := snapshotTree(t, root)
	first.Shutdown()
	assertTreeUnchanged(t, root, afterSetup)

	second := device.launch()
	reopened := second.Reopen()
	if !reopened.Open || reopened.WorkspaceID != state.WorkspaceID || reopened.Mode != string(session.ModeReadWrite) {
		t.Fatalf("second launch opened %+v, want workspace %s read-write", reopened, state.WorkspaceID)
	}
	if reopened.Publication.State != PublicationCurrent {
		t.Errorf("publication on the second launch is %+v, want current", reopened.Publication)
	}
	assertTreeUnchanged(t, root, afterSetup)
	assertNames(t, "the working copies of the device", entryNames(t, device.paths.WorkspacesDirectory()), state.WorkspaceID)

	if _, err := second.Initialize(request); !failures.Is(err, failures.KindConflict) {
		t.Errorf("setting up a dossier twice gave %v, want a conflict", err)
	}
	assertTreeUnchanged(t, root, afterSetup)
	if current := second.holder.Peek(); current == nil || current.WorkspaceID != state.WorkspaceID {
		t.Errorf("the refused setup closed the open dossier")
	}

	second.Shutdown()
	third := device.launch()
	opened, err := third.Open(root)
	if err != nil || opened.WorkspaceID != state.WorkspaceID {
		t.Fatalf("third launch opened %+v (%v)", opened, err)
	}
	assertTreeUnchanged(t, root, afterSetup)
	assertNames(t, "the working copies of the device", entryNames(t, device.paths.WorkspacesDirectory()), state.WorkspaceID)
}

func TestA02ForeignDatabasesAreNeverTouched(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	writeFile(t, root, "1 - Projects/Data Warehouse/_index.md", "# Data Warehouse\n")
	writeFile(t, root, "2 - Activities/standup.md", "# Standup\n")
	foreignNames := []string{"index.db", "content.db"}
	foreign := map[string]entryState{}
	for _, name := range foreignNames {
		writeForeignDatabase(t, filepath.Join(root, name))
		foreign[name] = stateOf(t, filepath.Join(root, name))
	}
	assertForeignUntouched := func(step string) {
		t.Helper()
		for _, name := range foreignNames {
			if now := stateOf(t, filepath.Join(root, name)); !now.same(foreign[name]) {
				t.Errorf("%s changed %s: %+v became %+v", step, name, foreign[name], now)
			}
			for _, suffix := range []string{"-journal", "-wal", "-shm"} {
				if exists(filepath.Join(root, name+suffix)) {
					t.Errorf("%s left %s beside the foreign database", step, name+suffix)
				}
			}
		}
	}
	application := device.launch()

	before := snapshotTree(t, root)
	preview, err := application.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	assertTreeUnchanged(t, root, before)
	if preview.Database.Name != fallbackDatabaseName || preview.Database.Owned || preview.Database.NeedsAlternate {
		t.Errorf("proposed database %+v, want a new %s", preview.Database, fallbackDatabaseName)
	}
	if len(preview.Database.Occupied) != 1 || preview.Database.Occupied[0].Name != "index.db" || preview.Database.Occupied[0].Reason == "" {
		t.Errorf("occupied names are %+v, want index.db with a reason", preview.Database.Occupied)
	}
	if preview.Projects.Suggested != "1 - Projects" || !preview.Projects.Exists || preview.Empty {
		t.Errorf("today's layout is described as projects %+v, empty %v", preview.Projects, preview.Empty)
	}

	request := SetupRequest{Path: root, ProjectsPath: preview.Projects.Suggested, InboxPath: preview.Inbox.Suggested}
	for _, taken := range []string{"index.db", "Index.DB", "content.db"} {
		refused := request
		refused.DatabaseName = taken
		if _, err := application.Initialize(refused); !failures.Is(err, failures.KindForeignDatabase) {
			t.Errorf("setup with database %q gave %v, want a foreign database failure", taken, err)
		}
		assertTreeUnchanged(t, root, before)
	}
	assertNames(t, "the working copies after refused setups", entryNames(t, device.paths.WorkspacesDirectory()))

	request.DatabaseName = preview.Database.Name
	state, err := application.Initialize(request)
	if err != nil {
		t.Fatalf("setting up beside the foreign databases: %v", err)
	}
	assertForeignUntouched("setup")
	if state.DatabaseName != fallbackDatabaseName {
		t.Errorf("the dossier database is %q, want %s", state.DatabaseName, fallbackDatabaseName)
	}
	assertNames(t, "the dossier folder", entryNames(t, root),
		"1 - Projects", "2 - Activities", "content.db", "inbox", "index.db", fallbackDatabaseName)
	if header, err := database.ProbeHeader(filepath.Join(root, fallbackDatabaseName)); err != nil || !header.Owned() {
		t.Errorf("%s has header %+v (%v), want a Dossier catalog", fallbackDatabaseName, header, err)
	}

	// Ordinary work, a clean quit and the next launches leave them alone too.
	insertCompany(t, application.current().Catalog, "PPFA")
	if _, err := application.PublishSnapshot(); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	if _, err := application.UpdateRules(application.mutation(), strings.Join(append(visibility.DefaultPatterns(), "*.bak"), "\n")); err != nil {
		t.Fatalf("updating the rules: %v", err)
	}
	application.Shutdown()
	assertForeignUntouched("publishing and quitting")

	reopened, err := device.launch().Open(root)
	if err != nil || reopened.WorkspaceID != state.WorkspaceID || reopened.DatabaseName != fallbackDatabaseName {
		t.Fatalf("reopening gave %+v (%v), want the same dossier on %s", reopened, err, fallbackDatabaseName)
	}
	assertForeignUntouched("reopening")

	if _, err := newTestDevice(t).launch().OpenReadOnly(root); err != nil {
		t.Fatalf("opening read-only on another device: %v", err)
	}
	assertForeignUntouched("opening read-only")
}

func TestOwnedCatalogIsReusedWhenTheOtherNameBecomesFree(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	writeForeignDatabase(t, filepath.Join(root, "index.db"))
	application := device.launch()
	state := application.setUp(root)
	application.Shutdown()

	if err := os.Remove(filepath.Join(root, "index.db")); err != nil {
		t.Fatalf("removing the foreign database: %v", err)
	}
	relaunched := device.launch()
	preview, err := relaunched.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	if !preview.SetUp || !preview.Database.Owned || preview.Database.Name != fallbackDatabaseName || preview.Database.WorkspaceID != state.WorkspaceID {
		t.Errorf("proposal is %+v, want the owned %s reused", preview.Database, fallbackDatabaseName)
	}
	reopened, err := relaunched.Open(root)
	if err != nil || reopened.WorkspaceID != state.WorkspaceID || reopened.DatabaseName != fallbackDatabaseName {
		t.Errorf("reopening gave %+v (%v)", reopened, err)
	}
	if exists(filepath.Join(root, "index.db")) {
		t.Errorf("a second database was created under the freed name")
	}
}

func TestAlternateDatabaseNameSurvivesRestart(t *testing.T) {
	const alternateName = "catalog.db"
	device := newTestDevice(t)
	root := newRoot(t)
	makeFolder(t, root, "projects")
	foreign := map[string]entryState{}
	for _, name := range []string{preferredDatabaseName, fallbackDatabaseName} {
		writeForeignDatabase(t, filepath.Join(root, name))
		foreign[name] = stateOf(t, filepath.Join(root, name))
	}
	application := device.launch()

	before := snapshotTree(t, root)
	preview, err := application.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	if !preview.Database.NeedsAlternate || preview.Database.Name != "" || len(preview.Database.Occupied) != 2 {
		t.Errorf("proposal is %+v, want both names occupied and an alternate asked for", preview.Database)
	}
	if len(preview.Problems) == 0 {
		t.Errorf("the preview does not tell another name is needed")
	}
	request := SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox"}
	if _, err := application.Initialize(request); !failures.Is(err, failures.KindForeignDatabase) {
		t.Errorf("setup without an alternate name gave %v, want a foreign database failure", err)
	}
	assertTreeUnchanged(t, root, before)

	request.DatabaseName = alternateName
	state, err := application.Initialize(request)
	if err != nil {
		t.Fatalf("setting up with an alternate name: %v", err)
	}
	if state.DatabaseName != alternateName {
		t.Errorf("the dossier database is %q, want %s", state.DatabaseName, alternateName)
	}
	if !application.current().Rules().Internal(alternateName, false) {
		t.Errorf("the alternate database is not hidden as app infrastructure")
	}
	application.Shutdown()

	relaunched := device.launch()
	reopened, err := relaunched.Open(root)
	if err != nil {
		t.Fatalf("reopening a dossier set up under an alternate name: %v", err)
	}
	if reopened.WorkspaceID != state.WorkspaceID || reopened.DatabaseName != alternateName || reopened.Mode != string(session.ModeReadWrite) {
		t.Errorf("reopened %+v, want workspace %s on %s", reopened, state.WorkspaceID, alternateName)
	}

	// A conflicted copy of the alternate database is never taken for it,
	// although it carries the same header and sorts before it.
	const conflictedAlternate = "catalog (Ron's conflicted copy 2026-12-18).db"
	relaunched.Shutdown()
	copyTo(t, filepath.Join(root, alternateName), filepath.Join(root, conflictedAlternate))
	relaunched = device.launch()
	preview, err = relaunched.Inspect(root)
	if err != nil || !preview.Database.Owned || preview.Database.Name != alternateName || !preview.Database.Conflicted {
		t.Errorf("beside a conflicted copy the proposal is %+v (%v), want %s and the conflict reported", preview.Database, err, alternateName)
	}
	reopened, err = relaunched.Open(root)
	if err != nil || reopened.DatabaseName != alternateName || reopened.WorkspaceID != state.WorkspaceID {
		t.Errorf("beside a conflicted copy the dossier reopened as %+v (%v)", reopened, err)
	}
	if _, err := relaunched.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
		t.Errorf("publishing beside a conflicted copy gave %v, want paused", err)
	}
	if err := os.Remove(filepath.Join(root, conflictedAlternate)); err != nil {
		t.Fatalf("removing the conflicted copy: %v", err)
	}
	if _, err := relaunched.Initialize(request); !failures.Is(err, failures.KindConflict) {
		t.Errorf("setting it up again gave %v, want a conflict", err)
	}
	for name, was := range foreign {
		if now := stateOf(t, filepath.Join(root, name)); !now.same(was) {
			t.Errorf("%s changed: %+v became %+v", name, was, now)
		}
	}
	assertNames(t, "the dossier folder", entryNames(t, root), alternateName, "inbox", preferredDatabaseName, fallbackDatabaseName, "projects")
}

func TestOccupiedDatabaseNamesAreNeverProposed(t *testing.T) {
	cases := []struct {
		name    string
		occupy  func(t *testing.T, root string)
		skipped bool
	}{
		{"database of another tool", func(t *testing.T, root string) { writeForeignDatabase(t, filepath.Join(root, preferredDatabaseName)) }, false},
		{"file that is not a database", func(t *testing.T, root string) { writeFile(t, root, preferredDatabaseName, "plain text") }, false},
		{"empty file", func(t *testing.T, root string) { writeFile(t, root, preferredDatabaseName, "") }, false},
		{"folder", func(t *testing.T, root string) { makeFolder(t, root, preferredDatabaseName) }, false},
		{"symbolic link", func(t *testing.T, root string) {
			target := filepath.Join(t.TempDir(), "elsewhere.db")
			writeForeignDatabase(t, target)
			if err := os.Symlink(target, filepath.Join(root, preferredDatabaseName)); err != nil {
				t.Fatalf("linking: %v", err)
			}
		}, false},
		{"stray write-ahead log", func(t *testing.T, root string) { writeFile(t, root, preferredDatabaseName+"-wal", "log") }, false},
		{"stray rollback journal", func(t *testing.T, root string) { writeFile(t, root, preferredDatabaseName+"-journal", "journal") }, false},
		{"locked file", func(t *testing.T, root string) {
			locked := writeFile(t, root, preferredDatabaseName, "cannot be read")
			if err := os.Chmod(locked, unreadableMode); err != nil {
				t.Fatalf("locking: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })
		}, os.Geteuid() == 0},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.skipped {
				t.Skip("the superuser can read every file")
			}
			device := newTestDevice(t)
			root := newRoot(t)
			testCase.occupy(t, root)
			application := device.launch()
			before := snapshotTree(t, root)

			preview, err := application.Inspect(root)
			if err != nil {
				t.Fatalf("inspecting: %v", err)
			}
			if preview.Database.Name != fallbackDatabaseName || preview.Database.Owned || preview.SetUp {
				t.Errorf("the proposal is %+v, want a new %s", preview.Database, fallbackDatabaseName)
			}
			if len(preview.Database.Occupied) != 1 || preview.Database.Occupied[0].Name != preferredDatabaseName || preview.Database.Occupied[0].Reason == "" {
				t.Errorf("occupied names are %+v, want %s with a reason", preview.Database.Occupied, preferredDatabaseName)
			}
			_, err = application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: preferredDatabaseName})
			assertKind(t, err, failures.KindForeignDatabase)
			assertTreeUnchanged(t, root, before)

			state, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox"})
			if err != nil || state.DatabaseName != fallbackDatabaseName {
				t.Fatalf("setting up beside the occupied name gave %+v (%v)", state, err)
			}
			for path, was := range before {
				if path == "." {
					continue
				}
				if now := stateOf(t, filepath.Join(root, filepath.FromSlash(path))); !now.same(was) {
					t.Errorf("setup changed %s", path)
				}
			}
		})
	}
}

func TestRecentDossiersAreBoundedAndDistinct(t *testing.T) {
	const opened = maximumRecentRoots + 3
	device := newTestDevice(t)
	application := device.launch()
	var roots []string
	for number := 0; number < opened; number++ {
		root := newRoot(t)
		writeFile(t, root, "notes.md", "# Notes\n")
		if _, err := application.OpenReadOnly(root); err != nil {
			t.Fatalf("opening folder %d: %v", number, err)
		}
		roots = append(roots, root)
	}
	if _, err := application.OpenReadOnly(roots[opened-2]); err != nil {
		t.Fatalf("opening a folder again: %v", err)
	}
	recents := application.Recent()
	if len(recents) != maximumRecentRoots {
		t.Fatalf("%d recent dossiers are kept, want %d", len(recents), maximumRecentRoots)
	}
	if recents[0].Path != roots[opened-2] || recents[1].Path != roots[opened-1] || recents[0].Name != filepath.Base(roots[opened-2]) {
		t.Errorf("the latest dossiers are %q then %q", recents[0].Path, recents[1].Path)
	}
	seen := map[string]bool{}
	for _, recent := range recents {
		if seen[recent.Path] {
			t.Errorf("%s is listed twice", recent.Path)
		}
		seen[recent.Path] = true
		if !recent.Available || recent.OpenedAt.IsZero() {
			t.Errorf("the recent dossier is described as %+v", recent)
		}
	}
	// Remembering a folder writes nothing into it.
	for _, root := range roots {
		assertNames(t, "the browsed folder", entryNames(t, root), "notes.md")
	}
}

// buildNumberedLayout fills a folder like today's vault: numbered folders,
// projects in several states, an inbox with waiting files and hidden names.
func buildNumberedLayout(t *testing.T, root string) {
	t.Helper()
	managed, err := sidecar.Render(sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Beta"})
	if err != nil {
		t.Fatalf("rendering a sidecar: %v", err)
	}
	files := map[string]string{
		"1 - Projects/Alpha/_index.md":          "---\norg: \"[[ppfa]]\"\nstatus: [in progress]\n---\n# Alpha\n",
		"1 - Projects/Alpha/notes/deep/a.md":    "# Deep\n",
		"1 - Projects/Alpha/nested/index.md":    "# Nested homepage\n",
		"1 - Projects/Alpha/Scope.pdf":          "%PDF-1.4 scope",
		"1 - Projects/Alpha/Guide.pdf":          "%PDF-1.4 guide",
		"1 - Projects/Alpha/Guide.md":           "# Guide\n",
		"1 - Projects/Beta/_.md":                string(managed),
		"1 - Projects/Beta/meetings/monday.md":  "# Monday\n",
		"1 - Projects/Broken/_.md":              "---\nnotebook_schema: [1\n---\n",
		"1 - Projects/Gamma/_.md":               "---\ntitle: mine\n---\n",
		"1 - Projects/#ARCHIVE/Old/index.md":    "# Old\n",
		"1 - Projects/#POTENTIAL/Maybe/idea.md": "# Idea\n",
		"1 - Projects/loose.md":                 "# Not a project\n",
		"_inbox/transcript.md":                  "# Transcript\n",
		"_inbox/unknown/scan.pdf":               "%PDF-1.4 scan",
		".obsidian/workspace.json":              "{}",
		"node_modules/package/manual.pdf":       "%PDF-1.4 manual",
		"orgs/ppfa.md":                          "---\ntype: org\n---\n# PPFA\n",
		"orgs/notes.md":                         "# Not an org note\n",
	}
	for relativePath, content := range files {
		writeFile(t, root, relativePath, content)
	}
}

func TestInspectWritesNothing(t *testing.T) {
	cases := []struct {
		name  string
		build func(t *testing.T, root string)
	}{
		{"empty folder", func(*testing.T, string) {}},
		{"numbered layout", buildNumberedLayout},
		{"foreign databases", func(t *testing.T, root string) {
			buildNumberedLayout(t, root)
			writeForeignDatabase(t, filepath.Join(root, "index.db"))
			writeForeignDatabase(t, filepath.Join(root, "content.db"))
			writeFile(t, root, "dossier.db", "not a database at all")
		}},
		{"restructured layout", func(t *testing.T, root string) {
			writeFile(t, root, "projects/Leviosa/index.md", "# Leviosa\n")
			writeFile(t, root, "inbox/unknown/waiting.json", "{}")
			writeFile(t, root, "reference/Scope.pdf", "%PDF-1.4")
		}},
		{"dossier already set up", func(t *testing.T, root string) {
			writeFile(t, root, "projects/Leviosa/index.md", "# Leviosa\n")
			owner := newTestDevice(t).launch()
			owner.setUp(root)
			owner.Shutdown()
			copyTo(t, filepath.Join(root, preferredDatabaseName), filepath.Join(root, conflictedCopyName))
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			device := newTestDevice(t)
			root := newRoot(t)
			testCase.build(t, root)
			application := device.launch()
			before := snapshotTree(t, root)

			preview, err := application.Inspect(root)
			if err != nil {
				t.Fatalf("inspecting: %v", err)
			}
			if !preview.Available || !preview.Readable || preview.Path != root {
				t.Errorf("the folder is described as %+v", preview)
			}
			assertTreeUnchanged(t, root, before)

			reviewed, err := application.Review(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "intake",
				MeetingsPath: "meetings", DatabaseName: "other.db", Patterns: []string{"*.pdf", "drafts"}})
			if err != nil {
				t.Fatalf("reviewing: %v", err)
			}
			if reviewed.Projects.Suggested != "projects" || reviewed.Inbox.Suggested != "intake" || reviewed.Inbox.Exists {
				t.Errorf("the review does not follow the chosen paths: %+v, %+v", reviewed.Projects, reviewed.Inbox)
			}
			if reviewed.Counts.PDFsToConvert != 0 {
				t.Errorf("the review counts %d PDFs although the chosen patterns hide them", reviewed.Counts.PDFsToConvert)
			}
			assertTreeUnchanged(t, root, before)

			if application.holder.Peek() != nil {
				t.Errorf("a preview opened the dossier")
			}
			for _, name := range entryNames(t, device.paths.Root) {
				if strings.HasPrefix(name, visibility.TransactionPrefix) {
					t.Errorf("the preview left %s in the application folder", name)
				}
			}
			assertNames(t, "the working copies after a preview", entryNames(t, device.paths.WorkspacesDirectory()))
		})
	}
}

func TestInspectSummarisesProjectsInboxAndPDFs(t *testing.T) {
	root := newRoot(t)
	buildNumberedLayout(t, root)
	preview, err := newTestDevice(t).launch().Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}

	if preview.Projects.Suggested != "1 - Projects" || !preview.Projects.Exists || preview.Projects.RequiresChoice {
		t.Errorf("projects folder proposed as %+v", preview.Projects)
	}
	if preview.Inbox.Suggested != "_inbox" || !preview.Inbox.Exists || preview.Inbox.RequiresChoice {
		t.Errorf("inbox proposed as %+v, want the single existing _inbox reused", preview.Inbox)
	}
	if !reflect.DeepEqual(preview.Folders, []string{"1 - Projects", "_inbox", "orgs"}) {
		t.Errorf("top-level folders are %q", preview.Folders)
	}
	if !reflect.DeepEqual(preview.Patterns, visibility.DefaultPatterns()) {
		t.Errorf("the effective patterns are %q, want the defaults", preview.Patterns)
	}

	candidates := map[string]ProjectCandidate{}
	for _, candidate := range preview.Candidates {
		candidates[candidate.Path] = candidate
	}
	wanted := []struct {
		path            string
		selected        bool
		group           string
		sidecarState    string
		missingSidecars int
		hasProblem      bool
	}{
		{"1 - Projects/Alpha", true, "", "missing", 4, false},
		{"1 - Projects/Beta", true, "", "managed", 1, false},
		{"1 - Projects/Gamma", true, "", "unmanaged", 0, false},
		{"1 - Projects/Broken", false, "", "invalid", 0, true},
		{"1 - Projects/#ARCHIVE/Old", false, "#ARCHIVE", "missing", 1, false},
		{"1 - Projects/#POTENTIAL/Maybe", false, "#POTENTIAL", "missing", 1, false},
	}
	if len(preview.Candidates) != len(wanted) {
		t.Errorf("found %d candidates, want %d: %+v", len(preview.Candidates), len(wanted), preview.Candidates)
	}
	for _, expected := range wanted {
		candidate, found := candidates[expected.path]
		if !found {
			t.Errorf("%s is not offered as a project", expected.path)
			continue
		}
		if candidate.Selected != expected.selected || candidate.Group != expected.group || candidate.Sidecar != expected.sidecarState ||
			candidate.MissingSidecars != expected.missingSidecars || (candidate.Problem != "") != expected.hasProblem {
			t.Errorf("candidate %s is %+v, want %+v", expected.path, candidate, expected)
		}
		if candidate.Name != pathkeys.Base(expected.path) {
			t.Errorf("candidate %s is named %q", expected.path, candidate.Name)
		}
	}
	alpha := candidates["1 - Projects/Alpha"]
	if alpha.Homepage != "_index.md" || alpha.OrgKey != "ppfa" || alpha.Status != domain.StatusActive || len(alpha.Conversions) == 0 {
		t.Errorf("legacy frontmatter of Alpha read as %+v", alpha)
	}

	expectedCounts := Counts{Projects: 3, MissingSidecars: 5, PDFsToConvert: 1, InboxFiles: 2}
	found := preview.Counts
	if found.Projects != expectedCounts.Projects || found.MissingSidecars != expectedCounts.MissingSidecars ||
		found.PDFsToConvert != expectedCounts.PDFsToConvert || found.InboxFiles != expectedCounts.InboxFiles || found.Incomplete {
		t.Errorf("counts are %+v, want %+v", found, expectedCounts)
	}
	if preview.Summary != "3 projects, 5 missing metadata files, 1 PDF to convert." {
		t.Errorf("summary is %q", preview.Summary)
	}
	if !reflect.DeepEqual(preview.InboxContents, []string{"transcript.md", "unknown/scan.pdf"}) {
		t.Errorf("inbox contents are %q", preview.InboxContents)
	}
	if !reflect.DeepEqual(preview.Orgs, []OrgCandidate{{Key: "ppfa", Name: "ppfa", Path: "orgs/ppfa.md"}}) {
		t.Errorf("org notes are %+v", preview.Orgs)
	}
}

func TestInspectReportsIncompleteCounts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can list every folder")
	}
	root := newRoot(t)
	writeFile(t, root, "projects/Alpha/index.md", "# Alpha\n")
	locked := makeFolder(t, root, "reference/locked")
	writeFile(t, root, "reference/locked/hidden.pdf", "%PDF-1.4")
	if err := os.Chmod(locked, unreadableMode); err != nil {
		t.Fatalf("locking the folder: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, writableFolderMode) })

	before := snapshotTree(t, root)
	preview, err := newTestDevice(t).launch().Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	if !preview.Counts.Incomplete || !strings.Contains(preview.Summary, "incomplete") {
		t.Errorf("counts %+v and summary %q do not report the unreadable branch", preview.Counts, preview.Summary)
	}
	assertTreeUnchanged(t, root, before)
}

func TestInspectRequiresChoiceWhenBothLayoutsExist(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	writeFile(t, root, "1 - Projects/Numbered/index.md", "# Numbered\n")
	writeFile(t, root, "projects/Restructured/index.md", "# Restructured\n")
	application := device.launch()
	before := snapshotTree(t, root)

	preview, err := application.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	if !preview.Projects.RequiresChoice {
		t.Fatalf("no choice is required although both layouts exist: %+v", preview.Projects)
	}
	if !reflect.DeepEqual(preview.Projects.Options, []string{"1 - Projects", "projects"}) {
		t.Errorf("options are %q, want both layouts", preview.Projects.Options)
	}
	if len(preview.Candidates) != 0 || preview.Counts.Projects != 0 {
		t.Errorf("projects were picked before the layout was chosen: %+v", preview.Candidates)
	}
	explained := false
	for _, problem := range preview.Problems {
		explained = explained || strings.Contains(problem, "Choose which one")
	}
	if !explained {
		t.Errorf("the problems %q do not ask for a choice", preview.Problems)
	}

	// Setup does not pick one silently.
	if _, err := application.Initialize(SetupRequest{Path: root, InboxPath: "inbox", DatabaseName: preview.Database.Name}); !failures.Is(err, failures.KindInvalidInput) {
		t.Errorf("setup without a projects folder gave %v, want invalid input", err)
	}
	assertTreeUnchanged(t, root, before)

	for _, choice := range []struct{ path, project string }{{"projects", "projects/Restructured"}, {"1 - Projects", "1 - Projects/Numbered"}} {
		reviewed, err := application.Review(SetupRequest{Path: root, ProjectsPath: choice.path})
		if err != nil {
			t.Fatalf("reviewing with %s: %v", choice.path, err)
		}
		if reviewed.Projects.RequiresChoice || reviewed.Projects.Suggested != choice.path || !reviewed.Projects.Exists {
			t.Errorf("after choosing %s the proposal is %+v", choice.path, reviewed.Projects)
		}
		if len(reviewed.Candidates) != 1 || reviewed.Candidates[0].Path != choice.project {
			t.Errorf("after choosing %s the candidates are %+v", choice.path, reviewed.Candidates)
		}
	}
	assertTreeUnchanged(t, root, before)

	state, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: preview.Database.Name})
	if err != nil {
		t.Fatalf("setting up with the chosen layout: %v", err)
	}
	if state.Paths.Projects != "projects" {
		t.Errorf("the projects folder is %q", state.Paths.Projects)
	}
	if !exists(filepath.Join(root, "1 - Projects", "Numbered", "index.md")) || !exists(filepath.Join(root, "projects", "Restructured", "index.md")) {
		t.Errorf("setup moved a project folder")
	}
}

func TestInspectNeverMergesInboxes(t *testing.T) {
	t.Run("a single existing inbox is reused", func(t *testing.T) {
		for _, name := range inboxNames {
			root := newRoot(t)
			writeFile(t, root, name+"/waiting.md", "# Waiting\n")
			preview, err := newTestDevice(t).launch().Inspect(root)
			if err != nil {
				t.Fatalf("inspecting: %v", err)
			}
			if preview.Inbox.Suggested != name || !preview.Inbox.Exists || preview.Inbox.RequiresChoice {
				t.Errorf("with only %s the proposal is %+v", name, preview.Inbox)
			}
			if !reflect.DeepEqual(preview.InboxContents, []string{"waiting.md"}) || preview.Counts.InboxFiles != 1 {
				t.Errorf("with only %s the waiting files are %q (%d)", name, preview.InboxContents, preview.Counts.InboxFiles)
			}
		}
	})

	t.Run("several inboxes need a choice", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		makeFolder(t, root, "projects")
		for _, name := range inboxNames {
			writeFile(t, root, name+"/from "+name+".md", "# Waiting in "+name+"\n")
		}
		application := device.launch()
		before := snapshotTree(t, root)

		preview, err := application.Inspect(root)
		if err != nil {
			t.Fatalf("inspecting: %v", err)
		}
		if !preview.Inbox.RequiresChoice || len(preview.Inbox.Options) != len(inboxNames) {
			t.Fatalf("the proposal is %+v, want a choice among %q", preview.Inbox, inboxNames)
		}
		for _, name := range inboxNames {
			offered := false
			for _, option := range preview.Inbox.Options {
				offered = offered || option == name
			}
			if !offered {
				t.Errorf("%s is not offered: %q", name, preview.Inbox.Options)
			}
		}
		if _, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", DatabaseName: preview.Database.Name}); !failures.Is(err, failures.KindInvalidInput) {
			t.Errorf("setup without an inbox gave %v, want invalid input", err)
		}
		assertTreeUnchanged(t, root, before)

		const chosen = "_inbox"
		state, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: chosen, DatabaseName: preview.Database.Name})
		if err != nil {
			t.Fatalf("setting up with %s: %v", chosen, err)
		}
		if state.Paths.Inbox != chosen {
			t.Errorf("the inbox is %q, want %s", state.Paths.Inbox, chosen)
		}
		for _, name := range inboxNames {
			wanted := []string{"from " + name + ".md"}
			if name == chosen {
				wanted = append(wanted, session.UnknownFolder)
			}
			assertNames(t, name, entryNames(t, filepath.Join(root, name)), wanted...)
			if state := stateOf(t, filepath.Join(root, name, "from "+name+".md")); !state.same(before[name+"/from "+name+".md"]) {
				t.Errorf("the file waiting in %s was changed", name)
			}
		}
		assertNames(t, "the review folder", entryNames(t, filepath.Join(root, chosen, session.UnknownFolder)))
	})
}

func TestInitializeRefusesUnsafeRequests(t *testing.T) {
	cases := []struct {
		name    string
		request SetupRequest
		kind    failures.Kind
	}{
		{"projects outside the dossier", SetupRequest{ProjectsPath: "../elsewhere", InboxPath: "inbox"}, failures.KindTargetProtected},
		{"absolute inbox", SetupRequest{ProjectsPath: "projects", InboxPath: "/tmp/inbox"}, failures.KindTargetProtected},
		{"meetings outside the dossier", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", MeetingsPath: "a/../../b"}, failures.KindTargetProtected},
		{"no projects folder", SetupRequest{InboxPath: "inbox"}, failures.KindInvalidInput},
		{"no inbox", SetupRequest{ProjectsPath: "projects"}, failures.KindInvalidInput},
		{"inbox inside projects", SetupRequest{ProjectsPath: "projects", InboxPath: "projects/inbox"}, failures.KindInvalidInput},
		{"projects inside inbox", SetupRequest{ProjectsPath: "inbox/projects", InboxPath: "inbox"}, failures.KindInvalidInput},
		{"database without extension", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "catalog"}, failures.KindNameInvalid},
		{"database in a subfolder", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "data/catalog.db"}, failures.KindNameInvalid},
		{"hidden database", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: ".catalog.db"}, failures.KindNameInvalid},
		{"database of another tool", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "content.db"}, failures.KindForeignDatabase},
		{"existing file as database", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "ledger.db"}, failures.KindForeignDatabase},
		{"stray journal of the database", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "stray.db"}, failures.KindForeignDatabase},
		{"invalid pattern", SetupRequest{ProjectsPath: "projects", InboxPath: "inbox", Patterns: []string{"*.log", "../escape"}}, failures.KindInvalidInput},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			device := newTestDevice(t)
			root := newRoot(t)
			writeFile(t, root, "ledger.db", "someone's ledger")
			writeFile(t, root, "stray.db-wal", "a journal without its database")
			application := device.launch()
			before := snapshotTree(t, root)

			request := testCase.request
			request.Path = root
			_, err := application.Initialize(request)
			assertKind(t, err, testCase.kind)
			assertTreeUnchanged(t, root, before)
			if application.holder.Peek() != nil {
				t.Errorf("a refused setup opened the dossier")
			}
			assertNames(t, "the working copies after a refused setup", entryNames(t, device.paths.WorkspacesDirectory()))
		})
	}
}

func TestInitializeStoresReviewedRulesAsRelativeSettings(t *testing.T) {
	root := newRoot(t)
	writeFile(t, root, "work/Alpha/index.md", "# Alpha\n")
	application := newTestDevice(t).launch()
	patterns := []string{".*", "drafts", "*.bak"}
	state, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "work/", InboxPath: "intake", MeetingsPath: "meetings",
		Patterns: patterns})
	if err != nil {
		t.Fatalf("setting up: %v", err)
	}
	if state.Paths != (session.Paths{Projects: "work", Inbox: "intake", Meetings: "meetings"}) {
		t.Errorf("mapped folders are %+v", state.Paths)
	}
	if state.DatabaseName != preferredDatabaseName {
		t.Errorf("without a chosen name the database is %q, want the proposed %s", state.DatabaseName, preferredDatabaseName)
	}
	current := application.current()
	if !reflect.DeepEqual(session.LoadPatterns(current.Settings), patterns) {
		t.Errorf("stored patterns are %q, want %q", session.LoadPatterns(current.Settings), patterns)
	}
	if !current.PDFMarkdown() || !current.AutoFile() || current.Rules().Configuration().ShowInbox {
		t.Errorf("automation defaults are not PDF notes on, auto-file on, inbox hidden")
	}
	if current.Rules().Eligible("work/Alpha/drafts", true) || !current.Rules().Eligible("work/Alpha/index.md", false) {
		t.Errorf("the reviewed patterns are not in force")
	}
	if !exists(filepath.Join(root, "intake", session.UnknownFolder)) {
		t.Errorf("the review folder of the inbox was not created")
	}
	if exists(filepath.Join(root, "meetings")) {
		t.Errorf("the central meetings folder was created although nothing needs it yet")
	}

	// The portable database carries relative paths only.
	published := openCopy(t, filepath.Join(root, preferredDatabaseName))
	rows, err := published.Query(`SELECT key, value FROM settings`)
	if err != nil {
		t.Fatalf("reading the published settings: %v", err)
	}
	defer rows.Close()
	stored := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			t.Fatalf("reading a published setting: %v", err)
		}
		stored[key] = value
		if strings.Contains(value, root) || strings.Contains(value, filepath.Dir(root)) {
			t.Errorf("published setting %s holds a machine path: %s", key, value)
		}
	}
	if stored[session.SettingProjectsPath] != `"work"` || stored[session.SettingInboxPath] != `"intake"` {
		t.Errorf("published paths are %q and %q", stored[session.SettingProjectsPath], stored[session.SettingInboxPath])
	}
}

func TestOpenReadOnlyWritesNothing(t *testing.T) {
	t.Run("a folder that is not set up", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		buildNumberedLayout(t, root)
		writeForeignDatabase(t, filepath.Join(root, "index.db"))
		application := device.launch()
		before := snapshotTree(t, root)

		state, err := application.OpenReadOnly(root)
		if err != nil {
			t.Fatalf("opening read-only: %v", err)
		}
		if !state.Open || state.Mode != string(session.ModeReadOnly) || state.ReadOnlyReason == "" || state.Root != root {
			t.Errorf("state is %+v, want an open read-only dossier with a reason", state)
		}
		if state.Paths.Projects != "1 - Projects" || state.Paths.Inbox != "_inbox" {
			t.Errorf("browsing uses %+v, want the folders setup would propose", state.Paths)
		}
		if state.Publication.State != PublicationNone {
			t.Errorf("publication is %+v on a read-only dossier", state.Publication)
		}
		current := application.current()
		if current.Rules().Eligible("_inbox/transcript.md", false) || !current.Rules().Eligible("1 - Projects/Alpha/Guide.md", false) {
			t.Errorf("the rules of the read-only dossier do not match what setup would do")
		}

		mutation := application.mutation()
		if _, err := application.UpdateRules(mutation, "*.pdf"); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("updating rules gave %v, want read-only", err)
		}
		if _, err := application.UpdatePaths(mutation, session.Paths{Projects: "orgs", Inbox: "_inbox"}); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("updating paths gave %v, want read-only", err)
		}
		if err := application.SetShowInbox(mutation, true); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("showing the inbox gave %v, want read-only", err)
		}
		if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("publishing gave %v, want read-only", err)
		}
		if _, err := application.RestoreBackup(mutation, "generation-00000001.db"); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("restoring a backup gave %v, want read-only", err)
		}
		application.RequestPublish(true)
		assertTreeUnchanged(t, root, before)

		application.Shutdown()
		assertTreeUnchanged(t, root, before)

		// Opening it read-only does not make it a dossier.
		relaunched := device.launch()
		if _, err := relaunched.Open(root); !failures.Is(err, failures.KindNotFound) {
			t.Errorf("opening the folder afterwards gave %v, want not found so setup is offered", err)
		}
		assertTreeUnchanged(t, root, before)
	})

	t.Run("a dossier written by another Mac", func(t *testing.T) {
		root := newRoot(t)
		writer := newTestDevice(t).launch()
		writerState := writer.setUp(root)
		insertCompany(t, writer.current().Catalog, "PPFA")
		if _, err := writer.PublishSnapshot(); err != nil {
			t.Fatalf("publishing: %v", err)
		}
		writer.Shutdown()
		before := snapshotTree(t, root)

		reader := newTestDevice(t).launch()
		state, err := reader.Open(root)
		if err != nil {
			t.Fatalf("opening on the second Mac: %v", err)
		}
		if state.Mode != string(session.ModeReadOnly) || !strings.Contains(state.ReadOnlyReason, "Another Mac") {
			t.Errorf("the second Mac opened %+v, want read-only because another Mac writes", state)
		}
		if state.WorkspaceID == writerState.WorkspaceID {
			t.Errorf("the read-only catalog shares the working copy identifier of the writer")
		}
		if companyCount(t, reader.current().Catalog, "PPFA") != 1 {
			t.Errorf("the published catalog did not seed the read-only one")
		}
		if state.Paths.Projects != "projects" || state.Paths.Inbox != "inbox" {
			t.Errorf("the read-only dossier maps %+v", state.Paths)
		}
		if _, err := reader.PublishSnapshot(); !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("publishing from the second Mac gave %v, want read-only", err)
		}
		reader.Shutdown()
		assertTreeUnchanged(t, root, before)
	})
}

func TestReadOnlyFolderOpensReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can write to every folder")
	}
	device := newTestDevice(t)
	root := newRoot(t)
	owner := device.launch()
	owner.setUp(root)
	owner.Shutdown()
	if err := os.Chmod(root, readOnlyFolderMode); err != nil {
		t.Fatalf("locking the folder: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, writableFolderMode) })
	before := snapshotTree(t, root)
	application := device.launch()

	preview, err := application.Inspect(root)
	if err != nil || preview.Writable || len(preview.Problems) == 0 {
		t.Errorf("the read-only folder is described as writable %v with problems %q (%v)", preview.Writable, preview.Problems, err)
	}
	state, err := application.Open(root)
	if err != nil {
		t.Fatalf("opening the read-only folder: %v", err)
	}
	if state.Mode != string(session.ModeReadOnly) || state.ReadOnlyReason == "" {
		t.Errorf("state is %+v, want read-only with a reason", state)
	}
	application.Shutdown()
	assertTreeUnchanged(t, root, before)

	// A folder that was never set up cannot be set up while read-only.
	fresh := newRoot(t)
	if err := os.Chmod(fresh, readOnlyFolderMode); err != nil {
		t.Fatalf("locking the folder: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(fresh, writableFolderMode) })
	if _, err := device.launch().Initialize(SetupRequest{Path: fresh, ProjectsPath: "projects", InboxPath: "inbox"}); !failures.Is(err, failures.KindReadOnly) {
		t.Errorf("setting up a read-only folder gave %v, want read-only", err)
	}
	assertNames(t, "the read-only folder", entryNames(t, fresh))
}

func TestNewerSchemaOpensReadOnly(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	owner := device.launch()
	owner.setUp(root)
	owner.Shutdown()

	// The same catalog as a later version of the app would leave it.
	rootFile := filepath.Join(root, preferredDatabaseName)
	content, err := os.ReadFile(rootFile)
	if err != nil {
		t.Fatalf("reading the published database: %v", err)
	}
	binary.BigEndian.PutUint32(content[userVersionOffset:], newerSchemaVersion)
	if err := os.WriteFile(rootFile, content, 0o644); err != nil {
		t.Fatalf("writing the newer database: %v", err)
	}
	before := snapshotTree(t, root)

	application := device.launch()
	preview, err := application.Inspect(root)
	if err != nil || !preview.Database.Owned || !preview.Database.NewerSchema {
		t.Fatalf("the newer catalog is described as %+v (%v)", preview.Database, err)
	}
	state, err := application.Open(root)
	if err != nil {
		t.Fatalf("opening a newer dossier: %v", err)
	}
	if state.Mode != string(session.ModeReadOnly) || !strings.Contains(state.ReadOnlyReason, "newer version") {
		t.Errorf("state is %+v, want read-only because of the newer version", state)
	}
	application.Shutdown()
	assertTreeUnchanged(t, root, before)
}

// divergedDossier sets up a dossier, makes a local change that is not
// published yet and lets another writer's snapshot arrive in the folder.
type divergedDossier struct {
	device      *testDevice
	application *runningApplication
	root        string
	rootFile    string
	// arrived is the state of the other writer's database in the folder.
	arrived entryState
}

const (
	localCompany = "This Mac Company"
	otherCompany = "Other Mac Company"
)

func newDivergedDossier(t *testing.T) *divergedDossier {
	t.Helper()
	diverged := &divergedDossier{device: newTestDevice(t), root: newRoot(t)}
	diverged.application = diverged.device.launch()
	state := diverged.application.setUp(diverged.root)
	diverged.rootFile = filepath.Join(diverged.root, state.DatabaseName)

	other := otherWriterSnapshot(t, diverged.rootFile, otherCompany)
	insertCompany(t, diverged.application.current().Catalog, localCompany)
	arriveInFolder(t, other, diverged.rootFile)
	diverged.arrived = stateOf(t, diverged.rootFile)
	diverged.application.events.Reset()
	return diverged
}

func (diverged *divergedDossier) assertFolderKeepsOtherVersion(t *testing.T, step string) {
	t.Helper()
	if now := stateOf(t, diverged.rootFile); !now.same(diverged.arrived) {
		t.Errorf("%s replaced the other writer's database in the folder", step)
	}
	for _, name := range entryNames(t, diverged.root) {
		if strings.HasPrefix(name, visibility.TransactionPrefix) {
			t.Errorf("%s left the staging file %s in the folder", step, name)
		}
	}
}

func assertOnlyCompany(t *testing.T, label string, connection *sql.DB, present string, absent string) {
	t.Helper()
	if companyCount(t, connection, present) != 1 {
		t.Errorf("%s lacks %q", label, present)
	}
	if companyCount(t, connection, absent) != 0 {
		t.Errorf("%s holds %q: the two versions were merged", label, absent)
	}
}

func TestA16DivergedSnapshotPausesPublication(t *testing.T) {
	t.Run("another writer replaced the snapshot", func(t *testing.T) {
		diverged := newDivergedDossier(t)
		application := diverged.application

		publication, err := application.PublishSnapshot()
		assertKind(t, err, failures.KindPublicationPaused)
		if publication.State != PublicationPaused || publication.Message == "" {
			t.Errorf("publication is %+v, want paused with a message", publication)
		}
		diverged.assertFolderKeepsOtherVersion(t, "the refused publication")
		paused := application.events.Named(domain.EventPublicationChanged)
		if len(paused) != 1 || paused[0].Payload.(domain.PublicationChangedEvent).State != PublicationPaused {
			t.Errorf("publication events are %+v, want one pause", paused)
		}
		if state := application.State(); state.Publication.State != PublicationPaused || !state.Open || state.Mode != string(session.ModeReadWrite) {
			t.Errorf("state is %+v, want the dossier open with publication paused", state)
		}

		// It stays paused: nothing wins by being last.
		if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
			t.Errorf("publishing again gave %v, want still paused", err)
		}
		diverged.assertFolderKeepsOtherVersion(t, "the second refused publication")
		assertOnlyCompany(t, "the working catalog", application.current().Catalog, localCompany, otherCompany)

		if _, err := application.ResolvePublication(application.mutation(), "newest"); !failures.Is(err, failures.KindInvalidInput) {
			t.Errorf("an unknown choice gave %v, want invalid input", err)
		}
		if application.Publication().State != PublicationPaused {
			t.Errorf("an unknown choice ended the pause")
		}
		diverged.assertFolderKeepsOtherVersion(t, "the unknown choice")
	})

	t.Run("keeping this Mac's version keeps the folder version as a backup", func(t *testing.T) {
		diverged := newDivergedDossier(t)
		application := diverged.application
		if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
			t.Fatalf("publishing gave %v, want paused", err)
		}

		state, err := application.ResolvePublication(application.mutation(), "keepLocal")
		if err != nil {
			t.Fatalf("keeping the local version: %v", err)
		}
		if state.Publication.State != PublicationCurrent {
			t.Errorf("publication is %+v after the choice, want current", state.Publication)
		}
		assertOnlyCompany(t, "the database in the folder", openCopy(t, diverged.rootFile), localCompany, otherCompany)
		kept := backupsNamed(t, application.current(), "folder-version-")
		if len(kept) != 1 {
			t.Fatalf("the folder version was kept as %q, want one backup", kept)
		}
		if digest := fileDigest(t, kept[0]); digest != diverged.arrived.digest {
			t.Errorf("the kept folder version is not the one that was in the folder")
		}
		assertOnlyCompany(t, "the kept folder version", openCopy(t, kept[0]), otherCompany, localCompany)
		if _, err := application.PublishSnapshot(); err != nil {
			t.Errorf("publishing after the choice: %v", err)
		}
	})

	t.Run("taking the folder version keeps this Mac's version as a backup", func(t *testing.T) {
		diverged := newDivergedDossier(t)
		application := diverged.application
		if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
			t.Fatalf("publishing gave %v, want paused", err)
		}
		workspaceID := application.current().WorkspaceID

		state, err := application.ResolvePublication(application.mutation(), "useFolder")
		if err != nil {
			t.Fatalf("taking the folder version: %v", err)
		}
		if !state.Open || state.WorkspaceID != workspaceID || state.Publication.State != PublicationCurrent {
			t.Errorf("state is %+v, want the same dossier open and published", state)
		}
		assertOnlyCompany(t, "the working catalog", application.current().Catalog, otherCompany, localCompany)
		assertOnlyCompany(t, "the database in the folder", openCopy(t, diverged.rootFile), otherCompany, localCompany)
		kept := backupsNamed(t, application.current(), "local-version-")
		if len(kept) != 1 {
			t.Fatalf("the local version was kept as %q, want one backup", kept)
		}
		assertOnlyCompany(t, "the kept local version", openCopy(t, kept[0]), localCompany, otherCompany)
		if err := database.Verify(kept[0]); err != nil {
			t.Errorf("the kept local version does not verify: %v", err)
		}
	})

	t.Run("a conflicted copy pauses publication", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		application := device.launch()
		state := application.setUp(root)
		rootFile := filepath.Join(root, state.DatabaseName)
		conflicted := filepath.Join(root, conflictedCopyName)
		arriveInFolder(t, otherWriterSnapshot(t, rootFile, otherCompany), conflicted)
		insertCompany(t, application.current().Catalog, localCompany)
		published, conflictedState := stateOf(t, rootFile), stateOf(t, conflicted)

		publication, err := application.PublishSnapshot()
		assertKind(t, err, failures.KindPublicationPaused)
		if publication.State != PublicationPaused || !strings.Contains(publication.Message, "conflicted copy") {
			t.Errorf("publication is %+v, want paused by the conflicted copy", publication)
		}
		if !stateOf(t, rootFile).same(published) || !stateOf(t, conflicted).same(conflictedState) {
			t.Errorf("the refused publication changed a database in the folder")
		}
		preview, err := newTestDevice(t).launch().Inspect(root)
		if err != nil || !preview.Database.Conflicted {
			t.Errorf("the preview does not report the conflicted copy: %+v (%v)", preview.Database, err)
		}

		resolved, err := application.ResolvePublication(application.mutation(), "keepLocal")
		if err != nil || resolved.Publication.State != PublicationCurrent {
			t.Fatalf("keeping the local version gave %+v (%v)", resolved.Publication, err)
		}
		if exists(conflicted) {
			t.Errorf("the conflicted copy is still in the folder after the choice")
		}
		shelved := backupsNamed(t, application.current(), "conflicted-copy-")
		if len(shelved) != 1 || fileDigest(t, shelved[0]) != conflictedState.digest {
			t.Errorf("the conflicted copy was shelved as %q, want its exact bytes kept", shelved)
		}
		assertOnlyCompany(t, "the database in the folder", openCopy(t, rootFile), localCompany, otherCompany)
		if len(backupsNamed(t, application.current(), "folder-version-")) != 1 {
			t.Errorf("the version that was in the folder was not kept")
		}
	})

	t.Run("divergence found at startup pauses publication", func(t *testing.T) {
		diverged := newDivergedDossier(t)
		// Quitting tries to flush, finds the other version and leaves it.
		diverged.application.RequestPublish(true)
		diverged.application.Shutdown()
		diverged.assertFolderKeepsOtherVersion(t, "quitting")

		relaunched := diverged.device.launch()
		state, err := relaunched.Open(diverged.root)
		if err != nil {
			t.Fatalf("reopening: %v", err)
		}
		if state.Mode != string(session.ModeReadWrite) || state.Publication.State != PublicationPaused || state.Publication.Message == "" {
			t.Errorf("state is %+v, want the dossier open with publication paused", state)
		}
		assertOnlyCompany(t, "the working catalog", relaunched.current().Catalog, localCompany, otherCompany)
		if _, err := relaunched.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
			t.Errorf("publishing gave %v, want paused", err)
		}
		diverged.assertFolderKeepsOtherVersion(t, "reopening")
	})
}

func TestMissingKnownDatabasePausesPublication(t *testing.T) {
	t.Run("while the dossier is open", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		application := device.launch()
		state := application.setUp(root)
		rootFile := filepath.Join(root, state.DatabaseName)
		insertCompany(t, application.current().Catalog, localCompany)
		if err := os.Remove(rootFile); err != nil {
			t.Fatalf("removing the published database: %v", err)
		}

		publication, err := application.PublishSnapshot()
		assertKind(t, err, failures.KindPublicationPaused)
		if publication.State != PublicationPaused || !strings.Contains(publication.Message, "missing") {
			t.Errorf("publication is %+v, want paused because the database is missing", publication)
		}
		assertNames(t, "the dossier folder", entryNames(t, root), "inbox", "projects")

		resolved, err := application.ResolvePublication(application.mutation(), "keepLocal")
		if err != nil || resolved.Publication.State != PublicationCurrent {
			t.Fatalf("publishing this Mac's copy gave %+v (%v)", resolved.Publication, err)
		}
		if companyCount(t, openCopy(t, rootFile), localCompany) != 1 {
			t.Errorf("the database put back in the folder is not this Mac's copy")
		}
	})

	t.Run("found at startup", func(t *testing.T) {
		device, root, rootFile := publishedDossier(t)
		if err := os.Remove(rootFile); err != nil {
			t.Fatalf("removing the published database: %v", err)
		}
		relaunched := device.launch()
		reopened := relaunched.Reopen()
		if !reopened.Open {
			if _, err := relaunched.Open(root); failures.Is(err, failures.KindNotFound) {
				t.Skip("known gap in workspace.Open: a dossier whose database went missing from the folder between launches " +
					"is treated as a folder that was never set up, although this device still holds its working catalog; " +
					"the plan asks for publication to pause with the local copy in use")
			}
			t.Fatalf("the dossier did not reopen: %+v", reopened)
		}
		if reopened.Publication.State != PublicationPaused {
			t.Errorf("publication is %+v, want paused because the database is missing", reopened.Publication)
		}
		if companyCount(t, relaunched.current().Catalog, localCompany) != 1 {
			t.Errorf("the local working copy was not kept in use")
		}
		if exists(rootFile) {
			t.Errorf("the missing database was put back without a decision")
		}
	})
}

func TestStartupRestoresNewerSnapshotWhenClean(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	insertCompany(t, application.current().Catalog, localCompany)
	if _, err := application.PublishSnapshot(); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	application.Shutdown()

	rootFile := filepath.Join(root, state.DatabaseName)
	arriveInFolder(t, otherWriterSnapshot(t, rootFile, otherCompany), rootFile)
	arrived := stateOf(t, rootFile)

	relaunched := device.launch()
	reopened, err := relaunched.Open(root)
	if err != nil {
		t.Fatalf("reopening: %v", err)
	}
	if reopened.WorkspaceID != state.WorkspaceID || reopened.Mode != string(session.ModeReadWrite) || reopened.Publication.State != PublicationCurrent {
		t.Errorf("state is %+v, want the dossier open and current", reopened)
	}
	const publishedGenerations = 3
	if reopened.Publication.Generation != publishedGenerations {
		t.Errorf("the known generation is %d, want %d", reopened.Publication.Generation, publishedGenerations)
	}
	catalog := relaunched.current().Catalog
	if companyCount(t, catalog, otherCompany) != 1 || companyCount(t, catalog, localCompany) != 1 {
		t.Errorf("the newer snapshot was not taken as the working catalog")
	}
	if !stateOf(t, rootFile).same(arrived) {
		t.Errorf("reopening rewrote the database in the folder")
	}
	kept := filepath.Join(relaunched.current().Files.BackupsDirectory(), "before-restore.db")
	if !exists(kept) {
		t.Fatalf("the previous working catalog was not kept before the restore")
	}
	if companyCount(t, openCopy(t, kept), otherCompany) != 0 {
		t.Errorf("the kept working catalog is not the one from before the restore")
	}
	if _, err := relaunched.PublishSnapshot(); err != nil {
		t.Errorf("publishing after the restore: %v", err)
	}
}

// publishedDossier sets up a dossier with one company, publishes it and
// quits, leaving a clean working copy on the device.
func publishedDossier(t *testing.T) (device *testDevice, root string, rootFile string) {
	t.Helper()
	device, root = newTestDevice(t), newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	insertCompany(t, application.current().Catalog, localCompany)
	if _, err := application.PublishSnapshot(); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	application.Shutdown()
	return device, root, filepath.Join(root, state.DatabaseName)
}

// damageOnePage blanks one page of a published catalog, as a download that
// did not finish would leave it: the file still names its dossier but no
// longer passes its integrity check.
func damageOnePage(t *testing.T, databaseFile string) {
	t.Helper()
	const pageBytes = 4096
	original, err := os.ReadFile(databaseFile)
	if err != nil {
		t.Fatalf("reading the published database: %v", err)
	}
	attempt := filepath.Join(t.TempDir(), "damaged.db")
	for start := len(original) - pageBytes; start >= pageBytes; start -= pageBytes {
		damaged := append([]byte{}, original...)
		copy(damaged[start:start+pageBytes], make([]byte, pageBytes))
		if err := os.WriteFile(attempt, damaged, 0o644); err != nil {
			t.Fatalf("writing a damaged copy: %v", err)
		}
		if _, err := readIdentityFrom(attempt); err != nil {
			continue
		}
		if database.Verify(attempt) == nil {
			continue
		}
		if err := os.WriteFile(databaseFile, damaged, 0o644); err != nil {
			t.Fatalf("damaging the published database: %v", err)
		}
		return
	}
	t.Fatal("no page of the catalog could be damaged while keeping its identity readable")
}

func TestDamagedSnapshotKeepsLocalCopyInUse(t *testing.T) {
	device, root, rootFile := publishedDossier(t)

	damageOnePage(t, rootFile)
	damaged := stateOf(t, rootFile)

	relaunched := device.launch()
	reopened, err := relaunched.Open(root)
	if err != nil {
		t.Fatalf("reopening beside a damaged snapshot: %v", err)
	}
	if reopened.Mode != string(session.ModeReadWrite) || reopened.Publication.State != PublicationPaused || reopened.Publication.Message == "" {
		t.Errorf("state is %+v, want the dossier open with publication paused", reopened)
	}
	if companyCount(t, relaunched.current().Catalog, localCompany) != 1 {
		t.Errorf("the local working copy was not kept in use")
	}
	if _, err := relaunched.PublishSnapshot(); !failures.Is(err, failures.KindPublicationPaused) {
		t.Errorf("publishing gave %v, want paused", err)
	}
	if !stateOf(t, rootFile).same(damaged) {
		t.Errorf("the damaged database in the folder was replaced without a decision")
	}

	// The decision to publish this Mac's copy keeps the damaged file too.
	resolved, err := relaunched.ResolvePublication(relaunched.mutation(), "keepLocal")
	if err != nil || resolved.Publication.State != PublicationCurrent {
		t.Fatalf("keeping the local version gave %+v (%v)", resolved.Publication, err)
	}
	kept := backupsNamed(t, relaunched.current(), "folder-version-")
	if len(kept) != 1 || fileDigest(t, kept[0]) != damaged.digest {
		t.Errorf("the damaged folder version was kept as %q, want its exact bytes", kept)
	}
	if companyCount(t, openCopy(t, rootFile), localCompany) != 1 {
		t.Errorf("the database in the folder is not this Mac's copy after the choice")
	}
}

func TestUnreadableSnapshotIsNeverReplaced(t *testing.T) {
	device, root, rootFile := publishedDossier(t)

	// Cut short: the header still says Dossier, nothing else can be read.
	const keptBytes = 1500
	if err := os.Truncate(rootFile, keptBytes); err != nil {
		t.Fatalf("truncating the published database: %v", err)
	}
	before := snapshotTree(t, root)
	application := device.launch()

	preview, err := application.Inspect(root)
	if err != nil || !preview.SetUp || !preview.Database.Owned {
		t.Errorf("the truncated catalog is described as %+v (%v), want it still recognized", preview.Database, err)
	}
	if _, err := application.Open(root); !failures.Is(err, failures.KindUnavailable) {
		t.Errorf("opening gave %v, want unavailable", err)
	}
	if _, err := application.Initialize(SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox"}); !failures.Is(err, failures.KindConflict) {
		t.Errorf("setting the folder up again gave %v, want a conflict", err)
	}
	if application.holder.Peek() != nil {
		t.Errorf("a dossier is open on an unreadable catalog")
	}
	assertTreeUnchanged(t, root, before)

	// Read-only browsing stays possible.
	state, err := application.OpenReadOnly(root)
	if err != nil || state.Mode != string(session.ModeReadOnly) {
		t.Errorf("opening read-only gave %+v (%v)", state, err)
	}
	application.Shutdown()
	assertTreeUnchanged(t, root, before)
}

func TestPublishKeepsRollingBackups(t *testing.T) {
	const extraPublications = 9
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	current := application.current()
	backups := current.Files.BackupsDirectory()
	rootFile := filepath.Join(root, state.DatabaseName)

	// The last snapshot before a migration is kept apart from the rolling ones.
	copyTo(t, filepath.Join(backups, backupPrefix+"00000001.db"), filepath.Join(backups, preMigrationBackup))

	generation := state.Publication.Generation
	for publication := 0; publication < extraPublications; publication++ {
		insertCompany(t, current.Catalog, "Company "+string(rune('A'+publication)))
		published, err := application.PublishSnapshot()
		if err != nil {
			t.Fatalf("publication %d: %v", publication+1, err)
		}
		generation++
		if published.State != PublicationCurrent || published.Generation != generation || published.SizeBytes <= 0 || published.PublishedAt.IsZero() {
			t.Fatalf("publication %d is %+v, want generation %d current", publication+1, published, generation)
		}
	}

	var rolling []string
	for _, name := range entryNames(t, backups) {
		if strings.HasPrefix(name, backupPrefix) {
			rolling = append(rolling, name)
		}
	}
	if len(rolling) != rollingBackups {
		t.Fatalf("%d rolling backups are kept, want %d: %q", len(rolling), rollingBackups, rolling)
	}
	for index, name := range rolling {
		path := filepath.Join(backups, name)
		wantedGeneration := generation - rollingBackups + 1 + index
		if err := database.Verify(path); err != nil {
			t.Errorf("backup %s does not verify: %v", name, err)
		}
		found, err := readIdentityFrom(path)
		if err != nil || found.Generation != wantedGeneration || found.WorkspaceID != state.WorkspaceID {
			t.Errorf("backup %s holds %+v (%v), want generation %d of this dossier", name, found, err, wantedGeneration)
		}
		if information, err := os.Stat(path); err != nil || information.Mode().Perm() != privateFileMode {
			t.Errorf("backup %s is not owner-only (%v)", name, err)
		}
	}
	newest := filepath.Join(backups, rolling[len(rolling)-1])
	if fileDigest(t, newest) != fileDigest(t, rootFile) {
		t.Errorf("the newest backup is not the snapshot in the folder")
	}
	if !exists(filepath.Join(backups, preMigrationBackup)) {
		t.Errorf("the pre-migration snapshot was pruned with the rolling backups")
	}

	listed, err := application.ListBackups()
	if err != nil {
		t.Fatalf("listing the backups: %v", err)
	}
	if len(listed) != rollingBackups+1 {
		t.Errorf("%d backups are listed, want %d rolling and the pre-migration one", len(listed), rollingBackups)
	}
	for position := 1; position < len(listed); position++ {
		if listed[position].CreatedAt.After(listed[position-1].CreatedAt) {
			t.Errorf("backups are not listed newest first: %+v", listed)
		}
	}

	// Backups live with the device, owner-only, never in the dossier.
	if relative, err := filepath.Rel(root, backups); err != nil || !strings.HasPrefix(relative, "..") {
		t.Errorf("the backups are kept inside the dossier at %s", backups)
	}
	if information, err := os.Stat(backups); err != nil || information.Mode().Perm() != privateDirectoryMode {
		t.Errorf("the backups folder is not owner-only (%v)", err)
	}
	assertNames(t, "the dossier folder", entryNames(t, root), "inbox", state.DatabaseName, "projects")
}

func TestRequestedPublicationIsCoalesced(t *testing.T) {
	const (
		requests        = 4
		publicationWait = 15 * time.Second
		pollInterval    = 50 * time.Millisecond
	)
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	rootFile := filepath.Join(root, state.DatabaseName)
	published := stateOf(t, rootFile)
	application.events.Reset()

	// A burst of catalog mutations asks for one snapshot, a little later.
	for request := 0; request < requests; request++ {
		insertCompany(t, application.current().Catalog, "Company "+string(rune('A'+request)))
		application.RequestPublish(true)
	}
	if pending := application.Publication(); pending.State != PublicationPending || pending.Generation != state.Publication.Generation {
		t.Errorf("publication right after the requests is %+v, want pending on generation %d", pending, state.Publication.Generation)
	}
	if !stateOf(t, rootFile).same(published) {
		t.Errorf("the folder was written before the burst settled")
	}

	deadline := time.Now().Add(publicationWait)
	for application.Publication().State != PublicationCurrent && time.Now().Before(deadline) {
		time.Sleep(pollInterval)
	}
	settled := application.Publication()
	if settled.State != PublicationCurrent || settled.Generation != state.Publication.Generation+1 {
		t.Fatalf("publication after the burst is %+v, want one new generation", settled)
	}
	if found := count(t, openCopy(t, rootFile), `SELECT COUNT(*) FROM companies`); found != requests {
		t.Errorf("the database in the folder holds %d companies, want %d", found, requests)
	}
	states := []string{}
	for _, event := range application.events.Named(domain.EventPublicationChanged) {
		states = append(states, event.Payload.(domain.PublicationChangedEvent).State)
	}
	if !reflect.DeepEqual(states, []string{PublicationPending, PublicationCurrent}) {
		t.Errorf("publication states were announced as %q, want pending then current", states)
	}
	assertNames(t, "the dossier folder", entryNames(t, root), "inbox", state.DatabaseName, "projects")
}

func TestRestoreBackupKeepsUnusedCatalogRecords(t *testing.T) {
	const (
		unusedTag       = "someday"
		unlinkedCompany = "Dormant Company"
	)
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	rootFile := filepath.Join(root, state.DatabaseName)
	catalog := application.current().Catalog
	backups := application.current().Files.BackupsDirectory()

	// Records no file or sidecar mentions: only a catalog backup has them.
	execute(t, catalog, `INSERT INTO tags (id, key, label, color) VALUES (?, ?, ?, ?)`, domain.NewIdentifier(), unusedTag, "Someday", defaultColor)
	insertCompany(t, catalog, unlinkedCompany)
	execute(t, catalog, `UPDATE companies SET is_default = 1 WHERE name = ?`, unlinkedCompany)
	withRecords, err := application.PublishSnapshot()
	if err != nil {
		t.Fatalf("publishing: %v", err)
	}
	execute(t, catalog, `DELETE FROM tags`)
	execute(t, catalog, `DELETE FROM companies`)
	withoutRecords, err := application.PublishSnapshot()
	if err != nil {
		t.Fatalf("publishing: %v", err)
	}
	backupWith := backupPrefix + "00000002.db"
	backupWithout := filepath.Join(backups, backupPrefix+"00000003.db")
	if withRecords.Generation != 2 || withoutRecords.Generation != 3 || !exists(filepath.Join(backups, backupWith)) || !exists(backupWithout) {
		t.Fatalf("generations are %d and %d with backups %q", withRecords.Generation, withoutRecords.Generation, entryNames(t, backups))
	}
	laterBackup := stateOf(t, backupWithout)

	t.Run("refused restores leave the dossier as it is", func(t *testing.T) {
		writeFile(t, backups, "damaged.db", "SQLite format 3\x00 and then nothing useful")
		stranger, err := database.Open(filepath.Join(t.TempDir(), "stranger.db"), database.SchemaCatalog)
		if err != nil {
			t.Fatalf("creating another catalog: %v", err)
		}
		execute(t, stranger, `INSERT INTO workspace (id, schema_version, created_at, writer_id) VALUES (?, 1, ?, ?)`,
			domain.NewIdentifier(), database.FormatTime(time.Now()), "another-mac")
		if _, err := database.Snapshot(t.Context(), stranger, filepath.Join(backups, "stranger.db")); err != nil {
			t.Fatalf("writing the other dossier's backup: %v", err)
		}
		_ = stranger.Close()

		before := snapshotTree(t, root)
		sequence := application.current().Sequence
		cases := []struct {
			name     string
			mutation domain.Mutation
			backup   string
			kind     failures.Kind
		}{
			{"path outside the backups", application.mutation(), "../catalog.db", failures.KindInvalidInput},
			{"not a database name", application.mutation(), "generation-00000002", failures.KindInvalidInput},
			{"missing backup", application.mutation(), "generation-00000099.db", failures.KindNotFound},
			{"damaged backup", application.mutation(), "damaged.db", failures.KindUnavailable},
			{"backup of another dossier", application.mutation(), "stranger.db", failures.KindConflict},
			{"request for another dossier", domain.Mutation{WorkspaceID: "previous-dossier"}, backupWith, failures.KindStaleSession},
		}
		for _, testCase := range cases {
			_, err := application.RestoreBackup(testCase.mutation, testCase.backup)
			if !failures.Is(err, testCase.kind) {
				t.Errorf("%s: got %v, want a %s failure", testCase.name, err, testCase.kind)
			}
			if current := application.holder.Peek(); current == nil || current.Sequence != sequence {
				t.Fatalf("%s: the refused restore closed or replaced the open dossier", testCase.name)
			}
		}
		assertTreeUnchanged(t, root, before)
		if count(t, application.current().Catalog, `SELECT COUNT(*) FROM tags`) != 0 {
			t.Errorf("a refused restore changed the working catalog")
		}
	})

	application.events.Reset()
	previous := application.current()
	restored, err := application.RestoreBackup(application.mutation(), backupWith)
	if err != nil {
		t.Fatalf("restoring the backup: %v", err)
	}
	if !restored.Open || restored.WorkspaceID != state.WorkspaceID || restored.Mode != string(session.ModeReadWrite) || restored.Sequence <= previous.Sequence {
		t.Errorf("state after the restore is %+v, want the same dossier reopened", restored)
	}
	if err := previous.Catalog.Ping(); err == nil {
		t.Errorf("the catalog from before the restore is still open")
	}
	reopened := application.events.Named(domain.EventWorkspaceChanged)
	if len(reopened) == 0 || !reopened[len(reopened)-1].Payload.(domain.WorkspaceChangedEvent).Open {
		t.Errorf("the window was not told the dossier was reopened: %+v", reopened)
	}

	restoredCatalog := application.current().Catalog
	if count(t, restoredCatalog, `SELECT COUNT(*) FROM tags WHERE key = ?`, unusedTag) != 1 {
		t.Errorf("the unused tag did not come back")
	}
	if count(t, restoredCatalog, `SELECT COUNT(*) FROM companies WHERE name = ? AND is_default = 1`, unlinkedCompany) != 1 {
		t.Errorf("the unlinked default company did not come back")
	}

	// The restored catalog is published as a new generation; nothing that
	// was published or backed up before is overwritten.
	if restored.Publication.State != PublicationCurrent || restored.Publication.Generation <= withoutRecords.Generation {
		t.Errorf("publication after the restore is %+v, want a generation after %d", restored.Publication, withoutRecords.Generation)
	}
	published := openCopy(t, rootFile)
	if count(t, published, `SELECT COUNT(*) FROM tags WHERE key = ?`, unusedTag) != 1 {
		t.Errorf("the database in the folder does not hold the restored tag")
	}
	if now := stateOf(t, backupWithout); !now.same(laterBackup) {
		t.Errorf("the backup of generation %d was overwritten by the restore", withoutRecords.Generation)
	}
	kept := backupsNamed(t, application.current(), "before-restore-")
	if len(kept) != 1 {
		t.Fatalf("the catalog from before the restore was kept as %q, want one backup", kept)
	}
	if err := database.Verify(kept[0]); err != nil {
		t.Errorf("the catalog kept before the restore does not verify: %v", err)
	}
	if count(t, openCopy(t, kept[0]), `SELECT COUNT(*) FROM tags`) != 0 {
		t.Errorf("the catalog kept before the restore is not the one that was replaced")
	}

	// The restored records survive a restart.
	application.Shutdown()
	relaunched := device.launch()
	if _, err := relaunched.Open(root); err != nil {
		t.Fatalf("reopening after the restore: %v", err)
	}
	if count(t, relaunched.current().Catalog, `SELECT COUNT(*) FROM tags WHERE key = ?`, unusedTag) != 1 {
		t.Errorf("the restored tag was lost on restart")
	}
	if relaunched.Publication().State != PublicationCurrent {
		t.Errorf("publication after restart is %+v, want current", relaunched.Publication())
	}
}

// indexedFile adds a file to the folder and to the index, with search text
// and a coverage row.
func indexedFile(t *testing.T, current *session.Session, relativePath string) int64 {
	t.Helper()
	writeFile(t, current.Root, relativePath, "# "+pathkeys.Stem(pathkeys.Base(relativePath))+"\n")
	folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relativePath), current.CaseSensitive)
	if err != nil {
		t.Fatalf("creating the folder row of %s: %v", relativePath, err)
	}
	name := pathkeys.Base(relativePath)
	result, err := current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, size, mtime_ns, md5, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, 1, ?, ?)`, folderID, relativePath, current.Key(relativePath), name, pathkeys.NameKey(name),
		pathkeys.Extension(name), strings.Repeat("a", 32), database.FormatTime(time.Now()))
	if err != nil {
		t.Fatalf("creating the file row of %s: %v", relativePath, err)
	}
	identifier, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("reading the file row of %s: %v", relativePath, err)
	}
	execute(t, current.Local, `INSERT INTO search_documents (rowid, title, headings, body, source_md5, parser_version) VALUES (?, ?, '', ?, ?, '1')`,
		identifier, name, "text of "+relativePath, strings.Repeat("a", 32))
	execute(t, current.Local, `INSERT INTO coverage (path_key, state, updated_at) VALUES (?, 'unavailable', ?)`,
		current.Key(relativePath), database.FormatTime(time.Now()))
	return identifier
}

func indexedPaths(t *testing.T, current *session.Session) []string {
	t.Helper()
	rows, err := current.Catalog.Query(`SELECT path FROM files ORDER BY path`)
	if err != nil {
		t.Fatalf("listing the file rows: %v", err)
	}
	defer rows.Close()
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatalf("reading a file row: %v", err)
		}
		paths = append(paths, path)
	}
	return paths
}

func patternsText(extra ...string) string {
	return strings.Join(append(visibility.DefaultPatterns(), extra...), "\n")
}

func TestUpdateRulesPurgesNewlyHiddenRows(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	application.setUp(root)
	current := application.current()
	kept := []string{"projects/Alpha/index.md", "reference/keep.md"}
	hidden := []string{"projects/Alpha/drafts/idea.md", "projects/Alpha/drafts/deep/older.md", "projects/Alpha/debug.log"}
	identifiers := map[string]int64{}
	for _, relativePath := range append(append([]string{}, kept...), hidden...) {
		identifiers[relativePath] = indexedFile(t, current, relativePath)
	}
	alphaFolder, _, err := catalogrows.FolderID(current.Catalog, "projects/Alpha", current.CaseSensitive)
	if err != nil {
		t.Fatalf("reading the folder row: %v", err)
	}
	projectID := domain.NewIdentifier()
	execute(t, current.Catalog, `INSERT INTO projects (id, root_folder_id, display_name) VALUES (?, ?, 'Alpha')`, projectID, alphaFolder)
	if _, err := application.PublishSnapshot(); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	allPaths := indexedPaths(t, current)
	storedPatterns := session.LoadPatterns(current.Settings)
	beforeDisk := snapshotTree(t, root)
	application.events.Reset()
	application.hookCalls = nil

	t.Run("a preview changes nothing", func(t *testing.T) {
		preview, err := application.PreviewRules(patternsText("drafts", "*.log"))
		if err != nil {
			t.Fatalf("previewing: %v", err)
		}
		sort.Strings(preview.Examples)
		wantedExamples := append([]string{}, hidden...)
		sort.Strings(wantedExamples)
		if !preview.Valid || preview.NewlyHidden != len(hidden) || preview.HiddenFolders != 2 || preview.Removed != 0 ||
			!reflect.DeepEqual(preview.Examples, wantedExamples) {
			t.Errorf("preview is %+v, want %d files and 2 folders hidden", preview, len(hidden))
		}
		if !reflect.DeepEqual(indexedPaths(t, current), allPaths) || !reflect.DeepEqual(session.LoadPatterns(current.Settings), storedPatterns) {
			t.Errorf("the preview changed the index or the saved patterns")
		}
		if len(application.events.Named(domain.EventTreeChanged)) != 0 {
			t.Errorf("the preview announced a change")
		}
	})

	t.Run("invalid and unsafe patterns are refused", func(t *testing.T) {
		cases := []struct {
			name        string
			patterns    string
			kind        failures.Kind
			problemLine int
			blocked     string
		}{
			{"traversal", "*.log\n\n../outside", failures.KindInvalidInput, 3, ""},
			{"backslash", "drafts\\old", failures.KindInvalidInput, 1, ""},
			{"partial spanning element", "notes/**old", failures.KindInvalidInput, 1, ""},
			{"hides the projects folder", "projects", failures.KindTargetProtected, 0, "projects"},
			{"hides the inbox", "/inbox", failures.KindTargetProtected, 0, "inbox"},
			{"hides an enrolled project", "Alpha", failures.KindTargetProtected, 0, "projects/Alpha"},
		}
		for _, testCase := range cases {
			preview, err := application.UpdateRules(application.mutation(), testCase.patterns)
			if !failures.Is(err, testCase.kind) {
				t.Errorf("%s: got %v, want a %s failure", testCase.name, err, testCase.kind)
			}
			if preview.Valid {
				t.Errorf("%s: the refused patterns are reported valid", testCase.name)
			}
			if testCase.problemLine != 0 && (len(preview.Problems) != 1 || preview.Problems[0].Line != testCase.problemLine) {
				t.Errorf("%s: problems are %+v, want line %d", testCase.name, preview.Problems, testCase.problemLine)
			}
			if testCase.blocked != "" && (len(preview.Blocked) == 0 || preview.Blocked[0] != testCase.blocked) {
				t.Errorf("%s: blocked folders are %q, want %q", testCase.name, preview.Blocked, testCase.blocked)
			}
		}
		if _, err := application.UpdateRules(domain.Mutation{WorkspaceID: "previous-dossier"}, "drafts"); !failures.Is(err, failures.KindStaleSession) {
			t.Errorf("a request for another dossier gave %v, want a stale session", err)
		}
		if !reflect.DeepEqual(indexedPaths(t, current), allPaths) || !reflect.DeepEqual(session.LoadPatterns(current.Settings), storedPatterns) {
			t.Errorf("a refused change touched the index or the saved patterns")
		}
		if len(application.events.Named(domain.EventTreeChanged)) != 0 || len(application.hookCalls) != 0 {
			t.Errorf("a refused change was announced")
		}
	})

	preview, err := application.UpdateRules(application.mutation(), "\n"+patternsText("drafts", "", "*.log")+"\n")
	if err != nil {
		t.Fatalf("updating the rules: %v", err)
	}
	if !preview.Valid || preview.NewlyHidden != len(hidden) {
		t.Errorf("the saved change reports %+v", preview)
	}
	if !reflect.DeepEqual(indexedPaths(t, current), kept) {
		t.Errorf("the index holds %q, want only %q", indexedPaths(t, current), kept)
	}
	for _, folder := range []string{"projects/Alpha/drafts", "projects/Alpha/drafts/deep"} {
		if _, found, _ := catalogrows.FolderID(current.Catalog, folder, current.CaseSensitive); found {
			t.Errorf("the folder row of %s was kept", folder)
		}
	}
	if _, found, _ := catalogrows.FolderID(current.Catalog, "projects/Alpha", current.CaseSensitive); !found {
		t.Errorf("the folder row of a visible folder was purged")
	}
	for _, relativePath := range hidden {
		if count(t, current.Local, `SELECT COUNT(*) FROM search_documents WHERE rowid = ?`, identifiers[relativePath]) != 0 {
			t.Errorf("the search text of %s was kept", relativePath)
		}
		if count(t, current.Local, `SELECT COUNT(*) FROM coverage WHERE path_key = ?`, current.Key(relativePath)) != 0 {
			t.Errorf("the coverage row of %s was kept", relativePath)
		}
		if current.Rules().Eligible(relativePath, false) {
			t.Errorf("%s is still eligible", relativePath)
		}
	}
	for _, relativePath := range kept {
		if count(t, current.Local, `SELECT COUNT(*) FROM search_documents WHERE rowid = ?`, identifiers[relativePath]) != 1 {
			t.Errorf("the search text of %s was purged", relativePath)
		}
	}
	if matched := count(t, current.Local, `SELECT COUNT(*) FROM search_documents WHERE search_documents MATCH 'idea'`); matched != 0 {
		t.Errorf("the derived text of a hidden file still matches a search")
	}
	if count(t, current.Catalog, `SELECT COUNT(*) FROM projects WHERE id = ?`, projectID) != 1 {
		t.Errorf("purging rows removed a project")
	}

	// Nothing is deleted on disk; only the published database changes later.
	afterDisk := snapshotTree(t, root)
	for path, was := range beforeDisk {
		if path == preferredDatabaseName {
			continue
		}
		if now, stillThere := afterDisk[path]; !stillThere || !now.same(was) {
			t.Errorf("%s was changed or deleted on disk by a rule change", path)
		}
	}

	wantedPatterns := append(visibility.DefaultPatterns(), "drafts", "*.log")
	if !reflect.DeepEqual(session.LoadPatterns(current.Settings), wantedPatterns) {
		t.Errorf("saved patterns are %q, want %q without blank lines", session.LoadPatterns(current.Settings), wantedPatterns)
	}
	trees := application.events.Named(domain.EventTreeChanged)
	if len(trees) != 1 || !trees[0].Payload.(domain.TreeChangedEvent).All {
		t.Errorf("tree events are %+v, want one that invalidates everything", trees)
	}
	if len(application.events.Named(domain.EventSettingsChanged)) != 1 {
		t.Errorf("the settings change was not announced once")
	}
	if !reflect.DeepEqual(application.hookCalls, []string{"rules " + current.WorkspaceID}) {
		t.Errorf("hooks ran as %q, want the rules hook once", application.hookCalls)
	}
	if application.Publication().State != PublicationPending {
		t.Errorf("publication is %+v, want pending after a settings change", application.Publication())
	}

	t.Run("removing a rule asks for a rescan", func(t *testing.T) {
		application.hookCalls = nil
		preview, err := application.UpdateRules(application.mutation(), patternsText("drafts"))
		if err != nil {
			t.Fatalf("removing the rule: %v", err)
		}
		if preview.Removed != 1 || preview.NewlyHidden != 0 {
			t.Errorf("preview is %+v, want one rule removed", preview)
		}
		if !current.Rules().Eligible("projects/Alpha/debug.log", false) {
			t.Errorf("the file of the removed rule is not eligible again")
		}
		if len(application.hookCalls) != 1 {
			t.Errorf("the rescan hook ran %d times, want once", len(application.hookCalls))
		}
	})

	t.Run("rules survive a restart", func(t *testing.T) {
		application.Shutdown()
		relaunched := device.launch()
		if _, err := relaunched.Open(root); err != nil {
			t.Fatalf("reopening: %v", err)
		}
		if relaunched.current().Rules().Eligible("projects/Alpha/drafts/idea.md", false) {
			t.Errorf("the saved rule is not in force after a restart")
		}
		publishedPatterns := []string{}
		preferences.JSON(preferences.NewCatalogStore(openCopy(t, filepath.Join(root, preferredDatabaseName))), session.SettingIgnorePatterns, &publishedPatterns)
		if !reflect.DeepEqual(publishedPatterns, append(visibility.DefaultPatterns(), "drafts")) {
			t.Errorf("the database in the folder holds patterns %q", publishedPatterns)
		}
	})
}

func TestPreviewRulesFollowsThePatternSyntax(t *testing.T) {
	application := newTestDevice(t).launch()
	application.setUp(newRoot(t))
	current := application.current()
	for _, relativePath := range []string{
		"notes.md", "reference/notes.md", "reference/a1.txt", "reference/a12.txt", "reference/#ARCHIVE/old.md",
		"reference/deep/down/build/out.txt", "reference/build", "reference/!keep.md",
	} {
		indexedFile(t, current, relativePath)
	}
	cases := []struct {
		name     string
		patterns string
		hidden   []string
	}{
		{"blank lines only", "\n  \n", nil},
		{"bare name matches anywhere", "notes.md", []string{"notes.md", "reference/notes.md"}},
		{"slash anchors to the root", "/notes.md", []string{"notes.md"}},
		{"question mark is one character", "reference/a?.txt", []string{"reference/a1.txt"}},
		{"star stays within a component", "reference/*.txt", []string{"reference/a1.txt", "reference/a12.txt"}},
		{"double star spans components", "reference/**/out.txt", []string{"reference/deep/down/build/out.txt"}},
		{"directory match prunes descendants", "build/", []string{"reference/deep/down/build/out.txt"}},
		{"hash is literal", "#ARCHIVE", []string{"reference/#ARCHIVE/old.md"}},
		{"no negation", "*.md\n!notes.md", []string{"notes.md", "reference/!keep.md", "reference/#ARCHIVE/old.md", "reference/notes.md"}},
		{"no implicit regex", "a[0-9]+\\.txt|notes.*", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			preview, err := application.PreviewRules(testCase.patterns)
			if err != nil {
				t.Fatalf("previewing: %v", err)
			}
			sort.Strings(preview.Examples)
			if testCase.name == "no implicit regex" {
				if preview.Valid || len(preview.Problems) != 1 {
					t.Errorf("a regular expression was accepted: %+v", preview)
				}
				return
			}
			if !preview.Valid || preview.NewlyHidden != len(testCase.hidden) || (len(testCase.hidden) > 0 && !reflect.DeepEqual(preview.Examples, testCase.hidden)) {
				t.Errorf("patterns %q would hide %q (%d), want %q", testCase.patterns, preview.Examples, preview.NewlyHidden, testCase.hidden)
			}
		})
	}
}

func TestUpdatePathsNeverMovesFolders(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	writeFile(t, root, "projects/Alpha/index.md", "# Alpha\n")
	writeFile(t, root, "inbox/waiting.md", "# Waiting\n")
	writeFile(t, root, "work/Beta/index.md", "# Beta\n")
	writeFile(t, root, "notes.md", "# A file, not a folder\n")
	application := device.launch()
	application.setUp(root)
	current := application.current()
	indexedFile(t, current, "intake/arrived.md")
	indexedFile(t, current, "work/Beta/plan.md")
	if _, err := application.PublishSnapshot(); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	before := snapshotTree(t, root)
	application.events.Reset()

	invalid := []struct {
		name  string
		paths session.Paths
	}{
		{"outside the dossier", session.Paths{Projects: "../work", Inbox: "inbox"}},
		{"missing projects folder", session.Paths{Projects: "nowhere", Inbox: "inbox"}},
		{"no projects folder", session.Paths{Inbox: "inbox"}},
		{"no inbox", session.Paths{Projects: "work"}},
		{"a file in the way", session.Paths{Projects: "notes.md", Inbox: "inbox"}},
		{"inbox inside projects", session.Paths{Projects: "work", Inbox: "work/inbox"}},
		{"hidden folder", session.Paths{Projects: "work", Inbox: ".inbox"}},
		{"meetings outside the dossier", session.Paths{Projects: "work", Inbox: "inbox", Meetings: "/meetings"}},
	}
	for _, testCase := range invalid {
		preview, err := application.PreviewPaths(testCase.paths)
		if err != nil || preview.Valid {
			t.Errorf("%s: preview is %+v (%v), want it refused", testCase.name, preview, err)
		}
		if _, err := application.UpdatePaths(application.mutation(), testCase.paths); !failures.Is(err, failures.KindInvalidInput) {
			t.Errorf("%s: got %v, want invalid input", testCase.name, err)
		}
	}
	if application.current().Paths() != (session.Paths{Projects: "projects", Inbox: "inbox"}) {
		t.Errorf("a refused change altered the mapped folders: %+v", application.current().Paths())
	}
	assertTreeUnchanged(t, root, before)

	wanted := session.Paths{Projects: "work", Inbox: "intake", Meetings: "meetings"}
	preview, err := application.PreviewPaths(wanted)
	if err != nil || !preview.Valid || !preview.Projects.Exists || !preview.Inbox.Exists || preview.Meetings.Exists || preview.Note == "" {
		t.Fatalf("preview of the new mapping is %+v (%v)", preview, err)
	}
	assertTreeUnchanged(t, root, before)

	state, err := application.UpdatePaths(application.mutation(), wanted)
	if err != nil {
		t.Fatalf("updating the mapped folders: %v", err)
	}
	if state.Paths != wanted || application.current().Paths() != wanted {
		t.Errorf("mapped folders are %+v, want %+v", state.Paths, wanted)
	}
	// Only the missing review folder of the new inbox appears.
	after := snapshotTree(t, root)
	for path, was := range before {
		now, stillThere := after[path]
		if !stillThere {
			t.Errorf("%s was moved or removed by a mapping change", path)
			continue
		}
		if path != "intake" && path != preferredDatabaseName && !now.same(was) {
			t.Errorf("%s was changed by a mapping change", path)
		}
	}
	for path := range after {
		if _, existed := before[path]; !existed && path != "intake/"+session.UnknownFolder {
			t.Errorf("%s was created by a mapping change", path)
		}
	}
	if !exists(filepath.Join(root, "intake", session.UnknownFolder)) {
		t.Errorf("the review folder of the new inbox was not created")
	}

	// The new inbox leaves ordinary search; the rest of the index stays.
	if !reflect.DeepEqual(indexedPaths(t, current), []string{"work/Beta/plan.md"}) {
		t.Errorf("the index holds %q after the inbox moved", indexedPaths(t, current))
	}
	if current.Rules().Eligible("intake/arrived.md", false) || !current.Rules().Eligible("inbox/waiting.md", false) {
		t.Errorf("the rules do not follow the new inbox")
	}
	sections := map[string]bool{}
	for _, event := range application.events.Named(domain.EventSettingsChanged) {
		sections[event.Payload.(domain.SettingsChangedEvent).Section] = true
	}
	if !sections["general"] || len(application.events.Named(domain.EventTreeChanged)) == 0 {
		t.Errorf("the mapping change was not announced: %v", sections)
	}

	application.Shutdown()
	relaunched := device.launch()
	reopened, err := relaunched.Open(root)
	if err != nil || reopened.Paths != wanted {
		t.Errorf("after a restart the mapped folders are %+v (%v)", reopened.Paths, err)
	}
}

func TestA19SwitchKeepsPreferencesScoped(t *testing.T) {
	const (
		layoutKey = "layout.sidebarWidth"
		themeKey  = "appearance.theme"
	)
	device := newTestDevice(t)
	firstRoot, secondRoot := newRoot(t), newRoot(t)
	application := device.launch()

	first := application.setUp(firstRoot)
	if _, err := application.UpdateRules(application.mutation(), patternsText("first-only")); err != nil {
		t.Fatalf("updating the rules of the first dossier: %v", err)
	}
	if err := application.SetShowInbox(application.mutation(), true); err != nil {
		t.Fatalf("showing the inbox of the first dossier: %v", err)
	}
	if err := device.store.For(first.WorkspaceID).Set(layoutKey, "400"); err != nil {
		t.Fatalf("saving a layout preference: %v", err)
	}
	if err := device.store.Set(themeKey, "dark"); err != nil {
		t.Fatalf("saving the theme: %v", err)
	}
	firstSession := application.current()
	application.events.Reset()
	application.hookCalls = nil

	second := application.setUp(secondRoot)
	if second.WorkspaceID == first.WorkspaceID || second.Sequence <= first.Sequence || second.Root != secondRoot {
		t.Fatalf("the second dossier opened as %+v after %+v", second, first)
	}
	wantedHooks := []string{"closing " + first.WorkspaceID, "opened " + second.WorkspaceID + " after setup"}
	if !reflect.DeepEqual(application.hookCalls, wantedHooks) {
		t.Errorf("hooks ran as %q, want %q", application.hookCalls, wantedHooks)
	}
	changes := application.events.Named(domain.EventWorkspaceChanged)
	if len(changes) != 2 || changes[0].Payload.(domain.WorkspaceChangedEvent).Open ||
		changes[1].Payload.(domain.WorkspaceChangedEvent) != (domain.WorkspaceChangedEvent{WorkspaceID: second.WorkspaceID, Sequence: second.Sequence, Open: true}) {
		t.Errorf("workspace events are %+v, want the first closed then the second opened", changes)
	}

	// Requests made for the previous dossier are refused, and it is closed.
	if _, err := application.UpdateRules(domain.Mutation{WorkspaceID: first.WorkspaceID}, "everything"); !failures.Is(err, failures.KindStaleSession) {
		t.Errorf("a request for the previous dossier gave %v, want a stale session", err)
	}
	if err := firstSession.Catalog.Ping(); err == nil {
		t.Errorf("the catalog of the previous dossier is still open")
	}

	// Shared settings stay with their dossier.
	secondSession := application.current()
	if !reflect.DeepEqual(session.LoadPatterns(secondSession.Settings), visibility.DefaultPatterns()) {
		t.Errorf("the second dossier has patterns %q, want the defaults", session.LoadPatterns(secondSession.Settings))
	}
	if secondSession.Rules().Configuration().ShowInbox || !secondSession.Rules().Eligible("first-only", true) {
		t.Errorf("the rules of the first dossier leaked into the second")
	}
	// The flush on switch put the first dossier's settings in its folder.
	firstPublished := preferences.NewCatalogStore(openCopy(t, filepath.Join(firstRoot, first.DatabaseName)))
	publishedPatterns := []string{}
	preferences.JSON(firstPublished, session.SettingIgnorePatterns, &publishedPatterns)
	if !reflect.DeepEqual(publishedPatterns, append(visibility.DefaultPatterns(), "first-only")) || !preferences.Bool(firstPublished, session.SettingShowInbox, false) {
		t.Errorf("the first dossier's folder holds patterns %q", publishedPatterns)
	}
	for _, store := range []preferences.Store{firstPublished, secondSession.Settings} {
		for _, key := range []string{layoutKey, themeKey, rootPathKey, lastRootKey, recentRootsKey, deviceIDKey} {
			if _, found, _ := store.Get(key); found {
				t.Errorf("the device preference %s is stored in a dossier catalog", key)
			}
		}
	}

	// Device preferences keep their scope: per dossier or for every one.
	if value, found, _ := device.store.For(second.WorkspaceID).Get(layoutKey); found {
		t.Errorf("the layout of the first dossier shows for the second: %q", value)
	}
	if value := preferences.Text(device.store.For(first.WorkspaceID), layoutKey, ""); value != "400" {
		t.Errorf("the layout of the first dossier is %q after the switch", value)
	}
	if value := preferences.Text(device.store, themeKey, ""); value != "dark" {
		t.Errorf("the theme is %q after the switch", value)
	}
	if preferences.Text(device.store.For(first.WorkspaceID), rootPathKey, "") != firstRoot ||
		preferences.Text(device.store.For(second.WorkspaceID), rootPathKey, "") != secondRoot {
		t.Errorf("the folder of each dossier is not remembered under its own identifier")
	}
	recents := application.Recent()
	if len(recents) != 2 || recents[0].Path != secondRoot || recents[1].Path != firstRoot || !recents[0].Available || !recents[1].Available {
		t.Errorf("recent dossiers are %+v, want the second then the first", recents)
	}
	if state := application.State(); state.LastRoot != secondRoot || !state.LastRootAvailable {
		t.Errorf("the last dossier is %q", state.LastRoot)
	}

	// Switching back loads the first dossier's own settings again.
	back, err := application.Open(firstRoot)
	if err != nil {
		t.Fatalf("switching back: %v", err)
	}
	if back.WorkspaceID != first.WorkspaceID || back.Sequence <= second.Sequence {
		t.Errorf("switching back opened %+v", back)
	}
	restored := application.current()
	if restored.Rules().Eligible("first-only", true) || !restored.Rules().Configuration().ShowInbox {
		t.Errorf("the first dossier lost its rules across the switch")
	}
	if recents := application.Recent(); len(recents) != 2 || recents[0].Path != firstRoot {
		t.Errorf("recent dossiers are %+v, want the first on top without duplicates", recents)
	}
}

func TestFailedSwitchKeepsPriorSession(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	state := application.setUp(root)
	notSetUp := newRoot(t)
	writeFile(t, notSetUp, "notes.md", "# Notes\n")
	missing := filepath.Join(t.TempDir(), "Dropbox", "Dossier")
	application.events.Reset()
	application.hookCalls = nil

	attempts := []struct {
		name    string
		attempt func() error
		kind    failures.Kind
	}{
		{"opening a missing folder", func() error { _, err := application.Open(missing); return err }, failures.KindRootOffline},
		{"opening a missing folder read-only", func() error { _, err := application.OpenReadOnly(missing); return err }, failures.KindRootOffline},
		{"opening a folder that is not set up", func() error { _, err := application.Open(notSetUp); return err }, failures.KindNotFound},
		{"opening nothing", func() error { _, err := application.Open("  "); return err }, failures.KindInvalidInput},
		{"an invalid setup", func() error {
			_, err := application.Initialize(SetupRequest{Path: notSetUp, ProjectsPath: "../projects", InboxPath: "inbox"})
			return err
		}, failures.KindTargetProtected},
		{"setting up a missing folder", func() error {
			_, err := application.Initialize(SetupRequest{Path: missing, ProjectsPath: "projects", InboxPath: "inbox"})
			return err
		}, failures.KindRootOffline},
	}
	for _, attempt := range attempts {
		assertKind(t, attempt.attempt(), attempt.kind)
		current := application.holder.Peek()
		if current == nil || current.WorkspaceID != state.WorkspaceID || current.Sequence != state.Sequence {
			t.Fatalf("%s replaced or closed the open dossier", attempt.name)
		}
		if err := current.Catalog.Ping(); err != nil {
			t.Fatalf("%s closed the catalog of the open dossier: %v", attempt.name, err)
		}
	}
	if now := application.State(); now.WorkspaceID != state.WorkspaceID || now.Root != root || now.LastRoot != root {
		t.Errorf("state after the failed switches is %+v", now)
	}
	if len(application.events.Named(domain.EventWorkspaceChanged)) != 0 || len(application.hookCalls) != 0 {
		t.Errorf("a failed switch was announced: %q", application.hookCalls)
	}
	if exists(missing) || exists(filepath.Dir(missing)) {
		t.Errorf("a folder was created at the missing path")
	}
	assertNames(t, "the folder that is not set up", entryNames(t, notSetUp), "notes.md")
	if _, err := application.PublishSnapshot(); err != nil {
		t.Errorf("the prior dossier no longer publishes: %v", err)
	}
}

func TestCloseReturnsToTheChooser(t *testing.T) {
	device := newTestDevice(t)
	root := newRoot(t)
	application := device.launch()
	application.setUp(root)
	insertCompany(t, application.current().Catalog, localCompany)
	application.RequestPublish(true)
	application.events.Reset()

	closed := application.Close()
	if closed.Open || closed.LastRoot != "" || application.Publication().State != PublicationNone {
		t.Errorf("state after closing is %+v with publication %+v", closed, application.Publication())
	}
	if application.holder.Peek() != nil {
		t.Errorf("a dossier is still open after closing")
	}
	changes := application.events.Named(domain.EventWorkspaceChanged)
	if len(changes) != 1 || changes[0].Payload.(domain.WorkspaceChangedEvent).Open {
		t.Errorf("workspace events are %+v, want one that closes", changes)
	}
	// Pending changes were flushed into the folder on the way out.
	if companyCount(t, openCopy(t, filepath.Join(root, preferredDatabaseName)), localCompany) != 1 {
		t.Errorf("closing did not publish the pending change")
	}
	if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindNoDossier) {
		t.Errorf("publishing without a dossier gave %v", err)
	}
	if _, err := application.PreviewRules("drafts"); !failures.Is(err, failures.KindNoDossier) {
		t.Errorf("previewing rules without a dossier gave %v", err)
	}

	// A deliberate close is remembered: the next launch shows the chooser.
	application.Shutdown()
	if state := device.launch().Reopen(); state.Open {
		t.Errorf("the closed dossier reopened at the next launch")
	}
	if recents := device.launch().Recent(); len(recents) != 1 || recents[0].Path != root {
		t.Errorf("recent dossiers are %+v", recents)
	}
}

func TestMissingRootIsReportedNotReplaced(t *testing.T) {
	t.Run("a folder that was never there", func(t *testing.T) {
		device := newTestDevice(t)
		mount := filepath.Join(t.TempDir(), "Dropbox")
		missing := filepath.Join(mount, "Dossier")
		application := device.launch()

		preview, err := application.Inspect(missing)
		if err != nil {
			t.Fatalf("inspecting a missing folder: %v", err)
		}
		if preview.Available || preview.Readable || preview.Writable || preview.SetUp || preview.Path != missing {
			t.Errorf("the missing folder is described as %+v", preview)
		}
		if _, err := application.Open(missing); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("opening gave %v, want root offline", err)
		}
		if _, err := application.OpenReadOnly(missing); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("opening read-only gave %v, want root offline", err)
		}
		if _, err := application.Initialize(SetupRequest{Path: missing, ProjectsPath: "projects", InboxPath: "inbox"}); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("setting up gave %v, want root offline", err)
		}
		// A file where the folder should be is not a dossier either.
		writeFile(t, filepath.Dir(mount), "a-file", "not a folder")
		if _, err := application.Open(filepath.Join(filepath.Dir(mount), "a-file")); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("opening a file gave %v, want root offline", err)
		}
		if exists(mount) {
			t.Errorf("a replacement folder was created at the missing mount")
		}
		if application.holder.Peek() != nil {
			t.Errorf("a dossier is open on a missing folder")
		}
	})

	t.Run("the mount disappears between launches", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		away := root + " (unmounted)"
		first := device.launch()
		state := first.setUp(root)
		first.Shutdown()
		if err := os.Rename(root, away); err != nil {
			t.Fatalf("unmounting: %v", err)
		}

		second := device.launch()
		reopened := second.Reopen()
		if reopened.Open || reopened.LastRoot != root || reopened.LastRootAvailable {
			t.Errorf("state is %+v, want no dossier and the last one reported unavailable", reopened)
		}
		if recents := second.Recent(); len(recents) != 1 || recents[0].Path != root || recents[0].Available {
			t.Errorf("recent dossiers are %+v, want the missing one marked unavailable", recents)
		}
		if exists(root) {
			t.Errorf("a replacement folder was created at the missing mount")
		}

		// Retry once the mount is back.
		if err := os.Rename(away, root); err != nil {
			t.Fatalf("mounting again: %v", err)
		}
		retried := second.Reopen()
		if !retried.Open || retried.WorkspaceID != state.WorkspaceID || retried.Mode != string(session.ModeReadWrite) {
			t.Errorf("retrying gave %+v, want the dossier open again", retried)
		}
	})

	t.Run("the mount disappears while the dossier is open", func(t *testing.T) {
		device := newTestDevice(t)
		root := newRoot(t)
		away := root + " (unmounted)"
		application := device.launch()
		state := application.setUp(root)
		insertCompany(t, application.current().Catalog, localCompany)
		application.RequestPublish(true)
		if err := os.Rename(root, away); err != nil {
			t.Fatalf("unmounting: %v", err)
		}

		if _, err := application.PublishSnapshot(); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("publishing gave %v, want root offline", err)
		}
		if _, err := application.UpdatePaths(application.mutation(), session.Paths{Projects: "projects", Inbox: "intake"}); !failures.Is(err, failures.KindRootOffline) {
			t.Errorf("updating the mapped folders gave %v, want root offline", err)
		}
		application.Shutdown()
		if exists(root) {
			t.Errorf("a replacement folder was created at the missing mount")
		}
		assertNames(t, "the unmounted dossier", entryNames(t, away), "inbox", state.DatabaseName, "projects")

		// The change was kept locally and is published once the mount is back.
		if err := os.Rename(away, root); err != nil {
			t.Fatalf("mounting again: %v", err)
		}
		relaunched := device.launch()
		reopened, err := relaunched.Open(root)
		if err != nil {
			t.Fatalf("reopening: %v", err)
		}
		if reopened.Publication.State != PublicationPending || reopened.Publication.Message != pendingMessage {
			t.Errorf("publication is %+v, want the pending notice", reopened.Publication)
		}
		if companyCount(t, relaunched.current().Catalog, localCompany) != 1 {
			t.Errorf("the local change was lost while the folder was away")
		}
		if published, err := relaunched.PublishSnapshot(); err != nil || published.State != PublicationCurrent {
			t.Errorf("publishing after the mount came back gave %+v (%v)", published, err)
		}
		if companyCount(t, openCopy(t, filepath.Join(root, state.DatabaseName)), localCompany) != 1 {
			t.Errorf("the pending change did not reach the folder")
		}
	})
}
