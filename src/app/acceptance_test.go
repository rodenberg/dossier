package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/features/catalog"
	"dossier/src/features/files"
	"dossier/src/features/indexing"
	"dossier/src/features/intake"
	"dossier/src/features/navigation"
	"dossier/src/features/search"
	"dossier/src/features/settings"
	"dossier/src/features/workspace"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

const (
	// patience bounds every wait on background work.
	patience = 30 * time.Second
	// pollInterval separates two looks at a condition.
	pollInterval = 10 * time.Millisecond
	// testStabilityInterval replaces the two seconds between the samples
	// of an inbox arrival.
	testStabilityInterval = 20 * time.Millisecond

	numberedProjects = "1 - Projects"
	sidecarName      = "_.md"
)

// desk is the application without its window: every real service wired as
// in production, over temporary folders only.
type desk struct {
	t        *testing.T
	services *services
	// root is the dossier folder; state is the dossier once open.
	root  string
	state workspace.State

	mutex  sync.Mutex
	events []eventbus.Event
}

// newDesk starts the services with a throwaway data directory. Nothing is
// launched and nothing outside the temporary folders of the test is read.
func newDesk(t *testing.T) *desk {
	t.Helper()
	t.Setenv("DOSSIER_DATA_DIRECTORY", t.TempDir())
	started, err := newServices()
	if err != nil {
		t.Fatalf("starting the services: %v", err)
	}
	// Registered after the temporary folder, so the services stop before
	// the folders are removed.
	t.Cleanup(started.shutdown)
	started.Files.SetOpener(func(...string) error { return nil })
	started.Intake.SetStabilityInterval(testStabilityInterval)
	table := &desk{t: t, services: started}
	started.bus.SubscribeAll(func(event eventbus.Event) {
		table.mutex.Lock()
		defer table.mutex.Unlock()
		table.events = append(table.events, event)
	})
	return table
}

// newRoot creates an empty folder to use as a dossier.
func newRoot(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("creating the dossier folder: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolving the dossier folder: %v", err)
	}
	return resolved
}

func (table *desk) absolute(relativePath string) string {
	return filepath.Join(table.root, filepath.FromSlash(relativePath))
}

func (table *desk) write(relativePath string, content string) {
	table.t.Helper()
	writeFile(table.t, table.absolute(relativePath), content)
}

func writeFile(t *testing.T, absolute string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		t.Fatalf("creating the folder of %s: %v", absolute, err)
	}
	if err := os.WriteFile(absolute, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", absolute, err)
	}
}

func (table *desk) mkdir(relativePath string) {
	table.t.Helper()
	if err := os.MkdirAll(table.absolute(relativePath), 0o755); err != nil {
		table.t.Fatalf("creating %s: %v", relativePath, err)
	}
}

func (table *desk) read(relativePath string) string {
	table.t.Helper()
	content, err := os.ReadFile(table.absolute(relativePath))
	if err != nil {
		table.t.Fatalf("reading %s: %v", relativePath, err)
	}
	return string(content)
}

func (table *desk) exists(relativePath string) bool {
	_, err := os.Lstat(table.absolute(relativePath))
	return err == nil
}

func (table *desk) mutation() domain.Mutation {
	return domain.Mutation{WorkspaceID: table.state.WorkspaceID}
}

