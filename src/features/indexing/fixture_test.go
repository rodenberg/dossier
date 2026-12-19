package indexing

import (
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

const (
	// scanDeadline bounds the wait for a scan or a watcher pass.
	scanDeadline = 30 * time.Second
	pollInterval = 2 * time.Millisecond
	// phaseReconciling is the phase after the walk and the writes, before
	// the deletion phase.
	phaseReconciling = "reconciling"
)

// hookPublisher records the events of the service and lets a test act at a
// precise point of a scan, from the goroutine that publishes.
type hookPublisher struct {
	recorder *sessiontest.Recorder
	mutex    sync.Mutex
	hook     func(name string)
}

func (publisher *hookPublisher) Publish(name string, payload any) {
	publisher.recorder.Publish(name, payload)
	publisher.mutex.Lock()
	hook := publisher.hook
	publisher.mutex.Unlock()
	if hook != nil {
		hook(name)
	}
}

func (publisher *hookPublisher) setHook(hook func(name string)) {
	publisher.mutex.Lock()
	defer publisher.mutex.Unlock()
	publisher.hook = hook
}

// sidecarCall is one reconciliation asked of the sidecar feature.
type sidecarCall struct {
	folders []string
	full    bool
}

type recordingSidecars struct {
	mutex sync.Mutex
	calls []sidecarCall
}

func (sidecars *recordingSidecars) Reconcile(_ *session.Session, changedFolders []string, full bool) {
	sidecars.mutex.Lock()
	defer sidecars.mutex.Unlock()
	folders := append([]string{}, changedFolders...)
	sort.Strings(folders)
	sidecars.calls = append(sidecars.calls, sidecarCall{folders: folders, full: full})
}

func (sidecars *recordingSidecars) recorded() []sidecarCall {
	sidecars.mutex.Lock()
	defer sidecars.mutex.Unlock()
	return append([]sidecarCall{}, sidecars.calls...)
}

type recordingIntake struct {
	notified atomic.Int32
}

func (intake *recordingIntake) Notify(*session.Session) {
	intake.notified.Add(1)
}

type recordingConverter struct {
	reconciled atomic.Int32
	pending    atomic.Int32
}

func (converter *recordingConverter) Reconcile(*session.Session) {
	converter.reconciled.Add(1)
}

func (converter *recordingConverter) Pending(*session.Session) int {
	return int(converter.pending.Load())
}

// scanFixture is an indexing service over a temporary dossier, with
// recording collaborators.
type scanFixture struct {
	t            *testing.T
	dossier      *sessiontest.Dossier
	service      *Service
	publisher    *hookPublisher
	sidecars     *recordingSidecars
	intake       *recordingIntake
	converter    *recordingConverter
	publications atomic.Int32
}

func newScanFixture(t *testing.T, options ...sessiontest.Option) *scanFixture {
	t.Helper()
	dossier := sessiontest.New(t, options...)
	fixture := &scanFixture{
		t: t, dossier: dossier, publisher: &hookPublisher{recorder: dossier.Events},
		sidecars: &recordingSidecars{}, intake: &recordingIntake{}, converter: &recordingConverter{},
	}
	fixture.service = NewService(dossier.Holder, fixture.publisher, func(bool) { fixture.publications.Add(1) },
		fixture.sidecars, fixture.intake, fixture.converter)
	// Registered after the dossier, so it runs before the databases close.
	t.Cleanup(func() {
		fixture.publisher.setHook(nil)
		fixture.service.Stop(dossier.Session)
	})
	return fixture
}

// atScanStart runs an action once, on the first progress event of the next
// scan: the run is pinned and nothing was walked yet.
func (fixture *scanFixture) atScanStart(action func()) {
	var done atomic.Bool
	fixture.publisher.setHook(func(name string) {
		if name == domain.EventScanProgress && done.CompareAndSwap(false, true) {
			action()
		}
	})
}

// beforeDeletion runs an action once, when the walk and the writes of the
// next scan are over and its deletion phase has not started.
func (fixture *scanFixture) beforeDeletion(action func()) {
	var done atomic.Bool
	fixture.publisher.setHook(func(name string) {
		if name != domain.EventScanProgress || fixture.service.Status().Phase != phaseReconciling {
			return
		}
		if done.CompareAndSwap(false, true) {
			action()
		}
	})
}

// fullScan runs the Re-index command and waits for its summary.
func (fixture *scanFixture) fullScan() Status {
	fixture.t.Helper()
	started, err := fixture.service.StartScan()
	if err != nil {
		fixture.t.Fatalf("starting the scan: %v", err)
	}
	return fixture.waitForScan(started.RunID)
}

// quickScan runs the scan that trusts unchanged stat fields and waits for
// its summary.
func (fixture *scanFixture) quickScan() Status {
	fixture.t.Helper()
	fixture.service.Rescan(fixture.dossier.Session)
	return fixture.waitForScan(fixture.service.Status().RunID)
}

// waitForScan polls the status until the run is over.
func (fixture *scanFixture) waitForScan(runID string) Status {
	fixture.t.Helper()
	deadline := time.Now().Add(scanDeadline)
	for {
		status := fixture.service.Status()
		if status.RunID == runID && status.State != StateScanning && !status.EndedAt.IsZero() {
			return status
		}
		if time.Now().After(deadline) {
			fixture.t.Fatalf("the scan %s did not end in %s: %+v", runID, scanDeadline, status)
		}
		time.Sleep(pollInterval)
	}
}

// eventually polls a condition until it holds.
func (fixture *scanFixture) eventually(what string, condition func() bool) {
	fixture.t.Helper()
	deadline := time.Now().Add(scanDeadline)
	for !condition() {
		if time.Now().After(deadline) {
			fixture.t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(pollInterval)
	}
}

// counters are the outcome counts of a run.
type counters struct {
	scanned, added, changed, metadataOnly, unchanged, removed, skipped, unavailable, failed int
}

func countersOf(status Status) counters {
	return counters{
		scanned: status.Scanned, added: status.Added, changed: status.Changed, metadataOnly: status.MetadataOnly,
		unchanged: status.Unchanged, removed: status.Removed, skipped: status.Skipped,
		unavailable: status.Unavailable, failed: status.Failed,
	}
}

func (fixture *scanFixture) expectCounters(status Status, expected counters) {
	fixture.t.Helper()
	if found := countersOf(status); found != expected {
		fixture.t.Fatalf("counters of the run:\n found    %+v\n expected %+v", found, expected)
	}
}

// expectComplete fails unless the run saw everything and says so.
func (fixture *scanFixture) expectComplete(status Status) {
	fixture.t.Helper()
	if status.Partial || status.State != StateUpToDate {
		fixture.t.Fatalf("the run should be complete and up to date: state %q, partial %t, message %q, failures %+v",
			status.State, status.Partial, status.Message, status.Failures)
	}
	if state := fixture.runState(status.RunID); state != "complete" {
		fixture.t.Fatalf("the recorded state of the run is %q, expected complete", state)
	}
}

// expectPartial fails unless the run is reported as incomplete, with
// nothing removed from the index.
func (fixture *scanFixture) expectPartial(status Status, recordedState string) {
	fixture.t.Helper()
	if !status.Partial {
		fixture.t.Fatalf("the run must be partial: %+v", status)
	}
	if status.State == StateUpToDate {
		fixture.t.Fatalf("a partial run must never look clean: state %q", status.State)
	}
	if status.Removed != 0 {
		fixture.t.Fatalf("a partial run removed %d rows", status.Removed)
	}
	if status.Message == "" {
		fixture.t.Fatal("a partial run must explain itself")
	}
	if state := fixture.runState(status.RunID); state != recordedState {
		fixture.t.Fatalf("the recorded state of the run is %q, expected %q", state, recordedState)
	}
}

func (fixture *scanFixture) runState(runID string) string {
	fixture.t.Helper()
	var state string
	if err := fixture.dossier.Session.Catalog.QueryRow(`SELECT state FROM scan_runs WHERE id = ?`, runID).Scan(&state); err != nil {
		fixture.t.Fatalf("reading the run %s: %v", runID, err)
	}
	return state
}

// indexedFile is a row of the file index.
type indexedFile struct {
	identifier int64
	folderID   string
	path       string
	name       string
	extension  string
	mime       string
	size       int64
	mtime      int64
	md5        string
	title      string
	seenRun    string
	indexedAt  string
}

// find returns the row of a dossier path, by its key.
func (fixture *scanFixture) find(relativePath string) (indexedFile, bool) {
	fixture.t.Helper()
	var row indexedFile
	err := fixture.dossier.Session.Catalog.QueryRow(`SELECT id, folder_id, path, name, extension, mime, size, mtime_ns, md5, title,
		seen_run, indexed_at FROM files WHERE path_key = ?`, fixture.dossier.Session.Key(relativePath)).
		Scan(&row.identifier, &row.folderID, &row.path, &row.name, &row.extension, &row.mime, &row.size, &row.mtime,
			&row.md5, &row.title, &row.seenRun, &row.indexedAt)
	if err == sql.ErrNoRows {
		return row, false
	}
	if err != nil {
		fixture.t.Fatalf("reading the row of %s: %v", relativePath, err)
	}
	return row, true
}

// indexed returns the row of a path and fails when it has none.
func (fixture *scanFixture) indexed(relativePath string) indexedFile {
	fixture.t.Helper()
	row, found := fixture.find(relativePath)
	if !found {
		fixture.t.Fatalf("%s should be in the index; the index holds %v", relativePath, fixture.indexedPaths())
	}
	return row
}

func (fixture *scanFixture) expectNotIndexed(relativePath string) {
	fixture.t.Helper()
	if row, found := fixture.find(relativePath); found {
		fixture.t.Fatalf("%s should not be in the index, found %+v", relativePath, row)
	}
}

// indexedPaths lists the paths of the index in order.
func (fixture *scanFixture) indexedPaths() []string {
	fixture.t.Helper()
	return tableRows(fixture.t, fixture.dossier.Session.Catalog, `SELECT path FROM files ORDER BY path`)
}

func (fixture *scanFixture) expectIndexedPaths(expected ...string) {
	fixture.t.Helper()
	sort.Strings(expected)
	found := fixture.indexedPaths()
	if strings.Join(found, "\n") != strings.Join(expected, "\n") {
		fixture.t.Fatalf("paths of the index:\n found    %v\n expected %v", found, expected)
	}
}

// searchDocument is the derived text of a file.
type searchDocument struct {
	title     string
	headings  string
	body      string
	sourceMD5 string
}

func (fixture *scanFixture) document(identifier int64) (searchDocument, bool) {
	fixture.t.Helper()
	var document searchDocument
	err := fixture.dossier.Session.Local.QueryRow(`SELECT title, headings, body, source_md5 FROM search_documents WHERE rowid = ?`,
		identifier).Scan(&document.title, &document.headings, &document.body, &document.sourceMD5)
	if err == sql.ErrNoRows {
		return document, false
	}
	if err != nil {
		fixture.t.Fatalf("reading the search document %d: %v", identifier, err)
	}
	return document, true
}

// documentOf returns the derived text of a path and fails without one.
func (fixture *scanFixture) documentOf(relativePath string) searchDocument {
	fixture.t.Helper()
	document, found := fixture.document(fixture.indexed(relativePath).identifier)
	if !found {
		fixture.t.Fatalf("%s should have derived text", relativePath)
	}
	return document
}

// matches returns the paths whose derived text matches a full-text query.
func (fixture *scanFixture) matches(query string) []string {
	fixture.t.Helper()
	rows, err := fixture.dossier.Session.Local.Query(`SELECT rowid FROM search_documents WHERE search_documents MATCH ?`, query)
	if err != nil {
		fixture.t.Fatalf("searching %q: %v", query, err)
	}
	var identifiers []int64
	for rows.Next() {
		var identifier int64
		if err := rows.Scan(&identifier); err != nil {
			fixture.t.Fatalf("reading a match: %v", err)
		}
		identifiers = append(identifiers, identifier)
	}
	rows.Close()
	var paths []string
	for _, identifier := range identifiers {
		var path string
		if err := fixture.dossier.Session.Catalog.QueryRow(`SELECT path FROM files WHERE id = ?`, identifier).Scan(&path); err != nil {
			fixture.t.Fatalf("the search document %d has no file row: %v", identifier, err)
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// treeEvents returns the tree changes published so far.
func (fixture *scanFixture) treeEvents() []domain.TreeChangedEvent {
	var events []domain.TreeChangedEvent
	for _, event := range fixture.dossier.Events.Named(domain.EventTreeChanged) {
		if payload, isTreeChange := event.Payload.(domain.TreeChangedEvent); isTreeChange {
			events = append(events, payload)
		}
	}
	return events
}

// changed runs the watcher pass for dossier paths.
func (fixture *scanFixture) changed(relativePaths ...string) {
	fixture.t.Helper()
	fixture.service.Changed(fixture.dossier.Session, relativePaths)
}

// remove deletes a file or a folder of the dossier.
func (fixture *scanFixture) remove(relativePath string) {
	fixture.t.Helper()
	if err := os.RemoveAll(fixture.dossier.Path(relativePath)); err != nil {
		fixture.t.Fatalf("removing %s: %v", relativePath, err)
	}
}

// rename moves a file or a folder of the dossier, as another program would.
func (fixture *scanFixture) rename(oldPath string, newPath string) {
	fixture.t.Helper()
	fixture.dossier.Mkdir(parentOf(newPath))
	if err := os.Rename(fixture.dossier.Path(oldPath), fixture.dossier.Path(newPath)); err != nil {
		fixture.t.Fatalf("renaming %s to %s: %v", oldPath, newPath, err)
	}
}

func parentOf(relativePath string) string {
	index := strings.LastIndex(relativePath, "/")
	if index < 0 {
		return ""
	}
	return relativePath[:index]
}

func digestOf(content string) string {
	return atomicfile.MD5([]byte(content))
}

// tableRows returns the rows of a query, one formatted line per row.
func tableRows(t *testing.T, connection *sql.DB, query string, arguments ...any) []string {
	t.Helper()
	rows, err := connection.Query(query, arguments...)
	if err != nil {
		t.Fatalf("running %q: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("reading the columns of %q: %v", query, err)
	}
	lines := []string{}
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatalf("reading a row of %q: %v", query, err)
		}
		cells := make([]string, len(values))
		for index, value := range values {
			if bytes, isBytes := value.([]byte); isBytes {
				value = string(bytes)
			}
			cells[index] = fmt.Sprint(value)
		}
		lines = append(lines, strings.Join(cells, " | "))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading the rows of %q: %v", query, err)
	}
	return lines
}

// skipWithoutPermissions skips a test that relies on a denied folder or
// file where the system does not enforce permissions for this user.
func skipWithoutPermissions(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permissions are not enforced for the root user")
	}
}

// restrict changes the mode of a dossier path until the test ends, so the
// temporary folder can always be removed.
func (fixture *scanFixture) restrict(relativePath string, mode os.FileMode, restored os.FileMode) func() {
	fixture.t.Helper()
	absolute := fixture.dossier.Path(relativePath)
	if err := os.Chmod(absolute, mode); err != nil {
		fixture.t.Fatalf("restricting %s: %v", relativePath, err)
	}
	restore := func() {
		if err := os.Chmod(absolute, restored); err != nil && !os.IsNotExist(err) {
			fixture.t.Errorf("restoring %s: %v", relativePath, err)
		}
	}
	fixture.t.Cleanup(restore)
	return restore
}
