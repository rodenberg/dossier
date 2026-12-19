package pdfconversion

import (
	"database/sql"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

const (
	// conversionDeadline bounds the wait for the background worker.
	conversionDeadline = 30 * time.Second
	pollInterval       = 2 * time.Millisecond
)

// scriptedExtractor stands in for PDFKit and Vision: it returns what a
// test tells it to and counts how often it is asked.
type scriptedExtractor struct {
	mutex   sync.Mutex
	calls   int
	respond func(absolutePath string) (Document, error)
	// active and overlapped tell whether two extractions ever ran at once.
	active     atomic.Int32
	overlapped atomic.Bool
}

// Extract returns the scripted answer, or two pages of text.
func (extractor *scriptedExtractor) Extract(absolutePath string) (Document, error) {
	if extractor.active.Add(1) > 1 {
		extractor.overlapped.Store(true)
	}
	defer extractor.active.Add(-1)
	extractor.mutex.Lock()
	extractor.calls++
	respond := extractor.respond
	extractor.mutex.Unlock()
	if respond == nil {
		return textDocument("The first page.", "The second page."), nil
	}
	return respond(absolutePath)
}

func (extractor *scriptedExtractor) count() int {
	extractor.mutex.Lock()
	defer extractor.mutex.Unlock()
	return extractor.calls
}

func (extractor *scriptedExtractor) script(respond func(absolutePath string) (Document, error)) {
	extractor.mutex.Lock()
	defer extractor.mutex.Unlock()
	extractor.respond = respond
}

// textDocument is a PDF whose pages all have a text layer.
func textDocument(pages ...string) Document {
	document := Document{Engine: "pdfkit"}
	for index, text := range pages {
		document.Pages = append(document.Pages, Page{Number: index + 1, Text: text})
	}
	return document
}

// recordingIndex stands in for the indexing feature: it refreshes the file
// rows of the paths it is given, from the disk.
type recordingIndex struct {
	t       *testing.T
	mutex   sync.Mutex
	changes [][]string
}

func (index *recordingIndex) Changed(current *session.Session, relativePaths []string) {
	index.mutex.Lock()
	index.changes = append(index.changes, append([]string{}, relativePaths...))
	index.mutex.Unlock()
	for _, relativePath := range relativePaths {
		refreshRow(index.t, current, relativePath)
	}
}

func (index *recordingIndex) recorded() [][]string {
	index.mutex.Lock()
	defer index.mutex.Unlock()
	return append([][]string{}, index.changes...)
}

// refreshRow makes the file row of a path say what is on disk: inserted,
// refreshed, or deleted when the file is gone. It may run on the worker,
// so it reports problems without stopping the test.
func refreshRow(t *testing.T, current *session.Session, relativePath string) {
	t.Helper()
	relativePath = pathkeys.Normalize(relativePath)
	absolute, err := current.Absolute(relativePath)
	if err != nil {
		t.Errorf("locating %s: %v", relativePath, err)
		return
	}
	information, err := os.Stat(absolute)
	if os.IsNotExist(err) {
		if _, err := current.Catalog.Exec(`DELETE FROM files WHERE path_key = ?`, current.Key(relativePath)); err != nil {
			t.Errorf("deleting the row of %s: %v", relativePath, err)
		}
		return
	}
	if err != nil {
		t.Errorf("reading %s: %v", relativePath, err)
		return
	}
	digest, err := atomicfile.MD5File(absolute)
	if err != nil {
		t.Errorf("hashing %s: %v", relativePath, err)
		return
	}
	insertRow(t, current, relativePath, information.Size(), information.ModTime().UnixNano(), digest)
}

// insertRow writes a file row as the index would.
func insertRow(t *testing.T, current *session.Session, relativePath string, size int64, mtime int64, digest string) {
	t.Helper()
	folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relativePath), current.CaseSensitive)
	if err != nil {
		t.Errorf("creating the folder row of %s: %v", relativePath, err)
		return
	}
	name := pathkeys.Base(relativePath)
	if _, err := current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, mime, size, mtime_ns,
		md5, indexed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (path_key) DO UPDATE SET size = excluded.size,
		mtime_ns = excluded.mtime_ns, md5 = excluded.md5`, folderID, relativePath, current.Key(relativePath), name,
		pathkeys.NameKey(name), pathkeys.Extension(name), filetypes.Detect(name, false).MIME, size, mtime, digest,
		database.FormatTime(time.Now())); err != nil {
		t.Errorf("writing the row of %s: %v", relativePath, err)
	}
}

// conversionFixture is a conversion service over a temporary dossier with
// a scripted extractor and a stand-in for the index.
type conversionFixture struct {
	t            *testing.T
	dossier      *sessiontest.Dossier
	service      *Service
	extractor    *scriptedExtractor
	index        *recordingIndex
	publications atomic.Int32
}

func newConversionFixture(t *testing.T, options ...sessiontest.Option) *conversionFixture {
	t.Helper()
	dossier := sessiontest.New(t, options...)
	fixture := &conversionFixture{t: t, dossier: dossier, extractor: &scriptedExtractor{}, index: &recordingIndex{t: t}}
	fixture.service = NewService(dossier.Holder, dossier.Events, func(bool) { fixture.publications.Add(1) }, fixture.extractor)
	fixture.service.SetIndex(fixture.index)
	// Registered after the dossier, so the worker ends before the
	// databases close.
	t.Cleanup(func() { fixture.service.Stop(dossier.Session) })
	return fixture
}

// addFile writes a file of the dossier and indexes it.
func (fixture *conversionFixture) addFile(relativePath string, content string) {
	fixture.t.Helper()
	fixture.dossier.Write(relativePath, content)
	refreshRow(fixture.t, fixture.dossier.Session, relativePath)
}

// refresh indexes a path again after the test changed it on disk.
func (fixture *conversionFixture) refresh(relativePath string) {
	fixture.t.Helper()
	refreshRow(fixture.t, fixture.dossier.Session, relativePath)
}

// reconcile checks every indexed PDF and waits for the worker to be idle.
func (fixture *conversionFixture) reconcile() {
	fixture.t.Helper()
	fixture.service.Reconcile(fixture.dossier.Session)
	fixture.waitForIdle()
}

func (fixture *conversionFixture) waitForIdle() {
	fixture.t.Helper()
	deadline := time.Now().Add(conversionDeadline)
	for fixture.service.Pending(fixture.dossier.Session) != 0 {
		if time.Now().After(deadline) {
			fixture.t.Fatalf("%d conversions are still pending after %s", fixture.service.Pending(fixture.dossier.Session), conversionDeadline)
		}
		time.Sleep(pollInterval)
	}
}

func (fixture *conversionFixture) mutation() domain.Mutation {
	return domain.Mutation{WorkspaceID: fixture.dossier.Session.WorkspaceID}
}

// names lists what a folder of the dossier holds on disk, staging files
// included.
func (fixture *conversionFixture) names(folder string) []string {
	fixture.t.Helper()
	entries, err := os.ReadDir(fixture.dossier.Path(folder))
	if err != nil {
		fixture.t.Fatalf("listing %s: %v", folder, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func (fixture *conversionFixture) expectNames(folder string, expected ...string) {
	fixture.t.Helper()
	sort.Strings(expected)
	found := fixture.names(folder)
	if strings.Join(found, "\n") != strings.Join(expected, "\n") {
		fixture.t.Fatalf("the folder %s holds %q, expected %q", folder, found, expected)
	}
}

// pairRow is a row of the pairs table.
type pairRow struct {
	state        string
	sourceMD5    string
	generatedMD5 string
	notePath     string
	errorCode    string
}

func (fixture *conversionFixture) pair(pdfPath string) (pairRow, bool) {
	fixture.t.Helper()
	var row pairRow
	err := fixture.dossier.Session.Catalog.QueryRow(`SELECT pair.state, pair.source_md5, COALESCE(pair.generated_md5, ''),
		COALESCE(note.path, ''), COALESCE(pair.last_error_code, '') FROM pdf_pairs pair JOIN files pdf ON pdf.id = pair.pdf_id
		LEFT JOIN files note ON note.id = pair.markdown_id WHERE pdf.path_key = ?`, fixture.dossier.Session.Key(pdfPath)).
		Scan(&row.state, &row.sourceMD5, &row.generatedMD5, &row.notePath, &row.errorCode)
	if err == sql.ErrNoRows {
		return row, false
	}
	if err != nil {
		fixture.t.Fatalf("reading the pair of %s: %v", pdfPath, err)
	}
	return row, true
}

func (fixture *conversionFixture) expectState(pdfPath string, state string) pairRow {
	fixture.t.Helper()
	row, found := fixture.pair(pdfPath)
	if !found {
		fixture.t.Fatalf("%s should have a pair in state %q, it has none", pdfPath, state)
	}
	if row.state != state {
		fixture.t.Fatalf("the pair of %s is %q, expected %q (%+v)", pdfPath, row.state, state, row)
	}
	return row
}

// jobs lists the conversion jobs as "path key | state | error code".
func (fixture *conversionFixture) jobs() []string {
	fixture.t.Helper()
	rows, err := fixture.dossier.Session.Local.Query(`SELECT path_key, state, COALESCE(error_code, '') FROM jobs WHERE kind = ? ORDER BY path_key`, jobKind)
	if err != nil {
		fixture.t.Fatalf("reading the jobs: %v", err)
	}
	defer rows.Close()
	jobs := []string{}
	for rows.Next() {
		var key, state, code string
		if err := rows.Scan(&key, &state, &code); err != nil {
			fixture.t.Fatalf("reading a job: %v", err)
		}
		jobs = append(jobs, key+" | "+state+" | "+code)
	}
	return jobs
}

// expectNoStaging fails when a folder holds a leftover of a publication.
func (fixture *conversionFixture) expectNoStaging(folder string) {
	fixture.t.Helper()
	for _, name := range fixture.names(folder) {
		if strings.HasPrefix(name, atomicfile.StagingPrefix) {
			fixture.t.Fatalf("a staging file was left in %s: %s", folder, name)
		}
	}
}

func digestOf(content string) string {
	return atomicfile.MD5([]byte(content))
}
