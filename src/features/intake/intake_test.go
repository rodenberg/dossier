package intake

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/visibility"
)

const (
	unknownFolder = "inbox/unknown"
	// projectTagTranscript is the first example of the plan.
	projectTagTranscript = `{"type":"meeting","metadata":{"tags":["project/Leviosa"]}}`
)

// fakeProjects returns the projects a test declared.
type fakeProjects struct {
	projects []domain.Project
}

func (fake *fakeProjects) ProjectsOf(*session.Session) ([]domain.Project, error) {
	return append([]domain.Project{}, fake.projects...), nil
}

// fakeIndex records the paths intake asked to index. With indexing set it
// also adds their file rows at once, as the index does when no scan runs.
type fakeIndex struct {
	mutex    sync.Mutex
	changed  []string
	indexing bool
}

func (fake *fakeIndex) Changed(current *session.Session, relativePaths []string) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.changed = append(fake.changed, relativePaths...)
	if fake.indexing {
		for _, relativePath := range relativePaths {
			_ = indexFile(current, relativePath)
		}
	}
}

// indexFile adds the file row of a dossier path to the catalog.
func indexFile(current *session.Session, relativePath string) error {
	folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relativePath), current.CaseSensitive)
	if err != nil {
		return err
	}
	_, err = current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, size, mtime_ns, md5, indexed_at)
		VALUES (?, ?, ?, ?, 0, 0, ?, ?)`, folderID, relativePath, current.Key(relativePath), pathkeys.Base(relativePath),
		strings.Repeat("0", 32), database.FormatTime(time.Now()))
	return err
}

func (fake *fakeIndex) paths() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]string{}, fake.changed...)
}

// inbox is a temporary dossier with the intake service over it.
type inbox struct {
	t        *testing.T
	dossier  *sessiontest.Dossier
	service  *Service
	projects *fakeProjects
	index    *fakeIndex
}

func newInbox(t *testing.T, options ...sessiontest.Option) *inbox {
	t.Helper()
	fixture := &inbox{t: t, dossier: sessiontest.New(t, options...), projects: &fakeProjects{}, index: &fakeIndex{}}
	fixture.service = fixture.newService()
	return fixture
}

// newService builds a service over the dossier, as a launch does. Its
// background passes are switched off, so every pass of a test is the
// synchronous one the test asked for.
func (fixture *inbox) newService() *Service {
	service := NewService(fixture.dossier.Holder, fixture.dossier.Events, nil, fixture.projects, fixture.index)
	service.SetStabilityInterval(0)
	service.Stop(fixture.dossier.Session)
	fixture.t.Cleanup(func() { service.Stop(fixture.dossier.Session) })
	return service
}

// restart replaces the service by a new one over the same dossier.
func (fixture *inbox) restart() {
	fixture.service = fixture.newService()
}

type projectOption func(*domain.Project)

func withAliases(aliases ...string) projectOption {
	return func(project *domain.Project) { project.Aliases = aliases }
}

func withCompany(orgKey string) projectOption {
	return func(project *domain.Project) {
		project.Company = &domain.Company{ID: domain.NewIdentifier(), OrgKey: orgKey, Name: strings.ToUpper(orgKey)}
	}
}

func withStatus(status string) projectOption {
	return func(project *domain.Project) { project.Status = status }
}

func withFolder(relativePath string) projectOption {
	return func(project *domain.Project) { project.RootPath = relativePath }
}

func withPersonal() projectOption {
	return func(project *domain.Project) { project.Personal = true }
}

// project declares an enrolled project and creates its folder.
func (fixture *inbox) project(name string, options ...projectOption) domain.Project {
	fixture.t.Helper()
	project := domain.Project{ID: domain.NewIdentifier(), DisplayName: name, RootPath: "projects/" + name,
		Status: domain.StatusActive, Initial: name[:1]}
	for _, option := range options {
		option(&project)
	}
	fixture.dossier.Mkdir(project.RootPath)
	fixture.projects.projects = append(fixture.projects.projects, project)
	return project
}

// drop writes a capture into the inbox.
func (fixture *inbox) drop(name string, content string) {
	fixture.t.Helper()
	fixture.dossier.Write("inbox/"+name, content)
}

// pass runs one synchronous intake pass.
func (fixture *inbox) pass() {
	fixture.service.Process(fixture.dossier.Session)
}

// settle runs the two passes a stable file needs.
func (fixture *inbox) settle() {
	fixture.pass()
	fixture.pass()
}

func (fixture *inbox) mutation() domain.Mutation {
	return domain.Mutation{WorkspaceID: fixture.dossier.Session.WorkspaceID}
}

// names lists the entries of a dossier folder, sorted.
func (fixture *inbox) names(relativePath string) []string {
	fixture.t.Helper()
	entries, err := os.ReadDir(fixture.dossier.Path(relativePath))
	if err != nil {
		fixture.t.Fatalf("listing %s: %v", relativePath, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func (fixture *inbox) review() []ReviewItem {
	fixture.t.Helper()
	items, err := fixture.service.ListReview()
	if err != nil {
		fixture.t.Fatalf("listing the review queue: %v", err)
	}
	return items
}

// item returns the review item stored under a name of the unknown folder.
func (fixture *inbox) item(storedName string) ReviewItem {
	fixture.t.Helper()
	for _, item := range fixture.review() {
		if item.Path == unknownFolder+"/"+storedName {
			return item
		}
	}
	fixture.t.Fatalf("%q is not in the review queue: %+v", storedName, fixture.review())
	return ReviewItem{}
}

// expectQueue asserts that the unknown folder holds exactly the named
// files and that the review rows, the badge count and the footer status
// all agree with the disk.
func (fixture *inbox) expectQueue(storedNames ...string) {
	fixture.t.Helper()
	expected := append([]string{}, storedNames...)
	sort.Strings(expected)
	if onDisk := fixture.names(unknownFolder); !equal(onDisk, expected) {
		fixture.t.Fatalf("the unknown folder holds %v, expected %v", onDisk, expected)
	}
	listed := []string{}
	for _, item := range fixture.review() {
		listed = append(listed, strings.TrimPrefix(item.Path, unknownFolder+"/"))
	}
	sort.Strings(listed)
	if !equal(listed, expected) {
		fixture.t.Fatalf("the review queue lists %v, the disk holds %v", listed, expected)
	}
	if count := fixture.service.ReviewCount(); count != len(expected) {
		fixture.t.Fatalf("the review count is %d, the disk holds %d files", count, len(expected))
	}
	if status := fixture.service.Status(); status.Review != len(expected) {
		fixture.t.Fatalf("the status counts %d files to review, the disk holds %d", status.Review, len(expected))
	}
}

// lastCount returns the count of the last ReviewCountChanged event.
func (fixture *inbox) lastCount() int {
	fixture.t.Helper()
	events := fixture.dossier.Events.Named(domain.EventReviewCountChanged)
	if len(events) == 0 {
		fixture.t.Fatal("no review count was published")
	}
	return events[len(events)-1].Payload.(domain.ReviewCountChangedEvent).Count
}

func (fixture *inbox) notices() []domain.NoticeEvent {
	notices := []domain.NoticeEvent{}
	for _, event := range fixture.dossier.Events.Named(domain.EventNotice) {
		notices = append(notices, event.Payload.(domain.NoticeEvent))
	}
	return notices
}

func (fixture *inbox) filingOperations() int {
	fixture.t.Helper()
	count := 0
	if err := fixture.dossier.Session.Local.QueryRow(`SELECT COUNT(*) FROM operations WHERE kind = ?`, operationFiling).Scan(&count); err != nil {
		fixture.t.Fatalf("counting the filing operations: %v", err)
	}
	return count
}

func equal(first []string, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

func contains(list []string, wanted string) bool {
	for _, value := range list {
		if value == wanted {
			return true
		}
	}
	return false
}

// routing is one arrival and where it must end up.
type routing struct {
	name    string
	file    string
	content string
	// filedTo is the dossier path the file must be filed at; empty when
	// the file must wait for review.
	filedTo string
	// reasonCode is the reason expected in the review queue.
	reasonCode string
}

// expectRoutings drops each arrival in a fresh dossier prepared the same
// way and checks that it was filed intact, or kept intact for review with
// a plain-language reason.
func expectRoutings(t *testing.T, prepare func(fixture *inbox), cases []routing, options ...sessiontest.Option) {
	t.Helper()
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newInbox(t, options...)
			prepare(fixture)
			fixture.drop(testCase.file, testCase.content)
			fixture.settle()
			fixture.pass()
			if fixture.dossier.Exists("inbox/" + testCase.file) {
				t.Fatalf("%s is still in the inbox", testCase.file)
			}
			if testCase.filedTo != "" {
				if !fixture.dossier.Exists(testCase.filedTo) {
					t.Fatalf("%s was not filed at %s; the review queue holds %+v", testCase.file, testCase.filedTo, fixture.review())
				}
				if content := fixture.dossier.Read(testCase.filedTo); content != testCase.content {
					t.Fatalf("the filed file was rewritten: %q", content)
				}
				fixture.expectQueue()
				if notices := fixture.notices(); len(notices) != 1 || notices[0].Path != testCase.filedTo {
					t.Fatalf("expected one notice for %s, got %+v", testCase.filedTo, notices)
				}
				return
			}
			fixture.expectQueue(testCase.file)
			if content := fixture.dossier.Read(unknownFolder + "/" + testCase.file); content != testCase.content {
				t.Fatalf("the file waiting for review was rewritten: %q", content)
			}
			item := fixture.item(testCase.file)
			if item.ReasonCode != testCase.reasonCode {
				t.Fatalf("reason code %q (%s), expected %q", item.ReasonCode, item.Reason, testCase.reasonCode)
			}
			if strings.TrimSpace(item.Reason) == "" {
				t.Fatal("the review item has no plain-language reason")
			}
			if item.Name != testCase.file || item.Manual {
				t.Fatalf("unexpected review item %+v", item)
			}
			if len(fixture.notices()) != 0 || len(fixture.index.paths()) != 0 || fixture.filingOperations() != 0 {
				t.Fatal("a file that needs review was reported as filed")
			}
		})
	}
}

func leviosaAndAlohomora(fixture *inbox) {
	fixture.project("Leviosa", withAliases("Wingardium"))
	fixture.project("Alohomora")
}

func TestA13ProjectTagFilesOnce(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.drop("standup.json", projectTagTranscript)

	fixture.pass()
	if !fixture.dossier.Exists("inbox/standup.json") {
		t.Fatal("the file was moved after a single sample")
	}
	fixture.pass()

	const filed = "projects/Leviosa/standup.json"
	expectFiledOnce := func() {
		t.Helper()
		if content := fixture.dossier.Read(filed); content != projectTagTranscript {
			t.Fatalf("Leviosa did not receive the original JSON: %q", content)
		}
		if fixture.dossier.Exists("inbox/standup.json") {
			t.Fatal("the transcript is still in the inbox")
		}
		if names := fixture.names("projects/Leviosa"); !equal(names, []string{"standup.json"}) {
			t.Fatalf("Leviosa holds %v", names)
		}
		if names := fixture.names("projects/Alohomora"); len(names) != 0 {
			t.Fatalf("Alohomora holds %v", names)
		}
		fixture.expectQueue()
		if count := fixture.filingOperations(); count != 1 {
			t.Fatalf("%d filing operations were journaled, expected 1", count)
		}
		if indexed := fixture.index.paths(); !equal(indexed, []string{filed}) {
			t.Fatalf("the index was told about %v", indexed)
		}
		notices := fixture.notices()
		if len(notices) != 1 {
			t.Fatalf("expected one notice, got %+v", notices)
		}
		if notices[0].Path != filed || notices[0].OperationID == "" || notices[0].Tone != "success" {
			t.Fatalf("the notice offers no Reveal or Undo: %+v", notices[0])
		}
		if notices[0].Message != "Moved standup.json to Leviosa" {
			t.Fatalf("unexpected notice message %q", notices[0].Message)
		}
		current := fixture.dossier.Session
		activity, err := journal.New(current.Local, current.Files.PreimagesDirectory()).Recent(10)
		if err != nil || len(activity) != 1 || activity[0].Message != notices[0].Message || activity[0].Kind != "intake" {
			t.Fatalf("the activity history holds %+v (%v)", activity, err)
		}
	}
	expectFiledOnce()
	trees := fixture.dossier.Events.Named(domain.EventTreeChanged)
	if len(trees) != 1 || !equal(trees[0].Payload.(domain.TreeChangedEvent).Folders, []string{"projects/Leviosa"}) {
		t.Fatalf("unexpected tree events %+v", trees)
	}

	// A watcher replay or a restart must not count or move the file again.
	fixture.settle()
	fixture.restart()
	fixture.settle()
	expectFiledOnce()
}

func TestA13ProjectTagForms(t *testing.T) {
	expectRoutings(t, leviosaAndAlohomora, []routing{
		{name: "top level tags", file: "call.json", content: `{"tags":["project/Leviosa"]}`, filedTo: "projects/Leviosa/call.json"},
		{name: "hash, case and an ordinary tag beside it", file: "call.json",
			content: `{"metadata":{"tags":["finance","#PROJECT/leviosa"]}}`, filedTo: "projects/Leviosa/call.json"},
		{name: "a single tag written as text", file: "call.json", content: `{"tags":"project/Leviosa"}`, filedTo: "projects/Leviosa/call.json"},
		{name: "a project tag naming an alias", file: "call.json", content: `{"tags":["project/Wingardium"]}`, filedTo: "projects/Leviosa/call.json"},
		{name: "frontmatter tags", file: "call.md", content: "---\ntags:\n  - project/Leviosa\n---\n# Call\n", filedTo: "projects/Leviosa/call.md"},
		{name: "a bare topic is insufficient", file: "call.json", content: `{"tags":["Leviosa","finance"]}`, reasonCode: ReasonNoProject},
		{name: "an empty project tag", file: "call.json", content: `{"tags":["project/"]}`, reasonCode: ReasonNoProject},
		{name: "metadata nested below the top level is not read", file: "call.json",
			content: `{"payload":{"metadata":{"tags":["project/Leviosa"]}}}`, reasonCode: ReasonNoProject},
		{name: "a tag for a project that is not enrolled", file: "call.json", content: `{"tags":["project/Expelliarmus"]}`, reasonCode: ReasonUnknown},
		{name: "two project tags", file: "call.json", content: `{"tags":["project/Leviosa","project/Alohomora"]}`, reasonCode: ReasonConflict},
		{name: "the file name alone never selects", file: "Leviosa.md", content: "# Leviosa\n\nNotes about Leviosa.\n", reasonCode: ReasonNoProject},
	})
}

func TestA13WikilinkResolvesHomepagePath(t *testing.T) {
	prepare := func(fixture *inbox) {
		leviosaAndAlohomora(fixture)
		fixture.dossier.Write("projects/Leviosa/_index.md", "# Leviosa\n")
		fixture.project("Data Warehouse", withFolder("projects/[ES-785] Data Warehouse"))
		fixture.project("Café")
	}
	note := func(reference string) string {
		return "---\nproject: " + reference + "\n---\n# Planning\n\nBody stays as written.\n"
	}
	expectRoutings(t, prepare, []routing{
		{name: "the example of the plan", file: "planning.md", content: note(`"[[projects/Leviosa/_index|Leviosa]]"`), filedTo: "projects/Leviosa/planning.md"},
		{name: "homepage with its extension", file: "planning.md", content: note(`"[[projects/Leviosa/_index.md|Leviosa]]"`), filedTo: "projects/Leviosa/planning.md"},
		{name: "index homepage", file: "planning.md", content: note(`"[[projects/Alohomora/index]]"`), filedTo: "projects/Alohomora/planning.md"},
		{name: "heading anchor", file: "planning.md", content: note(`"[[projects/Leviosa/_index#Goals|Leviosa]]"`), filedTo: "projects/Leviosa/planning.md"},
		{name: "folder with brackets and spaces", file: "planning.md",
			content: note(`"[[projects/[ES-785] Data Warehouse/_index|DW]]"`), filedTo: "projects/[ES-785] Data Warehouse/planning.md"},
		{name: "display name in brackets", file: "planning.md", content: note(`"[[Data Warehouse]]"`), filedTo: "projects/[ES-785] Data Warehouse/planning.md"},
		{name: "exact display name with other case and spacing", file: "planning.md", content: note(`"  data   warehouse "`), filedTo: "projects/[ES-785] Data Warehouse/planning.md"},
		{name: "registered alias", file: "planning.md", content: note(`"[[Wingardium]]"`), filedTo: "projects/Leviosa/planning.md"},
		{name: "decomposed Unicode name", file: "planning.md", content: note("Cafe\u0301"), filedTo: "projects/Café/planning.md"},
		{name: "configured project path", file: "planning.md", content: "---\nproject_path: projects/Leviosa/\n---\n# Planning\n", filedTo: "projects/Leviosa/planning.md"},
		{name: "stale path", file: "planning.md", content: note(`"[[projects/Old Leviosa/_index|Leviosa]]"`), reasonCode: ReasonUnknown},
		{name: "unmapped path is not guessed from its last element", file: "planning.md", content: note(`"[[archive/Leviosa/_index|Leviosa]]"`), reasonCode: ReasonUnknown},
		{name: "a note inside the project is not its homepage", file: "planning.md", content: note(`"[[projects/Leviosa/Decisions]]"`), reasonCode: ReasonUnknown},
	})
}

func TestA13ContradictoryHintsNeedReview(t *testing.T) {
	fixture := newInbox(t)
	leviosa := fixture.project("Leviosa")
	alohomora := fixture.project("Alohomora")
	fixture.project("Expelliarmus")
	content := "---\nproject_id: " + leviosa.ID + "\nproject: Alohomora\n---\n# Planning\n"
	fixture.drop("planning.md", content)
	fixture.settle()

	fixture.expectQueue("planning.md")
	if fixture.dossier.Read(unknownFolder+"/planning.md") != content {
		t.Fatal("the file waiting for review was rewritten")
	}
	item := fixture.item("planning.md")
	if item.ReasonCode != ReasonConflict || item.Reason == "" {
		t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
	}
	for _, project := range []domain.Project{leviosa, alohomora} {
		if names := fixture.names(project.RootPath); len(names) != 0 {
			t.Fatalf("%s received %v", project.DisplayName, names)
		}
	}

	// The review shows both candidates, and only them.
	detail, err := fixture.service.Inspect(item.ID)
	if err != nil {
		t.Fatalf("inspecting the item: %v", err)
	}
	suggested := []string{}
	for _, suggestion := range detail.Suggestions {
		suggested = append(suggested, suggestion.FolderPath)
	}
	sort.Strings(suggested)
	if !equal(suggested, []string{"projects/Alohomora", "projects/Leviosa"}) {
		t.Fatalf("the suggestions are %v, expected both candidates", suggested)
	}
	clues := map[string]string{}
	for _, clue := range detail.Clues {
		clues[clue.Label] = clue.Value
	}
	if clues["Project ID"] != leviosa.ID || clues["Project"] != "Alohomora" {
		t.Fatalf("the clues do not show both references: %+v", detail.Clues)
	}
	if detail.PreviewKind != "markdown" || !strings.Contains(detail.HTML, "Planning") {
		t.Fatalf("unexpected preview %q %q", detail.PreviewKind, detail.HTML)
	}
}

func TestA13EveryReferenceMustAgree(t *testing.T) {
	var leviosa, alohomora domain.Project
	prepare := func(fixture *inbox) {
		leviosa = fixture.project("Leviosa", withCompany("ppfa"))
		alohomora = fixture.project("Alohomora", withCompany("cx"), withPersonal())
		fixture.project("Finished", withStatus(domain.StatusDone))
		fixture.project("Shelved", withStatus(domain.StatusArchived))
		fixture.projects.projects = append(fixture.projects.projects, domain.Project{ID: domain.NewIdentifier(),
			DisplayName: "Vanished", RootPath: "projects/Vanished", Status: domain.StatusActive})
	}
	// The identifiers are only known once a dossier is prepared.
	scratch := newInbox(t)
	prepare(scratch)
	frontmatter := func(lines ...string) string {
		return "---\n" + strings.Join(lines, "\n") + "\n---\n# Note\n"
	}
	cases := func() []routing {
		return []routing{
			{name: "identifier, path, name and tag agree", file: "note.md",
				content: frontmatter("project_id: "+leviosa.ID, "project_path: projects/Leviosa", "project: Leviosa", "tags: [project/Leviosa]", `org: "[[ppfa]]"`, "personal: false"),
				filedTo: "projects/Leviosa/note.md"},
			{name: "identifier in other case", file: "note.md", content: frontmatter("project_id: " + strings.ToUpper(alohomora.ID)), filedTo: "projects/Alohomora/note.md"},
			{name: "identifier under metadata", file: "note.json", content: `{"metadata":{"project_id":"` + leviosa.ID + `"}}`, filedTo: "projects/Leviosa/note.json"},
			{name: "malformed identifier", file: "note.md", content: frontmatter("project_id: not-an-identifier", "project: Leviosa"), reasonCode: ReasonInvalidID},
			{name: "identifier of no project", file: "note.md", content: frontmatter("project_id: " + domain.NewIdentifier()), reasonCode: ReasonInvalidID},
			{name: "path contradicts name", file: "note.md", content: frontmatter("project_path: projects/Leviosa", "project: Alohomora"), reasonCode: ReasonConflict},
			{name: "identifier contradicts tag", file: "note.json",
				content: `{"project_id":"` + leviosa.ID + `","metadata":{"tags":["project/Alohomora"]}}`, reasonCode: ReasonConflict},
			{name: "conflicting org", file: "note.md", content: frontmatter("project: Leviosa", `org: "[[cx]]"`), reasonCode: ReasonConflict},
			{name: "conflicting personal flag", file: "note.md", content: frontmatter("project: Leviosa", "personal: true"), reasonCode: ReasonConflict},
			{name: "archived destination", file: "note.md", content: frontmatter("project: Shelved"), reasonCode: ReasonNotActive},
			{name: "finished destination", file: "note.md", content: frontmatter("project: Finished"), reasonCode: ReasonNotActive},
			{name: "destination folder missing", file: "note.md", content: frontmatter("project: Vanished"), reasonCode: ReasonDestinationGone},
			{name: "a company alone selects nothing", file: "note.md", content: frontmatter(`org: "[[ppfa]]"`), reasonCode: ReasonNoProject},
		}
	}
	// Each case gets its own dossier, so the identifiers are rebuilt with it.
	for index := range cases() {
		fixture := newInbox(t)
		prepare(fixture)
		testCase := cases()[index]
		t.Run(testCase.name, func(t *testing.T) {
			runRouting(t, fixture, testCase)
		})
	}
}

// runRouting checks one arrival in a dossier that is already prepared.
func runRouting(t *testing.T, fixture *inbox, testCase routing) {
	t.Helper()
	fixture.drop(testCase.file, testCase.content)
	fixture.settle()
	if testCase.filedTo != "" {
		if !fixture.dossier.Exists(testCase.filedTo) {
			t.Fatalf("%s was not filed at %s; the review queue holds %+v", testCase.file, testCase.filedTo, fixture.review())
		}
		if fixture.dossier.Read(testCase.filedTo) != testCase.content {
			t.Fatal("the filed file was rewritten")
		}
		fixture.expectQueue()
		return
	}
	fixture.expectQueue(testCase.file)
	item := fixture.item(testCase.file)
	if item.ReasonCode != testCase.reasonCode || strings.TrimSpace(item.Reason) == "" {
		t.Fatalf("reason %q (%q), expected %q", item.ReasonCode, item.Reason, testCase.reasonCode)
	}
	if fixture.dossier.Read(unknownFolder+"/"+testCase.file) != testCase.content {
		t.Fatal("the file waiting for review was rewritten")
	}
	if len(fixture.notices()) != 0 {
		t.Fatalf("a file that needs review was announced as filed: %+v", fixture.notices())
	}
}

func TestA13MalformedInputNeedsReviewWithReason(t *testing.T) {
	expectRoutings(t, leviosaAndAlohomora, []routing{
		{name: "frontmatter that is not valid YAML", file: "broken.md", content: "---\nproject: [Leviosa\n---\n# Broken\n", reasonCode: ReasonMalformed},
		{name: "frontmatter with a duplicate key", file: "twice.md", content: "---\nproject: Leviosa\nproject: Alohomora\n---\n# Twice\n", reasonCode: ReasonMalformed},
		{name: "frontmatter that is a list", file: "list.md", content: "---\n- project: Leviosa\n---\n# List\n", reasonCode: ReasonMalformed},
		{name: "frontmatter that never ends", file: "open.md", content: "---\nproject: Leviosa\n# Open\n", reasonCode: ReasonNoProject},
		{name: "truncated JSON", file: "cut.json", content: `{"type":"meeting","metadata":{"tags":["project/Leviosa"]}`, reasonCode: ReasonMalformed},
		{name: "JSON with a syntax error", file: "syntax.json", content: `{"metadata":{"tags":["project/Leviosa"],}}`, reasonCode: ReasonMalformed},
		{name: "not JSON at all", file: "words.json", content: "project: Leviosa", reasonCode: ReasonMalformed},
		{name: "empty JSON file", file: "empty.json", content: "", reasonCode: ReasonMalformed},
		{name: "arbitrary JSON object", file: "export.json", content: `{"rows":[{"project_name":"Leviosa"}],"count":1}`, reasonCode: ReasonNoProject},
		{name: "JSON array", file: "rows.json", content: `[{"project":"Leviosa"}]`, reasonCode: ReasonNoProject},
		{name: "PDF with no routing metadata", file: "Scope.pdf", content: "%PDF-1.4\n% project: Leviosa\n%%EOF\n", reasonCode: ReasonNoProject},
		{name: "untagged audio", file: "memo.m4a", content: "\x00\x00\x00\x20ftypM4A project/Leviosa", reasonCode: ReasonNoProject},
		{name: "plain text naming a project", file: "Leviosa notes.txt", content: "project: Leviosa\n", reasonCode: ReasonNoProject},
		{name: "Markdown without frontmatter", file: "loose.md", content: "# Loose\n\nproject: Leviosa\n", reasonCode: ReasonNoProject},
	})
}

func TestReviewPreviewIsSafe(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	hostile := "# Hostile\n\n<script>alert('x')</script>\n\n<img src=\"https://example.invalid/pixel.png\" onerror=\"alert(1)\">\n\n![remote](https://example.invalid/track.png)\n"
	fixture.drop("hostile.md", hostile)
	fixture.drop("Scope.pdf", "%PDF-1.4\n%%EOF\n")
	fixture.drop("memo.m4a", "\x00\x00\x00\x20ftypM4A")
	fixture.settle()
	fixture.expectQueue("Scope.pdf", "hostile.md", "memo.m4a")

	detail, err := fixture.service.Inspect(fixture.item("hostile.md").ID)
	if err != nil {
		t.Fatalf("inspecting the note: %v", err)
	}
	lowered := strings.ToLower(detail.HTML)
	for _, forbidden := range []string{"<script", "<img", "onerror=\"", "src=\"https://"} {
		if strings.Contains(lowered, forbidden) {
			t.Fatalf("the preview holds active or remote content (%s): %s", forbidden, detail.HTML)
		}
	}
	if detail.PreviewKind != "markdown" || detail.Size != int64(len(hostile)) {
		t.Fatalf("unexpected preview %+v", detail)
	}
	for _, name := range []string{"Scope.pdf", "memo.m4a"} {
		detail, err := fixture.service.Inspect(fixture.item(name).ID)
		if err != nil {
			t.Fatalf("inspecting %s: %v", name, err)
		}
		if detail.Text != "" || detail.HTML != "" {
			t.Fatalf("%s was read as text: %+v", name, detail)
		}
		if detail.Item.Type.Identifier == "" || detail.Item.Type.Identifier == "other" {
			t.Fatalf("%s has no type: %+v", name, detail.Item.Type)
		}
	}
	if _, err := fixture.service.Inspect("no-such-item"); !failures.Is(err, failures.KindNotFound) {
		t.Fatalf("inspecting an unknown item: %v", err)
	}
}

func TestAmbiguousAliasNeedsReview(t *testing.T) {
	prepare := func(fixture *inbox) {
		fixture.project("Finance Reporting", withAliases("Reporting"), withCompany("ppfa"))
		fixture.project("Clinic Reporting", withAliases("reporting"), withCompany("cx"))
		fixture.project("Leviosa", withCompany("ppfa"))
	}
	t.Run("two projects share the alias", func(t *testing.T) {
		fixture := newInbox(t)
		prepare(fixture)
		content := "---\nproject: Reporting\n---\n# Numbers\n"
		fixture.drop("numbers.md", content)
		fixture.settle()
		fixture.expectQueue("numbers.md")
		item := fixture.item("numbers.md")
		if item.ReasonCode != ReasonAmbiguous || !strings.Contains(item.Reason, "Reporting") {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		detail, err := fixture.service.Inspect(item.ID)
		if err != nil {
			t.Fatalf("inspecting the item: %v", err)
		}
		suggested := map[string]string{}
		for _, suggestion := range detail.Suggestions {
			suggested[suggestion.FolderPath] = suggestion.Company
		}
		if len(suggested) != 2 || suggested["projects/Finance Reporting"] != "PPFA" || suggested["projects/Clinic Reporting"] != "CX" {
			t.Fatalf("the suggestions do not show both projects with their company: %+v", detail.Suggestions)
		}
	})
	expectRoutings(t, prepare, []routing{
		{name: "an explicit company narrows the tie", file: "numbers.md",
			content: "---\nproject: Reporting\norg: \"[[ppfa]]\"\n---\n# Numbers\n", filedTo: "projects/Finance Reporting/numbers.md"},
		{name: "an explicit company in JSON narrows the tie", file: "numbers.json",
			content: `{"project":"Reporting","company":"cx"}`, filedTo: "projects/Clinic Reporting/numbers.json"},
		{name: "the tag form is ambiguous too", file: "numbers.json", content: `{"tags":["project/Reporting"]}`, reasonCode: ReasonAmbiguous},
		{name: "a company that matches neither does not break the tie", file: "numbers.md",
			content: "---\nproject: Reporting\norg: \"[[other]]\"\n---\n# Numbers\n", reasonCode: ReasonAmbiguous},
		{name: "a company never selects a project alone", file: "numbers.md", content: "---\norg: \"[[cx]]\"\n---\n# Numbers\n", reasonCode: ReasonNoProject},
	})
}

func TestUnstableFilesWait(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	if stabilityInterval != 2*time.Second {
		t.Fatalf("the two samples must be two seconds apart, not %s", stabilityInterval)
	}
	if launched := NewService(fixture.dossier.Holder, fixture.dossier.Events, nil, fixture.projects, fixture.index); launched.interval != stabilityInterval {
		t.Fatalf("a new service samples every %s", launched.interval)
	}
	clock := time.Date(2026, time.December, 18, 9, 0, 0, 0, time.UTC)
	fixture.service.now = func() time.Time { return clock }
	fixture.service.SetStabilityInterval(stabilityInterval)

	const firstPart = "---\nproject: Leviosa\n---\n# Transcript\n\nFirst part.\n"
	const complete = firstPart + "Second part.\n"
	fixture.drop("transcript.md", firstPart)

	expectWaiting := func(moment string) {
		t.Helper()
		if !fixture.dossier.Exists("inbox/transcript.md") {
			t.Fatalf("%s: the file was moved while still being written", moment)
		}
		if status := fixture.service.Status(); status.Waiting != 1 || status.Review != 0 {
			t.Fatalf("%s: unexpected status %+v", moment, status)
		}
		if names := fixture.names("projects/Leviosa"); len(names) != 0 {
			t.Fatalf("%s: Leviosa holds %v", moment, names)
		}
	}

	fixture.pass()
	expectWaiting("first sample")

	// The file grows before the second sample: sampling starts over.
	clock = clock.Add(stabilityInterval)
	fixture.dossier.Write("inbox/transcript.md", complete)
	fixture.pass()
	expectWaiting("after the file grew")

	// Same size and time, but the two samples are not far enough apart.
	clock = clock.Add(stabilityInterval / 2)
	fixture.pass()
	expectWaiting("half an interval later")

	// Same size, later modification time: still being written.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(fixture.dossier.Path("inbox/transcript.md"), later, later); err != nil {
		t.Fatalf("changing the modification time: %v", err)
	}
	clock = clock.Add(stabilityInterval)
	fixture.pass()
	expectWaiting("after the modification time changed")

	clock = clock.Add(stabilityInterval)
	fixture.pass()
	if content := fixture.dossier.Read("projects/Leviosa/transcript.md"); content != complete {
		t.Fatalf("the filed file is not the complete one: %q", content)
	}
	if status := fixture.service.Status(); status.Waiting != 0 {
		t.Fatalf("unexpected status %+v", status)
	}
	if len(fixture.notices()) != 1 || fixture.filingOperations() != 1 {
		t.Fatal("the file was not filed exactly once")
	}
}

func TestPartialDownloadsAndProtectedFilesAreLeftAlone(t *testing.T) {
	// A user ignore rule still takes precedence inside the inbox.
	patterns := append(visibility.DefaultPatterns(), "*.private", "drafts")
	fixture := newInbox(t, sessiontest.WithSetting(session.SettingIgnorePatterns, patterns))
	leviosaAndAlohomora(fixture)
	left := []string{"report.pdf.crdownload", "video.mp4.part", ".dossier-staging-1234", ".hidden.md", ".env", "_.md",
		"diary.private", "drafts/call.json"}
	for _, name := range left {
		fixture.drop(name, "---\nproject: Leviosa\n---\n")
	}
	fixture.drop("nested/deeper/call.json", projectTagTranscript)
	fixture.drop("nested/unsorted.txt", "words")
	fixture.settle()
	fixture.pass()

	for _, name := range left {
		if !fixture.dossier.Exists("inbox/" + name) {
			t.Errorf("%s was taken out of the inbox", name)
		}
	}
	if !fixture.dossier.Exists("projects/Leviosa/call.json") {
		t.Error("a capture in a subfolder of the inbox was not filed")
	}
	fixture.expectQueue("unsorted.txt")
	if status := fixture.service.Status(); status.Waiting != 0 || status.Blocked != 0 {
		t.Fatalf("ignored files are counted as work: %+v", status)
	}
}

func TestUnreadableArrivalIsBlockedNotWaiting(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser reads every file")
	}
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.drop("locked.json", projectTagTranscript)
	absolute := fixture.dossier.Path("inbox/locked.json")
	if err := os.Chmod(absolute, 0); err != nil {
		t.Fatalf("removing the permissions: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(absolute, 0o644) })
	fixture.settle()
	fixture.pass()

	if !fixture.dossier.Exists("inbox/locked.json") {
		t.Fatal("an unreadable file left the inbox")
	}
	fixture.expectQueue()
	if status := fixture.service.Status(); status.Blocked != 1 || status.Waiting != 0 {
		t.Fatalf("a permission failure must show as blocked intake: %+v", status)
	}

	if err := os.Chmod(absolute, 0o644); err != nil {
		t.Fatalf("restoring the permissions: %v", err)
	}
	fixture.settle()
	if !fixture.dossier.Exists("projects/Leviosa/locked.json") {
		t.Fatal("the file was not filed once it could be read")
	}
	if status := fixture.service.Status(); status.Blocked != 0 || status.Waiting != 0 {
		t.Fatalf("unexpected status %+v", status)
	}
}

func TestUnknownFolderIsNeverFreshIntake(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	// Put there by hand while the app was closed, with an exact match.
	fixture.dossier.Write(unknownFolder+"/standup.json", projectTagTranscript)
	fixture.dossier.Write(unknownFolder+"/nested/deeper.json", projectTagTranscript)
	fixture.settle()
	fixture.pass()
	fixture.restart()
	fixture.settle()

	if !fixture.dossier.Exists(unknownFolder+"/standup.json") || !fixture.dossier.Exists(unknownFolder+"/nested/deeper.json") {
		t.Fatal("a file waiting in unknown was treated as a fresh arrival")
	}
	if names := fixture.names("projects/Leviosa"); len(names) != 0 {
		t.Fatalf("Leviosa received %v", names)
	}
	items := fixture.review()
	if len(items) != 1 || items[0].Path != unknownFolder+"/standup.json" || items[0].Reason == "" || items[0].ReasonCode == "" {
		t.Fatalf("unexpected review queue %+v", items)
	}
	if fixture.service.ReviewCount() != 1 || len(fixture.notices()) != 0 {
		t.Fatal("the count does not follow the files of the unknown folder")
	}
	// The match is offered, and one move files it.
	detail, err := fixture.service.Inspect(items[0].ID)
	if err != nil || len(detail.Suggestions) != 1 || detail.Suggestions[0].FolderPath != "projects/Leviosa" {
		t.Fatalf("unexpected suggestions %+v %v", detail.Suggestions, err)
	}
	outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: items[0].ID, FolderPath: detail.Suggestions[0].FolderPath}})
	if err != nil || !outcomes[0].Moved || !fixture.dossier.Exists("projects/Leviosa/standup.json") {
		t.Fatalf("filing the suggestion: %+v %v", outcomes, err)
	}
}

func TestDestinationThatCannotTakeTheFileNeedsReview(t *testing.T) {
	t.Run("read-only project folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the superuser writes everywhere")
		}
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		folder := fixture.dossier.Path("projects/Leviosa")
		if err := os.Chmod(folder, 0o555); err != nil {
			t.Fatalf("making the folder read-only: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()
		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonDestinationGone || item.Reason == "" {
			t.Fatalf("unexpected reason %+v", item)
		}
		preview, err := fixture.service.PreviewFiling(fixture.item("standup.json").ID, "projects/Leviosa")
		if err != nil || preview.Valid || preview.Message == "" {
			t.Fatalf("a read-only folder is offered as a destination: %+v %v", preview, err)
		}
	})
	t.Run("project folder hidden by a user rule", func(t *testing.T) {
		patterns := append(visibility.DefaultPatterns(), "Leviosa")
		fixture := newInbox(t, sessiontest.WithSetting(session.SettingIgnorePatterns, patterns))
		leviosaAndAlohomora(fixture)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()
		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonDestinationGone {
			t.Fatalf("unexpected reason %+v", item)
		}
		if names := fixture.names("projects/Leviosa"); len(names) != 0 {
			t.Fatalf("a hidden folder received %v", names)
		}
	})
}

func TestAutoFilingOffSendsStableArrivalsToReview(t *testing.T) {
	expectRoutings(t, leviosaAndAlohomora, []routing{
		{name: "an exact match", file: "standup.json", content: projectTagTranscript, reasonCode: ReasonAutoFilingOff},
		{name: "an unresolved file keeps its own reason", file: "loose.md", content: "# Loose\n", reasonCode: ReasonNoProject},
	}, sessiontest.WithSetting(session.SettingAutoFile, false))

	t.Run("the match is still suggested", func(t *testing.T) {
		fixture := newInbox(t, sessiontest.WithSetting(session.SettingAutoFile, false))
		leviosaAndAlohomora(fixture)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()
		detail, err := fixture.service.Inspect(fixture.item("standup.json").ID)
		if err != nil {
			t.Fatalf("inspecting the item: %v", err)
		}
		if len(detail.Suggestions) != 1 || detail.Suggestions[0].FolderPath != "projects/Leviosa" {
			t.Fatalf("unexpected suggestions %+v", detail.Suggestions)
		}
	})
}

func TestReadOnlyDossierMovesNothing(t *testing.T) {
	fixture := newInbox(t, sessiontest.ReadOnly())
	leviosaAndAlohomora(fixture)
	fixture.drop("standup.json", projectTagTranscript)
	fixture.dossier.Write(unknownFolder+"/older.md", "# Older\n")
	fixture.settle()
	fixture.pass()

	if !fixture.dossier.Exists("inbox/standup.json") || !fixture.dossier.Exists(unknownFolder+"/older.md") {
		t.Fatal("a read-only dossier was changed")
	}
	if names := fixture.names("projects/Leviosa"); len(names) != 0 {
		t.Fatalf("Leviosa holds %v", names)
	}
	item := ReviewItem{}
	if _, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: item.ID, FolderPath: "projects/Leviosa"}}); !failures.Is(err, failures.KindReadOnly) {
		t.Fatalf("filing in a read-only dossier: %v", err)
	}
	if _, err := fixture.service.UndoFiling(fixture.mutation(), "operation"); !failures.Is(err, failures.KindReadOnly) {
		t.Fatalf("undoing in a read-only dossier: %v", err)
	}
}

func TestNoDossierAnswersEmpty(t *testing.T) {
	service := NewService(session.NewHolder(), &sessiontest.Recorder{}, nil, &fakeProjects{}, &fakeIndex{})
	if count := service.ReviewCount(); count != 0 {
		t.Fatalf("review count %d without a dossier", count)
	}
	if status := service.Status(); status != (Status{}) {
		t.Fatalf("status %+v without a dossier", status)
	}
	if _, err := service.ListReview(); !failures.Is(err, failures.KindNoDossier) {
		t.Fatalf("listing without a dossier: %v", err)
	}
	if _, err := service.Inspect("item"); !failures.Is(err, failures.KindNoDossier) {
		t.Fatalf("inspecting without a dossier: %v", err)
	}
	if _, err := service.PreviewFiling("item", "projects"); !failures.Is(err, failures.KindNoDossier) {
		t.Fatalf("previewing without a dossier: %v", err)
	}
	if _, err := service.FileItems(domain.Mutation{}, nil); !failures.Is(err, failures.KindNoDossier) {
		t.Fatalf("filing without a dossier: %v", err)
	}
	if _, err := service.UndoFiling(domain.Mutation{}, "operation"); !failures.Is(err, failures.KindNoDossier) {
		t.Fatalf("undoing without a dossier: %v", err)
	}
}

func TestA14ReviewCountsFollowDisk(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.dossier.Mkdir("reference")
	contents := map[string]string{
		"alpha.md":   "# Alpha\n",
		"beta.pdf":   "%PDF-1.4 beta",
		"gamma.json": `{"note":"arbitrary"}`,
		"delta.md":   "# Delta\n",
	}
	for _, name := range []string{"alpha.md", "beta.pdf", "gamma.json"} {
		fixture.drop(name, contents[name])
	}
	fixture.settle()
	fixture.expectQueue("alpha.md", "beta.pdf", "gamma.json")
	if count := fixture.lastCount(); count != 3 {
		t.Fatalf("the published count is %d, expected 3", count)
	}

	// Restart: a capture landed in unknown while the app was closed and the
	// review rows are gone. They are rebuilt from the files found there.
	fixture.dossier.Write(unknownFolder+"/delta.md", contents["delta.md"])
	if _, err := fixture.dossier.Session.Catalog.Exec(`DELETE FROM inbox_items`); err != nil {
		t.Fatalf("dropping the review rows: %v", err)
	}
	fixture.restart()
	fixture.pass()
	fixture.expectQueue("alpha.md", "beta.pdf", "delta.md", "gamma.json")
	if count := fixture.lastCount(); count != 4 {
		t.Fatalf("the published count is %d, expected 4", count)
	}
	for _, item := range fixture.review() {
		if item.Reason == "" || item.ReasonCode == "" || item.Manual {
			t.Fatalf("a rebuilt row has no reason: %+v", item)
		}
	}
	// A restart that keeps its rows keeps them as they are.
	before := fixture.review()
	fixture.restart()
	fixture.settle()
	if after := fixture.review(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a restart changed the review rows:\n%v\n%v", before, after)
	}

	// Skip: looking at items and previewing destinations changes nothing.
	published := len(fixture.dossier.Events.Named(domain.EventReviewCountChanged))
	for _, item := range before {
		if _, err := fixture.service.Inspect(item.ID); err != nil {
			t.Fatalf("inspecting %s: %v", item.Name, err)
		}
		preview, err := fixture.service.PreviewFiling(item.ID, "projects/Leviosa")
		if err != nil || !preview.Valid || preview.FinalPath != "projects/Leviosa/"+item.Name {
			t.Fatalf("previewing %s: %+v %v", item.Name, preview, err)
		}
	}
	fixture.pass()
	fixture.expectQueue("alpha.md", "beta.pdf", "delta.md", "gamma.json")
	if after := fixture.review(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatal("skipping changed the review rows")
	}
	if len(fixture.dossier.Events.Named(domain.EventReviewCountChanged)) != published {
		t.Fatal("skipping published a new count")
	}

	// Batch move: each request has its own preflight; only the successful
	// moves leave the queue.
	fixture.dossier.Write("projects/Leviosa/gamma.json", "already here")
	collision, err := fixture.service.PreviewFiling(fixture.item("gamma.json").ID, "projects/Leviosa")
	if err != nil || collision.Valid || !collision.Collision || collision.Message == "" {
		t.Fatalf("the collision was not previewed: %+v %v", collision, err)
	}
	requests := []FilingRequest{
		{ItemID: fixture.item("alpha.md").ID, FolderPath: "projects/Leviosa"},
		{ItemID: fixture.item("beta.pdf").ID, FolderPath: "projects/Missing"},
		{ItemID: fixture.item("gamma.json").ID, FolderPath: "projects/Leviosa"},
		{ItemID: fixture.item("delta.md").ID, FolderPath: "reference"},
		{ItemID: "no-such-item", FolderPath: "reference"},
	}
	outcomes, err := fixture.service.FileItems(fixture.mutation(), requests)
	if err != nil {
		t.Fatalf("filing the batch: %v", err)
	}
	if len(outcomes) != len(requests) {
		t.Fatalf("%d outcomes for %d requests", len(outcomes), len(requests))
	}
	expectedMoves := []string{"projects/Leviosa/alpha.md", "", "", "reference/delta.md", ""}
	for index, outcome := range outcomes {
		if outcome.ItemID != requests[index].ItemID {
			t.Fatalf("outcome %d answers %q", index, outcome.ItemID)
		}
		if expectedMoves[index] == "" {
			if outcome.Moved || outcome.FinalPath != "" || outcome.OperationID != "" || outcome.Message == "" || outcome.Code == "" {
				t.Fatalf("request %d must fail with a reason: %+v", index, outcome)
			}
			continue
		}
		if !outcome.Moved || outcome.FinalPath != expectedMoves[index] || outcome.OperationID == "" {
			t.Fatalf("request %d must move to %s: %+v", index, expectedMoves[index], outcome)
		}
	}
	if outcomes[2].Code != string(failures.KindNameTaken) {
		t.Fatalf("the collision reports %q", outcomes[2].Code)
	}
	if fixture.dossier.Read("projects/Leviosa/alpha.md") != contents["alpha.md"] || fixture.dossier.Read("reference/delta.md") != contents["delta.md"] {
		t.Fatal("a filed file was rewritten")
	}
	if fixture.dossier.Read("projects/Leviosa/gamma.json") != "already here" {
		t.Fatal("the file already at the destination was replaced")
	}
	fixture.expectQueue("beta.pdf", "gamma.json")
	if count := fixture.lastCount(); count != 2 {
		t.Fatalf("the published count is %d, expected 2", count)
	}
	if indexed := fixture.index.paths(); !equal(indexed, []string{"projects/Leviosa/alpha.md", "reference/delta.md"}) {
		t.Fatalf("the index was told about %v", indexed)
	}

	// Collide again, then keep both: the first free numbered name is used.
	fixture.dossier.Write("projects/Leviosa/gamma 2.json", "second copy")
	keepBoth := []FilingRequest{{ItemID: fixture.item("gamma.json").ID, FolderPath: "projects/Leviosa", Collision: "keepBoth"}}
	outcomes, err = fixture.service.FileItems(fixture.mutation(), keepBoth)
	if err != nil || len(outcomes) != 1 || !outcomes[0].Moved || outcomes[0].FinalPath != "projects/Leviosa/gamma 3.json" {
		t.Fatalf("keeping both: %+v %v", outcomes, err)
	}
	if fixture.dossier.Read("projects/Leviosa/gamma 3.json") != contents["gamma.json"] ||
		fixture.dossier.Read("projects/Leviosa/gamma.json") != "already here" ||
		fixture.dossier.Read("projects/Leviosa/gamma 2.json") != "second copy" {
		t.Fatal("keeping both changed a file")
	}
	fixture.expectQueue("beta.pdf")

	// Another editor moves the last item: the queue follows the disk.
	if err := os.Rename(fixture.dossier.Path(unknownFolder+"/beta.pdf"), fixture.dossier.Path("reference/beta.pdf")); err != nil {
		t.Fatalf("moving the file outside the app: %v", err)
	}
	fixture.pass()
	fixture.expectQueue()
	if count := fixture.lastCount(); count != 0 {
		t.Fatalf("the published count is %d, expected 0", count)
	}
}

func TestA14FilingRefusesUnsafeDestinations(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.dossier.Mkdir(".git")
	fixture.dossier.Mkdir("reference")
	fixture.dossier.Write("reference/file.txt", "a file, not a folder")
	outside := filepath.Join(filepath.Dir(fixture.dossier.Root), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("creating a folder outside the dossier: %v", err)
	}
	if err := os.Symlink(outside, fixture.dossier.Path("reference/link")); err != nil {
		t.Fatalf("creating a link: %v", err)
	}
	fixture.drop("loose.md", "# Loose\n")
	fixture.settle()
	item := fixture.item("loose.md")

	destinations := []string{"", "  ", "../outside", "projects/../../outside", outside, ".git", "inbox", unknownFolder,
		"reference/file.txt", "reference/link", "projects/Nowhere"}
	for _, destination := range destinations {
		preview, err := fixture.service.PreviewFiling(item.ID, destination)
		if err != nil || preview.Valid || preview.Message == "" {
			t.Errorf("destination %q was previewed as valid: %+v %v", destination, preview, err)
		}
		outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: item.ID, FolderPath: destination, Collision: "keepBoth"}})
		if err != nil || len(outcomes) != 1 || outcomes[0].Moved || outcomes[0].Message == "" {
			t.Errorf("destination %q was accepted: %+v %v", destination, outcomes, err)
		}
	}
	fixture.expectQueue("loose.md")
	if names, _ := os.ReadDir(outside); len(names) != 0 {
		t.Fatal("a file left the dossier")
	}
	if fixture.filingOperations() != 0 {
		t.Fatal("a refused filing was journaled")
	}

	// A request made for another dossier is refused as a whole.
	stale := domain.Mutation{WorkspaceID: "another-workspace"}
	if _, err := fixture.service.FileItems(stale, []FilingRequest{{ItemID: item.ID, FolderPath: "reference"}}); !failures.Is(err, failures.KindStaleSession) {
		t.Fatalf("a stale request was not refused: %v", err)
	}
	fixture.expectQueue("loose.md")

	// The same request sent twice files once and answers the same.
	mutation := fixture.mutation()
	mutation.IdempotencyKey = "file-loose-once"
	request := []FilingRequest{{ItemID: item.ID, FolderPath: "reference"}}
	first, err := fixture.service.FileItems(mutation, request)
	if err != nil || !first[0].Moved {
		t.Fatalf("filing in a reference folder: %+v %v", first, err)
	}
	second, err := fixture.service.FileItems(mutation, request)
	if err != nil || fmt.Sprint(second) != fmt.Sprint(first) {
		t.Fatalf("the repeated request answered %+v %v, first %+v", second, err, first)
	}
	if fixture.filingOperations() != 1 || !fixture.dossier.Exists("reference/loose.md") {
		t.Fatal("the repeated request filed again")
	}
	fixture.expectQueue()
}

func TestA14UndoReturnsWithManualMarker(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.drop("standup.json", projectTagTranscript)
	fixture.settle()
	const filed = "projects/Leviosa/standup.json"
	notices := fixture.notices()
	if len(notices) != 1 || notices[0].OperationID == "" || !fixture.dossier.Exists(filed) {
		t.Fatalf("the transcript was not filed with an Undo: %+v", notices)
	}

	returned, err := fixture.service.UndoFiling(fixture.mutation(), notices[0].OperationID)
	if err != nil {
		t.Fatalf("undoing the filing: %v", err)
	}
	if !returned.Manual || returned.Path != unknownFolder+"/standup.json" || returned.Name != "standup.json" ||
		returned.ReasonCode != ReasonManual || returned.Reason == "" || returned.ID == "" {
		t.Fatalf("unexpected returned item %+v", returned)
	}
	if fixture.dossier.Exists(filed) {
		t.Fatal("the file is still in the project")
	}
	if fixture.dossier.Read(returned.Path) != projectTagTranscript {
		t.Fatal("the returned file was rewritten")
	}
	fixture.expectQueue("standup.json")
	if count := fixture.lastCount(); count != 1 {
		t.Fatalf("the published count is %d, expected 1", count)
	}
	if indexed := fixture.index.paths(); !equal(indexed, []string{filed, filed}) {
		t.Fatalf("the index was not told the file left: %v", indexed)
	}

	// Automation must not move it again: not on the next passes, not after
	// a restart.
	fixture.settle()
	fixture.pass()
	fixture.restart()
	fixture.settle()
	fixture.expectQueue("standup.json")
	if fixture.dossier.Exists(filed) || !fixture.item("standup.json").Manual {
		t.Fatal("the returned file was routed again")
	}
	if len(fixture.notices()) != 1 || fixture.filingOperations() != 1 {
		t.Fatal("the returned file was filed again")
	}

	// The same Undo cannot run twice.
	if _, err := fixture.service.UndoFiling(fixture.mutation(), notices[0].OperationID); !failures.Is(err, failures.KindConflict) {
		t.Fatalf("a second Undo was not refused: %v", err)
	}
	if _, err := fixture.service.UndoFiling(fixture.mutation(), "no-such-operation"); !failures.Is(err, failures.KindConflict) {
		t.Fatalf("an unknown operation was not refused: %v", err)
	}
	fixture.expectQueue("standup.json")

	// The user files it by hand, and that filing can be undone as well.
	outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: returned.ID, FolderPath: "projects/Alohomora"}})
	if err != nil || len(outcomes) != 1 || !outcomes[0].Moved || outcomes[0].FinalPath != "projects/Alohomora/standup.json" {
		t.Fatalf("filing by hand: %+v %v", outcomes, err)
	}
	fixture.expectQueue()
	again, err := fixture.service.UndoFiling(fixture.mutation(), outcomes[0].OperationID)
	if err != nil || !again.Manual || again.Path != unknownFolder+"/standup.json" {
		t.Fatalf("undoing the manual filing: %+v %v", again, err)
	}
	fixture.expectQueue("standup.json")
	if fixture.dossier.Exists("projects/Alohomora/standup.json") {
		t.Fatal("the file is still in the project")
	}
}

func TestA14UndoLeavesAnEditedFileInPlace(t *testing.T) {
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.drop("standup.json", projectTagTranscript)
	fixture.drop("planning.md", "---\nproject: Leviosa\n---\n# Planning\n")
	fixture.settle()
	operations := map[string]string{}
	for _, notice := range fixture.notices() {
		operations[notice.Path] = notice.OperationID
	}

	// Edited since it was filed: it stays where it is.
	edited := projectTagTranscript + "\n"
	fixture.dossier.Write("projects/Leviosa/standup.json", edited)
	if _, err := fixture.service.UndoFiling(fixture.mutation(), operations["projects/Leviosa/standup.json"]); !failures.Is(err, failures.KindSourceChanged) {
		t.Fatalf("undoing an edited file: %v", err)
	}
	if fixture.dossier.Read("projects/Leviosa/standup.json") != edited {
		t.Fatal("the edited file was touched")
	}

	// Moved away since: nothing to return.
	if err := os.Rename(fixture.dossier.Path("projects/Leviosa/planning.md"), fixture.dossier.Path("projects/Alohomora/planning.md")); err != nil {
		t.Fatalf("moving the file outside the app: %v", err)
	}
	if _, err := fixture.service.UndoFiling(fixture.mutation(), operations["projects/Leviosa/planning.md"]); !failures.Is(err, failures.KindNotFound) {
		t.Fatalf("undoing a file that moved: %v", err)
	}
	fixture.expectQueue()

	// A name taken in unknown meanwhile: the returned file gets a numbered
	// name and keeps its original one for the next filing.
	fixture.drop("report.md", "---\nproject: Leviosa\n---\n# Report\n")
	fixture.settle()
	operationID := fixture.notices()[len(fixture.notices())-1].OperationID
	fixture.dossier.Write(unknownFolder+"/report.md", "# Another report\n")
	returned, err := fixture.service.UndoFiling(fixture.mutation(), operationID)
	if err != nil || returned.Path != unknownFolder+"/report 2.md" || returned.Name != "report.md" || !returned.Manual {
		t.Fatalf("unexpected returned item %+v %v", returned, err)
	}
	fixture.pass()
	fixture.expectQueue("report.md", "report 2.md")
	if !fixture.item("report 2.md").Manual || fixture.item("report.md").Manual {
		t.Fatal("the manual marker is on the wrong item")
	}
}

func TestMeetingsRouteByMonthWhenEnabled(t *testing.T) {
	meetings := sessiontest.WithSetting(session.SettingMeetingsPath, "meetings")
	expectRoutings(t, leviosaAndAlohomora, []routing{
		{name: "dated meeting", file: "standup.json",
			content: `{"type":"meeting","date":"2026-03-05","metadata":{"tags":["project/Leviosa"]}}`, filedTo: "meetings/2026/March/standup.json"},
		{name: "date with a time", file: "standup.json",
			content: `{"type":"Meeting","metadata":{"date":"2025-12-31T23:30:00-06:00","project":"Leviosa"}}`, filedTo: "meetings/2025/December/standup.json"},
		{name: "frontmatter date", file: "standup.md",
			content: "---\ntype: meeting\ndate: 2026-07-04\nproject: Alohomora\n---\n# Standup\n", filedTo: "meetings/2026/July/standup.md"},
		{name: "missing date", file: "standup.json", content: projectTagTranscript, reasonCode: ReasonMissingDate},
		{name: "invalid date", file: "standup.json",
			content: `{"type":"meeting","date":"next Tuesday","metadata":{"tags":["project/Leviosa"]}}`, reasonCode: ReasonMissingDate},
		{name: "impossible date", file: "standup.json",
			content: `{"type":"meeting","date":"2026-02-30","metadata":{"tags":["project/Leviosa"]}}`, reasonCode: ReasonMissingDate},
		{name: "meeting without a project", file: "standup.json", content: `{"type":"meeting","date":"2026-03-05"}`, reasonCode: ReasonNoProject},
		{name: "a note that is not a meeting goes to the project", file: "planning.md",
			content: "---\ndate: 2026-03-05\nproject: Leviosa\n---\n# Planning\n", filedTo: "projects/Leviosa/planning.md"},
	}, meetings)

	t.Run("project root when the central folder is off", func(t *testing.T) {
		expectRoutings(t, leviosaAndAlohomora, []routing{
			{name: "dated meeting", file: "standup.json",
				content: `{"type":"meeting","date":"2026-03-05","metadata":{"tags":["project/Leviosa"]}}`, filedTo: "projects/Leviosa/standup.json"},
			{name: "meeting without a date", file: "standup.json", content: projectTagTranscript, filedTo: "projects/Leviosa/standup.json"},
		})
	})

	t.Run("the month folder is reused and nothing is replaced", func(t *testing.T) {
		fixture := newInbox(t, meetings)
		leviosaAndAlohomora(fixture)
		first := `{"type":"meeting","date":"2026-03-05","metadata":{"tags":["project/Leviosa"]}}`
		second := `{"type":"meeting","date":"2026-03-19","metadata":{"tags":["project/Alohomora"]}}`
		fixture.drop("standup.json", first)
		fixture.settle()
		fixture.drop("standup.json", second)
		fixture.drop("retro.json", second)
		fixture.settle()
		if fixture.dossier.Read("meetings/2026/March/standup.json") != first {
			t.Fatal("the first meeting was replaced")
		}
		if fixture.dossier.Read("meetings/2026/March/retro.json") != second {
			t.Fatal("the second meeting of the month was not filed")
		}
		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonNameCollision {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		if names := fixture.names("projects/Leviosa"); len(names) != 0 {
			t.Fatalf("the project folder received %v", names)
		}
	})
}

func TestMeetingKeepsItsProjectWhileTheIndexIsBusy(t *testing.T) {
	const meeting = `{"type":"meeting","date":"2026-03-05","metadata":{"tags":["project/Leviosa"]}}`
	const filed = "meetings/2026/March/standup.json"
	prepare := func(t *testing.T) (*inbox, func() int) {
		fixture := newInbox(t, sessiontest.WithSetting(session.SettingMeetingsPath, "meetings"))
		leviosa := fixture.project("Leviosa")
		fixture.project("Alohomora")
		catalog := fixture.dossier.Session.Catalog
		if _, err := catalog.Exec(`INSERT INTO projects (id, display_name) VALUES (?, ?)`, leviosa.ID, leviosa.DisplayName); err != nil {
			t.Fatalf("enrolling the project: %v", err)
		}
		linked := func() int {
			return fixture.dossier.Count(`SELECT COUNT(*) FROM file_projects fp JOIN files f ON f.id = fp.file_id
				WHERE f.path = ? AND fp.project_id = ? AND fp.origin = 'meeting'`, filed, leviosa.ID)
		}
		fixture.drop("standup.json", meeting)
		return fixture, linked
	}

	t.Run("indexed at once", func(t *testing.T) {
		fixture, linked := prepare(t)
		fixture.index.indexing = true
		fixture.settle()
		if !fixture.dossier.Exists(filed) || linked() != 1 || len(fixture.service.links) != 0 {
			t.Fatalf("the relationship was not recorded with the filing: %d links, %d waiting", linked(), len(fixture.service.links))
		}
		fixture.settle()
		if linked() != 1 {
			t.Fatalf("%d relationships for one meeting", linked())
		}
	})

	t.Run("indexed after the scan that was running", func(t *testing.T) {
		fixture, linked := prepare(t)
		fixture.settle()
		fixture.pass()
		if !fixture.dossier.Exists(filed) || linked() != 0 || len(fixture.service.links) != 1 {
			t.Fatalf("unexpected state before the file is indexed: %d links, %d waiting", linked(), len(fixture.service.links))
		}
		if err := indexFile(fixture.dossier.Session, filed); err != nil {
			t.Fatalf("indexing the file: %v", err)
		}
		fixture.pass()
		if linked() != 1 || len(fixture.service.links) != 0 {
			t.Fatalf("the relationship was lost: %d links, %d waiting", linked(), len(fixture.service.links))
		}
		fixture.settle()
		if linked() != 1 {
			t.Fatalf("%d relationships for one meeting", linked())
		}
	})

	t.Run("a meeting moved away stops waiting", func(t *testing.T) {
		fixture, linked := prepare(t)
		fixture.settle()
		if err := os.Remove(fixture.dossier.Path(filed)); err != nil {
			t.Fatalf("removing the file: %v", err)
		}
		fixture.pass()
		if linked() != 0 || len(fixture.service.links) != 0 {
			t.Fatalf("a missing meeting is still waiting: %d links, %d waiting", linked(), len(fixture.service.links))
		}
	})

	t.Run("a meeting never indexed stops waiting in the end", func(t *testing.T) {
		fixture, _ := prepare(t)
		clock := time.Now()
		fixture.service.now = func() time.Time { return clock }
		fixture.settle()
		clock = clock.Add(linkLifetime + time.Minute)
		fixture.pass()
		if len(fixture.service.links) != 0 {
			t.Fatal("the relationship waits forever")
		}
	})
}

// writeHugeTranscript writes a JSON transcript of at least the given size:
// a huge array intake has no use for, with the routing fields before or
// after it.
func writeHugeTranscript(t *testing.T, absolute string, minimumBytes int, routing string, routingFirst bool, arrayKey string) int64 {
	t.Helper()
	file, err := os.Create(absolute)
	if err != nil {
		t.Fatalf("creating the transcript: %v", err)
	}
	writer := bufio.NewWriterSize(file, 1<<20)
	written := 0
	write := func(text string) {
		count, err := writer.WriteString(text)
		if err != nil {
			t.Fatalf("writing the transcript: %v", err)
		}
		written += count
	}
	write("{")
	if routingFirst {
		write(routing + ",")
	}
	write(`"` + arrayKey + `":[`)
	for segment := 0; written < minimumBytes; segment++ {
		if segment > 0 {
			write(",")
		}
		if arrayKey == "tags" {
			write(fmt.Sprintf(`"topic-%d"`, segment))
			continue
		}
		write(fmt.Sprintf(`{"speaker":"Speaker %d","start":%d.5,"tags":["project/Alohomora"],"text":"Segment %d of a long meeting, nothing intake needs to keep."}`,
			segment%4, segment, segment))
	}
	write("]")
	if !routingFirst {
		write("," + routing)
	}
	write("}")
	if err := writer.Flush(); err != nil {
		t.Fatalf("writing the transcript: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("closing the transcript: %v", err)
	}
	return int64(written)
}

// peakHeapGrowth runs work and returns how much the live heap grew at its
// highest, sampled while it runs.
func peakHeapGrowth(work func()) uint64 {
	const sampleInterval = 2 * time.Millisecond
	runtime.GC()
	var statistics runtime.MemStats
	runtime.ReadMemStats(&statistics)
	baseline := statistics.HeapAlloc
	stop := make(chan struct{})
	result := make(chan uint64)
	go func() {
		peak := baseline
		ticker := time.NewTicker(sampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				result <- peak - baseline
				return
			case <-ticker.C:
				var sampled runtime.MemStats
				runtime.ReadMemStats(&sampled)
				peak = max(peak, sampled.HeapAlloc)
			}
		}
	}()
	work()
	close(stop)
	return <-result
}

func TestA18HugeJSONIsStreamed(t *testing.T) {
	const (
		megabyte = 1 << 20
		// transcriptBytes is far above anything intake may keep in memory.
		transcriptBytes = 32 * megabyte
		// heapAllowance is what one pass may add to the heap at its peak.
		heapAllowance = 12 * megabyte
		timeAllowance = 60 * time.Second
	)
	const routingFields = `"type":"meeting","metadata":{"tags":["project/Leviosa"]}`
	if maximumMetadataBytes != 256*1024 || maximumMetadataDepth != 16 {
		t.Fatalf("metadata is limited to 256 KiB and 16 levels, not %d bytes and %d levels", maximumMetadataBytes, maximumMetadataDepth)
	}

	for _, layout := range []struct {
		name         string
		routingFirst bool
	}{{"routing fields before the transcript", true}, {"routing fields after the transcript", false}} {
		t.Run(layout.name, func(t *testing.T) {
			fixture := newInbox(t)
			leviosaAndAlohomora(fixture)
			size := writeHugeTranscript(t, fixture.dossier.Path("inbox/recording.meeting.json"), transcriptBytes, routingFields, layout.routingFirst, "segments")
			started := time.Now()
			growth := peakHeapGrowth(fixture.settle)
			elapsed := time.Since(started)
			information, err := os.Stat(fixture.dossier.Path("projects/Leviosa/recording.meeting.json"))
			if err != nil {
				t.Fatalf("the transcript was not filed in Leviosa: %v; review queue %+v", err, fixture.review())
			}
			if information.Size() != size {
				t.Fatalf("the filed transcript has %d bytes, expected %d", information.Size(), size)
			}
			fixture.expectQueue()
			if names := fixture.names("projects/Alohomora"); len(names) != 0 {
				t.Fatalf("tags inside the transcript routed the file: %v", names)
			}
			t.Logf("%d MB routed in %s, heap grew by %d KB at most", size/megabyte, elapsed.Round(time.Millisecond), growth/1024)
			if elapsed > timeAllowance {
				t.Fatalf("routing took %s", elapsed)
			}
			if growth > heapAllowance {
				t.Fatalf("the heap grew by %d MB for a %d MB file: the transcript was buffered", growth/megabyte, size/megabyte)
			}
		})
	}

	t.Run("an oversize allowlisted value is refused without being buffered", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		size := writeHugeTranscript(t, fixture.dossier.Path("inbox/flood.json"), transcriptBytes, `"project":"Leviosa"`, true, "tags")
		growth := peakHeapGrowth(fixture.settle)
		fixture.expectQueue("flood.json")
		item := fixture.item("flood.json")
		if item.ReasonCode != ReasonMalformed || item.Reason == "" {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		if information, err := os.Stat(fixture.dossier.Path(unknownFolder + "/flood.json")); err != nil || information.Size() != size {
			t.Fatalf("the file waiting for review is not intact: %v", err)
		}
		if growth > heapAllowance {
			t.Fatalf("the heap grew by %d MB: the oversize value was buffered before it was refused", growth/megabyte)
		}
		// Looking at it in the review does not buffer it either.
		growth = peakHeapGrowth(func() {
			if _, err := fixture.service.Inspect(item.ID); err != nil {
				t.Errorf("inspecting the item: %v", err)
			}
		})
		if growth > heapAllowance {
			t.Fatalf("the heap grew by %d MB while previewing", growth/megabyte)
		}
	})

	nested := func(levels int) string {
		return strings.Repeat("[", levels) + `"project/Alohomora"` + strings.Repeat("]", levels)
	}
	yamlNested := func(levels int) string {
		lines := []string{"---", "project: Leviosa", "title:"}
		for level := 1; level <= levels; level++ {
			lines = append(lines, strings.Repeat("  ", level)+"level:")
		}
		lines[len(lines)-1] += " bottom"
		return strings.Join(append(lines, "---", "# Deep", ""), "\n")
	}
	oversize := strings.Repeat("x", maximumMetadataBytes+1)
	expectRoutings(t, leviosaAndAlohomora, []routing{
		{name: "allowlisted JSON nested deeper than the limit", file: "deep.json",
			content: `{"project":"Leviosa","title":` + nested(maximumMetadataDepth+1) + `}`, reasonCode: ReasonMalformed},
		{name: "deep nesting under metadata", file: "deep.json",
			content: `{"project":"Leviosa","metadata":{"tags":` + nested(4*maximumMetadataDepth) + `}}`, reasonCode: ReasonMalformed},
		{name: "allowlisted JSON within the limit", file: "shallow.json",
			content: `{"project":"Leviosa","title":` + nested(3) + `}`, filedTo: "projects/Leviosa/shallow.json"},
		{name: "deep nesting outside the allowlist is skipped", file: "skipped.json",
			content: `{"project":"Leviosa","payload":` + nested(4*maximumMetadataDepth) + `}`, filedTo: "projects/Leviosa/skipped.json"},
		{name: "oversize allowlisted JSON text", file: "long.json",
			content: `{"project":"Leviosa","title":"` + oversize + `"}`, reasonCode: ReasonMalformed},
		{name: "oversize text outside the allowlist is skipped", file: "body.json",
			content: `{"project":"Leviosa","body":"` + oversize + `"}`, filedTo: "projects/Leviosa/body.json"},
		{name: "frontmatter nested deeper than the limit", file: "deep.md", content: yamlNested(maximumMetadataDepth + 4), reasonCode: ReasonMalformed},
		{name: "frontmatter just over the size limit", file: "long.md",
			content: "---\nproject: Leviosa\ntitle: " + oversize + "\n---\n# Long\n", reasonCode: ReasonMalformed},
	})

	t.Run("frontmatter far over the size limit is not parsed", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.drop("flood.md", "---\nproject: Leviosa\ntitle: "+strings.Repeat("x", 8*maximumMetadataBytes)+"\n---\n# Flood\n")
		fixture.settle()
		fixture.expectQueue("flood.md")
		if item := fixture.item("flood.md"); item.Reason == "" || item.ReasonCode == "" {
			t.Fatalf("the refused file has no reason: %+v", item)
		}
	})
}

func TestA18MetadataIsNeverUsedAsAPath(t *testing.T) {
	prepare := func(fixture *inbox) {
		leviosaAndAlohomora(fixture)
		if err := os.MkdirAll(filepath.Join(filepath.Dir(fixture.dossier.Root), "outside"), 0o755); err != nil {
			fixture.t.Fatalf("creating a folder outside the dossier: %v", err)
		}
		fixture.dossier.Mkdir("reference/private")
	}
	note := func(lines ...string) string {
		return "---\n" + strings.Join(lines, "\n") + "\n---\n# Note\n"
	}
	expectRoutings(t, prepare, []routing{
		{name: "traversal in a project path", file: "note.md", content: note("project_path: ../outside"), reasonCode: ReasonUnknown},
		{name: "traversal back into a project", file: "note.md", content: note("project_path: projects/Alohomora/../Leviosa"), reasonCode: ReasonUnknown},
		{name: "absolute project path", file: "note.md", content: note("project_path: /tmp"), reasonCode: ReasonUnknown},
		{name: "an ordinary folder is not a project", file: "note.md", content: note("project_path: reference/private"), reasonCode: ReasonUnknown},
		{name: "a subfolder of a project is not the project", file: "note.md", content: note("project_path: projects/Leviosa/meetings"), reasonCode: ReasonUnknown},
		{name: "traversal in a homepage link", file: "note.md", content: note(`project: "[[../outside/_index]]"`), reasonCode: ReasonUnknown},
		{name: "traversal in a project tag", file: "note.json", content: `{"tags":["project/../../outside"]}`, reasonCode: ReasonUnknown},
		{name: "fields outside the allowlist are not instructions", file: "note.json",
			content: `{"destination":"../outside","move_to":"projects/Leviosa","folder":"projects/Leviosa","script":"rm -rf ."}`, reasonCode: ReasonNoProject},
	})
	t.Run("nothing leaves the dossier", func(t *testing.T) {
		fixture := newInbox(t)
		prepare(fixture)
		fixture.drop("note.md", note("project_path: ../outside", `project: "[[../outside/_index]]"`))
		fixture.settle()
		outside := filepath.Join(filepath.Dir(fixture.dossier.Root), "outside")
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Fatalf("the folder outside the dossier holds %v (%v)", entries, err)
		}
	})
}

func TestDuplicateIsFlaggedNeverDiscarded(t *testing.T) {
	t.Run("same name and same bytes", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.dossier.Write("projects/Leviosa/standup.json", projectTagTranscript)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()
		fixture.pass()

		fixture.expectQueue("standup.json")
		item := fixture.item("standup.json")
		if item.ReasonCode != ReasonDuplicate || !strings.Contains(item.Reason, "Leviosa") {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		for _, copyPath := range []string{"projects/Leviosa/standup.json", unknownFolder + "/standup.json"} {
			if fixture.dossier.Read(copyPath) != projectTagTranscript {
				t.Fatalf("%s is not intact", copyPath)
			}
		}
		if names := fixture.names("projects/Leviosa"); !equal(names, []string{"standup.json"}) {
			t.Fatalf("Leviosa holds %v", names)
		}
		// The user may still keep both.
		outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: item.ID, FolderPath: "projects/Leviosa", Collision: "keepBoth"}})
		if err != nil || !outcomes[0].Moved || outcomes[0].FinalPath != "projects/Leviosa/standup 2.json" {
			t.Fatalf("keeping both copies: %+v %v", outcomes, err)
		}
		fixture.expectQueue()
	})

	t.Run("same name and other bytes", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.dossier.Write("projects/Leviosa/standup.json", `{"earlier":true}`)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()

		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonNameCollision || item.Reason == "" {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		if fixture.dossier.Read("projects/Leviosa/standup.json") != `{"earlier":true}` ||
			fixture.dossier.Read(unknownFolder+"/standup.json") != projectTagTranscript {
			t.Fatal("a copy was replaced")
		}
	})

	t.Run("same name in another case", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.dossier.Write("projects/Leviosa/Standup.JSON", projectTagTranscript)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.settle()

		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonDuplicate {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		if names := fixture.names("projects/Leviosa"); !equal(names, []string{"Standup.JSON"}) {
			t.Fatalf("Leviosa holds %v", names)
		}
	})

	t.Run("same bytes already in the central meetings month", func(t *testing.T) {
		fixture := newInbox(t, sessiontest.WithSetting(session.SettingMeetingsPath, "meetings"))
		leviosaAndAlohomora(fixture)
		meeting := `{"type":"meeting","date":"2026-03-05","metadata":{"tags":["project/Leviosa"]}}`
		fixture.drop("standup.json", meeting)
		fixture.settle()
		fixture.drop("standup.json", meeting)
		fixture.settle()

		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonDuplicate {
			t.Fatalf("unexpected reason %q %q", item.ReasonCode, item.Reason)
		}
		if fixture.dossier.Read("meetings/2026/March/standup.json") != meeting || fixture.dossier.Read(unknownFolder+"/standup.json") != meeting {
			t.Fatal("a copy was discarded")
		}
	})

	t.Run("unresolved files with one name keep both copies", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.drop("scan.pdf", "first scan")
		fixture.settle()
		fixture.drop("scan.pdf", "second scan")
		fixture.settle()
		fixture.drop("scan.pdf", "first scan")
		fixture.settle()

		fixture.expectQueue("scan.pdf", "scan 2.pdf", "scan 3.pdf")
		expected := map[string]string{"scan.pdf": "first scan", "scan 2.pdf": "second scan", "scan 3.pdf": "first scan"}
		for stored, content := range expected {
			if fixture.dossier.Read(unknownFolder+"/"+stored) != content {
				t.Fatalf("%s is not intact", stored)
			}
			if item := fixture.item(stored); item.Name != "scan.pdf" {
				t.Fatalf("%s lost its original name: %+v", stored, item)
			}
		}
		// Oldest arrival first.
		order := []string{}
		for _, item := range fixture.review() {
			order = append(order, strings.TrimPrefix(item.Path, unknownFolder+"/"))
		}
		if !equal(order, []string{"scan.pdf", "scan 2.pdf", "scan 3.pdf"}) {
			t.Fatalf("the queue is not ordered by arrival: %v", order)
		}
		// Filed under the original name, not the numbered one.
		outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: fixture.item("scan 2.pdf").ID, FolderPath: "projects/Leviosa"}})
		if err != nil || !outcomes[0].Moved || outcomes[0].FinalPath != "projects/Leviosa/scan.pdf" {
			t.Fatalf("filing the second copy: %+v %v", outcomes, err)
		}
		if fixture.dossier.Read("projects/Leviosa/scan.pdf") != "second scan" {
			t.Fatal("the wrong copy was filed")
		}
		fixture.expectQueue("scan.pdf", "scan 3.pdf")
	})
}

func TestFilingMessageNamesTheProject(t *testing.T) {
	fixture := newInbox(t, sessiontest.WithSetting(session.SettingMeetingsPath, "meetings"))
	fixture.project("Data Warehouse", withFolder("projects/[ES-785] Data Warehouse"))
	fixture.dossier.Mkdir("projects/[ES-785] Data Warehouse/Meetings/2026")
	fixture.dossier.Mkdir("reference/vendors")
	for _, name := range []string{"Planning.md", "Budget.md", "Contract.md", "Scope.md"} {
		fixture.drop(name, "# "+name+"\n")
	}
	fixture.drop("brief.md", "---\nproject: Data Warehouse\n---\n# Brief\n")
	fixture.drop("standup.json", `{"type":"meeting","date":"2026-03-05","project":"Data Warehouse"}`)
	fixture.settle()

	automatic := []string{}
	for _, notice := range fixture.notices() {
		automatic = append(automatic, notice.Message)
	}
	sort.Strings(automatic)
	if !equal(automatic, []string{"Moved brief.md to Data Warehouse", "Moved standup.json to meetings / 2026 / March"}) {
		t.Fatalf("unexpected notices %v", automatic)
	}

	destinations := map[string]string{
		"Planning.md": "projects/[ES-785] Data Warehouse/Meetings",
		"Budget.md":   "projects/[ES-785] Data Warehouse/Meetings/2026",
		"Contract.md": "reference/vendors",
		"Scope.md":    "projects/[ES-785] Data Warehouse",
	}
	expected := map[string]string{
		"Planning.md": "Moved Planning.md to Data Warehouse / Meetings",
		"Budget.md":   "Moved Budget.md to Data Warehouse / Meetings / 2026",
		"Contract.md": "Moved Contract.md to reference / vendors",
		"Scope.md":    "Moved Scope.md to Data Warehouse",
	}
	for name, destination := range destinations {
		outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: fixture.item(name).ID, FolderPath: destination}})
		if err != nil || len(outcomes) != 1 || !outcomes[0].Moved {
			t.Fatalf("filing %s: %+v %v", name, outcomes, err)
		}
		if outcomes[0].Message != expected[name] {
			t.Errorf("filing %s said %q, expected %q", name, outcomes[0].Message, expected[name])
		}
	}
	fixture.expectQueue()
}

func TestSuggestionsOrderWithoutSelecting(t *testing.T) {
	fixture := newInbox(t)
	fixture.project("Leviosa", withCompany("ppfa"), func(project *domain.Project) {
		project.Tags = []domain.Tag{{ID: domain.NewIdentifier(), Key: "finance", Label: "Finance"}}
	})
	fixture.project("Alohomora", withAliases("Unlocking"), withPersonal())
	fixture.project("Lumos")
	fixture.project("Nox")
	fixture.project("Expelliarmus")
	fixture.project("Shelved Leviosa", withStatus(domain.StatusArchived), withAliases("Leviosa"))
	fixture.dossier.Mkdir("projects/Leviosa/Meetings")
	fixture.dossier.Mkdir("projects/Lumos/.meetings")
	// The file name names Leviosa and the body three more projects: four
	// clues, none of them a reference.
	fixture.drop("Leviosa meeting.md", "---\ntitle: Leviosa weekly\ntags: [finance]\n---\n# Notes\n\nWe talked about unlocking, Lumos and nox.\n")
	fixture.drop("unrelated.md", "# Groceries\n")
	fixture.settle()
	fixture.expectQueue("Leviosa meeting.md", "unrelated.md")
	if item := fixture.item("Leviosa meeting.md"); item.ReasonCode != ReasonNoProject {
		t.Fatalf("clues selected a project: %+v", item)
	}

	detail, err := fixture.service.Inspect(fixture.item("Leviosa meeting.md").ID)
	if err != nil {
		t.Fatalf("inspecting the item: %v", err)
	}
	if len(detail.Suggestions) != maximumSuggestions {
		t.Fatalf("expected %d suggestions, got %+v", maximumSuggestions, detail.Suggestions)
	}
	byProject := map[string]Suggestion{}
	for _, suggestion := range detail.Suggestions {
		byProject[suggestion.ProjectName] = suggestion
		if suggestion.ProjectName == "Expelliarmus" || strings.Contains(suggestion.ProjectName, "Shelved") {
			t.Fatalf("a project without a clue or an archived one was suggested: %+v", suggestion)
		}
	}
	// Named by the file and sharing the ordinary tag, Leviosa comes first.
	first := detail.Suggestions[0]
	if first.ProjectName != "Leviosa" || first.FolderPath != "projects/Leviosa/Meetings" || first.Subfolder != "Meetings" ||
		first.Company != "PPFA" || first.Personal {
		t.Fatalf("unexpected first suggestion %+v", first)
	}
	if suggestion, found := byProject["Alohomora"]; found && (!suggestion.Personal || suggestion.FolderPath != "projects/Alohomora") {
		t.Fatalf("unexpected suggestion %+v", suggestion)
	}
	if suggestion, found := byProject["Lumos"]; found && suggestion.FolderPath != "projects/Lumos" {
		t.Fatalf("a hidden folder was suggested: %+v", suggestion)
	}
	clues := []string{}
	for _, clue := range detail.Clues {
		clues = append(clues, clue.Label+"="+clue.Value)
	}
	if !equal(clues, []string{"Title=Leviosa weekly", "Tag=finance"}) {
		t.Fatalf("unexpected clues %v", clues)
	}

	empty, err := fixture.service.Inspect(fixture.item("unrelated.md").ID)
	if err != nil || len(empty.Suggestions) != 0 || len(empty.Clues) != 0 {
		t.Fatalf("a file with no clue got suggestions: %+v %v", empty, err)
	}
}

func TestA17InterruptedFilingIsRecoveredOnStart(t *testing.T) {
	begin := func(fixture *inbox, source string, destination string, content string) string {
		fixture.t.Helper()
		current := fixture.dossier.Session
		digest := sha256Of(fixture.t, content)
		operations := journal.New(current.Local, current.Files.PreimagesDirectory())
		operationID, err := operations.Begin(operationFiling, current.WorkspaceID, "File "+filepath.Base(source),
			filingPayload{Source: source, Destination: destination, OriginalName: filepath.Base(source), Digest: digest, Automatic: true},
			[]journal.Step{{Action: "move", Source: source, Destination: destination, BeforeHash: digest, AfterHash: digest}})
		if err != nil {
			fixture.t.Fatalf("recording the operation: %v", err)
		}
		return operationID
	}
	state := func(fixture *inbox, operationID string) string {
		fixture.t.Helper()
		current := fixture.dossier.Session
		operation, err := journal.New(current.Local, current.Files.PreimagesDirectory()).Get(operationID)
		if err != nil {
			fixture.t.Fatalf("reading the operation: %v", err)
		}
		return operation.State
	}
	relaunch := func(fixture *inbox) {
		fixture.restart()
		fixture.service.Start(fixture.dossier.Session)
		fixture.service.Stop(fixture.dossier.Session)
		fixture.settle()
	}

	t.Run("stopped after the move, before the catalog", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		const content = "# Loose\n"
		fixture.drop("loose.md", content)
		fixture.settle()
		fixture.expectQueue("loose.md")
		// The crash: journaled and moved on disk, the review row still there.
		source, destination := unknownFolder+"/loose.md", "projects/Leviosa/loose.md"
		operationID := begin(fixture, source, destination, content)
		if err := os.Rename(fixture.dossier.Path(source), fixture.dossier.Path(destination)); err != nil {
			t.Fatalf("moving the file: %v", err)
		}

		relaunch(fixture)
		fixture.expectQueue()
		if fixture.dossier.Read(destination) != content {
			t.Fatal("the destination is not intact")
		}
		if got := state(fixture, operationID); got != journal.StateComplete {
			t.Fatalf("the operation is %q", got)
		}
		if indexed := fixture.index.paths(); !contains(indexed, destination) {
			t.Fatalf("the final path was not indexed: %v", indexed)
		}
		// The recovered filing can still be undone.
		if _, err := fixture.service.UndoFiling(fixture.mutation(), operationID); err != nil {
			t.Fatalf("undoing the recovered filing: %v", err)
		}
		fixture.expectQueue("loose.md")
	})

	t.Run("stopped before the move", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.drop("standup.json", projectTagTranscript)
		operationID := begin(fixture, "inbox/standup.json", "projects/Leviosa/standup.json", projectTagTranscript)

		relaunch(fixture)
		if got := state(fixture, operationID); got != journal.StateFailed {
			t.Fatalf("the operation that never moved is %q", got)
		}
		// One intended destination, filed by the pass that follows.
		if fixture.dossier.Read("projects/Leviosa/standup.json") != projectTagTranscript || fixture.dossier.Exists("inbox/standup.json") {
			t.Fatal("the file is not at its one destination")
		}
		fixture.expectQueue()
		if len(fixture.notices()) != 1 {
			t.Fatalf("the file was filed %d times", len(fixture.notices()))
		}
	})

	t.Run("destination taken by other bytes", func(t *testing.T) {
		fixture := newInbox(t)
		leviosaAndAlohomora(fixture)
		fixture.drop("standup.json", projectTagTranscript)
		fixture.dossier.Write("projects/Leviosa/standup.json", "someone else's file")
		operationID := begin(fixture, "inbox/standup.json", "projects/Leviosa/standup.json", projectTagTranscript)

		relaunch(fixture)
		if got := state(fixture, operationID); got != journal.StateFailed {
			t.Fatalf("the operation is %q", got)
		}
		if fixture.dossier.Read("projects/Leviosa/standup.json") != "someone else's file" {
			t.Fatal("the file at the destination was replaced")
		}
		fixture.expectQueue("standup.json")
		if item := fixture.item("standup.json"); item.ReasonCode != ReasonNameCollision {
			t.Fatalf("the conflict is not reported: %+v", item)
		}
	})
}

func TestNotifyFilesInTheBackground(t *testing.T) {
	const deadline = 10 * time.Second
	fixture := newInbox(t)
	leviosaAndAlohomora(fixture)
	fixture.service.SetStabilityInterval(5 * time.Millisecond)
	fixture.drop("standup.json", projectTagTranscript)
	fixture.drop("loose.md", "# Loose\n")
	// Start reads the inbox as a launch does and keeps sampling on its own.
	fixture.service.Start(fixture.dossier.Session)

	limit := time.Now().Add(deadline)
	for !(fixture.dossier.Exists("projects/Leviosa/standup.json") && fixture.dossier.Exists(unknownFolder+"/loose.md")) {
		if time.Now().After(limit) {
			t.Fatalf("the inbox was not processed in the background: %v", fixture.names("inbox"))
		}
		time.Sleep(5 * time.Millisecond)
	}
	fixture.service.Stop(fixture.dossier.Session)
	fixture.expectQueue("loose.md")
	if len(fixture.notices()) != 1 || fixture.filingOperations() != 1 {
		t.Fatal("the transcript was not filed exactly once")
	}

	// After Stop nothing is scheduled any more.
	fixture.drop("late.json", projectTagTranscript)
	fixture.service.Notify(fixture.dossier.Session)
	time.Sleep(50 * time.Millisecond)
	if !fixture.dossier.Exists("inbox/late.json") {
		t.Fatal("a stopped service processed the inbox")
	}
}

func TestReadHintsReadsOnlyTheAllowlist(t *testing.T) {
	directory := t.TempDir()
	cases := []struct {
		name    string
		file    string
		content string
		check   func(t *testing.T, found hints)
	}{
		{"top level and metadata are merged", "call.json",
			`{"type":"meeting","title":"Weekly","date":"2026-03-05","project":"Leviosa","metadata":{"project_id":"abc","tags":["project/Leviosa","finance"],"org":"[[ppfa]]","personal":true,"metadata":{"project":"Nested"}}}`,
			func(t *testing.T, found hints) {
				if found.kind != "meeting" || found.title != "Weekly" || found.date != "2026-03-05" || found.malformed != "" {
					t.Fatalf("unexpected hints %+v", found)
				}
				if !equal(found.projectNames, []string{"Leviosa"}) || !equal(found.projectIDs, []string{"abc"}) ||
					!equal(found.projectTags, []string{"Leviosa"}) || !equal(found.topics, []string{"finance"}) || !equal(found.orgs, []string{"[[ppfa]]"}) {
					t.Fatalf("unexpected references %+v", found)
				}
				if found.personal == nil || !*found.personal {
					t.Fatalf("the personal flag was not read: %+v", found)
				}
			}},
		{"numbers and nulls are data", "odd.json", `{"project":42,"tags":null,"title":{"nested":"object"},"personal":"yes","date":20260305}`,
			func(t *testing.T, found hints) {
				if !equal(found.projectNames, []string{"42"}) || found.title != "" || found.personal != nil || found.date != "20260305" || found.malformed != "" {
					t.Fatalf("unexpected hints %+v", found)
				}
			}},
		{"metadata that is not an object", "flat.json", `{"metadata":["project/Leviosa"],"project":"Leviosa"}`,
			func(t *testing.T, found hints) {
				if !equal(found.projectNames, []string{"Leviosa"}) || len(found.projectTags) != 0 || found.malformed != "" {
					t.Fatalf("unexpected hints %+v", found)
				}
			}},
		{"frontmatter with a nested metadata map", "note.md", "---\nproject: Leviosa\nmetadata:\n  tags: ['#project/Alohomora']\n  date: 2026-03-05\nunrelated: [1, 2]\n---\nbody\n",
			func(t *testing.T, found hints) {
				if !equal(found.projectNames, []string{"Leviosa"}) || !equal(found.projectTags, []string{"Alohomora"}) || found.date != "2026-03-05" {
					t.Fatalf("unexpected hints %+v", found)
				}
			}},
		{"other files carry no metadata", "notes.txt", "---\nproject: Leviosa\n---\n",
			func(t *testing.T, found hints) {
				if found.explicit() || found.malformed != "" {
					t.Fatalf("unexpected hints %+v", found)
				}
			}},
		{"a missing file is malformed, not a crash", "", "",
			func(t *testing.T, found hints) {
				if found.malformed == "" {
					t.Fatalf("unexpected hints %+v", found)
				}
			}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			name := testCase.file
			absolute := filepath.Join(directory, "missing.json")
			if name == "" {
				name = "missing.json"
			} else {
				absolute = filepath.Join(directory, name)
				if err := os.WriteFile(absolute, []byte(testCase.content), 0o644); err != nil {
					t.Fatalf("writing the file: %v", err)
				}
			}
			testCase.check(t, readHints(absolute, name))
		})
	}
}

func sha256Of(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "content")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing the content: %v", err)
	}
	digest, err := atomicfile.SHA256File(path)
	if err != nil {
		t.Fatalf("hashing the content: %v", err)
	}
	return digest
}

func TestBatchReservesNamesAndRefusesChangedDestination(t *testing.T) {
	fixture := newInbox(t)
	fixture.dossier.Mkdir("reference")
	fixture.drop("Note.md", "First")
	fixture.settle()
	fixture.drop("Note.md", "Second")
	fixture.settle()
	ids := []string{fixture.item("Note.md").ID, fixture.item("Note 2.md").ID}
	previews, err := fixture.service.PreviewBatch(ids, "reference")
	if err != nil || len(previews) != 2 || !previews[0].Valid || !previews[1].Collision || previews[1].FinalPath != "reference/Note 2.md" {
		t.Fatalf("unexpected previews %+v %v", previews, err)
	}
	fixture.dossier.Write("reference/Note.md", "Someone else")
	outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: ids[0], FolderPath: "reference", ExpectedPath: previews[0].FinalPath, Collision: "keepBoth"}})
	if err != nil || outcomes[0].Moved || outcomes[0].Code != string(failures.KindPlanExpired) {
		t.Fatalf("unexpected outcome %+v %v", outcomes, err)
	}
}

func TestOnlyActiveEligibleDestinationsReceiveArrivals(t *testing.T) {
	for _, status := range []string{domain.StatusPotential, domain.StatusOnHold, domain.StatusActive} {
		t.Run(status, func(t *testing.T) {
			fixture := newInbox(t, sessiontest.WithSetting(session.SettingIgnorePatterns, []string{"projects/Leviosa/private.json"}))
			fixture.project("Leviosa", withStatus(status))
			name := "note.json"
			if status == domain.StatusActive {
				name = "private.json"
			}
			fixture.drop(name, projectTagTranscript)
			fixture.settle()
			fixture.expectQueue(name)
			if status == domain.StatusActive {
				item := fixture.item(name)
				preview, err := fixture.service.PreviewFiling(item.ID, "projects/Leviosa")
				if err != nil || preview.Valid {
					t.Fatal("offered a hidden name")
				}
				outcomes, err := fixture.service.FileItems(fixture.mutation(), []FilingRequest{{ItemID: item.ID, FolderPath: "projects/Leviosa"}})
				if err != nil || outcomes[0].Moved {
					t.Fatal("filed under a hidden name")
				}
			}
		})
	}
}

func TestIntakeRefusesSymlinkedReviewFolder(t *testing.T) {
	fixture := newInbox(t)
	fixture.drop("Note.md", "In transit")
	outside := t.TempDir()
	if err := os.Remove(fixture.dossier.Path(unknownFolder)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, fixture.dossier.Path(unknownFolder)); err != nil {
		t.Fatal(err)
	}
	fixture.settle()
	if !fixture.dossier.Exists("inbox/Note.md") || fixture.service.Status().Blocked != 1 {
		t.Fatal("did not retain blocked arrival")
	}
}