// eventually waits for a condition that background work brings about.
func (table *desk) eventually(what string, condition func() bool) {
	table.t.Helper()
	deadline := time.Now().Add(patience)
	for !condition() {
		if time.Now().After(deadline) {
			table.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(pollInterval)
	}
}

// completedScans counts the finished runs of one scope in the catalog. A
// run is recorded as finished after the sidecars were reconciled.
func (table *desk) completedScans(scope string) int {
	current := table.services.holder.Peek()
	if current == nil {
		return 0
	}
	count := 0
	_ = current.Catalog.QueryRow(`SELECT COUNT(*) FROM scan_runs WHERE scope = ? AND ended_at IS NOT NULL`, scope).Scan(&count)
	return count
}

// idle waits until no scan is running and one has ended.
func (table *desk) idle() indexing.Status {
	table.t.Helper()
	var status indexing.Status
	table.eventually("the scan to end", func() bool {
		status = table.services.Indexing.Status()
		return status.State != indexing.StateScanning && !status.EndedAt.IsZero()
	})
	return status
}

// reindex runs the Re-index command and waits for that full scan.
func (table *desk) reindex() indexing.Status {
	table.t.Helper()
	table.idle()
	before := table.completedScans(indexing.ScopeFull)
	if _, err := table.services.Indexing.StartScan(); err != nil {
		table.t.Fatalf("starting the scan: %v", err)
	}
	table.eventually("the full scan to complete", func() bool {
		return table.completedScans(indexing.ScopeFull) > before
	})
	status := table.idle()
	if status.State != indexing.StateUpToDate {
		table.t.Fatalf("the index is %q after a scan: %+v", status.State, status)
	}
	return status
}

// setUp inspects the folder and applies the proposed setup with every
// selected candidate, as the review screen does when nothing is changed.
func (table *desk) setUp(root string) workspace.Preview {
	table.t.Helper()
	table.root = root
	preview, err := table.services.Workspace.Inspect(root)
	if err != nil {
		table.t.Fatalf("inspecting the folder: %v", err)
	}
	request := workspace.SetupRequest{Path: root, ProjectsPath: preview.Projects.Suggested, InboxPath: preview.Inbox.Suggested,
		DatabaseName: preview.Database.Name}
	for _, candidate := range preview.Candidates {
		if candidate.Selected {
			request.Projects = append(request.Projects, candidate.Path)
		}
	}
	for _, org := range preview.Orgs {
		request.Orgs = append(request.Orgs, org.Key)
	}
	state, err := table.services.Workspace.Initialize(request)
	if err != nil {
		table.t.Fatalf("setting up the dossier: %v", err)
	}
	if !state.Open || state.Mode != string(session.ModeReadWrite) || state.WorkspaceID == "" {
		table.t.Fatalf("the dossier is not open read-write: %+v", state)
	}
	table.state = state
	table.idle()
	return preview
}

// open opens a folder that is already a dossier.
func (table *desk) open(root string) {
	table.t.Helper()
	state, err := table.services.Workspace.Open(root)
	if err != nil {
		table.t.Fatalf("opening the dossier: %v", err)
	}
	table.root, table.state = root, state
	table.idle()
}

func (table *desk) listing(folderPath string) []navigation.Entry {
	table.t.Helper()
	listing, err := table.services.Navigation.ListChildren(folderPath, 0, 0)
	if err != nil {
		table.t.Fatalf("listing %q: %v", folderPath, err)
	}
	return listing.Entries
}

func entryNames(entries []navigation.Entry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}

// tree lists every path the window can reach from the root.
func (table *desk) tree() []string {
	table.t.Helper()
	var paths []string
	var visit func(folder string)
	visit = func(folder string) {
		for _, entry := range table.listing(folder) {
			paths = append(paths, entry.Path)
			if entry.Folder {
				visit(entry.Path)
			}
		}
	}
	visit("")
	return paths
}

func (table *desk) project(name string) domain.Project {
	table.t.Helper()
	projects, err := table.services.Catalog.ListProjects()
	if err != nil {
		table.t.Fatalf("listing the projects: %v", err)
	}
	for _, project := range projects {
		if project.DisplayName == name {
			return project
		}
	}
	table.t.Fatalf("project %q is not enrolled: %+v", name, projects)
	return domain.Project{}
}

func (table *desk) searchPaths(request search.Request) []string {
	table.t.Helper()
	response, err := table.services.Search.Search(request)
	if err != nil {
		table.t.Fatalf("searching %q: %v", request.Query, err)
	}
	paths := []string{}
	for _, result := range response.Results {
		paths = append(paths, result.Path)
		if result.Companion != nil {
			paths = append(paths, result.Companion.Path)
		}
	}
	return paths
}

// properties reads the managed fields of a sidecar.
func (table *desk) properties(folderPath string) sidecar.Properties {
	table.t.Helper()
	properties, _, err := sidecar.Parse([]byte(table.read(folderPath + "/" + sidecarName)))
	if err != nil {
		table.t.Fatalf("parsing the sidecar of %s: %v", folderPath, err)
	}
	return properties
}

func (table *desk) noticesFor(path string) []domain.NoticeEvent {
	table.mutex.Lock()
	defer table.mutex.Unlock()
	var notices []domain.NoticeEvent
	for _, event := range table.events {
		if notice, isNotice := event.Payload.(domain.NoticeEvent); isNotice && event.Name == domain.EventNotice && notice.Path == path {
			notices = append(notices, notice)
		}
	}
	return notices
}

// move plans and commits a move the way the dialog does.
func (table *desk) move(request files.MoveRequest, options files.MoveOptions) (files.MovePlan, files.MoveResult) {
	table.t.Helper()
	plan, err := table.services.Files.PlanMove(request)
	if err != nil {
		table.t.Fatalf("planning the move of %s: %v", request.SourcePath, err)
	}
	if plan.Blocked != "" {
		table.t.Fatalf("the move of %s is blocked: %s", request.SourcePath, plan.Blocked)
	}
	result, err := table.services.Files.CommitMove(table.mutation(), plan.ID, options)
	if err != nil {
		table.t.Fatalf("moving %s: %v", request.SourcePath, err)
	}
	return plan, result
}

func digestOf(t *testing.T, absolute string) string {
	t.Helper()
	content, err := os.ReadFile(absolute)
	if err != nil {
		t.Fatalf("reading %s: %v", absolute, err)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// snapshot records every entry under a folder with its size and time, to
// prove a step wrote nothing.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		information, err := entry.Info()
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		found[relative] = fmt.Sprintf("%v %d %d", information.Mode(), information.Size(), information.ModTime().UnixNano())
		if entry.IsDir() {
			found[relative] = information.Mode().String()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return found
}

func sameSnapshot(first map[string]string, second map[string]string) string {
	for path, value := range first {
		if second[path] != value {
			return path
		}
	}
	for path := range second {
		if _, known := first[path]; !known {
			return path
		}
	}
	return ""
}

func contains(list []string, wanted string) bool {
	for _, value := range list {
		if value == wanted {
			return true
		}
	}
	return false
}

// stage runs one step of a journey as a subtest and stops the journey when
// the step fails, since the next ones build on it.
func stage(t *testing.T, name string, run func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, run) {
		t.FailNow()
	}
}

const (
	kickoffNote = "# Kickoff\n\nThe quokka budget is approved.\n\n" +
		"See [[1 - Projects/Data Warehouse/Notes/Decisions|the decisions]] and [the same page](Decisions.md#outcome).\n"
	decisionsNote     = "# Decisions\n\n## Outcome\n\nShip the warehouse.\n"
	warehouseHomepage = "---\norg: \"[[ppfa]]\"\nstatus: [Active]\ntags:\n  - finance\n---\n# Data Warehouse\n\nThe project brief.\n"
	websiteHomepage   = "---\norg: \"[[cx]]\"\nstatus: Active\n---\n# Website\n"
	foreignDatabase   = "not a Dossier database, and none of its business"
	environmentFile   = "WAREHOUSE_PASSWORD=opensesame\n"
	referenceNote     = "# Reference\n\nHidden targets: [[1 - Projects/Data Warehouse/_]], [the properties](1%20-%20Projects/Data%20Warehouse/_.md), " +
		"[[.env]], [environment](.env), [[content.db]] and [[index.db]].\n\nA visible one: [[Kickoff]].\n"
)

// numberedLayout writes a synthetic copy of today's numbered folders.
func numberedLayout(t *testing.T, root string) {
	t.Helper()
	layout := map[string]string{
		"1 - Projects/Data Warehouse/_index.md":           warehouseHomepage,
		"1 - Projects/Data Warehouse/Notes/Kickoff.md":    kickoffNote,
		"1 - Projects/Data Warehouse/Notes/Decisions.md":  decisionsNote,
		"1 - Projects/Data Warehouse/Notes/Deep/Later.md": "# Later\n",
		"1 - Projects/Website/_index.md":                  websiteHomepage,
		"1 - Projects/Website/Pages/Home.md":              "# Home\n",
		"1 - Projects/#ARCHIVE/Old Portal/_index.md":      "# Old Portal\n",
		"2 - Areas/Reference.md":                          referenceNote,
		"2 - Areas/.env":                                  environmentFile,
		".env":                                            environmentFile,
		"content.db":                                      foreignDatabase,
	}
	for relativePath, content := range layout {
		writeFile(t, filepath.Join(root, filepath.FromSlash(relativePath)), content)
	}
}

func TestSetupCreateProjectAndSearchEndToEnd(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.root = root
	warehouse := numberedProjects + "/Data Warehouse"

	stage(t, "inspecting writes nothing", func(t *testing.T) {
		before := snapshot(t, root)
		preview, err := table.services.Workspace.Inspect(root)
		if err != nil {
			t.Fatalf("inspecting: %v", err)
		}
		if changed := sameSnapshot(before, snapshot(t, root)); changed != "" {
			t.Fatalf("inspecting changed %s", changed)
		}
		if !preview.Available || !preview.Writable || preview.SetUp || preview.Empty {
			t.Fatalf("unexpected preview %+v", preview)
		}
		if preview.Projects.Suggested != numberedProjects || preview.Inbox.Suggested != "inbox" || preview.Inbox.Exists {
			t.Fatalf("unexpected paths %+v %+v", preview.Projects, preview.Inbox)
		}
		if preview.Database.Name != "index.db" || preview.Database.Owned {
			t.Fatalf("unexpected database proposal %+v", preview.Database)
		}
		selected := map[string]workspace.ProjectCandidate{}
		for _, candidate := range preview.Candidates {
			if candidate.Selected {
				selected[candidate.Path] = candidate
			} else if candidate.Group != "#ARCHIVE" {
				t.Fatalf("a candidate outside a group is not selected: %+v", candidate)
			}
		}
		if len(selected) != 2 || selected[warehouse].OrgKey != "ppfa" || selected[warehouse].Status != domain.StatusActive ||
			selected[numberedProjects+"/Website"].OrgKey != "cx" {
			t.Fatalf("unexpected candidates %+v", preview.Candidates)
		}
		if preview.Counts.Projects != 2 || !strings.HasPrefix(preview.Summary, "2 projects, ") {
			t.Fatalf("unexpected summary %q %+v", preview.Summary, preview.Counts)
		}
	})

	stage(t, "setup opens the dossier and enrolls the projects", func(t *testing.T) {
		table.setUp(root)
		if table.state.Paths.Projects != numberedProjects || table.state.Paths.Inbox != "inbox" || table.state.Name != "Dossier" {
			t.Fatalf("unexpected state %+v", table.state)
		}
		if !table.exists("inbox/unknown") {
			t.Fatal("the inbox was not created")
		}
		status := table.idle()
		if status.State != indexing.StateUpToDate || status.Failed != 0 || status.Partial {
			t.Fatalf("the first scan did not converge: %+v", status)
		}
		if table.read("content.db") != foreignDatabase {
			t.Fatal("the unrelated database was touched")
		}
		table.eventually("the dossier database to be published", func() bool { return table.exists("index.db") })
	})

	stage(t, "project tiles", func(t *testing.T) {
		entries := table.listing(numberedProjects)
		if names := entryNames(entries); !equalLists(names, []string{"#ARCHIVE", "Data Warehouse", "Website"}) {
			t.Fatalf("the projects folder lists %v", names)
		}
		for _, entry := range entries {
			isProject := entry.Name != "#ARCHIVE"
			if (entry.Project != nil) != isProject || !entry.Folder {
				t.Fatalf("unexpected tile on %+v", entry)
			}
			if isProject && (entry.Project.Name != entry.Name || entry.Project.Initial != entry.Name[:1] || entry.Project.ID == "" || entry.Project.Color == "") {
				t.Fatalf("unexpected tile %+v", entry.Project)
			}
		}
		project := table.project("Data Warehouse")
		if project.RootPath != warehouse || project.Status != domain.StatusActive || project.Company == nil || project.Company.OrgKey != "ppfa" ||
			project.Personal || len(project.Tags) != 1 || project.Tags[0].Key != "finance" {
			t.Fatalf("the legacy frontmatter was not adopted: %+v", project)
		}
		if website := table.project("Website"); website.Company == nil || website.Company.OrgKey != "cx" {
			t.Fatalf("unexpected project %+v", website)
		}
		if roots := entryNames(table.listing("")); !equalLists(roots, []string{"1 - Projects", "2 - Areas"}) {
			t.Fatalf("the root lists %v", roots)
		}
	})

	stage(t, "landing page", func(t *testing.T) {
		landing, err := table.services.Navigation.ResolveLanding(warehouse)
		if err != nil || landing.State != navigation.LandingPage || landing.FilePath != warehouse+"/_index.md" {
			t.Fatalf("unexpected landing %+v %v", landing, err)
		}
		preview, err := table.services.Navigation.ReadPreview(landing.FilePath)
		if err != nil {
			t.Fatalf("reading the landing page: %v", err)
		}
		if preview.Title != "Data Warehouse" || !preview.ProjectLanding || preview.Project == nil ||
			preview.Project.Project.DisplayName != "Data Warehouse" || !strings.Contains(preview.HTML, "The project brief.") {
			t.Fatalf("unexpected landing page %+v", preview)
		}
		if strings.Contains(preview.HTML, "ppfa") {
			t.Fatalf("the frontmatter is rendered: %s", preview.HTML)
		}
		if table.read(warehouse+"/_index.md") != warehouseHomepage {
			t.Fatal("the homepage was rewritten by adoption")
		}
	})

	stage(t, "every folder of a project carries a byte-identical sidecar", func(t *testing.T) {
		rootSidecar := table.read(warehouse + "/" + sidecarName)
		properties := table.properties(warehouse)
		if properties.ProjectID != table.project("Data Warehouse").ID || properties.Project != "Data Warehouse" || properties.OrgKey != "ppfa" {
			t.Fatalf("unexpected root sidecar %+v", properties)
		}
		for _, child := range []string{warehouse + "/Notes", warehouse + "/Notes/Deep"} {
			if table.read(child+"/"+sidecarName) != rootSidecar {
				t.Fatalf("the sidecar of %s is not a byte-identical copy", child)
			}
		}
		for _, outside := range []string{"2 - Areas", numberedProjects, numberedProjects + "/#ARCHIVE", numberedProjects + "/#ARCHIVE/Old Portal", "inbox"} {
			if table.exists(outside + "/" + sidecarName) {
				t.Fatalf("%s got a sidecar without being in an enrolled project", outside)
			}
		}
	})

	stage(t, "create a project", func(t *testing.T) {
		check, err := table.services.Catalog.CheckProjectName("  Annual planning ")
		if err != nil || !check.Valid || check.FolderPath != numberedProjects+"/Annual planning" {
			t.Fatalf("unexpected name check %+v %v", check, err)
		}
		created, err := table.services.Catalog.CreateProject(table.mutation(), catalog.ProjectInput{Name: "Annual planning"})
		if err != nil {
			t.Fatalf("creating the project: %v", err)
		}
		folder := numberedProjects + "/Annual planning"
		if created.FolderPath != folder || created.HomepagePath != folder+"/index.md" || created.Project.DisplayName != "Annual planning" {
			t.Fatalf("unexpected result %+v", created)
		}
		if homepage := table.read(folder + "/index.md"); homepage != "# Annual planning\n" {
			t.Fatalf("unexpected homepage %q", homepage)
		}
		properties := table.properties(folder)
		if properties.ProjectID != created.Project.ID || properties.Project != "Annual planning" || properties.Status != domain.StatusActive || properties.Personal {
			t.Fatalf("unexpected sidecar %+v", properties)
		}
		if names, _ := os.ReadDir(table.absolute(folder)); len(names) != 2 {
			t.Fatalf("the new project folder holds %d entries", len(names))
		}
		landing, err := table.services.Navigation.ResolveLanding(folder)
		if err != nil || landing.FilePath != folder+"/index.md" {
			t.Fatalf("unexpected landing %+v %v", landing, err)
		}
		tiled := false
		for _, entry := range table.listing(numberedProjects) {
			tiled = tiled || (entry.Path == folder && entry.Project != nil && entry.Project.ID == created.Project.ID)
		}
		if !tiled {
			t.Fatal("the new project has no tile")
		}
		if again, err := table.services.Catalog.CheckProjectName("annual PLANNING"); err != nil || again.Valid {
			t.Fatalf("a colliding name is accepted: %+v %v", again, err)
		}
		if _, err := table.services.Catalog.CreateProject(table.mutation(), catalog.ProjectInput{Name: "annual PLANNING"}); !failures.Is(err, failures.KindNameTaken) {
			t.Fatalf("a colliding project was created: %v", err)
		}
	})

	stage(t, "search finds a note by its text", func(t *testing.T) {
		kickoff := warehouse + "/Notes/Kickoff.md"
		response, err := table.services.Search.Search(search.Request{Query: "quokka"})
		if err != nil || len(response.Results) != 1 {
			t.Fatalf("unexpected results %+v %v", response, err)
		}
		result := response.Results[0]
		if result.Path != kickoff || result.Title != "Kickoff" || result.ProjectName != "Data Warehouse" ||
			!strings.Contains(strings.ToLower(result.Excerpt), "quokka") {
			t.Fatalf("unexpected result %+v", result)
		}
		table.eventually("the new project to be searchable", func() bool {
			return contains(table.searchPaths(search.Request{Query: "Annual planning"}), numberedProjects+"/Annual planning/index.md")
		})
	})

	stage(t, "moving a linked note updates the link and Undo restores both", func(t *testing.T) {
		kickoff, decisions := warehouse+"/Notes/Kickoff.md", warehouse+"/Notes/Decisions.md"
		archive, err := table.services.Files.CreateFolder(table.mutation(), warehouse, "Archive")
		if err != nil {
			t.Fatalf("creating the folder: %v", err)
		}
		if table.read(archive.Path+"/"+sidecarName) != table.read(warehouse+"/"+sidecarName) {
			t.Fatal("the new folder did not get a copy of its parent's sidecar")
		}
		plan, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: decisions, DestinationFolder: archive.Path})
		if err != nil || plan.Blocked != "" {
			t.Fatalf("planning the move: %+v %v", plan, err)
		}
		moved := archive.Path + "/Decisions.md"
		if plan.DestinationPath != moved || plan.LinkCount != 2 || len(plan.LinkUpdates) != 1 || plan.LinkUpdates[0].NotePath != kickoff || plan.NeedsConfirmation {
			t.Fatalf("unexpected plan %+v", plan)
		}
		if table.read(kickoff) != kickoffNote || !table.exists(decisions) {
			t.Fatal("planning changed the dossier")
		}
		result, err := table.services.Files.CommitMove(table.mutation(), plan.ID, files.MoveOptions{UpdateLinks: true})
		if err != nil {
			t.Fatalf("moving the note: %v", err)
		}
		if result.Path != moved || result.LinksUpdated != 2 || result.OperationID == "" {
			t.Fatalf("unexpected result %+v", result)
		}
		if table.exists(decisions) || table.read(moved) != decisionsNote {
			t.Fatal("the note was not moved intact")
		}
		rewritten := table.read(kickoff)
		if strings.Contains(rewritten, "Notes/Decisions") || strings.Contains(rewritten, "(Decisions.md") {
			t.Fatalf("the links still point at the old path: %q", rewritten)
		}
		if !strings.Contains(rewritten, "|the decisions]]") || !strings.Contains(rewritten, "[the same page](") || !strings.Contains(rewritten, "#outcome)") {
			t.Fatalf("a label or an anchor was lost: %q", rewritten)
		}
		preview, err := table.services.Navigation.ReadPreview(kickoff)
		if err != nil {
			t.Fatalf("reading the note: %v", err)
		}
		if strings.Count(preview.HTML, `data-path="`+moved+`"`) != 2 || strings.Contains(preview.HTML, "broken-link") {
			t.Fatalf("the rewritten links do not resolve to the moved note: %s", preview.HTML)
		}

		undone, err := table.services.Files.Undo(table.mutation(), result.OperationID)
		if err != nil {
			t.Fatalf("undoing the move: %v", err)
		}
		if undone.Path != decisions || len(undone.Skipped) != 0 {
			t.Fatalf("unexpected undo %+v", undone)
		}
		if table.exists(moved) || table.read(decisions) != decisionsNote || table.read(kickoff) != kickoffNote {
			t.Fatal("Undo did not restore the note and the links byte for byte")
		}
		table.eventually("search to follow the restored path", func() bool {
			paths := table.searchPaths(search.Request{Query: "Ship the warehouse"})
			return len(paths) == 1 && paths[0] == decisions
		})
	})

	stage(t, "a tagged transcript dropped in the inbox is filed exactly once", func(t *testing.T) {
		const transcript = `{"type":"meeting","title":"Standup","metadata":{"tags":["project/Data Warehouse"]}}`
		filed := warehouse + "/standup.json"
		table.write("inbox/standup.json", transcript)
		table.write("inbox/mystery.txt", "nobody knows where this goes\n")
		table.reindex()
		table.eventually("the transcript to be filed", func() bool { return table.exists(filed) })
		table.eventually("the unknown file to wait for review", func() bool { return table.services.Intake.ReviewCount() == 1 })
		if table.read(filed) != transcript || table.exists("inbox/standup.json") {
			t.Fatal("the transcript was not moved intact")
		}
		// A replay of the same inbox must not file or count anything twice.
		table.reindex()
		table.reindex()
		copies := 0
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.Name() == "standup.json" {
				copies++
			}
			return nil
		})
		if notices := table.noticesFor(filed); copies != 1 || len(notices) != 1 || notices[0].OperationID == "" {
			t.Fatalf("%d copies and %d notices for one transcript", copies, len(notices))
		}
		items, err := table.services.Intake.ListReview()
		if err != nil || len(items) != 1 || items[0].Name != "mystery.txt" || items[0].Reason == "" || items[0].Path != "inbox/unknown/mystery.txt" {
			t.Fatalf("unexpected review queue %+v %v", items, err)
		}
		table.eventually("the filed transcript to be indexed", func() bool {
			return contains(table.searchPaths(search.Request{Query: "standup"}), filed)
		})
	})

	stage(t, "hidden files never appear", func(t *testing.T) {
		table.reindex()
		hiddenNames := []string{sidecarName, ".env", "content.db", "index.db", "inbox", "unknown", "mystery.txt"}
		for _, path := range table.tree() {
			if contains(hiddenNames, filepath.Base(path)) || strings.HasPrefix(path, "inbox") {
				t.Errorf("the tree shows %s", path)
			}
		}
		for _, hidden := range []string{warehouse + "/" + sidecarName, ".env", "2 - Areas/.env", "content.db", "index.db"} {
			if !table.exists(hidden) {
				t.Fatalf("%s is not on disk, so the test proves nothing", hidden)
			}
			if _, err := table.services.Navigation.ReadPreview(hidden); !failures.Is(err, failures.KindTargetProtected) && !failures.Is(err, failures.KindNotFound) {
				t.Errorf("%s can be previewed: %v", hidden, err)
			}
			table.services.Navigation.Opened(hidden)
		}
		for _, folder := range []string{"inbox", "inbox/unknown", ".git"} {
			if _, err := table.services.Navigation.ListChildren(folder, 0, 0); err == nil {
				t.Errorf("%s can be listed", folder)
			}
		}
		recents, err := table.services.Navigation.Recents()
		if err != nil || len(recents) != 0 {
			t.Errorf("hidden files are in the recents: %+v %v", recents, err)
		}
		// Words that only hidden files hold, then their names.
		for _, query := range []string{"opensesame", "WAREHOUSE_PASSWORD", "notebook_schema", "project_id", "none of its business",
			"nobody knows", "mystery", sidecarName, ".env", "content.db", "index.db"} {
			for _, path := range table.searchPaths(search.Request{Query: query}) {
				base := filepath.Base(path)
				if contains(hiddenNames, base) || strings.HasPrefix(path, "inbox") || query == "opensesame" || query == "nobody knows" {
					t.Errorf("searching %q shows %s", query, path)
				}
			}
		}
		for _, path := range table.searchPaths(search.Request{}) {
			if contains(hiddenNames, filepath.Base(path)) || strings.HasPrefix(path, "inbox") {
				t.Errorf("the recent files show %s", path)
			}
		}
		preview, err := table.services.Navigation.ReadPreview("2 - Areas/Reference.md")
		if err != nil {
			t.Fatalf("reading the note: %v", err)
		}
		for _, forbidden := range []string{`/_"`, `/_.md"`, `.env"`, `content.db"`, `index.db"`} {
			if strings.Contains(preview.HTML, forbidden) {
				t.Errorf("a hidden file is a link target (%s): %s", forbidden, preview.HTML)
			}
		}
		if strings.Count(preview.HTML, "broken-link") != 6 || !strings.Contains(preview.HTML, `data-path="`+warehouse+`/Notes/Kickoff.md"`) {
			t.Errorf("unexpected links: %s", preview.HTML)
		}
		destinations, err := table.services.Navigation.Destinations("")
		if err != nil {
			t.Fatalf("listing the destinations: %v", err)
		}
		for _, destination := range destinations {
			if strings.HasPrefix(destination.Path, "inbox") || strings.HasPrefix(destination.Path, ".") {
				t.Errorf("%s is offered as a destination", destination.Path)
			}
		}
		if _, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: warehouse + "/" + sidecarName, DestinationFolder: "2 - Areas"}); !failures.Is(err, failures.KindTargetProtected) {
			t.Errorf("a sidecar can be moved: %v", err)
		}
		if plan, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: "2 - Areas/Reference.md", DestinationFolder: "inbox"}); err == nil && plan.Blocked == "" {
			t.Errorf("the inbox is a move destination: %+v", plan)
		}
		if table.read("content.db") != foreignDatabase {
			t.Error("the unrelated database was touched")
		}
		for _, companion := range []string{"content.db-journal", "content.db-wal", "content.db-shm"} {
			if table.exists(companion) {
				t.Errorf("%s appeared beside the unrelated database", companion)
			}
		}
	})
}

