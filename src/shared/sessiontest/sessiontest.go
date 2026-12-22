// Package sessiontest builds a dossier session over a temporary folder for
// tests: a root with a projects folder and an inbox, the working catalog
// and the local database, without the workspace feature. Nothing leaves the
// temporary directories of the test.
package sessiontest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Default mapped folders of a test dossier.
const (
	ProjectsPath = "projects"
	InboxPath    = "inbox"
)

// Dossier is a session over a temporary folder with what a feature test
// needs around it.
type Dossier struct {
	T       testing.TB
	Root    string
	Session *session.Session
	Holder  *session.Holder
	// Device is the device preference store, in its own database.
	Device *preferences.DeviceStore
	// Events records everything published on the bus.
	Events *Recorder
}

// Option changes how the dossier is built.
type Option func(*options)

type options struct {
	mode     session.Mode
	settings map[string]any
	root     string
}

// ReadOnly builds a read-only session.
func ReadOnly() Option {
	return func(configured *options) { configured.mode = session.ModeReadOnly }
}

// WithSetting stores a catalog setting, as JSON, before the rules load.
func WithSetting(key string, value any) Option {
	return func(configured *options) { configured.settings[key] = value }
}

// AtRoot uses an existing folder as the dossier root.
func AtRoot(root string) Option {
	return func(configured *options) { configured.root = root }
}

// New builds a writable dossier with "projects" and "inbox/unknown"
// folders and makes it the open one of its holder. Everything is closed and
// removed with the test.
func New(t testing.TB, configure ...Option) *Dossier {
	t.Helper()
	configured := &options{mode: session.ModeReadWrite, settings: map[string]any{}}
	for _, option := range configure {
		option(configured)
	}
	root := configured.root
	if root == "" {
		root = filepath.Join(t.TempDir(), "dossier")
	}
	// macOS reports /private/var for /var: sessions hold the resolved path.
	for _, folder := range []string{filepath.Join(root, ProjectsPath), filepath.Join(root, InboxPath, session.UnknownFolder)} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatalf("creating %s: %v", folder, err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	paths, err := applicationpaths.ResolveAt(t.TempDir())
	if err != nil {
		t.Fatalf("resolving the application paths: %v", err)
	}
	files, err := paths.Workspace("test-workspace")
	if err != nil {
		t.Fatalf("creating the workspace folder: %v", err)
	}
	catalog, err := database.Open(files.CatalogFile(), database.SchemaCatalog)
	if err != nil {
		t.Fatalf("opening the catalog: %v", err)
	}
	// Feature tests start from an empty entity list; the seeded "Personal"
	// default is tested with the migrations.
	if _, err := catalog.Exec(`DELETE FROM entities`); err != nil {
		t.Fatalf("emptying the entities: %v", err)
	}
	local, err := database.Open(files.LocalFile(), database.SchemaLocal)
	if err != nil {
		t.Fatalf("opening the local database: %v", err)
	}
	index, err := database.OpenIndex(files.ReadOnlyIndexFile())
	if err != nil {
		t.Fatalf("opening the content index: %v", err)
	}
	device, err := database.Open(paths.DeviceDatabaseFile(), database.SchemaDevice)
	if err != nil {
		t.Fatalf("opening the device database: %v", err)
	}
	current := &session.Session{
		WorkspaceID: "test-workspace", Root: root, Mode: configured.mode, Catalog: catalog, Index: index, Local: local,
		Settings: preferences.NewCatalogStore(catalog), DatabaseName: "index.db",
		CaseSensitive: atomicfile.CaseSensitive(root), Files: files,
	}
	if configured.mode == session.ModeReadOnly {
		current.ReadOnlyReason = "This dossier is open read-only."
	}
	settings := map[string]any{session.SettingProjectsPath: ProjectsPath, session.SettingInboxPath: InboxPath}
	for key, value := range configured.settings {
		settings[key] = value
	}
	for key, value := range settings {
		if err := preferences.SetJSON(current.Settings, key, value); err != nil {
			t.Fatalf("saving setting %s: %v", key, err)
		}
	}
	current.Reload()
	holder := session.NewHolder()
	holder.Swap(current)
	t.Cleanup(func() {
		current.Close()
		_ = device.Close()
	})
	return &Dossier{T: t, Root: root, Session: current, Holder: holder,
		Device: preferences.NewDeviceStore(device), Events: &Recorder{}}
}

// Write creates or replaces a file of the dossier, with its folders.
func (dossier *Dossier) Write(relativePath string, content string) string {
	dossier.T.Helper()
	absolute := dossier.Path(relativePath)
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		dossier.T.Fatalf("creating the folder of %s: %v", relativePath, err)
	}
	if err := os.WriteFile(absolute, []byte(content), 0o644); err != nil {
		dossier.T.Fatalf("writing %s: %v", relativePath, err)
	}
	return absolute
}

// Mkdir creates a folder of the dossier.
func (dossier *Dossier) Mkdir(relativePath string) string {
	dossier.T.Helper()
	absolute := dossier.Path(relativePath)
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		dossier.T.Fatalf("creating %s: %v", relativePath, err)
	}
	return absolute
}

// Path returns the absolute path of a dossier path.
func (dossier *Dossier) Path(relativePath string) string {
	return filepath.Join(dossier.Root, filepath.FromSlash(relativePath))
}

// Read returns the content of a file of the dossier.
func (dossier *Dossier) Read(relativePath string) string {
	dossier.T.Helper()
	content, err := os.ReadFile(dossier.Path(relativePath))
	if err != nil {
		dossier.T.Fatalf("reading %s: %v", relativePath, err)
	}
	return string(content)
}

// Exists reports whether a dossier path is on disk.
func (dossier *Dossier) Exists(relativePath string) bool {
	_, err := os.Lstat(dossier.Path(relativePath))
	return err == nil
}

// Count runs a counting query on the catalog.
func (dossier *Dossier) Count(query string, arguments ...any) int {
	dossier.T.Helper()
	count := 0
	if err := dossier.Session.Catalog.QueryRow(query, arguments...).Scan(&count); err != nil {
		dossier.T.Fatalf("counting with %q: %v", query, err)
	}
	return count
}

// Recorder is an event publisher that keeps what it receives.
type Recorder struct {
	mutex  sync.Mutex
	events []eventbus.Event
}

// Publish records an event.
func (recorder *Recorder) Publish(name string, payload any) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.events = append(recorder.events, eventbus.Event{Name: name, Payload: payload})
}

// Named returns the recorded events of one name.
func (recorder *Recorder) Named(name string) []eventbus.Event {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	var found []eventbus.Event
	for _, event := range recorder.events {
		if event.Name == name {
			found = append(found, event)
		}
	}
	return found
}

// Reset forgets the recorded events.
func (recorder *Recorder) Reset() {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.events = nil
}