func equalLists(first []string, second []string) bool {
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

func sorted(list []string) []string {
	copied := append([]string{}, list...)
	sort.Strings(copied)
	return copied
}

func TestA20ServicesStartWithoutDossier(t *testing.T) {
	table := newDesk(t)
	started := table.services
	mutation := domain.Mutation{}

	state := started.Workspace.State()
	if state.Open || state.WorkspaceID != "" || state.Root != "" || state.LastRoot != "" {
		t.Fatalf("a dossier is open at first launch: %+v", state)
	}
	if reopened := started.Workspace.Reopen(); reopened.Open {
		t.Fatalf("reopening without a last dossier opened one: %+v", reopened)
	}
	if closed := started.Workspace.Close(); closed.Open {
		t.Fatalf("closing without a dossier: %+v", closed)
	}
	if recent := started.Workspace.Recent(); len(recent) != 0 {
		t.Fatalf("recent dossiers at first launch: %+v", recent)
	}
	if publication := started.Workspace.Publication(); publication.State != workspace.PublicationNone {
		t.Fatalf("unexpected publication %+v", publication)
	}

	needsDossier := map[string]func() error{
		"Workspace.PublishSnapshot": func() error { _, err := started.Workspace.PublishSnapshot(); return err },
		"Workspace.ListBackups":     func() error { _, err := started.Workspace.ListBackups(); return err },
		"Workspace.PreviewRules":    func() error { _, err := started.Workspace.PreviewRules("*.tmp"); return err },
		"Workspace.UpdateRules":     func() error { _, err := started.Workspace.UpdateRules(mutation, "*.tmp"); return err },
		"Workspace.PreviewPaths": func() error {
			_, err := started.Workspace.PreviewPaths(session.Paths{Projects: "projects"})
			return err
		},
		"Workspace.UpdatePaths": func() error {
			_, err := started.Workspace.UpdatePaths(mutation, session.Paths{Projects: "projects"})
			return err
		},
		"Workspace.SetShowInbox":       func() error { return started.Workspace.SetShowInbox(mutation, true) },
		"Workspace.ResolvePublication": func() error { _, err := started.Workspace.ResolvePublication(mutation, "keepLocal"); return err },
		"Workspace.RestoreBackup":      func() error { _, err := started.Workspace.RestoreBackup(mutation, "backup"); return err },
		"Navigation.ListChildren":      func() error { _, err := started.Navigation.ListChildren("", 0, 0); return err },
		"Navigation.ResolveLanding":    func() error { _, err := started.Navigation.ResolveLanding(""); return err },
		"Navigation.ReadPreview":       func() error { _, err := started.Navigation.ReadPreview("note.md"); return err },
		"Navigation.Recents":           func() error { _, err := started.Navigation.Recents(); return err },
		"Navigation.Destinations":      func() error { _, err := started.Navigation.Destinations(""); return err },
		"Search.Search":                func() error { _, err := started.Search.Search(search.Request{Query: "anything"}); return err },
		"Search.Facets":                func() error { _, err := started.Search.Facets(); return err },
		"Indexing.StartScan":           func() error { _, err := started.Indexing.StartScan(); return err },
		"Indexing.Activity":            func() error { _, err := started.Indexing.Activity(); return err },
		"Catalog.ListCompanies":        func() error { _, err := started.Catalog.ListCompanies(); return err },
		"Catalog.SaveCompany": func() error {
			_, err := started.Catalog.SaveCompany(mutation, catalog.CompanyInput{Name: "PPFA"})
			return err
		},
		"Catalog.SetDefaultCompany": func() error { return started.Catalog.SetDefaultCompany(mutation, "company") },
		"Catalog.ArchiveCompany":    func() error { return started.Catalog.ArchiveCompany(mutation, "company", true) },
		"Catalog.DeleteCompany":     func() error { return started.Catalog.DeleteCompany(mutation, "company", "") },
		"Catalog.ListTags":          func() error { _, err := started.Catalog.ListTags(); return err },
		"Catalog.PreviewTag":        func() error { _, err := started.Catalog.PreviewTag(catalog.TagInput{Label: "finance"}); return err },
		"Catalog.SaveTag": func() error {
			_, err := started.Catalog.SaveTag(mutation, catalog.TagInput{Label: "finance"})
			return err
		},
		"Catalog.PreviewMerge":     func() error { _, err := started.Catalog.PreviewMerge("first", "second"); return err },
		"Catalog.MergeTags":        func() error { _, err := started.Catalog.MergeTags(mutation, "first", "second"); return err },
		"Catalog.DeleteTag":        func() error { return started.Catalog.DeleteTag(mutation, "tag") },
		"Catalog.ListProjects":     func() error { _, err := started.Catalog.ListProjects(); return err },
		"Catalog.Project":          func() error { _, err := started.Catalog.Project("project"); return err },
		"Catalog.ProjectOf":        func() error { _, err := started.Catalog.ProjectOf("projects/Leviosa", true); return err },
		"Catalog.CheckProjectName": func() error { _, err := started.Catalog.CheckProjectName("Leviosa"); return err },
		"Catalog.CreateProject": func() error {
			_, err := started.Catalog.CreateProject(mutation, catalog.ProjectInput{Name: "Leviosa"})
			return err
		},
		"Catalog.PreviewProperties": func() error {
			_, err := started.Catalog.PreviewProperties("project", catalog.ProjectInput{})
			return err
		},
		"Catalog.FolderCount": func() error { _, err := started.Catalog.FolderCount("project"); return err },
		"Catalog.SaveProperties": func() error {
			_, err := started.Catalog.SaveProperties(mutation, "project", catalog.ProjectInput{})
			return err
		},
		"Catalog.Conflicts": func() error { _, err := started.Catalog.Conflicts("project"); return err },
		"Catalog.ResolveConflict": func() error {
			_, err := started.Catalog.ResolveConflict(mutation, "folder", catalog.ResolveRestore)
			return err
		},
		"Catalog.RetryPropagation": func() error { _, err := started.Catalog.RetryPropagation(mutation, "project"); return err },
		"Catalog.ResolveDuplicate": func() error { return started.Catalog.ResolveDuplicate(mutation, "projects/Copy", "relink") },
		"Catalog.SaveIcon":         func() error { _, err := started.Catalog.SaveIcon(mutation, "data:image/png;base64,AAAA"); return err },
		"Files.CreateNote":         func() error { _, err := started.Files.CreateNote(mutation, "", "Note"); return err },
		"Files.CreateFolder":       func() error { _, err := started.Files.CreateFolder(mutation, "", "Folder"); return err },
		"Files.PlanMove": func() error {
			_, err := started.Files.PlanMove(files.MoveRequest{SourcePath: "a.md", DestinationFolder: "b"})
			return err
		},
		"Files.CommitMove":     func() error { _, err := started.Files.CommitMove(mutation, "plan", files.MoveOptions{}); return err },
		"Files.Undo":           func() error { _, err := started.Files.Undo(mutation, "operation"); return err },
		"Files.PlanImport":     func() error { _, err := started.Files.PlanImport([]string{t.TempDir()}, ""); return err },
		"Files.CommitImport":   func() error { _, err := started.Files.CommitImport(mutation, "plan", files.CollisionSkip); return err },
		"Files.Reveal":         func() error { return started.Files.Reveal("note.md") },
		"Files.OpenExternally": func() error { return started.Files.OpenExternally("note.md") },
		"Files.EditExternally": func() error { return started.Files.EditExternally("note.md") },
		"Intake.ListReview":    func() error { _, err := started.Intake.ListReview(); return err },
		"Intake.Inspect":       func() error { _, err := started.Intake.Inspect("item"); return err },
		"Intake.PreviewFiling": func() error { _, err := started.Intake.PreviewFiling("item", "projects"); return err },
		"Intake.FileItems": func() error {
			_, err := started.Intake.FileItems(mutation, []intake.FilingRequest{{ItemID: "item"}})
			return err
		},
		"Intake.UndoFiling":               func() error { _, err := started.Intake.UndoFiling(mutation, "operation"); return err },
		"PDFConversion.Convert":           func() error { _, err := started.PDFConversion.Convert(mutation, "Scope.pdf"); return err },
		"PDFConversion.PairOf":            func() error { _, err := started.PDFConversion.PairOf("Scope.pdf"); return err },
		"PDFConversion.PreviewRegenerate": func() error { _, err := started.PDFConversion.PreviewRegeneration("Scope.pdf"); return err },
		"PDFConversion.Regenerate":        func() error { _, err := started.PDFConversion.Regenerate(mutation, "Scope.pdf", "replace"); return err },
		"PDFConversion.Failures":          func() error { _, err := started.PDFConversion.Failures(); return err },
		"PDFConversion.BacklogCount":      func() error { _, err := started.PDFConversion.BacklogCount(); return err },
		"Settings.Files":                  func() error { _, err := started.Settings.Files(); return err },
		"Settings.PreviewAutomation": func() error {
			_, err := started.Settings.PreviewAutomation(settings.AutomationAutoFile, true)
			return err
		},
		"Settings.SetAutomation": func() error {
			_, err := started.Settings.SetAutomation(mutation, settings.AutomationAutoFile, false)
			return err
		},
	}
	names := make([]string, 0, len(needsDossier))
	for name := range needsDossier {
		names = append(names, name)
	}
	for _, name := range sorted(names) {
		t.Run(name, func(t *testing.T) {
			err := needsDossier[name]()
			if !failures.Is(err, failures.KindNoDossier) {
				t.Fatalf("expected NO_DOSSIER, got %v", err)
			}
			if failures.MessageOf(err) == "" {
				t.Fatal("the failure has no message for the user")
			}
		})
	}

	// What the window reads at launch answers empty, never an error page.
	if status := started.Indexing.Status(); status.State != indexing.StateUpToDate || status.Scanned != 0 || len(status.Failures) != 0 {
		t.Fatalf("unexpected index status %+v", status)
	}
	if cancelled := started.Indexing.CancelScan(); cancelled.State == indexing.StateScanning {
		t.Fatalf("a scan runs without a dossier: %+v", cancelled)
	}
	if count := started.Intake.ReviewCount(); count != 0 {
		t.Fatalf("review count %d", count)
	}
	if status := started.Intake.Status(); status != (intake.Status{}) {
		t.Fatalf("unexpected intake status %+v", status)
	}
	if duplicates := started.Catalog.Duplicates(); len(duplicates) != 0 {
		t.Fatalf("unexpected duplicates %+v", duplicates)
	}
	if swatches := started.Catalog.Swatches(); len(swatches) != 6 {
		t.Fatalf("expected six swatches, got %v", swatches)
	}
	started.Navigation.Opened("note.md")
	if layout := started.Settings.Layout(); layout.SidebarWidth != settings.DefaultSidebarWidth || len(layout.Expanded) != 0 || layout.LastSelection != "" {
		t.Fatalf("unexpected layout %+v", layout)
	}
	if err := started.Settings.SaveLayout(settings.Layout{SidebarWidth: 340, LastSelection: "note.md"}); err != nil {
		t.Fatalf("saving the layout without a dossier: %v", err)
	}
	if layout := started.Settings.Layout(); layout.SidebarWidth != settings.DefaultSidebarWidth || layout.LastSelection != "" {
		t.Fatalf("a layout was stored for no dossier: %+v", layout)
	}
	if appearance := started.Settings.Appearance(); appearance.Theme != settings.ThemeSystem {
		t.Fatalf("unexpected theme %+v", appearance)
	}
	if appearance, err := started.Settings.SetTheme(settings.ThemeDark); err != nil || appearance.Theme != settings.ThemeDark {
		t.Fatalf("the theme needs no dossier: %+v %v", appearance, err)
	}
	if _, err := started.Settings.SetTheme("neon"); !failures.Is(err, failures.KindInvalidInput) {
		t.Fatalf("an unknown theme was accepted: %v", err)
	}
	if editor := started.Files.Editor(); editor != files.EditorSystem {
		t.Fatalf("unexpected editor %q", editor)
	}
	if about := started.Application.About(); about.Version == "" || about.DataDirectory != started.paths.Root {
		t.Fatalf("unexpected about %+v", about)
	}
	if err := started.Application.OpenURL("file:///etc/passwd"); !failures.Is(err, failures.KindInvalidInput) {
		t.Fatalf("a file address was opened: %v", err)
	}

	// Looking at folders is possible before any dossier is open.
	missing := filepath.Join(t.TempDir(), "not-mounted")
	preview, err := started.Workspace.Inspect(missing)
	if err != nil || preview.Available {
		t.Fatalf("a missing folder is reported available: %+v %v", preview, err)
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Fatal("a replacement folder was created at a missing mount")
	}
	if _, err := started.Workspace.Open(missing); !failures.Is(err, failures.KindRootOffline) {
		t.Fatalf("opening a missing folder: %v", err)
	}
	if _, err := started.Workspace.Initialize(workspace.SetupRequest{Path: missing, ProjectsPath: "projects", InboxPath: "inbox"}); err == nil {
		t.Fatal("a missing folder was set up")
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Fatal("a replacement folder was created at a missing mount")
	}
	if _, err := started.Workspace.Inspect(""); !failures.Is(err, failures.KindInvalidInput) {
		t.Fatalf("inspecting an empty path: %v", err)
	}
	empty := newRoot(t, "Empty")
	if _, err := started.Workspace.Open(empty); !failures.Is(err, failures.KindNotFound) {
		t.Fatalf("opening a folder that is not set up: %v", err)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("a refused open wrote %d entries", len(entries))
	}
	if started.Workspace.State().Open {
		t.Fatal("a failed open left a dossier open")
	}
}

// relaunch quits the application and starts it again over the same data
// directory, as a second launch does.
func (table *desk) relaunch() {
	table.t.Helper()
	table.services.shutdown()
	started, err := newServices()
	if err != nil {
		table.t.Fatalf("starting the services again: %v", err)
	}
	table.t.Cleanup(started.shutdown)
	started.Files.SetOpener(func(...string) error { return nil })
	started.Intake.SetStabilityInterval(testStabilityInterval)
	started.bus.SubscribeAll(func(event eventbus.Event) {
		table.mutex.Lock()
		defer table.mutex.Unlock()
		table.events = append(table.events, event)
	})
	table.services = started
	state := started.Workspace.Reopen()
	if !state.Open {
		table.t.Fatalf("the last dossier did not reopen: %+v", state)
	}
	table.state = state
	table.idle()
}

// inputOf fills the properties form with what a project holds now.
func inputOf(project domain.Project) catalog.ProjectInput {
	input := catalog.ProjectInput{Name: project.DisplayName, Personal: project.Personal, Status: project.Status,
		Priority: project.Priority, Color: project.ExplicitColor, IconID: project.IconID, Ticket: project.Ticket,
		Repo: project.Repo, Aliases: project.Aliases, Custom: project.Custom}
	if project.Company != nil {
		input.CompanyID = project.Company.ID
	}
	for _, tag := range project.Tags {
		input.Tags = append(input.Tags, tag.Label)
	}
	return input
}

// sidecarFolders lists the folders under a dossier path that hold a
// sidecar, the path itself included.
func (table *desk) sidecarFolders(folderPath string) []string {
	table.t.Helper()
	var folders []string
	err := filepath.WalkDir(table.absolute(folderPath), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && entry.Name() == sidecarName {
			relative, _ := filepath.Rel(table.root, filepath.Dir(path))
			folders = append(folders, filepath.ToSlash(relative))
		}
		return nil
	})
	if err != nil {
		table.t.Fatalf("walking %s: %v", folderPath, err)
	}
	sort.Strings(folders)
	return folders
}

// expectBranch asserts that the folders of a branch are exactly the given
// ones and that each carries the same managed fields as the project root.
func (table *desk) expectBranch(projectRoot string, branch string, folders ...string) {
	table.t.Helper()
	if found := table.sidecarFolders(branch); !equalLists(found, sorted(folders)) {
		table.t.Fatalf("the folders with a sidecar under %s are %v, expected %v", branch, found, sorted(folders))
	}
	expected := table.properties(projectRoot)
	for _, folder := range folders {
		if differences := sidecar.Delta(expected, table.properties(folder)); len(differences) != 0 ||
			table.properties(folder).ProjectID != expected.ProjectID {
			table.t.Fatalf("the sidecar of %s differs from its project on %v", folder, differences)
		}
	}
}

func rootEntries(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("listing %s: %v", root, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestA01EmptyRootOpensTwice(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Fresh")
	preview, err := table.services.Workspace.Inspect(root)
	if err != nil {
		t.Fatalf("inspecting: %v", err)
	}
	if !preview.Empty || preview.SetUp || preview.Projects.Suggested != "projects" || preview.Projects.Exists ||
		preview.Inbox.Suggested != "inbox" || preview.Database.Name != "index.db" || len(preview.Candidates) != 0 {
		t.Fatalf("unexpected preview of an empty folder: %+v", preview)
	}
	if names := rootEntries(t, root); len(names) != 0 {
		t.Fatalf("inspecting an empty folder created %v", names)
	}

	table.setUp(root)
	expected := []string{"inbox", "index.db", "projects"}
	if names := rootEntries(t, root); !equalLists(names, expected) {
		t.Fatalf("setup created %v, expected %v", names, expected)
	}
	if names := rootEntries(t, filepath.Join(root, "inbox")); !equalLists(names, []string{"unknown"}) {
		t.Fatalf("the inbox holds %v", names)
	}
	workspaceID := table.state.WorkspaceID
	if again, err := table.services.Workspace.Inspect(root); err != nil || !again.SetUp || !again.Database.Owned ||
		again.Database.WorkspaceID != workspaceID || again.Database.ForeignWriter {
		t.Fatalf("the folder is not recognized as this dossier: %+v %v", again.Database, err)
	}
	request := workspace.SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox"}
	if _, err := table.services.Workspace.Initialize(request); !failures.Is(err, failures.KindConflict) {
		t.Fatalf("a dossier was set up twice: %v", err)
	}

	// Second launch, then closing and choosing the folder again.
	table.relaunch()
	for attempt := 0; attempt < 2; attempt++ {
		if table.state.WorkspaceID != workspaceID || table.state.Mode != string(session.ModeReadWrite) || table.state.DatabaseName != "index.db" {
			t.Fatalf("launch %d opened another dossier: %+v", attempt+2, table.state)
		}
		table.reindex()
		if names := rootEntries(t, root); !equalLists(names, expected) {
			t.Fatalf("launch %d left %v, expected %v", attempt+2, names, expected)
		}
		if names := rootEntries(t, filepath.Join(root, "inbox")); !equalLists(names, []string{"unknown"}) {
			t.Fatalf("the inbox holds %v", names)
		}
		if names := rootEntries(t, filepath.Join(root, "projects")); len(names) != 0 {
			t.Fatalf("the projects folder holds %v", names)
		}
		if copies := rootEntries(t, table.services.paths.WorkspacesDirectory()); !equalLists(copies, []string{workspaceID}) {
			t.Fatalf("the working copies are %v", copies)
		}
		if closed := table.services.Workspace.Close(); closed.Open {
			t.Fatalf("the dossier did not close: %+v", closed)
		}
		table.open(root)
	}
}

func TestA02ForeignDatabasesAreNeverRepurposed(t *testing.T) {
	foreignSQLite := func(t *testing.T, absolute string) {
		t.Helper()
		_ = os.Remove(absolute)
		connection, err := sql.Open("sqlite", absolute)
		if err != nil {
			t.Fatalf("creating a foreign database: %v", err)
		}
		if _, err := connection.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes (body) VALUES ('omnitool')`); err != nil {
			t.Fatalf("filling a foreign database: %v", err)
		}
		if err := connection.Close(); err != nil {
			t.Fatalf("closing a foreign database: %v", err)
		}
	}
	companions := func(names ...string) []string {
		var all []string
		for _, name := range names {
			for _, suffix := range []string{"-journal", "-wal", "-shm"} {
				all = append(all, name+suffix)
			}
		}
		return all
	}

	t.Run("today's layout with index.db and content.db", func(t *testing.T) {
		table := newDesk(t)
		root := newRoot(t, "Dossier")
		numberedLayout(t, root)
		foreignSQLite(t, filepath.Join(root, "index.db"))
		foreignSQLite(t, filepath.Join(root, "content.db"))
		foreign := map[string]string{}
		for _, name := range []string{"index.db", "content.db"} {
			foreign[name] = digestOf(t, filepath.Join(root, name)) + " " + snapshot(t, root)[name]
		}
		expectUntouched := func(moment string) {
			t.Helper()
			for name, before := range foreign {
				if now := digestOf(t, filepath.Join(root, name)) + " " + snapshot(t, root)[name]; now != before {
					t.Fatalf("%s: %s changed (bytes, size or time)", moment, name)
				}
			}
			for _, companion := range companions("index.db", "content.db") {
				if _, err := os.Lstat(filepath.Join(root, companion)); err == nil {
					t.Fatalf("%s: %s appeared", moment, companion)
				}
			}
		}

		preview, err := table.services.Workspace.Inspect(root)
		if err != nil {
			t.Fatalf("inspecting: %v", err)
		}
		if preview.Database.Name != "dossier.db" || preview.Database.Owned || preview.Database.NeedsAlternate ||
			len(preview.Database.Occupied) != 1 || preview.Database.Occupied[0].Name != "index.db" || preview.Database.Occupied[0].Reason == "" {
			t.Fatalf("unexpected proposal %+v", preview.Database)
		}
		expectUntouched("after inspecting")
		for _, taken := range []string{"index.db", "content.db", "INDEX.DB"} {
			request := workspace.SetupRequest{Path: root, ProjectsPath: numberedProjects, InboxPath: "inbox", DatabaseName: taken}
			if _, err := table.services.Workspace.Initialize(request); !failures.Is(err, failures.KindForeignDatabase) {
				t.Fatalf("setup accepted %s as its database: %v", taken, err)
			}
		}
		expectUntouched("after refused setups")

		table.setUp(root)
		if table.state.DatabaseName != "dossier.db" || !table.exists("dossier.db") {
			t.Fatalf("unexpected state %+v", table.state)
		}
		table.reindex()
		if _, err := table.services.Catalog.CreateProject(table.mutation(), catalog.ProjectInput{Name: "Annual planning"}); err != nil {
			t.Fatalf("creating a project: %v", err)
		}
		if _, err := table.services.Workspace.PublishSnapshot(); err != nil {
			t.Fatalf("publishing the snapshot: %v", err)
		}
		expectUntouched("after setup, a scan and a publication")
		for _, path := range table.tree() {
			if strings.HasSuffix(path, ".db") {
				t.Errorf("the tree shows %s", path)
			}
		}
		// A note that names a database is still found; the database is not.
		for _, query := range []string{"omnitool", "index.db", "content.db", "dossier.db"} {
			for _, path := range table.searchPaths(search.Request{Query: query}) {
				if strings.HasSuffix(path, ".db") || query == "omnitool" {
					t.Errorf("searching %q shows %s", query, path)
				}
			}
		}

		workspaceID := table.state.WorkspaceID
		table.relaunch()
		if table.state.WorkspaceID != workspaceID || table.state.DatabaseName != "dossier.db" || table.state.Mode != string(session.ModeReadWrite) {
			t.Fatalf("the second launch opened %+v", table.state)
		}
		table.reindex()
		expectUntouched("after a second launch")
		if project := table.project("Annual planning"); project.RootPath != numberedProjects+"/Annual planning" {
			t.Fatalf("the catalog did not survive the restart: %+v", project)
		}
	})

	t.Run("both standard names taken", func(t *testing.T) {
		table := newDesk(t)
		root := newRoot(t, "Crowded")
		foreignSQLite(t, filepath.Join(root, "index.db"))
		writeFile(t, filepath.Join(root, "dossier.db"), "an unknown file with the other name")
		writeFile(t, filepath.Join(root, "notes.md"), "# Notes\n")
		before := snapshot(t, root)
		preview, err := table.services.Workspace.Inspect(root)
		if err != nil || !preview.Database.NeedsAlternate || preview.Database.Name != "" || len(preview.Database.Occupied) != 2 {
			t.Fatalf("unexpected proposal %+v %v", preview.Database, err)
		}
		for _, name := range []string{"", "index.db", "dossier.db", "catalog", "../catalog.db"} {
			request := workspace.SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: name}
			if _, err := table.services.Workspace.Initialize(request); err == nil {
				t.Fatalf("setup accepted the database name %q", name)
			}
		}
		if changed := sameSnapshot(before, snapshot(t, root)); changed != "" {
			t.Fatalf("a refused setup changed %s", changed)
		}
		if table.services.Workspace.State().Open {
			t.Fatal("a refused setup opened a dossier")
		}

		// A validated alternate name works, and the folder opens again.
		request := workspace.SetupRequest{Path: root, ProjectsPath: "projects", InboxPath: "inbox", DatabaseName: "catalog.db"}
		state, err := table.services.Workspace.Initialize(request)
		if err != nil || state.DatabaseName != "catalog.db" {
			t.Fatalf("setting up with an alternate name: %+v %v", state, err)
		}
		table.root, table.state = root, state
		table.idle()
		for _, name := range []string{"index.db", "dossier.db"} {
			if snapshot(t, root)[name] != before[name] {
				t.Fatalf("%s changed", name)
			}
		}
		if names := entryNames(table.listing("")); !equalLists(names, []string{"projects", "notes.md"}) {
			t.Fatalf("the root lists %v", names)
		}
		table.services.Workspace.Close()
		reopened, err := table.services.Workspace.Open(root)
		if err != nil {
			t.Fatalf("a dossier set up under an alternate database name does not open again: %v", err)
		}
		if reopened.WorkspaceID != state.WorkspaceID || reopened.DatabaseName != "catalog.db" {
			t.Fatalf("the folder reopened as %+v", reopened)
		}
	})
}

func TestA06PersonalProjectSurvivesRestart(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.setUp(root)

	companies, err := table.services.Catalog.ListCompanies()
	if err != nil || len(companies) != 2 {
		t.Fatalf("the companies of the legacy notes were not imported: %+v %v", companies, err)
	}
	byKey := map[string]domain.Company{}
	for _, company := range companies {
		byKey[company.OrgKey] = company
	}
	if err := table.services.Catalog.SetDefaultCompany(table.mutation(), byKey["ppfa"].ID); err != nil {
		t.Fatalf("setting the default company: %v", err)
	}
	created, err := table.services.Catalog.CreateProject(table.mutation(), catalog.ProjectInput{Name: "Side quest",
		CompanyID: byKey["ppfa"].ID, Personal: true, Tags: []string{"Reporting", "Finance"}, Aliases: []string{"Quest"}})
	if err != nil {
		t.Fatalf("creating the project: %v", err)
	}
	folder := numberedProjects + "/Side quest"
	check := func(moment string) {
		t.Helper()
		project := table.project("Side quest")
		tags := []string{}
		for _, tag := range project.Tags {
			tags = append(tags, tag.Key)
		}
		if project.ID != created.Project.ID || !project.Personal || project.Company == nil || project.Company.OrgKey != "ppfa" ||
			!equalLists(tags, []string{"reporting", "finance"}) || !equalLists(project.Aliases, []string{"Quest"}) || project.RootPath != folder {
			t.Fatalf("%s: unexpected project %+v", moment, project)
		}
		properties := table.properties(folder)
		if !properties.Personal || properties.OrgKey != "ppfa" || !equalLists(properties.Tags, []string{"reporting", "finance"}) {
			t.Fatalf("%s: unexpected sidecar %+v", moment, properties)
		}
		if table.read(folder+"/index.md") != "# Side quest\n" {
			t.Fatalf("%s: the homepage changed", moment)
		}
		if names := entryNames(table.listing(folder)); !equalLists(names, []string{"index.md"}) {
			t.Fatalf("%s: the project folder lists %v", moment, names)
		}
	}
	check("after creation")

	// Changing the default affects future projects only.
	if err := table.services.Catalog.SetDefaultCompany(table.mutation(), byKey["cx"].ID); err != nil {
		t.Fatalf("changing the default company: %v", err)
	}
	companies, _ = table.services.Catalog.ListCompanies()
	defaults := 0
	for _, company := range companies {
		if company.IsDefault {
			defaults++
			if company.OrgKey != "cx" {
				t.Fatalf("the default is %s", company.OrgKey)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("%d default companies", defaults)
	}
	check("after changing the default")
	table.relaunch()
	table.reindex()
	check("after a restart")
	companies, _ = table.services.Catalog.ListCompanies()
	for _, company := range companies {
		if company.IsDefault != (company.OrgKey == "cx") {
			t.Fatalf("the default did not survive the restart: %+v", companies)
		}
	}
}

func TestA07SubfoldersInheritAndConverge(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.setUp(root)
	warehouse := numberedProjects + "/Data Warehouse"
	notes := warehouse + "/Notes"
	rootSidecar := table.read(warehouse + "/" + sidecarName)

	// One subfolder through the app, one branch directly on disk.
	research, err := table.services.Files.CreateFolder(table.mutation(), notes, "Research")
	if err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	if research.Path != notes+"/Research" || table.read(research.Path+"/"+sidecarName) != table.read(notes+"/"+sidecarName) {
		t.Fatal("the folder made in the app does not start with a copy of its parent's sidecar")
	}
	table.write(notes+"/From Finder/Nested/Scan notes.md", "# Scan notes\n")
	table.mkdir("2 - Areas/Outside")
	table.reindex()
	folders := []string{warehouse, notes, notes + "/Deep", notes + "/Research", notes + "/From Finder", notes + "/From Finder/Nested"}
	for _, folder := range folders {
		if table.read(folder+"/"+sidecarName) != rootSidecar {
			t.Fatalf("the sidecar of %s is not a byte-identical copy of its parent's", folder)
		}
	}
	table.expectBranch(warehouse, warehouse, folders...)
	if table.exists("2 - Areas/Outside/" + sidecarName) {
		t.Fatal("a folder outside every project got a sidecar")
	}

	// Text that belongs to one child only.
	const localKey, localBody = "local_note: keep this here", "Only this folder says this.\n"
	childSidecar := notes + "/Research/" + sidecarName
	child := table.read(childSidecar)
	closing := strings.LastIndex(child, "---")
	if closing <= 0 {
		t.Fatalf("unexpected sidecar %q", child)
	}
	table.write(childSidecar, child[:closing]+localKey+"\n"+child[closing:]+localBody)
	untouched := map[string]string{}
	for _, note := range []string{warehouse + "/_index.md", notes + "/Kickoff.md", notes + "/Decisions.md", notes + "/From Finder/Nested/Scan notes.md"} {
		untouched[note] = table.read(note)
	}
	expectLocalText := func(moment string) {
		t.Helper()
		content := table.read(childSidecar)
		if !strings.Contains(content, localKey) || !strings.HasSuffix(content, localBody) {
			t.Fatalf("%s: the child-only text is gone: %q", moment, content)
		}
		for note, before := range untouched {
			if table.read(note) != before {
				t.Fatalf("%s: %s was rewritten", moment, note)
			}
		}
	}

	// Change parent fields.
	project := table.project("Data Warehouse")
	input := inputOf(project)
	input.Tags = append(input.Tags, "Reporting")
	input.Status, input.Ticket, input.Priority = domain.StatusOnHold, "ES-785", "high"
	preview, err := table.services.Catalog.PreviewProperties(project.ID, input)
	if err != nil {
		t.Fatalf("previewing the properties: %v", err)
	}
	changed := []string{}
	for _, change := range preview.Changes {
		changed = append(changed, change.Field)
	}
	if !equalLists(sorted(changed), []string{"priority", "status", "tags", "ticket"}) || preview.FolderCount != len(folders) ||
		len(preview.Conflicts) != 0 || preview.ProjectPath != warehouse {
		t.Fatalf("unexpected preview %+v", preview)
	}
	if table.read(warehouse+"/"+sidecarName) != rootSidecar {
		t.Fatal("previewing wrote the project file")
	}
	mutation := table.mutation()
	mutation.ExpectedRevision = project.Revision
	summary, err := table.services.Catalog.SaveProperties(mutation, project.ID, input)
	if err != nil {
		t.Fatalf("saving the properties: %v", err)
	}
	if !summary.Complete || len(summary.Conflicts) != 0 || summary.Folders != len(folders) || summary.Rewritten != len(folders) || summary.Created != 0 {
		t.Fatalf("unexpected summary %+v", summary)
	}
	table.expectBranch(warehouse, warehouse, folders...)
	saved := table.properties(warehouse)
	if !equalLists(saved.Tags, []string{"finance", "reporting"}) || saved.Status != domain.StatusOnHold || saved.Ticket != "ES-785" || saved.Priority != "high" {
		t.Fatalf("unexpected project file %+v", saved)
	}
	expectLocalText("after changing fields")
	if _, err := table.services.Catalog.SaveProperties(mutation, project.ID, input); !failures.Is(err, failures.KindRevisionConflict) {
		t.Fatalf("a stale form was saved: %v", err)
	}

	// Remove parent fields: every copy loses them too.
	input.Tags, input.Ticket, input.Priority = []string{"Reporting"}, "", ""
	summary, err = table.services.Catalog.SaveProperties(table.mutation(), project.ID, input)
	if err != nil || !summary.Complete || summary.Rewritten != len(folders) {
		t.Fatalf("removing fields: %+v %v", summary, err)
	}
	table.expectBranch(warehouse, warehouse, folders...)
	for _, folder := range folders {
		content := table.read(folder + "/" + sidecarName)
		if strings.Contains(content, "finance") || strings.Contains(content, "ticket") || strings.Contains(content, "priority") {
			t.Fatalf("%s still carries a removed field: %q", folder, content)
		}
	}
	expectLocalText("after removing fields")

	// Repeating the save, and scanning again, writes nothing.
	before := snapshot(t, table.absolute(numberedProjects))
	summary, err = table.services.Catalog.SaveProperties(table.mutation(), project.ID, input)
	if err != nil || !summary.Complete || summary.Rewritten != 0 || summary.Created != 0 || summary.Unchanged != len(folders) {
		t.Fatalf("repeating the save: %+v %v", summary, err)
	}
	table.reindex()
	if changed := sameSnapshot(before, snapshot(t, table.absolute(numberedProjects))); changed != "" {
		t.Fatalf("repeating the save changed %s", changed)
	}
	if conflicts, err := table.services.Catalog.Conflicts(project.ID); err != nil || len(conflicts) != 0 {
		t.Fatalf("unexpected conflicts %+v %v", conflicts, err)
	}

	// A subfolder added tomorrow inherits the current values.
	table.mkdir(warehouse + "/Tomorrow")
	table.reindex()
	if table.read(warehouse+"/Tomorrow/"+sidecarName) != table.read(warehouse+"/"+sidecarName) {
		t.Fatal("a new subfolder did not inherit the current project file")
	}
	if tomorrow := table.properties(warehouse + "/Tomorrow"); !equalLists(tomorrow.Tags, []string{"reporting"}) || tomorrow.Status != domain.StatusOnHold {
		t.Fatalf("unexpected sidecar %+v", tomorrow)
	}
	expectLocalText("after a later scan")
}

func TestA09MovingAFolderBetweenProjectsPreviewsInheritance(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.setUp(root)
	warehouse, website := numberedProjects+"/Data Warehouse", numberedProjects+"/Website"
	source, moved := warehouse+"/Notes", website+"/Notes"
	warehouseSidecar, websiteSidecar := table.read(warehouse+"/"+sidecarName), table.read(website+"/"+sidecarName)
	if warehouseSidecar == websiteSidecar {
		t.Fatal("the two projects have the same file, so the test proves nothing")
	}
	before := snapshot(t, table.absolute(numberedProjects))

	stage(t, "the preview shows both projects and needs confirmation", func(t *testing.T) {
		plan, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: source, DestinationFolder: website})
		if err != nil || plan.Blocked != "" {
			t.Fatalf("planning: %+v %v", plan, err)
		}
		impact := plan.Inheritance
		if !plan.NeedsConfirmation || !plan.Folder || plan.DestinationPath != moved || !impact.ReplacesInherited || impact.RemovesInherited ||
			impact.MovesProject || impact.Folders != 2 || impact.SourceProject == nil || impact.TargetProject == nil {
			t.Fatalf("unexpected plan %+v", plan)
		}
		if impact.SourceProject.DisplayName != "Data Warehouse" || impact.SourceProject.Company.OrgKey != "ppfa" ||
			impact.TargetProject.DisplayName != "Website" || impact.TargetProject.Company.OrgKey != "cx" {
			t.Fatalf("the preview does not show the company change: %+v", impact)
		}
		if _, err := table.services.Files.CommitMove(table.mutation(), plan.ID, files.MoveOptions{UpdateLinks: true}); !failures.Is(err, failures.KindConflict) {
			t.Fatalf("the move ran without confirmation: %v", err)
		}
		if changed := sameSnapshot(before, snapshot(t, table.absolute(numberedProjects))); changed != "" {
			t.Fatalf("an unconfirmed move changed %s", changed)
		}
	})

	var operationID string
	stage(t, "the confirmed move rewrites the branch", func(t *testing.T) {
		_, result := table.move(files.MoveRequest{SourcePath: source, DestinationFolder: website},
			files.MoveOptions{UpdateLinks: true, ConfirmInheritance: true})
		operationID = result.OperationID
		if result.Path != moved || operationID == "" || table.exists(source) {
			t.Fatalf("unexpected result %+v", result)
		}
		for _, folder := range []string{moved, moved + "/Deep"} {
			if table.read(folder+"/"+sidecarName) != websiteSidecar {
				t.Fatalf("the sidecar of %s was not replaced by the one of Website", folder)
			}
		}
		table.expectBranch(website, website, website, website+"/Pages", moved, moved+"/Deep")
		table.expectBranch(warehouse, warehouse, warehouse)
		if table.read(warehouse+"/"+sidecarName) != warehouseSidecar || table.read(moved+"/Decisions.md") != decisionsNote {
			t.Fatal("the move changed a file it should not touch")
		}
		owner, err := table.services.Catalog.ProjectOf(moved+"/Deep/Later.md", false)
		if err != nil || owner == nil || owner.Project.DisplayName != "Website" {
			t.Fatalf("the moved notes do not belong to Website: %+v %v", owner, err)
		}
		// The links between the moved notes still resolve.
		preview, err := table.services.Navigation.ReadPreview(moved + "/Kickoff.md")
		if err != nil || strings.Contains(preview.HTML, "broken-link") || strings.Count(preview.HTML, `data-path="`+moved+`/Decisions.md"`) != 2 {
			t.Fatalf("the links of a moved note are broken: %s %v", preview.HTML, err)
		}
		table.eventually("search to show the note under Website", func() bool {
			response, err := table.services.Search.Search(search.Request{Query: "quokka"})
			return err == nil && len(response.Results) == 1 && response.Results[0].Path == moved+"/Kickoff.md" &&
				response.Results[0].ProjectName == "Website"
		})
	})

	stage(t, "Undo restores the folder and its sidecars", func(t *testing.T) {
		undone, err := table.services.Files.Undo(table.mutation(), operationID)
		if err != nil || undone.Path != source || len(undone.Skipped) != 0 {
			t.Fatalf("undoing: %+v %v", undone, err)
		}
		if table.exists(moved) {
			t.Fatal("the folder is still in Website")
		}
		for _, folder := range []string{source, source + "/Deep"} {
			if table.read(folder+"/"+sidecarName) != warehouseSidecar {
				t.Fatalf("the sidecar of %s was not restored", folder)
			}
		}
		table.expectBranch(website, website, website, website+"/Pages")
		table.expectBranch(warehouse, warehouse, warehouse, source, source+"/Deep")
		if table.read(source+"/Kickoff.md") != kickoffNote || table.read(source+"/Decisions.md") != decisionsNote {
			t.Fatal("Undo did not restore the notes byte for byte")
		}
		table.reindex()
		if changed := sameSnapshot(snapshotWithoutTimes(before), snapshotWithoutTimes(snapshot(t, table.absolute(numberedProjects)))); changed != "" {
			t.Fatalf("after Undo and a scan %s differs from the start", changed)
		}
	})

	stage(t, "cycles and nested projects are refused", func(t *testing.T) {
		refused := []files.MoveRequest{
			{SourcePath: source, DestinationFolder: source},
			{SourcePath: source, DestinationFolder: source + "/Deep"},
			{SourcePath: website, DestinationFolder: warehouse},
			{SourcePath: website, DestinationFolder: source},
			{SourcePath: warehouse, DestinationFolder: "2 - Areas"},
			{SourcePath: source, DestinationFolder: "inbox"},
			{SourcePath: source, DestinationFolder: "../outside"},
		}
		for _, request := range refused {
			plan, err := table.services.Files.PlanMove(request)
			if err == nil && plan.Blocked == "" {
				t.Errorf("moving %s into %s is allowed: %+v", request.SourcePath, request.DestinationFolder, plan)
				continue
			}
			if err == nil {
				if _, err := table.services.Files.CommitMove(table.mutation(), plan.ID, files.MoveOptions{ConfirmInheritance: true}); err == nil {
					t.Errorf("a blocked move of %s into %s was committed", request.SourcePath, request.DestinationFolder)
				}
			}
		}
		if _, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: "", DestinationFolder: website}); !failures.Is(err, failures.KindTargetProtected) {
			t.Errorf("the dossier folder itself can be moved: %v", err)
		}
		if changed := sameSnapshot(snapshotWithoutTimes(before), snapshotWithoutTimes(snapshot(t, table.absolute(numberedProjects)))); changed != "" {
			t.Fatalf("a refused move changed %s", changed)
		}
	})

	stage(t, "moving out of every project removes the inherited fields after confirmation", func(t *testing.T) {
		plan, err := table.services.Files.PlanMove(files.MoveRequest{SourcePath: source + "/Deep", DestinationFolder: "2 - Areas"})
		if err != nil || plan.Blocked != "" || !plan.NeedsConfirmation || !plan.Inheritance.RemovesInherited || plan.Inheritance.TargetProject != nil ||
			plan.Inheritance.Folders != 1 {
			t.Fatalf("unexpected plan %+v %v", plan, err)
		}
		result, err := table.services.Files.CommitMove(table.mutation(), plan.ID, files.MoveOptions{ConfirmInheritance: true})
		if err != nil || result.Path != "2 - Areas/Deep" {
			t.Fatalf("moving out: %+v %v", result, err)
		}
		if table.read("2 - Areas/Deep/Later.md") != "# Later\n" {
			t.Fatal("the note was not moved intact")
		}
		if table.exists("2 - Areas/Deep/" + sidecarName) {
			content := table.read("2 - Areas/Deep/" + sidecarName)
			for _, managed := range []string{"project_id", "notebook_schema", "ppfa", "finance"} {
				if strings.Contains(content, managed) {
					t.Fatalf("the folder left the project but keeps %q: %q", managed, content)
				}
			}
		}
		if owner, err := table.services.Catalog.ProjectOf("2 - Areas/Deep", true); err != nil || owner != nil {
			t.Fatalf("the folder still belongs to a project: %+v %v", owner, err)
		}
		if _, err := table.services.Files.Undo(table.mutation(), result.OperationID); err != nil {
			t.Fatalf("undoing: %v", err)
		}
		if table.read(source+"/Deep/"+sidecarName) != warehouseSidecar {
			t.Fatal("Undo did not restore the inherited sidecar")
		}
	})

	stage(t, "copying from the Finder leaves the originals untouched", func(t *testing.T) {
		outside := newRoot(t, "Downloads")
		writeFile(t, filepath.Join(outside, "Vendor pack", "Quote.md"), "# Quote\n\nThe wombat estimate.\n")
		writeFile(t, filepath.Join(outside, "Vendor pack", "Sheets", "costs.csv"), "item,cost\nrack,10\n")
		writeFile(t, filepath.Join(outside, "Decisions.md"), "# Other decisions\n")
		original := snapshot(t, outside)
		sources := []string{filepath.Join(outside, "Vendor pack"), filepath.Join(outside, "Decisions.md")}

		plan, err := table.services.Files.PlanImport(sources, source)
		if err != nil || !plan.Valid || plan.TotalFiles != 3 || plan.Collisions != 1 || plan.TargetFolder != source {
			t.Fatalf("unexpected import plan %+v %v", plan, err)
		}
		result, err := table.services.Files.CommitImport(table.mutation(), plan.ID, files.CollisionKeepBoth)
		if err != nil {
			t.Fatalf("copying: %v", err)
		}
		expected := []string{source + "/Decisions 2.md", source + "/Vendor pack"}
		if !equalLists(sorted(result.Copied), expected) || len(result.Skipped) != 0 {
			t.Fatalf("unexpected import result %+v", result)
		}
		if table.read(source+"/Decisions.md") != decisionsNote || table.read(source+"/Decisions 2.md") != "# Other decisions\n" ||
			table.read(source+"/Vendor pack/Sheets/costs.csv") != "item,cost\nrack,10\n" {
			t.Fatal("the copies are not intact, or a note was replaced")
		}
		if changed := sameSnapshot(original, snapshot(t, outside)); changed != "" {
			t.Fatalf("copying changed the original %s", changed)
		}
		table.reindex()
		table.expectBranch(warehouse, source, source, source+"/Deep", source+"/Vendor pack", source+"/Vendor pack/Sheets")
		table.eventually("the copied note to be searchable", func() bool {
			return contains(table.searchPaths(search.Request{Query: "wombat"}), source+"/Vendor pack/Quote.md")
		})

		// Skip on a second drop, and a link is refused as a whole.
		plan, err = table.services.Files.PlanImport(sources, source)
		if err != nil || plan.Collisions != 2 {
			t.Fatalf("unexpected second plan %+v %v", plan, err)
		}
		result, err = table.services.Files.CommitImport(table.mutation(), plan.ID, files.CollisionSkip)
		if err != nil || len(result.Copied) != 0 || len(result.Skipped) != 2 {
			t.Fatalf("unexpected second result %+v %v", result, err)
		}
		if err := os.Symlink(filepath.Join(outside, "Decisions.md"), filepath.Join(outside, "Vendor pack", "link.md")); err != nil {
			t.Fatalf("creating a link: %v", err)
		}
		plan, err = table.services.Files.PlanImport([]string{filepath.Join(outside, "Vendor pack")}, "2 - Areas")
		if err != nil || plan.Valid || plan.Items[0].Refused == "" {
			t.Fatalf("a folder holding a link was accepted: %+v %v", plan, err)
		}
		if _, err := table.services.Files.CommitImport(table.mutation(), plan.ID, files.CollisionKeepBoth); err == nil {
			t.Fatal("a refused import was committed")
		}
		if table.exists("2 - Areas/Vendor pack") {
			t.Fatal("a refused import copied something")
		}
	})
}

// snapshotWithoutTimes keeps the mode and size of each entry only.
func snapshotWithoutTimes(found map[string]string) map[string]string {
	stripped := map[string]string{}
	for path, value := range found {
		fields := strings.Fields(value)
		if len(fields) == 3 {
			value = fields[0] + " " + fields[1]
		}
		stripped[path] = value
	}
	return stripped
}

func TestA13A14ReviewQueueEndToEnd(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.setUp(root)
	warehouse := numberedProjects + "/Data Warehouse"
	reviewNames := func() []string {
		items, err := table.services.Intake.ListReview()
		if err != nil {
			t.Fatalf("listing the review queue: %v", err)
		}
		names := []string{}
		for _, item := range items {
			names = append(names, item.Name)
		}
		return sorted(names)
	}
	expectQueue := func(moment string, names ...string) {
		t.Helper()
		table.eventually(moment+": the queue to hold "+fmt.Sprint(names), func() bool { return equalLists(reviewNames(), sorted(names)) })
		if onDisk := rootEntries(t, table.absolute("inbox/unknown")); !equalLists(onDisk, sorted(names)) {
			t.Fatalf("%s: the unknown folder holds %v, the queue %v", moment, onDisk, names)
		}
		if count := table.services.Intake.ReviewCount(); count != len(names) {
			t.Fatalf("%s: the badge shows %d for %d files", moment, count, len(names))
		}
	}
	item := func(name string) intake.ReviewItem {
		t.Helper()
		items, _ := table.services.Intake.ListReview()
		for _, found := range items {
			if found.Name == name {
				return found
			}
		}
		t.Fatalf("%s is not in the review queue: %+v", name, items)
		return intake.ReviewItem{}
	}

	const transcript = `{"type":"meeting","metadata":{"tags":["project/Data Warehouse"]}}`
	wikilinked := "---\nproject: \"[[1 - Projects/Website/_index|Website]]\"\n---\n# Launch plan\n\nThe numbat launch.\n"
	contradictory := "---\nproject_id: " + table.project("Data Warehouse").ID + "\nproject: Website\n---\n# Torn\n"
	table.write("inbox/standup.json", transcript)
	table.write("inbox/launch.md", wikilinked)
	table.write("inbox/torn.md", contradictory)
	table.write("inbox/broken.md", "---\nproject: [Website\n---\n# Broken\n")
	table.write("inbox/Scope.pdf", "%PDF-1.4\n%%EOF\n")
	table.reindex()
	expectQueue("after the first arrivals", "Scope.pdf", "broken.md", "torn.md")
	table.eventually("both exact matches to be filed", func() bool {
		return table.exists(warehouse+"/standup.json") && table.exists(numberedProjects+"/Website/launch.md")
	})
	if table.read(numberedProjects+"/Website/launch.md") != wikilinked || table.read(warehouse+"/standup.json") != transcript {
		t.Fatal("a filed file was rewritten")
	}
	if len(table.noticesFor(warehouse+"/standup.json")) != 1 || len(table.noticesFor(numberedProjects+"/Website/launch.md")) != 1 {
		t.Fatal("an exact match was not filed exactly once")
	}
	table.eventually("the filed note to be searchable in its project", func() bool {
		response, err := table.services.Search.Search(search.Request{Query: "numbat"})
		return err == nil && len(response.Results) == 1 && response.Results[0].ProjectName == "Website"
	})
	if torn := item("torn.md"); torn.ReasonCode != intake.ReasonConflict || torn.Reason == "" {
		t.Fatalf("unexpected reason %+v", torn)
	}
	if broken := item("broken.md"); broken.ReasonCode != intake.ReasonMalformed || broken.Reason == "" {
		t.Fatalf("unexpected reason %+v", broken)
	}
	detail, err := table.services.Intake.Inspect(item("torn.md").ID)
	if err != nil || len(detail.Suggestions) != 2 {
		t.Fatalf("the contradictory file does not show both candidates: %+v %v", detail.Suggestions, err)
	}
	for _, suggestion := range detail.Suggestions {
		if suggestion.Company == "" || suggestion.ProjectName == "" {
			t.Fatalf("a suggestion has no company label: %+v", suggestion)
		}
	}
	// A PDF waiting for review gets no Markdown before it is filed.
	if table.exists("inbox/unknown/Scope.md") {
		t.Fatal("a PDF in the inbox was converted")
	}

	// Restart with unresolved files.
	table.relaunch()
	table.reindex()
	expectQueue("after a restart", "Scope.pdf", "broken.md", "torn.md")

	// Batch move with a collision.
	table.write(warehouse+"/torn.md", "# Already here\n")
	outcomes, err := table.services.Intake.FileItems(table.mutation(), []intake.FilingRequest{
		{ItemID: item("torn.md").ID, FolderPath: warehouse},
		{ItemID: item("broken.md").ID, FolderPath: "2 - Areas"},
	})
	if err != nil || len(outcomes) != 2 || outcomes[0].Moved || !outcomes[1].Moved || outcomes[1].FinalPath != "2 - Areas/broken.md" {
		t.Fatalf("unexpected outcomes %+v %v", outcomes, err)
	}
	expectQueue("after the batch", "Scope.pdf", "torn.md")
	if table.read(warehouse+"/torn.md") != "# Already here\n" {
		t.Fatal("the collision replaced a note")
	}
	table.eventually("the filed note to appear in the tree and the index", func() bool {
		return contains(table.tree(), "2 - Areas/broken.md") && contains(table.searchPaths(search.Request{Query: "broken"}), "2 - Areas/broken.md")
	})

	// Undo of a manual filing and of an automatic one.
	returned, err := table.services.Intake.UndoFiling(table.mutation(), outcomes[1].OperationID)
	if err != nil || !returned.Manual || returned.Path != "inbox/unknown/broken.md" {
		t.Fatalf("undoing the manual filing: %+v %v", returned, err)
	}
	automatic := table.noticesFor(warehouse + "/standup.json")[0].OperationID
	returned, err = table.services.Intake.UndoFiling(table.mutation(), automatic)
	if err != nil || !returned.Manual || returned.Name != "standup.json" {
		t.Fatalf("undoing the automatic filing: %+v %v", returned, err)
	}
	expectQueue("after two undos", "Scope.pdf", "broken.md", "standup.json", "torn.md")
	table.reindex()
	table.relaunch()
	table.reindex()
	expectQueue("after scans and a restart", "Scope.pdf", "broken.md", "standup.json", "torn.md")
	if table.exists(warehouse+"/standup.json") || !item("standup.json").Manual {
		t.Fatal("the returned transcript was routed again")
	}
	table.eventually("the returned files to leave the index", func() bool {
		return len(table.searchPaths(search.Request{Query: "standup"})) == 0 && !contains(table.searchPaths(search.Request{Query: "broken"}), "2 - Areas/broken.md")
	})

	// With a central meetings folder, a dated meeting keeps its project.
	if _, err := table.services.Workspace.UpdatePaths(table.mutation(), session.Paths{Projects: numberedProjects, Inbox: "inbox", Meetings: "Meetings"}); err != nil {
		t.Fatalf("enabling the meetings folder: %v", err)
	}
	table.write("inbox/retro.json", `{"type":"meeting","date":"2026-03-05","title":"Retro","metadata":{"tags":["project/Data Warehouse"]}}`)
	table.write("inbox/undated.json", transcript)
	table.reindex()
	table.eventually("the dated meeting to be filed by month", func() bool { return table.exists("Meetings/2026/March/retro.json") })
	expectQueue("after the meetings", "Scope.pdf", "broken.md", "standup.json", "torn.md", "undated.json")
	if undated := item("undated.json"); undated.ReasonCode != intake.ReasonMissingDate {
		t.Fatalf("unexpected reason %+v", undated)
	}
	warehouseID := table.project("Data Warehouse").ID
	table.eventually("the meeting to keep its project in the catalog", func() bool {
		linked := 0
		_ = table.services.holder.Peek().Catalog.QueryRow(`SELECT COUNT(*) FROM file_projects fp JOIN files f ON f.id = fp.file_id
			WHERE fp.project_id = ? AND f.path = ? AND fp.origin = 'meeting'`, warehouseID, "Meetings/2026/March/retro.json").Scan(&linked)
		return linked == 1
	})
	response, err := table.services.Search.Search(search.Request{Query: "retro", Filters: search.Filters{Projects: []string{warehouseID}}})
	if err != nil || len(response.Results) != 1 || response.Results[0].Path != "Meetings/2026/March/retro.json" {
		t.Fatalf("the routed meeting is not found under its project: %+v %v", response, err)
	}
}

func TestA15RenamedProjectStaysLinkedAndCopyIsFlagged(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	table.setUp(root)
	website, renamed, copied := numberedProjects+"/Website", numberedProjects+"/Web Presence", numberedProjects+"/Web Presence copy"
	project := table.project("Website")

	stage(t, "a note changed in another editor is read fresh", func(t *testing.T) {
		before, err := table.services.Navigation.ReadPreview(website + "/Pages/Home.md")
		if err != nil {
			t.Fatalf("reading the note: %v", err)
		}
		table.write(website+"/Pages/Home.md", "# Home\n\nNow with a platypus.\n")
		after, err := table.services.Navigation.ReadPreview(website + "/Pages/Home.md")
		if err != nil || !strings.Contains(after.HTML, "platypus") || after.Revision == before.Revision {
			t.Fatalf("the reader shows the old note: %+v %v", after, err)
		}
		table.reindex()
		if paths := table.searchPaths(search.Request{Query: "platypus"}); !equalLists(paths, []string{website + "/Pages/Home.md"}) {
			t.Fatalf("search did not follow the edit: %v", paths)
		}
	})

	stage(t, "a project folder renamed on disk stays linked", func(t *testing.T) {
		if err := os.Rename(table.absolute(website), table.absolute(renamed)); err != nil {
			t.Fatalf("renaming the folder: %v", err)
		}
		table.reindex()
		linked, err := table.services.Catalog.Project(project.ID)
		if err != nil || linked.RootPath != renamed || linked.Detached || linked.DisplayName != "Website" ||
			linked.Company == nil || linked.Company.OrgKey != "cx" {
			t.Fatalf("the project is not linked to the renamed folder: %+v %v", linked, err)
		}
		if duplicates := table.services.Catalog.Duplicates(); len(duplicates) != 0 {
			t.Fatalf("a rename was flagged as a duplicate: %+v", duplicates)
		}
		tiles := map[string]string{}
		for _, entry := range table.listing(numberedProjects) {
			if entry.Project != nil {
				tiles[entry.Path] = entry.Project.ID
			}
		}
		if tiles[renamed] != project.ID || len(tiles) != 2 {
			t.Fatalf("unexpected tiles %v", tiles)
		}
		table.expectBranch(renamed, renamed, renamed, renamed+"/Pages")
		if paths := table.searchPaths(search.Request{Query: "platypus"}); !equalLists(paths, []string{renamed + "/Pages/Home.md"}) {
			t.Fatalf("search did not follow the rename: %v", paths)
		}
		if projects, _ := table.services.Catalog.ListProjects(); len(projects) != 2 {
			t.Fatalf("the rename changed the number of projects: %+v", projects)
		}
	})

	stage(t, "a copied project folder needs an explicit choice", func(t *testing.T) {
		copyTree(t, table.absolute(renamed), table.absolute(copied))
		table.reindex()
		duplicates := table.services.Catalog.Duplicates()
		if len(duplicates) != 1 || duplicates[0].FolderPath != copied || duplicates[0].ProjectID != project.ID ||
			duplicates[0].OriginalPath != renamed || duplicates[0].ProjectName != "Website" {
			t.Fatalf("the copy was not flagged: %+v", duplicates)
		}
		linked, err := table.services.Catalog.Project(project.ID)
		if err != nil || linked.RootPath != renamed || linked.Detached {
			t.Fatalf("the copy took the project over: %+v %v", linked, err)
		}
		if projects, _ := table.services.Catalog.ListProjects(); len(projects) != 2 {
			t.Fatalf("the copy was enrolled without a choice: %+v", projects)
		}
		for _, entry := range table.listing(numberedProjects) {
			if entry.Path == copied && entry.Project != nil {
				t.Fatalf("the copy shows as a project before any choice: %+v", entry.Project)
			}
		}
		if table.properties(copied).ProjectID != project.ID {
			t.Fatal("the copy was rewritten without a choice")
		}
		if err := table.services.Catalog.ResolveDuplicate(table.mutation(), copied, "merge"); !failures.Is(err, failures.KindInvalidInput) {
			t.Fatalf("an unknown choice was accepted: %v", err)
		}

		if err := table.services.Catalog.ResolveDuplicate(table.mutation(), copied, "assignNew"); err != nil {
			t.Fatalf("assigning a new identifier: %v", err)
		}
		if duplicates := table.services.Catalog.Duplicates(); len(duplicates) != 0 {
			t.Fatalf("the duplicate is still flagged: %+v", duplicates)
		}
		fresh := table.properties(copied)
		if fresh.ProjectID == project.ID || fresh.ProjectID == "" {
			t.Fatalf("the copy kept the identifier: %+v", fresh)
		}
		table.expectBranch(copied, copied, copied, copied+"/Pages")
		table.expectBranch(renamed, renamed, renamed, renamed+"/Pages")
		if table.properties(renamed).ProjectID != project.ID {
			t.Fatal("the original lost its identifier")
		}
		projects, _ := table.services.Catalog.ListProjects()
		roots := map[string]string{}
		for _, enrolled := range projects {
			roots[enrolled.RootPath] = enrolled.ID
		}
		if len(projects) != 3 || roots[renamed] != project.ID || roots[copied] != fresh.ProjectID {
			t.Fatalf("unexpected projects %v", roots)
		}
		table.reindex()
		if duplicates := table.services.Catalog.Duplicates(); len(duplicates) != 0 {
			t.Fatalf("a scan flagged the resolved copy again: %+v", duplicates)
		}
	})
}

func copyTree(t *testing.T, source string, destination string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(source, path)
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
	if err != nil {
		t.Fatalf("copying %s: %v", source, err)
	}
}

func TestA19TagsAndPreferencesKeepTheirScope(t *testing.T) {
	table := newDesk(t)
	first := newRoot(t, "Dossier")
	numberedLayout(t, first)
	table.setUp(first)
	firstWorkspace := table.state.WorkspaceID
	warehouse, website := numberedProjects+"/Data Warehouse", numberedProjects+"/Website"
	prose := "# Budget talk\n\nInline #finance and #reporting stay as written.\n"
	table.write(warehouse+"/Notes/Hashtags.md", prose)

	tagNamed := func(key string) domain.Tag {
		t.Helper()
		tags, err := table.services.Catalog.ListTags()
		if err != nil {
			t.Fatalf("listing the tags: %v", err)
		}
		for _, tag := range tags {
			if tag.Key == key {
				return tag
			}
		}
		t.Fatalf("no tag %q in %+v", key, tags)
		return domain.Tag{}
	}
	tagsOf := func(projectRoot string, folders ...string) []string {
		t.Helper()
		table.expectBranch(projectRoot, projectRoot, folders...)
		return table.properties(projectRoot).Tags
	}
	warehouseFolders := []string{warehouse, warehouse + "/Notes", warehouse + "/Notes/Deep"}
	websiteFolders := []string{website, website + "/Pages"}

	stage(t, "renaming a tag refreshes every copy", func(t *testing.T) {
		site := table.project("Website")
		input := inputOf(site)
		input.Tags = []string{"Finance", "Reporting"}
		if _, err := table.services.Catalog.SaveProperties(table.mutation(), site.ID, input); err != nil {
			t.Fatalf("tagging Website: %v", err)
		}
		finance := tagNamed("finance")
		if finance.UsageCount != 2 || tagNamed("reporting").UsageCount != 1 {
			t.Fatalf("unexpected usage %+v", finance)
		}
		impact, err := table.services.Catalog.PreviewTag(catalog.TagInput{ID: finance.ID, Label: "Reporting"})
		if err != nil || impact.Duplicate == "" || len(impact.Projects) != 2 || impact.Folders != len(warehouseFolders)+len(websiteFolders) {
			t.Fatalf("unexpected rename preview %+v %v", impact, err)
		}
		if _, err := table.services.Catalog.SaveTag(table.mutation(), catalog.TagInput{ID: finance.ID, Label: " reporting ", Color: finance.Color}); !failures.Is(err, failures.KindNameTaken) {
			t.Fatalf("a duplicate label was accepted: %v", err)
		}
		renamed, err := table.services.Catalog.SaveTag(table.mutation(), catalog.TagInput{ID: finance.ID, Label: "Budget", Color: finance.Color})
		if err != nil || renamed.ID != finance.ID || renamed.Key != "budget" || renamed.Label != "Budget" || renamed.UsageCount != 2 {
			t.Fatalf("unexpected renamed tag %+v %v", renamed, err)
		}
		if tags := tagsOf(warehouse, warehouseFolders...); !equalLists(tags, []string{"budget"}) {
			t.Fatalf("Data Warehouse carries %v", tags)
		}
		if tags := tagsOf(website, websiteFolders...); !equalLists(tags, []string{"budget", "reporting"}) {
			t.Fatalf("Website carries %v", tags)
		}
		if table.read(warehouse+"/Notes/Hashtags.md") != prose || table.read(warehouse+"/_index.md") != warehouseHomepage {
			t.Fatal("renaming a tag rewrote a note")
		}
	})

	stage(t, "merging a tag unites the associations", func(t *testing.T) {
		budget, reporting := tagNamed("budget"), tagNamed("reporting")
		if _, err := table.services.Catalog.MergeTags(table.mutation(), budget.ID, budget.ID); !failures.Is(err, failures.KindInvalidInput) {
			t.Fatalf("a tag was merged into itself: %v", err)
		}
		merged, err := table.services.Catalog.MergeTags(table.mutation(), reporting.ID, budget.ID)
		if err != nil || merged.ID != budget.ID || merged.UsageCount != 2 {
			t.Fatalf("unexpected merged tag %+v %v", merged, err)
		}
		tags, _ := table.services.Catalog.ListTags()
		if len(tags) != 1 || tags[0].Key != "budget" {
			t.Fatalf("the merged tag was not retired: %+v", tags)
		}
		if tags := tagsOf(website, websiteFolders...); !equalLists(tags, []string{"budget"}) {
			t.Fatalf("Website carries %v", tags)
		}
		if tags := tagsOf(warehouse, warehouseFolders...); !equalLists(tags, []string{"budget"}) {
			t.Fatalf("Data Warehouse carries %v", tags)
		}
		if site := table.project("Website"); len(site.Tags) != 1 || site.Tags[0].ID != budget.ID {
			t.Fatalf("unexpected project tags %+v", site.Tags)
		}
		response, err := table.services.Search.Search(search.Request{Query: "Home", Filters: search.Filters{Tags: []string{budget.ID}}})
		if err != nil || len(response.Results) != 1 || response.Results[0].Path != website+"/Pages/Home.md" {
			t.Fatalf("the tag filter does not follow the merge: %+v %v", response, err)
		}
		if table.read(warehouse+"/Notes/Hashtags.md") != prose {
			t.Fatal("merging a tag rewrote a note")
		}
	})

	stage(t, "archiving the default company keeps the default constraint", func(t *testing.T) {
		companies, err := table.services.Catalog.ListCompanies()
		if err != nil || len(companies) != 2 {
			t.Fatalf("unexpected companies %+v %v", companies, err)
		}
		var ppfa domain.Company
		for _, company := range companies {
			if company.OrgKey == "ppfa" {
				ppfa = company
			}
		}
		for _, company := range companies {
			if err := table.services.Catalog.SetDefaultCompany(table.mutation(), company.ID); err != nil {
				t.Fatalf("setting the default: %v", err)
			}
		}
		if err := table.services.Catalog.SetDefaultCompany(table.mutation(), ppfa.ID); err != nil {
			t.Fatalf("setting the default: %v", err)
		}
		if err := table.services.Catalog.ArchiveCompany(table.mutation(), ppfa.ID, true); err != nil {
			t.Fatalf("archiving the default company: %v", err)
		}
		companies, _ = table.services.Catalog.ListCompanies()
		for _, company := range companies {
			if company.IsDefault {
				t.Fatalf("an archived or other company is the default: %+v", company)
			}
			if company.Archived != (company.ID == ppfa.ID) {
				t.Fatalf("unexpected archive state %+v", company)
			}
		}
		if err := table.services.Catalog.SetDefaultCompany(table.mutation(), ppfa.ID); err == nil {
			t.Fatal("an archived company became the default")
		}
		if project := table.project("Data Warehouse"); project.Company == nil || project.Company.ID != ppfa.ID {
			t.Fatalf("archiving reassigned the project: %+v", project)
		}
		if table.properties(warehouse).OrgKey != "ppfa" {
			t.Fatal("archiving rewrote the project file")
		}
	})

	firstLayout := settings.Layout{SidebarWidth: 312, Expanded: []string{numberedProjects, warehouse}, LastSelection: warehouse + "/Notes/Kickoff.md", SettingsSection: "tags"}
	stage(t, "switching dossiers keeps local and shared preferences apart", func(t *testing.T) {
		if _, err := table.services.Settings.SetTheme(settings.ThemeDark); err != nil {
			t.Fatalf("changing the theme: %v", err)
		}
		if err := table.services.Settings.SaveLayout(firstLayout); err != nil {
			t.Fatalf("saving the layout: %v", err)
		}
		if _, err := table.services.Settings.SetAutomation(table.mutation(), settings.AutomationAutoFile, false); err != nil {
			t.Fatalf("turning automatic filing off: %v", err)
		}
		table.services.Navigation.Opened(warehouse + "/Notes/Kickoff.md")
		staleMutation := table.mutation()

		second := newRoot(t, "Second")
		writeFile(t, filepath.Join(second, "projects", "Garden", "index.md"), "# Garden\n\nTomatoes.\n")
		table.setUp(second)
		if table.state.WorkspaceID == firstWorkspace || table.state.Root != second {
			t.Fatalf("the second dossier is %+v", table.state)
		}
		if layout := table.services.Settings.Layout(); layout.SidebarWidth != settings.DefaultSidebarWidth || len(layout.Expanded) != 0 || layout.LastSelection != "" {
			t.Fatalf("the layout of the first dossier leaked: %+v", layout)
		}
		if appearance := table.services.Settings.Appearance(); appearance.Theme != settings.ThemeDark {
			t.Fatalf("the theme of this device was lost: %+v", appearance)
		}
		if filesSettings, err := table.services.Settings.Files(); err != nil || !filesSettings.AutoFile {
			t.Fatalf("a shared setting of the first dossier leaked: %+v %v", filesSettings, err)
		}
		if recents, err := table.services.Navigation.Recents(); err != nil || len(recents) != 0 {
			t.Fatalf("the recent files of the first dossier leaked: %+v %v", recents, err)
		}
		if tags, _ := table.services.Catalog.ListTags(); len(tags) != 0 {
			t.Fatalf("the tags of the first dossier leaked: %+v", tags)
		}
		if paths := table.searchPaths(search.Request{Query: "quokka"}); len(paths) != 0 {
			t.Fatalf("the index of the first dossier leaked: %v", paths)
		}
		if paths := table.searchPaths(search.Request{Query: "Tomatoes"}); !equalLists(paths, []string{"projects/Garden/index.md"}) {
			t.Fatalf("the second dossier is not indexed: %v", paths)
		}
		// A request made for the first dossier is refused, not applied here.
		if _, err := table.services.Files.CreateNote(staleMutation, "projects", "Stray"); !failures.Is(err, failures.KindStaleSession) {
			t.Fatalf("a stale request was applied: %v", err)
		}
		if _, err := table.services.Catalog.CreateProject(staleMutation, catalog.ProjectInput{Name: "Stray"}); !failures.Is(err, failures.KindStaleSession) {
			t.Fatalf("a stale request was applied: %v", err)
		}
		if table.exists("projects/Stray.md") || table.exists("projects/Stray") {
			t.Fatal("a stale request wrote to the second dossier")
		}
		secondLayout := settings.Layout{SidebarWidth: 220, Expanded: []string{"projects"}, LastSelection: "projects/Garden/index.md"}
		if err := table.services.Settings.SaveLayout(secondLayout); err != nil {
			t.Fatalf("saving the layout: %v", err)
		}
		if _, err := table.services.Settings.SetTheme(settings.ThemeLight); err != nil {
			t.Fatalf("changing the theme: %v", err)
		}
		if recent := table.services.Workspace.Recent(); len(recent) != 2 || recent[0].Path != second || recent[1].Path != first {
			t.Fatalf("unexpected recent dossiers %+v", recent)
		}

		// Back to the first dossier.
		table.open(first)
		if table.state.WorkspaceID != firstWorkspace || table.state.Mode != string(session.ModeReadWrite) {
			t.Fatalf("the first dossier reopened as %+v", table.state)
		}
		layout := table.services.Settings.Layout()
		if layout.SidebarWidth != firstLayout.SidebarWidth || !equalLists(layout.Expanded, firstLayout.Expanded) ||
			layout.LastSelection != firstLayout.LastSelection || layout.SettingsSection != firstLayout.SettingsSection {
			t.Fatalf("the layout of the first dossier is %+v", layout)
		}
		if appearance := table.services.Settings.Appearance(); appearance.Theme != settings.ThemeLight {
			t.Fatalf("the theme is per device, it is %+v", appearance)
		}
		if filesSettings, err := table.services.Settings.Files(); err != nil || filesSettings.AutoFile {
			t.Fatalf("the shared setting of the first dossier was lost: %+v %v", filesSettings, err)
		}
		if recents, err := table.services.Navigation.Recents(); err != nil || len(recents) != 1 || recents[0].Path != warehouse+"/Notes/Kickoff.md" {
			t.Fatalf("the recent files of the first dossier were cleared: %+v %v", recents, err)
		}
		tags, _ := table.services.Catalog.ListTags()
		if len(tags) != 1 || tags[0].Key != "budget" || tags[0].UsageCount != 2 {
			t.Fatalf("the tags of the first dossier changed: %+v", tags)
		}
		if paths := table.searchPaths(search.Request{Query: "quokka"}); !equalLists(paths, []string{warehouse + "/Notes/Kickoff.md"}) {
			t.Fatalf("the index of the first dossier was cleared: %v", paths)
		}
		if paths := table.searchPaths(search.Request{Query: "Tomatoes"}); len(paths) != 0 {
			t.Fatalf("the second dossier leaked into the first: %v", paths)
		}
		if _, err := os.Lstat(filepath.Join(second, "projects", "Garden", "index.md")); err != nil {
			t.Fatalf("switching removed a file of the second dossier: %v", err)
		}
	})
}

func TestOpenReadOnlyWritesNothing(t *testing.T) {
	table := newDesk(t)
	root := newRoot(t, "Dossier")
	numberedLayout(t, root)
	writeFile(t, filepath.Join(root, "inbox", "standup.json"), `{"tags":["project/Data Warehouse"]}`)
	before := snapshot(t, root)
	state, err := table.services.Workspace.OpenReadOnly(root)
	if err != nil || !state.Open || state.Mode != string(session.ModeReadOnly) || state.ReadOnlyReason == "" {
		t.Fatalf("opening read-only: %+v %v", state, err)
	}
	table.root, table.state = root, state
	table.idle()
	table.reindex()

	if names := entryNames(table.listing(numberedProjects + "/Data Warehouse")); !equalLists(names, []string{"Notes", "_index.md"}) {
		t.Fatalf("the project folder lists %v", names)
	}
	landing, err := table.services.Navigation.ResolveLanding(numberedProjects + "/Data Warehouse")
	if err != nil || landing.State != navigation.LandingPage {
		t.Fatalf("unexpected landing %+v %v", landing, err)
	}
	if paths := table.searchPaths(search.Request{Query: "quokka"}); len(paths) != 1 {
		t.Fatalf("search does not work read-only: %v", paths)
	}
	for _, path := range table.tree() {
		if strings.HasPrefix(path, "inbox") || strings.HasSuffix(path, ".env") || strings.HasSuffix(path, ".db") {
			t.Errorf("the tree shows %s", path)
		}
	}
	mutation := table.mutation()
	refused := map[string]error{}
	_, refused["CreateNote"] = table.services.Files.CreateNote(mutation, "2 - Areas", "Note")
	_, refused["CreateFolder"] = table.services.Files.CreateFolder(mutation, "2 - Areas", "Folder")
	_, refused["PlanMove"] = table.services.Files.PlanMove(files.MoveRequest{SourcePath: "2 - Areas/Reference.md", DestinationFolder: numberedProjects})
	_, refused["CreateProject"] = table.services.Catalog.CreateProject(mutation, catalog.ProjectInput{Name: "Annual planning"})
	_, refused["SaveTag"] = table.services.Catalog.SaveTag(mutation, catalog.TagInput{Label: "finance"})
	_, refused["FileItems"] = table.services.Intake.FileItems(mutation, nil)
	_, refused["SetAutomation"] = table.services.Settings.SetAutomation(mutation, settings.AutomationAutoFile, false)
	_, refused["UpdateRules"] = table.services.Workspace.UpdateRules(mutation, "*.tmp")
	for name, err := range refused {
		if !failures.Is(err, failures.KindReadOnly) {
			t.Errorf("%s on a read-only dossier: %v", name, err)
		}
	}
	// Intake saw the arrival and left it where it is.
	table.eventually("intake to look at the inbox", func() bool { return table.services.Intake.Status().Waiting == 1 })
	table.services.Workspace.Close()
	if changed := sameSnapshot(before, snapshot(t, root)); changed != "" {
		t.Fatalf("browsing read-only changed %s", changed)
	}
}
