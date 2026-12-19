package files

import (
	"os"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/sessiontest"
)

func TestCreateNoteNeverReplaces(t *testing.T) {
	built := open(t)
	dossier, service := built.dossier, built.service
	dossier.Mkdir("projects/Alpha")

	created, err := service.CreateNote(built.change(), "projects/Alpha", "  Meeting notes ")
	if err != nil {
		t.Fatalf("creating the note: %v", err)
	}
	if created != (Created{Path: "projects/Alpha/Meeting notes.md", Name: "Meeting notes.md"}) {
		t.Fatalf("unexpected note: %+v", created)
	}
	if dossier.Read(created.Path) != "# Meeting notes\n" {
		t.Fatalf("the note must start with a heading that matches its title: %q", dossier.Read(created.Path))
	}
	requireStrings(t, "the folder", entryNames(t, dossier, "projects/Alpha"), "Meeting notes.md")
	requireStrings(t, "the indexed paths", built.index.last(), created.Path)
	trees := dossier.Events.Named(domain.EventTreeChanged)
	if len(trees) != 1 || !sameStrings(trees[0].Payload.(domain.TreeChangedEvent).Folders, []string{"projects/Alpha"}) {
		t.Fatalf("the folder must be refreshed once, got %+v", trees)
	}

	titles := []struct {
		title   string
		name    string
		heading string
	}{
		{"Plan.md", "Plan.md", "# Plan\n"},
		{"Summary.MD", "Summary.md", "# Summary\n"},
		{"v1.2 release", "v1.2 release.md", "# v1.2 release\n"},
		{"Q3 → Q4 [draft]", "Q3 → Q4 [draft].md", "# Q3 → Q4 [draft]\n"},
		{"計画", "計画.md", "# 計画\n"},
	}
	for _, scenario := range titles {
		t.Run("title "+scenario.title, func(t *testing.T) {
			note, err := service.CreateNote(built.change(), "projects/Alpha", scenario.title)
			if err != nil {
				t.Fatalf("creating the note: %v", err)
			}
			if note.Name != scenario.name || note.Path != "projects/Alpha/"+scenario.name || dossier.Read(note.Path) != scenario.heading {
				t.Fatalf("unexpected note %+v with %q", note, dossier.Read(note.Path))
			}
		})
	}

	// An existing note is never replaced, whatever the spelling.
	const original = "# Budget\n\nTyped by hand.\n"
	dossier.Write("projects/Alpha/Budget.md", original)
	dossier.Write("projects/Alpha/Résumé.md", original)
	dossier.Mkdir("projects/Alpha/Archive.md")
	before := treeOf(t, dossier.Root)
	taken := []string{"Budget", "Budget.md", "budget", "BUDGET.MD", " Budget ", "Re\u0301sume\u0301", "archive"}
	for _, title := range taken {
		t.Run("taken "+title, func(t *testing.T) {
			_, err := service.CreateNote(built.change(), "projects/Alpha", title)
			requireKind(t, err, failures.KindNameTaken)
			requireSameTree(t, dossier.Root, before)
		})
	}

	if err := os.Symlink(dossier.Path("projects/Alpha"), dossier.Path("projects/Linked")); err != nil {
		t.Fatalf("creating a link: %v", err)
	}
	before = treeOf(t, dossier.Root)
	refused := []struct {
		label  string
		folder string
		title  string
		wanted failures.Kind
	}{
		{"empty title", "projects/Alpha", "", failures.KindNameInvalid},
		{"title of spaces", "projects/Alpha", "   ", failures.KindNameInvalid},
		{"only the extension", "projects/Alpha", ".md", failures.KindNameInvalid},
		{"slash in the title", "projects/Alpha", "Plans/2027", failures.KindNameInvalid},
		{"leading period", "projects/Alpha", ".hidden", failures.KindNameInvalid},
		{"control character", "projects/Alpha", "Plan\t2027", failures.KindNameInvalid},
		{"the sidecar name", "projects/Alpha", "_", failures.KindNameInvalid},
		{"the inbox", "inbox", "Dropped", failures.KindTargetProtected},
		{"a folder the rules hide", "projects/Alpha/node_modules", "Readme", failures.KindTargetProtected},
		{"outside the dossier", "../elsewhere", "Escape", failures.KindTargetProtected},
		{"an absolute path", "/tmp", "Escape", failures.KindTargetProtected},
		{"a linked folder", "projects/Linked", "Through the link", failures.KindTargetProtected},
		{"a folder that is gone", "projects/Missing", "Lost", failures.KindNotFound},
		{"a file as the folder", "projects/Alpha/Budget.md", "Nested", failures.KindInvalidInput},
	}
	for _, scenario := range refused {
		t.Run("refuses "+scenario.label, func(t *testing.T) {
			_, err := service.CreateNote(built.change(), scenario.folder, scenario.title)
			requireKind(t, err, scenario.wanted)
			requireSameTree(t, dossier.Root, before)
		})
	}

	t.Run("in the dossier root", func(t *testing.T) {
		note, err := service.CreateNote(built.change(), "", "Scratch")
		if err != nil || note.Path != "Scratch.md" || dossier.Read("Scratch.md") != "# Scratch\n" {
			t.Fatalf("unexpected root note %+v (%v)", note, err)
		}
	})

	t.Run("a repeated request creates one note", func(t *testing.T) {
		request := built.change()
		request.IdempotencyKey = "new-note-agenda"
		first, err := service.CreateNote(request, "projects/Alpha", "Agenda")
		if err != nil {
			t.Fatalf("creating the note: %v", err)
		}
		dossier.Write(first.Path, "# Agenda\n\nAlready edited.\n")
		second, err := service.CreateNote(request, "projects/Alpha", "Agenda")
		if err != nil || second != first {
			t.Fatalf("the repeated request did not return the first result: %+v (%v)", second, err)
		}
		if dossier.Read(first.Path) != "# Agenda\n\nAlready edited.\n" {
			t.Fatalf("the repeated request replaced the note")
		}
	})

	t.Run("read-only dossier", func(t *testing.T) {
		readOnly := open(t, sessiontest.ReadOnly())
		_, err := readOnly.service.CreateNote(readOnly.change(), "projects", "Note")
		requireKind(t, err, failures.KindReadOnly)
		_, err = readOnly.service.CreateFolder(readOnly.change(), "projects", "Folder")
		requireKind(t, err, failures.KindReadOnly)
		requireStrings(t, "the projects folder", entryNames(t, readOnly.dossier, "projects"))
	})

	t.Run("request made for another dossier", func(t *testing.T) {
		_, err := service.CreateNote(domain.Mutation{WorkspaceID: "previous-dossier"}, "projects/Alpha", "Stale")
		requireKind(t, err, failures.KindStaleSession)
	})
}

func TestCreateFolderInProjectCopiesParentSidecar(t *testing.T) {
	built := open(t)
	dossier, service := built.dossier, built.service
	built.projects.roots["projects/Alpha"] = domain.Project{ID: "alpha", DisplayName: "Alpha"}
	const rootSidecar = "---\nnotebook_schema: 1\nproject: \"Alpha\"\npersonal: false\n---\n"
	dossier.Write("projects/Alpha/_.md", rootSidecar)
	dossier.Mkdir("reference")

	created, err := service.CreateFolder(built.change(), "projects/Alpha", "  Meetings ")
	if err != nil {
		t.Fatalf("creating the folder: %v", err)
	}
	if created != (Created{Path: "projects/Alpha/Meetings", Name: "Meetings"}) {
		t.Fatalf("unexpected folder: %+v", created)
	}
	requireStrings(t, "the new folder", entryNames(t, dossier, "projects/Alpha/Meetings"), "_.md")
	if dossier.Read("projects/Alpha/Meetings/_.md") != rootSidecar {
		t.Fatalf("the new folder does not carry a copy of its parent's properties")
	}
	// Nothing of the staging is left beside it.
	requireStrings(t, "the project folder", entryNames(t, dossier, "projects/Alpha"), "Meetings", "_.md")
	requireStrings(t, "the folders recorded with the project", built.projects.ensured, "projects/Alpha/Meetings")
	requireStrings(t, "the indexed paths", built.index.last(), "projects/Alpha/Meetings")
	trees := dossier.Events.Named(domain.EventTreeChanged)
	if len(trees) != 1 || !sameStrings(trees[0].Payload.(domain.TreeChangedEvent).Folders, []string{"projects/Alpha"}) {
		t.Fatalf("the parent must be refreshed once, got %+v", trees)
	}

	// The copy comes from the immediate parent, byte for byte.
	const meetingsSidecar = "---\nnotebook_schema: 1\nproject: \"Alpha\"\npersonal: false\n# kept here\nagenda_owner: Sam\n---\nMeeting notes live here.\n"
	dossier.Write("projects/Alpha/Meetings/_.md", meetingsSidecar)
	nested, err := service.CreateFolder(built.change(), "projects/Alpha/Meetings", "2027")
	if err != nil || nested.Path != "projects/Alpha/Meetings/2027" {
		t.Fatalf("creating the nested folder: %+v (%v)", nested, err)
	}
	if dossier.Read("projects/Alpha/Meetings/2027/_.md") != meetingsSidecar {
		t.Fatalf("the nested folder must copy its immediate parent")
	}
	requireStrings(t, "the folders recorded with the project", built.projects.ensured, "projects/Alpha/Meetings", "projects/Alpha/Meetings/2027")

	// A parent that lost its copy: the folder is still created and recorded,
	// the project gives it its properties.
	dossier.Mkdir("projects/Alpha/Bare")
	if _, err := service.CreateFolder(built.change(), "projects/Alpha/Bare", "Child"); err != nil {
		t.Fatalf("creating a folder under a parent without properties: %v", err)
	}
	requireStrings(t, "the folder under a bare parent", entryNames(t, dossier, "projects/Alpha/Bare/Child"))
	if !containsString(built.projects.ensured, "projects/Alpha/Bare/Child") {
		t.Fatalf("the folder was not recorded with its project")
	}

	// Outside a project only the directory is created.
	recorded := len(built.projects.ensured)
	outside, err := service.CreateFolder(built.change(), "reference", "Library")
	if err != nil || outside.Path != "reference/Library" {
		t.Fatalf("creating a folder outside a project: %+v (%v)", outside, err)
	}
	requireStrings(t, "the ordinary folder", entryNames(t, dossier, "reference/Library"))
	if len(built.projects.ensured) != recorded {
		t.Fatalf("a folder outside a project was recorded with one")
	}
	if root, err := service.CreateFolder(built.change(), "", "Journal"); err != nil || root.Path != "Journal" || !dossier.Exists("Journal") {
		t.Fatalf("creating a folder in the dossier root: %+v (%v)", root, err)
	}

	dossier.Write("projects/Alpha/Budget.md", "# Budget\n")
	before := treeOf(t, dossier.Root)
	refused := []struct {
		label  string
		parent string
		name   string
		wanted failures.Kind
	}{
		{"same name", "projects/Alpha", "Meetings", failures.KindNameTaken},
		{"same name in another case", "projects/Alpha", "MEETINGS", failures.KindNameTaken},
		{"name of a file", "projects/Alpha", "budget.md", failures.KindNameTaken},
		{"same name outside a project", "reference", "library", failures.KindNameTaken},
		{"empty name", "projects/Alpha", "  ", failures.KindNameInvalid},
		{"slash in the name", "projects/Alpha", "a/b", failures.KindNameInvalid},
		{"parent segment", "projects/Alpha", "..", failures.KindNameInvalid},
		{"leading period", "projects/Alpha", ".cache", failures.KindNameInvalid},
		{"the sidecar name", "projects/Alpha", "_.md", failures.KindNameInvalid},
		{"a name the rules hide", "projects/Alpha", "node_modules", failures.KindNameInvalid},
		{"a database name", "", "index.db", failures.KindNameInvalid},
		{"inside the inbox", "inbox/unknown", "Sorted", failures.KindTargetProtected},
		{"outside the dossier", "..", "Escape", failures.KindTargetProtected},
		{"a parent that is gone", "projects/Missing", "Child", failures.KindNotFound},
		{"a file as the parent", "projects/Alpha/Budget.md", "Child", failures.KindInvalidInput},
	}
	for _, scenario := range refused {
		t.Run("refuses "+scenario.label, func(t *testing.T) {
			_, err := service.CreateFolder(built.change(), scenario.parent, scenario.name)
			requireKind(t, err, scenario.wanted)
			requireSameTree(t, dossier.Root, before)
			if len(built.projects.ensured) != recorded {
				t.Fatalf("a refused folder was recorded with a project")
			}
		})
	}
}

func TestA09MoveRejectsCyclesAndCollisions(t *testing.T) {
	built := open(t)
	dossier, service := built.dossier, built.service
	dossier.Write("projects/Alpha/Plan.md", "# Plan\n")
	dossier.Write("projects/Alpha/Sub/inner.md", "# Inner\n")
	dossier.Mkdir("projects/Alpha/Sub/Deep")
	dossier.Write("projects/Beta/Plan.md", "# The plan of Beta\n")
	dossier.Write("projects/Beta/sub/other.md", "# Other\n")
	dossier.Write("projects/Private/visible.md", "# Visible\n")
	dossier.Write("projects/Private/Nested/.secret-notes", "not shown in the dossier")
	dossier.Write("projects/Vendor/node_modules/package/index.js", "module.exports = {}")
	dossier.Write("projects/Tidy/_.md", "---\nnotebook_schema: 1\n---\n")
	dossier.Write("projects/Tidy/.DS_Store", "finder data")
	dossier.Write("projects/Tidy/note.md", "# Note\n")
	dossier.Mkdir("projects/Refused")
	dossier.Mkdir("reference")
	if err := os.Symlink(dossier.Path("reference"), dossier.Path("projects/Linked")); err != nil {
		t.Fatalf("creating a link: %v", err)
	}
	if err := os.Symlink(dossier.Path("projects/Alpha/Plan.md"), dossier.Path("projects/Alpha/Shortcut.md")); err != nil {
		t.Fatalf("creating a link: %v", err)
	}
	built.projects.impact = func(sourcePath string, isDirectory bool, destinationFolder string, newName string) (domain.MoveImpact, error) {
		if destinationFolder == "projects/Refused" {
			return domain.MoveImpact{Blocked: "A project cannot be moved inside another project."}, nil
		}
		return domain.MoveImpact{}, nil
	}
	reindex(t, dossier)

	blocked := []struct {
		label    string
		request  MoveRequest
		mentions []string
	}{
		{"folder onto itself", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Alpha/Sub"}, nil},
		{"folder into its descendant", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Alpha/Sub/Deep"}, nil},
		{"folder into itself under another name", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Alpha/Sub", NewName: "Copy"}, nil},
		{"file into the folder it is in", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Alpha"}, nil},
		{"folder into the folder it is in", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Alpha", NewName: "Sub"}, nil},
		{"file onto a file of the same name", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Beta"},
			[]string{"projects/Beta/Plan.md", "projects/Alpha/Plan.md"}},
		{"folder onto a folder that differs by case", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Beta"},
			[]string{"projects/Beta/sub", "projects/Alpha/Sub"}},
		{"rename onto a sibling", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Alpha", NewName: "SUB"},
			[]string{"projects/Alpha/Sub"}},
		{"rename to the sidecar name", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Alpha", NewName: "_.md"}, nil},
		{"rename to a hidden name", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Alpha", NewName: ".plan.md"}, nil},
		{"rename with a slash", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Alpha", NewName: "Plans/2027.md"}, nil},
		{"into the inbox", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "inbox/unknown"}, nil},
		{"into a folder the rules hide", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Vendor/node_modules"}, nil},
		{"into a folder that is gone", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Missing"}, nil},
		{"into a file", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Beta/Plan.md"}, nil},
		{"out of the dossier", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "../elsewhere"}, nil},
		{"through a linked folder", MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Linked"}, nil},
		{"folder with hidden files", MoveRequest{SourcePath: "projects/Private", DestinationFolder: "reference"}, []string{"Reveal"}},
		{"folder with an ignored folder", MoveRequest{SourcePath: "projects/Vendor", DestinationFolder: "reference"}, []string{"Reveal"}},
		{"refused by the project membership", MoveRequest{SourcePath: "projects/Alpha/Sub", DestinationFolder: "projects/Refused"},
			[]string{"A project cannot be moved inside another project."}},
	}
	before := treeOf(t, dossier.Root)
	for _, scenario := range blocked {
		t.Run(scenario.label, func(t *testing.T) {
			plan := built.plan(t, scenario.request)
			if plan.Blocked == "" {
				t.Fatalf("the move must be blocked: %+v", plan)
			}
			for _, mention := range scenario.mentions {
				if !strings.Contains(plan.Blocked, mention) {
					t.Fatalf("the reason %q must mention %q", plan.Blocked, mention)
				}
			}
			for _, hiddenName := range []string{".secret-notes", "node_modules", "Nested"} {
				if strings.HasPrefix(scenario.request.SourcePath, "projects/Private") && strings.Contains(plan.Blocked, hiddenName) {
					t.Fatalf("the reason lists a hidden name: %q", plan.Blocked)
				}
			}
			_, err := service.CommitMove(built.change(), plan.ID, MoveOptions{UpdateLinks: true, MovePartner: true, ConfirmInheritance: true})
			requireKind(t, err, failures.KindConflict)
			requireSameTree(t, dossier.Root, before)
			if len(built.projects.afterMoves) != 0 {
				t.Fatalf("a refused move changed the project membership")
			}
		})
	}

	refused := []struct {
		label   string
		request MoveRequest
		wanted  failures.Kind
	}{
		{"the dossier folder itself", MoveRequest{SourcePath: "", DestinationFolder: "projects"}, failures.KindTargetProtected},
		{"a source outside the dossier", MoveRequest{SourcePath: "../elsewhere/file.md", DestinationFolder: "projects"}, failures.KindTargetProtected},
		{"a sidecar", MoveRequest{SourcePath: "projects/Tidy/_.md", DestinationFolder: "reference"}, failures.KindTargetProtected},
		{"a hidden file", MoveRequest{SourcePath: "projects/Private/Nested/.secret-notes", DestinationFolder: "reference"}, failures.KindTargetProtected},
		{"a link", MoveRequest{SourcePath: "projects/Alpha/Shortcut.md", DestinationFolder: "reference"}, failures.KindTargetProtected},
		{"a linked folder", MoveRequest{SourcePath: "projects/Linked", DestinationFolder: "projects/Beta"}, failures.KindTargetProtected},
		{"an item that is gone", MoveRequest{SourcePath: "projects/Alpha/Gone.md", DestinationFolder: "reference"}, failures.KindNotFound},
	}
	for _, scenario := range refused {
		t.Run("cannot plan "+scenario.label, func(t *testing.T) {
			_, err := service.PlanMove(scenario.request)
			requireKind(t, err, scenario.wanted)
			requireSameTree(t, dossier.Root, before)
		})
	}

	t.Run("read-only destination", func(t *testing.T) {
		dossier.Mkdir("projects/Locked")
		lockFolder(t, dossier.Path("projects/Locked"))
		plan := built.plan(t, MoveRequest{SourcePath: "projects/Alpha/Plan.md", DestinationFolder: "projects/Locked"})
		if plan.Blocked == "" {
			t.Fatalf("a move into a read-only folder must be blocked")
		}
		_, err := service.CommitMove(built.change(), plan.ID, MoveOptions{})
		requireKind(t, err, failures.KindConflict)
		if !dossier.Exists("projects/Alpha/Plan.md") {
			t.Fatalf("the file left its folder")
		}
	})

	t.Run("read-only source folder", func(t *testing.T) {
		dossier.Write("projects/Frozen/Kept.md", "# Kept\n")
		lockFolder(t, dossier.Path("projects/Frozen"))
		plan := built.plan(t, MoveRequest{SourcePath: "projects/Frozen/Kept.md", DestinationFolder: "reference"})
		if plan.Blocked == "" {
			t.Fatalf("a move out of a read-only folder must be blocked")
		}
	})

	t.Run("read-only dossier plans nothing", func(t *testing.T) {
		readOnly := open(t, sessiontest.ReadOnly())
		readOnly.dossier.Write("projects/Plan.md", "# Plan\n")
		_, err := readOnly.service.PlanMove(MoveRequest{SourcePath: "projects/Plan.md", DestinationFolder: "inbox"})
		requireKind(t, err, failures.KindReadOnly)
		_, err = readOnly.service.CommitMove(readOnly.change(), "any-plan", MoveOptions{})
		requireKind(t, err, failures.KindReadOnly)
	})

	t.Run("a folder with only managed and system files moves whole", func(t *testing.T) {
		plan, result := built.move(t, MoveRequest{SourcePath: "projects/Tidy", DestinationFolder: "reference"}, MoveOptions{})
		if !plan.Folder || plan.Rename || result.Path != "reference/Tidy" || result.Message != "Moved Tidy to reference" {
			t.Fatalf("unexpected move: %+v %+v", plan, result)
		}
		requireStrings(t, "the moved folder", entryNames(t, dossier, "reference/Tidy"), ".DS_Store", "_.md", "note.md")
		if dossier.Exists("projects/Tidy") {
			t.Fatalf("the folder is still at its old place")
		}
		requireStrings(t, "the membership changes", built.projects.afterMoves, "reference/Tidy")
	})

	t.Run("inherited fields are replaced only after confirmation", func(t *testing.T) {
		confirming := open(t)
		confirming.dossier.Write("projects/Alpha/Branch/note.md", "# Note\n")
		confirming.dossier.Mkdir("projects/Beta")
		alpha, beta := domain.Project{ID: "alpha", DisplayName: "Alpha"}, domain.Project{ID: "beta", DisplayName: "Beta", Personal: true}
		confirming.projects.impact = func(string, bool, string, string) (domain.MoveImpact, error) {
			return domain.MoveImpact{SourceProject: &alpha, TargetProject: &beta, ReplacesInherited: true, Folders: 1}, nil
		}
		request := MoveRequest{SourcePath: "projects/Alpha/Branch", DestinationFolder: "projects/Beta"}
		plan := confirming.plan(t, request)
		if !plan.NeedsConfirmation || plan.Blocked != "" || plan.Inheritance.TargetProject.ID != "beta" || plan.Inheritance.Folders != 1 {
			t.Fatalf("the preview must show the change of project and ask for confirmation: %+v", plan)
		}
		_, err := confirming.service.CommitMove(confirming.change(), plan.ID, MoveOptions{})
		requireKind(t, err, failures.KindConflict)
		if !confirming.dossier.Exists("projects/Alpha/Branch/note.md") || len(confirming.projects.afterMoves) != 0 {
			t.Fatalf("the folder moved without confirmation")
		}
		_, result := confirming.move(t, request, MoveOptions{ConfirmInheritance: true})
		if result.Path != "projects/Beta/Branch" || !confirming.dossier.Exists("projects/Beta/Branch/note.md") {
			t.Fatalf("the confirmed move did not happen: %+v", result)
		}
		requireStrings(t, "the membership changes", confirming.projects.afterMoves, "projects/Beta/Branch")

		// A membership change that fails is reported, the move stands.
		confirming.projects.afterMoveError = failures.New(failures.KindConflict, "the properties could not be written")
		_, failed := confirming.move(t, MoveRequest{SourcePath: "projects/Beta/Branch", DestinationFolder: "projects/Alpha"}, MoveOptions{ConfirmInheritance: true})
		if len(failed.Unresolved) != 1 || !strings.Contains(failed.Unresolved[0], "projects/Alpha/Branch") {
			t.Fatalf("a failed membership change must be reported: %+v", failed)
		}
	})
}

func TestA09MoveUpdatesLinksAndUndoRestores(t *testing.T) {
	const (
		plan     = "projects/Alpha/Plan.md"
		budget   = "projects/Alpha/Budget.md"
		overview = "projects/Beta/Overview.md"
		chart    = "projects/Alpha/assets/chart.png"

		planContent     = "# Plan\n\nSee [the budget](Budget.md#totals) and [[Budget]].\n\n![chart](assets/chart.png)\n"
		budgetContent   = "# Budget\n\nBack to [[Plan#Goals|the plan]] or [plan](Plan.md).\n"
		overviewContent = "---\nrelated: \"[[Plan]]\"\n---\n# Overview\n\nRead [the plan](../Alpha/Plan.md#goals \"Goals\"), [[Plan|the plan]] and [[projects/Alpha/Plan#Goals|from the root]].\n\n" +
			"Outside: [site](https://example.com/Plan.md) and `[code](../Alpha/Plan.md)`.\n\n```\n[not a link](../Alpha/Plan.md)\n```\n"
	)
	// setup writes three notes that link to each other across two folders.
	setup := func(t *testing.T) *harness {
		built := open(t)
		built.dossier.Write(plan, planContent)
		built.dossier.Write(budget, budgetContent)
		built.dossier.Write(overview, overviewContent)
		built.dossier.Write(chart, "not really a picture")
		built.dossier.Mkdir("projects/Beta/Archive")
		reindex(t, built.dossier)
		return built
	}
	all := MoveOptions{UpdateLinks: true, MovePartner: true}

	t.Run("move to another folder and undo", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		before := treeOf(t, dossier.Root)
		planID := mustFileID(t, dossier, plan)

		preview := built.plan(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"})
		const moved = "projects/Beta/Archive/Plan.md"
		if preview.Blocked != "" || preview.DestinationPath != moved || preview.Folder || preview.Rename || preview.Partner != nil {
			t.Fatalf("unexpected preview: %+v", preview)
		}
		counts := linkUpdatesOf(preview)
		if len(counts) != 3 || counts[overview] != 2 || counts[budget] != 1 || counts[plan] != 2 || preview.LinkCount != 5 || len(preview.Unresolved) != 0 {
			t.Fatalf("unexpected link impact: %+v (unresolved %v)", preview.LinkUpdates, preview.Unresolved)
		}
		// A preview writes nothing.
		requireSameTree(t, dossier.Root, before)

		result, err := built.service.CommitMove(built.change(), preview.ID, all)
		if err != nil {
			t.Fatalf("committing the move: %v", err)
		}
		if result.Path != moved || result.LinksUpdated != 5 || len(result.Unresolved) != 0 || result.OperationID == "" ||
			result.Message != "Moved Plan.md to projects / Beta / Archive" {
			t.Fatalf("unexpected result: %+v", result)
		}
		if dossier.Exists(plan) {
			t.Fatalf("the note is still at its old place")
		}
		// Only unambiguously resolved targets change: anchors, labels, titles,
		// bare names, addresses, code and frontmatter stay as typed.
		wanted := map[string]string{
			moved:  "# Plan\n\nSee [the budget](../../Alpha/Budget.md#totals) and [[Budget]].\n\n![chart](../../Alpha/assets/chart.png)\n",
			budget: "# Budget\n\nBack to [[Plan#Goals|the plan]] or [plan](../Beta/Archive/Plan.md).\n",
			overview: "---\nrelated: \"[[Plan]]\"\n---\n# Overview\n\nRead [the plan](Archive/Plan.md#goals \"Goals\"), [[Plan|the plan]] and [[projects/Beta/Archive/Plan#Goals|from the root]].\n\n" +
				"Outside: [site](https://example.com/Plan.md) and `[code](../Alpha/Plan.md)`.\n\n```\n[not a link](../Alpha/Plan.md)\n```\n",
		}
		for path, content := range wanted {
			if dossier.Read(path) != content {
				t.Fatalf("unexpected content of %s:\n%s", path, dossier.Read(path))
			}
		}
		// The path mapping follows: same file identifier, new path.
		if identifier, stored, found := fileRow(t, dossier, moved); !found || identifier != planID || stored != moved {
			t.Fatalf("the file row did not follow the move: %d at %q", identifier, stored)
		}
		if _, _, found := fileRow(t, dossier, plan); found {
			t.Fatalf("a file row is left at the old path")
		}
		for _, path := range []string{plan, moved, budget, overview} {
			if !containsString(built.index.last(), path) {
				t.Fatalf("%s was not sent to the index: %v", path, built.index.last())
			}
		}
		trees := dossier.Events.Named(domain.EventTreeChanged)
		if len(trees) != 1 || !sameStrings(trees[0].Payload.(domain.TreeChangedEvent).Folders, []string{"projects/Alpha", "projects/Beta/Archive"}) {
			t.Fatalf("both folders must be refreshed: %+v", trees)
		}
		if operationState(t, dossier, result.OperationID) != journal.StateComplete {
			t.Fatalf("the move is recorded as %q", operationState(t, dossier, result.OperationID))
		}

		undone := built.undo(t, result.OperationID)
		if undone.Path != plan || len(undone.Skipped) != 0 || undone.Message != "Moved Plan.md back" {
			t.Fatalf("unexpected undo: %+v", undone)
		}
		requireSameTree(t, dossier.Root, before)
		if identifier, stored, found := fileRow(t, dossier, plan); !found || identifier != planID || stored != plan {
			t.Fatalf("the file row did not come back: %d at %q", identifier, stored)
		}
		if operationState(t, dossier, result.OperationID) != journal.StateUndone {
			t.Fatalf("the move is recorded as %q", operationState(t, dossier, result.OperationID))
		}
		// An undone move is not undone twice.
		_, err = built.service.Undo(built.change(), result.OperationID)
		requireKind(t, err, failures.KindConflict)
		requireSameTree(t, dossier.Root, before)
	})

	t.Run("rename keeps anchors and labels", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		before := treeOf(t, dossier.Root)
		preview, result := built.move(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Alpha", NewName: "Road map.md"}, all)
		const renamed = "projects/Alpha/Road map.md"
		if !preview.Rename || result.Path != renamed || result.Message != "Renamed Plan.md to Road map.md" || result.LinksUpdated != 5 {
			t.Fatalf("unexpected rename: %+v %+v", preview, result)
		}
		wanted := map[string]string{
			// The links of the renamed note itself still point where they did.
			renamed: planContent,
			budget:  "# Budget\n\nBack to [[Road map#Goals|the plan]] or [plan](Road%20map.md).\n",
			overview: "---\nrelated: \"[[Plan]]\"\n---\n# Overview\n\nRead [the plan](../Alpha/Road%20map.md#goals \"Goals\"), [[Road map|the plan]] and [[projects/Alpha/Road map#Goals|from the root]].\n\n" +
				"Outside: [site](https://example.com/Plan.md) and `[code](../Alpha/Plan.md)`.\n\n```\n[not a link](../Alpha/Plan.md)\n```\n",
		}
		for path, content := range wanted {
			if dossier.Read(path) != content {
				t.Fatalf("unexpected content of %s:\n%s", path, dossier.Read(path))
			}
		}
		built.undo(t, result.OperationID)
		requireSameTree(t, dossier.Root, before)
	})

	t.Run("links are left alone when the update is declined", func(t *testing.T) {
		built := setup(t)
		_, result := built.move(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"}, MoveOptions{})
		if result.LinksUpdated != 0 {
			t.Fatalf("links were updated without the choice: %+v", result)
		}
		for path, content := range map[string]string{"projects/Beta/Archive/Plan.md": planContent, budget: budgetContent, overview: overviewContent} {
			if built.dossier.Read(path) != content {
				t.Fatalf("%s was rewritten:\n%s", path, built.dossier.Read(path))
			}
		}
	})

	t.Run("a note changed since it was indexed is reported, not rewritten", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		const edited = overviewContent + "\nAdded after the last scan, with [the plan](../Alpha/Plan.md).\n"
		dossier.Write(overview, edited)

		preview := built.plan(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"})
		counts := linkUpdatesOf(preview)
		if _, planned := counts[overview]; planned || !sameStrings(preview.Unresolved, []string{overview}) || preview.LinkCount != 3 {
			t.Fatalf("the changed note must be reported as unresolved: %+v (unresolved %v)", preview.LinkUpdates, preview.Unresolved)
		}
		result, err := built.service.CommitMove(built.change(), preview.ID, all)
		if err != nil {
			t.Fatalf("committing the move: %v", err)
		}
		if dossier.Read(overview) != edited || !sameStrings(result.Unresolved, []string{overview}) || result.LinksUpdated != 3 {
			t.Fatalf("the changed note must be left as it is and reported: %+v", result)
		}
	})

	t.Run("a note changed between the preview and the move is left alone", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		preview := built.plan(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"})
		if linkUpdatesOf(preview)[budget] != 1 {
			t.Fatalf("the preview must plan the note: %+v", preview.LinkUpdates)
		}
		const edited = budgetContent + "\nSaved in another editor meanwhile.\n"
		dossier.Write(budget, edited)
		result, err := built.service.CommitMove(built.change(), preview.ID, all)
		if err != nil {
			t.Fatalf("committing the move: %v", err)
		}
		if dossier.Read(budget) != edited || !containsString(result.Unresolved, budget) || result.LinksUpdated != 4 {
			t.Fatalf("the note saved meanwhile must be left as it is and reported: %+v", result)
		}
	})

	t.Run("an ambiguous name is reported, not guessed", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Write("projects/Alpha/Notes.md", "# Notes of Alpha\n")
		dossier.Write("projects/Beta/Notes.md", "# Notes of Beta\n")
		const index = "projects/Gamma/Index.md"
		dossier.Write(index, "# Index\n\n[alpha](../Alpha/Notes.md), [[Notes]] and [[Missing note]]\n")
		dossier.Mkdir("projects/Alpha/Old")
		reindex(t, dossier)

		preview, result := built.move(t, MoveRequest{SourcePath: "projects/Alpha/Notes.md", DestinationFolder: "projects/Alpha/Old"}, all)
		if linkUpdatesOf(preview)[index] != 1 || !sameStrings(preview.Unresolved, []string{index}) {
			t.Fatalf("the path link is planned and the bare name reported: %+v (unresolved %v)", preview.LinkUpdates, preview.Unresolved)
		}
		if dossier.Read(index) != "# Index\n\n[alpha](../Alpha/Old/Notes.md), [[Notes]] and [[Missing note]]\n" {
			t.Fatalf("unexpected content:\n%s", dossier.Read(index))
		}
		if result.LinksUpdated != 1 || !sameStrings(result.Unresolved, []string{index}) {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("folder move and undo", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		const (
			first        = "projects/Alpha/Pack/A.md"
			firstContent = "# A\n\n[b](B.md), [[B]], [budget](../Budget.md) and [deep](Deep/C.md)\n"
			owner        = "projects/Alpha/Budget.md"
			ownerContent = "# Budget\n\n[a](Pack/A.md), the [pack](Pack) and [c](Pack/Deep/C.md#top)\n"
		)
		dossier.Write(first, firstContent)
		dossier.Write("projects/Alpha/Pack/B.md", "# B\n")
		dossier.Write("projects/Alpha/Pack/Deep/C.md", "# C\n\n[up](../A.md) and [out](../../Budget.md)\n")
		dossier.Write("projects/Alpha/Pack/_.md", "---\nnotebook_schema: 1\n---\n")
		dossier.Write(owner, ownerContent)
		dossier.Mkdir("projects/Beta")
		reindex(t, dossier)
		before := treeOf(t, dossier.Root)
		deepID := mustFileID(t, dossier, "projects/Alpha/Pack/Deep/C.md")

		preview, result := built.move(t, MoveRequest{SourcePath: "projects/Alpha/Pack", DestinationFolder: "projects/Beta"}, all)
		if !preview.Folder || result.Path != "projects/Beta/Pack" || result.LinksUpdated != 5 || len(result.Unresolved) != 0 {
			t.Fatalf("unexpected folder move: %+v %+v", preview, result)
		}
		wanted := map[string]string{
			// Links inside the moved folder still hold; links out of it and
			// into it are rewritten.
			"projects/Beta/Pack/A.md":      "# A\n\n[b](B.md), [[B]], [budget](../../Alpha/Budget.md) and [deep](Deep/C.md)\n",
			"projects/Beta/Pack/Deep/C.md": "# C\n\n[up](../A.md) and [out](../../../Alpha/Budget.md)\n",
			owner:                          "# Budget\n\n[a](../Beta/Pack/A.md), the [pack](../Beta/Pack) and [c](../Beta/Pack/Deep/C.md#top)\n",
			// Managed metadata travels with its folder.
			"projects/Beta/Pack/_.md": "---\nnotebook_schema: 1\n---\n",
		}
		for path, content := range wanted {
			if dossier.Read(path) != content {
				t.Fatalf("unexpected content of %s:\n%s", path, dossier.Read(path))
			}
		}
		if dossier.Exists("projects/Alpha/Pack") {
			t.Fatalf("the folder is still at its old place")
		}
		if identifier, stored, found := fileRow(t, dossier, "projects/Beta/Pack/Deep/C.md"); !found || identifier != deepID || stored != "projects/Beta/Pack/Deep/C.md" {
			t.Fatalf("the rows under the folder did not follow: %d at %q", identifier, stored)
		}
		requireStrings(t, "the membership changes", built.projects.afterMoves, "projects/Beta/Pack")

		built.undo(t, result.OperationID)
		requireSameTree(t, dossier.Root, before)
		requireStrings(t, "the membership changes", built.projects.afterMoves, "projects/Beta/Pack", "projects/Alpha/Pack")
		if identifier, _, found := fileRow(t, dossier, "projects/Alpha/Pack/Deep/C.md"); !found || identifier != deepID {
			t.Fatalf("the rows under the folder did not come back")
		}
	})

	t.Run("undo is refused when it would overwrite or lose an edit", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		const moved = "projects/Beta/Archive/Plan.md"
		_, result := built.move(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"}, all)

		// Something else took the original place.
		dossier.Write(plan, "# Another plan\n")
		after := treeOf(t, dossier.Root)
		_, err := built.service.Undo(built.change(), result.OperationID)
		requireKind(t, err, failures.KindNameTaken)
		requireSameTree(t, dossier.Root, after)
		if err := os.Remove(dossier.Path(plan)); err != nil {
			t.Fatalf("freeing the original place: %v", err)
		}

		// The moved file was edited since.
		movedContent := dossier.Read(moved)
		dossier.Write(moved, movedContent+"\nEdited after the move.\n")
		after = treeOf(t, dossier.Root)
		_, err = built.service.Undo(built.change(), result.OperationID)
		requireKind(t, err, failures.KindSourceChanged)
		requireSameTree(t, dossier.Root, after)

		// Back to what the move left: a note changed since keeps its text
		// and is named, the rest is restored.
		dossier.Write(moved, movedContent)
		const edited = "# Budget\n\nRewritten after the move, with [plan](../Beta/Archive/Plan.md).\n"
		dossier.Write(budget, edited)
		undone := built.undo(t, result.OperationID)
		if !sameStrings(undone.Skipped, []string{budget}) {
			t.Fatalf("the note changed since must be named: %+v", undone)
		}
		if dossier.Read(plan) != planContent || dossier.Read(overview) != overviewContent || dossier.Read(budget) != edited || dossier.Exists(moved) {
			t.Fatalf("the undo did not restore what it safely could")
		}

		// The moved file is gone.
		_, second := built.move(t, MoveRequest{SourcePath: plan, DestinationFolder: "projects/Beta/Archive"}, MoveOptions{})
		if err := os.Remove(dossier.Path(moved)); err != nil {
			t.Fatalf("removing the moved file: %v", err)
		}
		_, err = built.service.Undo(built.change(), second.OperationID)
		requireKind(t, err, failures.KindNotFound)
		_, err = built.service.Undo(built.change(), "no-such-operation")
		requireKind(t, err, failures.KindNotFound)
	})
}

func TestMovePDFOffersItsNote(t *testing.T) {
	const (
		document     = "projects/Alpha/Scope.pdf"
		note         = "projects/Alpha/Scope.md"
		homepage     = "projects/Alpha/index.md"
		documentData = "%PDF-1.4 scope"
		noteContent  = "# Scope\n\n[Original](Scope.pdf)\n"
		homeContent  = "# Alpha\n\nThe [scope](Scope.pdf) and its [notes](Scope.md).\n"
	)
	setup := func(t *testing.T) *harness {
		built := open(t)
		built.dossier.Write(document, documentData)
		built.dossier.Write(note, noteContent)
		built.dossier.Write(homepage, homeContent)
		built.dossier.Write("projects/Alpha/Lone.pdf", "%PDF-1.4 lone")
		built.dossier.Write("projects/Alpha/Sheet.csv", "a,b\n")
		built.dossier.Mkdir("projects/Beta")
		reindex(t, built.dossier)
		return built
	}

	t.Run("an edited partner prevents the entire undo", func(t *testing.T) {
		built := setup(t)
		_, result := built.move(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Beta"}, MoveOptions{MovePartner: true, UpdateLinks: true})
		built.dossier.Write(result.PartnerPath, "Independent edits")
		before := treeOf(t, built.dossier.Root)
		_, err := built.service.Undo(built.change(), result.OperationID)
		requireKind(t, err, failures.KindSourceChanged)
		requireSameTree(t, built.dossier.Root, before)
	})
	t.Run("both move by default and come back together", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		before := treeOf(t, dossier.Root)
		documentID, noteID := mustFileID(t, dossier, document), mustFileID(t, dossier, note)

		preview := built.plan(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Beta"})
		if preview.Partner == nil || *preview.Partner != (PartnerMove{SourcePath: note, DestinationPath: "projects/Beta/Scope.md"}) {
			t.Fatalf("the preview must list the note with both paths: %+v", preview.Partner)
		}
		result, err := built.service.CommitMove(built.change(), preview.ID, MoveOptions{UpdateLinks: true, MovePartner: true})
		if err != nil {
			t.Fatalf("moving the pair: %v", err)
		}
		if result.Path != "projects/Beta/Scope.pdf" || result.PartnerPath != "projects/Beta/Scope.md" || result.LinksUpdated != 2 {
			t.Fatalf("unexpected result: %+v", result)
		}
		if dossier.Read("projects/Beta/Scope.pdf") != documentData || dossier.Read("projects/Beta/Scope.md") != noteContent {
			t.Fatalf("the pair did not arrive as it was")
		}
		if dossier.Exists(document) || dossier.Exists(note) {
			t.Fatalf("half of the pair stayed behind")
		}
		if dossier.Read(homepage) != "# Alpha\n\nThe [scope](../Beta/Scope.pdf) and its [notes](../Beta/Scope.md).\n" {
			t.Fatalf("the links to the pair were not updated:\n%s", dossier.Read(homepage))
		}
		for path, wanted := range map[string]int64{"projects/Beta/Scope.pdf": documentID, "projects/Beta/Scope.md": noteID} {
			if identifier, stored, found := fileRow(t, dossier, path); !found || identifier != wanted || stored != path {
				t.Fatalf("the row of %s did not follow: %d at %q", path, identifier, stored)
			}
		}

		built.undo(t, result.OperationID)
		requireSameTree(t, dossier.Root, before)
		if mustFileID(t, dossier, document) != documentID || mustFileID(t, dossier, note) != noteID {
			t.Fatalf("the rows of the pair did not come back")
		}
	})

	t.Run("the note offers its PDF", func(t *testing.T) {
		built := setup(t)
		preview, result := built.move(t, MoveRequest{SourcePath: note, DestinationFolder: "projects/Beta"}, MoveOptions{UpdateLinks: true, MovePartner: true})
		if preview.Partner == nil || preview.Partner.SourcePath != document || preview.Partner.DestinationPath != "projects/Beta/Scope.pdf" {
			t.Fatalf("the preview must list the PDF: %+v", preview.Partner)
		}
		if result.PartnerPath != "projects/Beta/Scope.pdf" || !built.dossier.Exists("projects/Beta/Scope.pdf") || !built.dossier.Exists("projects/Beta/Scope.md") {
			t.Fatalf("the pair did not move together: %+v", result)
		}
	})

	t.Run("the PDF can move alone", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		_, result := built.move(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Beta"}, MoveOptions{UpdateLinks: true})
		if result.PartnerPath != "" || !dossier.Exists(note) || dossier.Exists("projects/Beta/Scope.md") {
			t.Fatalf("the note moved without the choice: %+v", result)
		}
		// The note stays and keeps pointing at its PDF.
		if dossier.Read(note) != "# Scope\n\n[Original](../Beta/Scope.pdf)\n" {
			t.Fatalf("the note lost its PDF:\n%s", dossier.Read(note))
		}
		if dossier.Read(homepage) != "# Alpha\n\nThe [scope](../Beta/Scope.pdf) and its [notes](Scope.md).\n" {
			t.Fatalf("unexpected links:\n%s", dossier.Read(homepage))
		}
	})

	t.Run("a partial pair collision is refused until resolved", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		dossier.Write("projects/Beta/scope.MD", "# Another scope\n")
		before := treeOf(t, dossier.Root)
		preview := built.plan(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Beta"})
		if preview.Blocked != "" || preview.Partner == nil || !preview.Partner.Collision {
			t.Fatalf("the preview must show the collision of the note: %+v", preview)
		}
		_, err := built.service.CommitMove(built.change(), preview.ID, MoveOptions{UpdateLinks: true, MovePartner: true})
		requireKind(t, err, failures.KindConflict)
		requireSameTree(t, dossier.Root, before)

		// Resolved by leaving the note behind.
		_, result := built.move(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Beta"}, MoveOptions{})
		if result.PartnerPath != "" || !dossier.Exists(note) || dossier.Read("projects/Beta/scope.MD") != "# Another scope\n" {
			t.Fatalf("the existing note was touched: %+v", result)
		}
	})

	t.Run("renaming the PDF renames its note", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		preview, result := built.move(t, MoveRequest{SourcePath: document, DestinationFolder: "projects/Alpha", NewName: "Scope v2.1.pdf"},
			MoveOptions{UpdateLinks: true, MovePartner: true})
		if preview.Partner == nil || preview.Partner.DestinationPath != "projects/Alpha/Scope v2.1.md" || result.PartnerPath != "projects/Alpha/Scope v2.1.md" {
			t.Fatalf("the note must follow the full stem: %+v %+v", preview.Partner, result)
		}
		if dossier.Read("projects/Alpha/Scope v2.1.md") != "# Scope\n\n[Original](Scope%20v2.1.pdf)\n" {
			t.Fatalf("the note lost its PDF:\n%s", dossier.Read("projects/Alpha/Scope v2.1.md"))
		}
		if dossier.Read(homepage) != "# Alpha\n\nThe [scope](Scope%20v2.1.pdf) and its [notes](Scope%20v2.1.md).\n" {
			t.Fatalf("unexpected links:\n%s", dossier.Read(homepage))
		}
	})

	t.Run("only a sibling with the same stem is a partner", func(t *testing.T) {
		built := setup(t)
		for _, source := range []string{"projects/Alpha/Lone.pdf", "projects/Alpha/Sheet.csv", homepage} {
			if preview := built.plan(t, MoveRequest{SourcePath: source, DestinationFolder: "projects/Beta"}); preview.Partner != nil || preview.Blocked != "" {
				t.Fatalf("%s has no partner, got %+v", source, preview)
			}
		}
		// The stem is compared whatever the case of the names.
		built.dossier.Write("projects/Alpha/LONE.MD", "# Lone\n")
		preview := built.plan(t, MoveRequest{SourcePath: "projects/Alpha/Lone.pdf", DestinationFolder: "projects/Beta"})
		if preview.Partner == nil || preview.Partner.SourcePath != "projects/Alpha/LONE.MD" {
			t.Fatalf("the note in another case must be offered: %+v", preview.Partner)
		}
	})
}

func TestCaseOnlyRenameGoesThroughTemporaryName(t *testing.T) {
	const (
		folder      = "projects/Alpha"
		noteContent = "# Notes\n"
		linkContent = "# Index\n\n[[notes]] and [the notes](notes.md)\n"
	)
	setup := func(t *testing.T) *harness {
		built := open(t)
		built.dossier.Write(folder+"/notes.md", noteContent)
		built.dossier.Write(folder+"/Index.md", linkContent)
		built.dossier.Write(folder+"/meetings/2027/agenda.md", "# Agenda\n")
		reindex(t, built.dossier)
		return built
	}
	renameFile := func(t *testing.T, built *harness) {
		t.Helper()
		dossier := built.dossier
		noteID := mustFileID(t, dossier, folder+"/notes.md")
		preview, result := built.move(t, MoveRequest{SourcePath: folder + "/notes.md", DestinationFolder: folder, NewName: "Notes.md"},
			MoveOptions{UpdateLinks: true})
		if !preview.Rename || preview.DestinationPath != folder+"/Notes.md" || result.Path != folder+"/Notes.md" || result.Message != "Renamed notes.md to Notes.md" {
			t.Fatalf("unexpected rename: %+v %+v", preview, result)
		}
		// The volume spells the new name, the content is the same and no
		// temporary name is left.
		requireStrings(t, "the folder", entryNames(t, dossier, folder), "Index.md", "Notes.md", "meetings")
		if dossier.Read(folder+"/Notes.md") != noteContent {
			t.Fatalf("the renamed note changed")
		}
		if identifier, stored, found := fileRow(t, dossier, folder+"/Notes.md"); !found || identifier != noteID || stored != folder+"/Notes.md" {
			t.Fatalf("the file row does not spell the new name: %d at %q", identifier, stored)
		}
		if dossier.Read(folder+"/Index.md") != "# Index\n\n[[Notes]] and [the notes](Notes.md)\n" {
			t.Fatalf("the links do not spell the new name:\n%s", dossier.Read(folder+"/Index.md"))
		}

		built.undo(t, result.OperationID)
		requireStrings(t, "the folder after the undo", entryNames(t, dossier, folder), "Index.md", "meetings", "notes.md")
		if dossier.Read(folder+"/notes.md") != noteContent || dossier.Read(folder+"/Index.md") != linkContent {
			t.Fatalf("the undo did not restore the note and its links")
		}
		if _, stored, _ := fileRow(t, dossier, folder+"/notes.md"); stored != folder+"/notes.md" {
			t.Fatalf("the file row spells %q after the undo", stored)
		}
	}

	t.Run("file", func(t *testing.T) {
		renameFile(t, setup(t))
	})

	// Names that differ only by case always collide in the dossier, on
	// every volume: the rename must not be stopped by the item itself.
	t.Run("file, with the path keys of a case-sensitive volume", func(t *testing.T) {
		built := setup(t)
		built.dossier.Session.CaseSensitive = true
		built.dossier.Session.Reload()
		reindex(t, built.dossier)
		renameFile(t, built)
	})

	t.Run("folder", func(t *testing.T) {
		built := setup(t)
		dossier := built.dossier
		agendaID := mustFileID(t, dossier, folder+"/meetings/2027/agenda.md")
		preview, result := built.move(t, MoveRequest{SourcePath: folder + "/meetings", DestinationFolder: folder, NewName: "Meetings"}, MoveOptions{})
		if !preview.Rename || !preview.Folder || result.Path != folder+"/Meetings" {
			t.Fatalf("unexpected rename: %+v %+v", preview, result)
		}
		requireStrings(t, "the folder", entryNames(t, dossier, folder), "Index.md", "Meetings", "notes.md")
		if dossier.Read(folder+"/Meetings/2027/agenda.md") != "# Agenda\n" {
			t.Fatalf("the renamed folder lost its content")
		}
		if identifier, stored, found := fileRow(t, dossier, folder+"/Meetings/2027/agenda.md"); !found || identifier != agendaID || stored != folder+"/Meetings/2027/agenda.md" {
			t.Fatalf("the rows under the folder do not spell the new name: %d at %q", identifier, stored)
		}
		if spelled := textColumn(t, dossier, `SELECT path FROM folders WHERE path_key = ?`, dossier.Session.Key(folder+"/Meetings")); !sameStrings(spelled, []string{folder + "/Meetings"}) {
			t.Fatalf("the folder row spells %q", spelled)
		}
		requireStrings(t, "the membership changes", built.projects.afterMoves, folder+"/Meetings")

		built.undo(t, result.OperationID)
		requireStrings(t, "the folder after the undo", entryNames(t, dossier, folder), "Index.md", "meetings", "notes.md")
	})

	t.Run("a name that differs by more than case still collides", func(t *testing.T) {
		built := setup(t)
		plan := built.plan(t, MoveRequest{SourcePath: folder + "/notes.md", DestinationFolder: folder, NewName: "INDEX.md"})
		if plan.Blocked == "" || !strings.Contains(plan.Blocked, folder+"/Index.md") {
			t.Fatalf("renaming onto another note must be blocked: %+v", plan)
		}
	})

	t.Run("the same name is not a rename", func(t *testing.T) {
		built := setup(t)
		plan := built.plan(t, MoveRequest{SourcePath: folder + "/notes.md", DestinationFolder: folder, NewName: "notes.md"})
		if plan.Blocked == "" {
			t.Fatalf("a rename to the same name must be refused as a no-op: %+v", plan)
		}
	})
}

func TestImportCopiesAndKeepsBoth(t *testing.T) {
	// dropped builds what is dragged in from the Finder, outside the dossier.
	dropped := func(t *testing.T) string {
		t.Helper()
		outside := t.TempDir()
		files := map[string]string{
			"Scope.pdf":                 "%PDF-1.4 dropped",
			"site.tar.gz":               "archive bytes",
			"Pack/Readme.md":            "# Readme\n",
			"Pack/Deep/data.csv":        "a,b\n1,2\n",
			"Pack/.DS_Store":            "finder data",
			"Pack/.git/config":          "[core]",
			"Pack/node_modules/x/x.js":  "module.exports = {}",
			"Pack/_.md":                 "---\nnotebook_schema: 1\nproject: \"From elsewhere\"\npersonal: false\n---\n",
			"Pack/Deep/credentials.pem": "-----BEGIN PRIVATE KEY-----",
		}
		for relative, content := range files {
			absolute := outside + "/" + relative
			if err := os.MkdirAll(absolute[:strings.LastIndex(absolute, "/")], 0o755); err != nil {
				t.Fatalf("creating the folder of %s: %v", relative, err)
			}
			if err := os.WriteFile(absolute, []byte(content), 0o644); err != nil {
				t.Fatalf("writing %s: %v", relative, err)
			}
		}
		return outside
	}
	const target = "projects/Alpha"

	t.Run("copies and leaves the originals", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Mkdir(target)
		outside := dropped(t)
		originals := treeOf(t, outside)

		plan, err := built.service.PlanImport([]string{outside + "/Scope.pdf", outside + "/Pack/"}, target)
		if err != nil {
			t.Fatalf("previewing the copy: %v", err)
		}
		if !plan.Valid || plan.TargetFolder != target || len(plan.Items) != 2 || plan.Collisions != 0 || plan.Message != "" {
			t.Fatalf("unexpected preview: %+v", plan)
		}
		if first := plan.Items[0]; first.Name != "Scope.pdf" || first.Folder || first.Files != 1 || first.Bytes != int64(len("%PDF-1.4 dropped")) || first.Collision || first.Refused != "" {
			t.Fatalf("unexpected file item: %+v", first)
		}
		if second := plan.Items[1]; second.Name != "Pack" || !second.Folder || second.Files == 0 || second.Refused != "" {
			t.Fatalf("unexpected folder item: %+v", second)
		}
		if plan.TotalFiles != plan.Items[0].Files+plan.Items[1].Files || plan.TotalBytes != plan.Items[0].Bytes+plan.Items[1].Bytes {
			t.Fatalf("the totals do not add up: %+v", plan)
		}
		// A preview copies nothing.
		requireStrings(t, "the target before the copy", entryNames(t, dossier, target))

		result, err := built.service.CommitImport(built.change(), plan.ID, CollisionSkip)
		if err != nil {
			t.Fatalf("copying: %v", err)
		}
		requireStrings(t, "the copied items", result.Copied, target+"/Scope.pdf", target+"/Pack")
		if len(result.Skipped) != 0 || result.Message != "Copied 2 items" {
			t.Fatalf("unexpected result: %+v", result)
		}
		// What the dossier hides, and what it manages itself, is left out.
		copied := treeOf(t, dossier.Path(target))
		wanted := map[string]string{
			"Scope.pdf": "%PDF-1.4 dropped", "Pack": folderEntry, "Pack/Readme.md": "# Readme\n",
			"Pack/Deep": folderEntry, "Pack/Deep/data.csv": "a,b\n1,2\n",
		}
		requireSameTree(t, dossier.Path(target), wanted)
		if len(copied) != len(wanted) {
			t.Fatalf("unexpected copy: %v", copied)
		}
		requireSameTree(t, outside, originals)
		requireStrings(t, "the indexed paths", built.index.last(), target+"/Scope.pdf", target+"/Pack")
		if len(dossier.Events.Named(domain.EventTreeChanged)) != 1 {
			t.Fatalf("the target must be refreshed once")
		}

		// A preview is used once.
		_, err = built.service.CommitImport(built.change(), plan.ID, CollisionSkip)
		requireKind(t, err, failures.KindPlanExpired)
		_, err = built.service.CommitImport(built.change(), "no-such-preview", CollisionKeepBoth)
		requireKind(t, err, failures.KindPlanExpired)
	})

	t.Run("collisions are skipped, kept beside or cancelled", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		outside := dropped(t)
		originals := treeOf(t, outside)
		const existing = "typed here before the drop"
		dossier.Write(target+"/scope.PDF", existing)
		dossier.Write(target+"/Pack/Readme.md", "# The readme that was here\n")
		dossier.Write(target+"/site.tar.gz", existing)
		dossier.Write(target+"/site 2.tar.gz", existing)
		sources := []string{outside + "/Scope.pdf", outside + "/Pack", outside + "/site.tar.gz"}
		preview := func() ImportPlan {
			t.Helper()
			plan, err := built.service.PlanImport(sources, target)
			if err != nil || !plan.Valid || plan.Collisions != 3 {
				t.Fatalf("the preview must show three collisions: %+v (%v)", plan, err)
			}
			for _, item := range plan.Items {
				if !item.Collision {
					t.Fatalf("%s must be marked as a collision", item.Name)
				}
			}
			return plan
		}
		before := treeOf(t, dossier.Root)

		cancelled, err := built.service.CommitImport(built.change(), preview().ID, CollisionCancel)
		if err != nil || len(cancelled.Copied) != 0 || cancelled.Message != "Nothing was copied." {
			t.Fatalf("unexpected cancel: %+v (%v)", cancelled, err)
		}
		requireSameTree(t, dossier.Root, before)

		skipped, err := built.service.CommitImport(built.change(), preview().ID, CollisionSkip)
		if err != nil || len(skipped.Copied) != 0 || !sameStrings(skipped.Skipped, []string{"Scope.pdf", "Pack", "site.tar.gz"}) {
			t.Fatalf("unexpected skip: %+v (%v)", skipped, err)
		}
		requireSameTree(t, dossier.Root, before)

		// Keep both: the first free numbered name, before the extension.
		kept, err := built.service.CommitImport(built.change(), preview().ID, CollisionKeepBoth)
		if err != nil {
			t.Fatalf("keeping both: %v", err)
		}
		requireStrings(t, "the copies kept beside", kept.Copied, target+"/Scope 2.pdf", target+"/Pack 2", target+"/site 3.tar.gz")
		if len(kept.Skipped) != 0 || kept.Message != "Copied 3 items" {
			t.Fatalf("unexpected result: %+v", kept)
		}
		again, err := built.service.CommitImport(built.change(), preview().ID, CollisionKeepBoth)
		if err != nil {
			t.Fatalf("keeping both again: %v", err)
		}
		requireStrings(t, "the next free names", again.Copied, target+"/Scope 3.pdf", target+"/Pack 3", target+"/site 4.tar.gz")
		// Nothing that was there is replaced, and the originals are untouched.
		for path, content := range before {
			if content != folderEntry && dossier.Read(path) != content {
				t.Fatalf("%s was replaced", path)
			}
		}
		if dossier.Read(target+"/Scope 2.pdf") != "%PDF-1.4 dropped" || dossier.Read(target+"/Pack 2/Deep/data.csv") != "a,b\n1,2\n" {
			t.Fatalf("the copies kept beside are not complete")
		}
		requireSameTree(t, outside, originals)
	})

	t.Run("links, unreadable children and reserved names are refused as a whole", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Mkdir(target)
		outside := dropped(t)
		if err := os.Symlink(outside+"/Scope.pdf", outside+"/Pack/Deep/shortcut.pdf"); err != nil {
			t.Fatalf("creating a link: %v", err)
		}
		if err := os.Symlink(outside+"/Pack", outside+"/Linked pack"); err != nil {
			t.Fatalf("creating a link: %v", err)
		}
		if err := os.WriteFile(outside+"/_.md", []byte("---\n---\n"), 0o644); err != nil {
			t.Fatalf("writing a file: %v", err)
		}
		refused := map[string][]string{
			"a link inside a folder":  {outside + "/Scope.pdf", outside + "/Pack"},
			"a link":                  {outside + "/Linked pack"},
			"an item that is gone":    {outside + "/Gone.pdf"},
			"a reserved name":         {outside + "/_.md"},
			"nothing":                 {},
			"a folder of this target": {dossier.Path("projects")},
		}
		for label, sources := range refused {
			plan, err := built.service.PlanImport(sources, target)
			if err != nil {
				t.Fatalf("previewing %s: %v", label, err)
			}
			if plan.Valid || plan.Message == "" {
				t.Fatalf("%s must make the preview invalid: %+v", label, plan)
			}
			if len(sources) > 0 && plan.Items[len(plan.Items)-1].Refused == "" {
				t.Fatalf("%s must be refused with a reason: %+v", label, plan.Items)
			}
			_, err = built.service.CommitImport(built.change(), plan.ID, CollisionKeepBoth)
			requireKind(t, err, failures.KindConflict)
			requireStrings(t, "the target after "+label, entryNames(t, dossier, target))
		}

		t.Run("unreadable child", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("the superuser reads everything")
			}
			locked := t.TempDir()
			if err := os.MkdirAll(locked+"/Pack/Private", 0o755); err != nil {
				t.Fatalf("creating a folder: %v", err)
			}
			if err := os.Chmod(locked+"/Pack/Private", 0); err != nil {
				t.Fatalf("locking a folder: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked+"/Pack/Private", 0o755) })
			plan, err := built.service.PlanImport([]string{locked + "/Pack"}, target)
			if err != nil || plan.Valid || plan.Items[0].Refused == "" {
				t.Fatalf("an unreadable child must refuse the folder: %+v (%v)", plan, err)
			}
		})
	})

	t.Run("protected targets and read-only dossiers", func(t *testing.T) {
		built := open(t)
		outside := dropped(t)
		for folder, wanted := range map[string]failures.Kind{
			"inbox": failures.KindTargetProtected, "../elsewhere": failures.KindTargetProtected, "projects/Missing": failures.KindNotFound,
		} {
			_, err := built.service.PlanImport([]string{outside + "/Scope.pdf"}, folder)
			requireKind(t, err, wanted)
		}
		readOnly := open(t, sessiontest.ReadOnly())
		_, err := readOnly.service.PlanImport([]string{outside + "/Scope.pdf"}, "projects")
		requireKind(t, err, failures.KindReadOnly)
		_, err = readOnly.service.CommitImport(readOnly.change(), "any-preview", CollisionSkip)
		requireKind(t, err, failures.KindReadOnly)
	})
}

func TestPlanExpiresWhenDiskChanges(t *testing.T) {
	const (
		source      = "projects/Alpha/Plan.md"
		destination = "projects/Beta"
		content     = "# Plan\n"
	)
	request := MoveRequest{SourcePath: source, DestinationFolder: destination}
	setup := func(t *testing.T) (*harness, MovePlan) {
		built := open(t)
		built.dossier.Write(source, content)
		built.dossier.Mkdir(destination)
		reindex(t, built.dossier)
		plan := built.plan(t, request)
		if plan.Blocked != "" {
			t.Fatalf("the move must be possible: %+v", plan)
		}
		return built, plan
	}
	options := MoveOptions{UpdateLinks: true, MovePartner: true, ConfirmInheritance: true}
	requireNotMoved := func(t *testing.T, built *harness) {
		t.Helper()
		if built.dossier.Read(source) != content {
			t.Fatalf("the note changed or left its folder")
		}
		if len(built.projects.afterMoves) != 0 {
			t.Fatalf("an expired preview changed the project membership")
		}
	}

	expiring := []struct {
		label  string
		change func(t *testing.T, built *harness)
	}{
		{"a file took the destination name", func(t *testing.T, built *harness) {
			built.dossier.Write(destination+"/plan.md", "# Arrived meanwhile\n")
		}},
		{"the destination folder is gone", func(t *testing.T, built *harness) {
			if err := os.Remove(built.dossier.Path(destination)); err != nil {
				t.Fatalf("removing the destination: %v", err)
			}
		}},
		{"the destination became read-only", func(t *testing.T, built *harness) {
			lockFolder(t, built.dossier.Path(destination))
		}},
		{"the destination became a link", func(t *testing.T, built *harness) {
			if err := os.Remove(built.dossier.Path(destination)); err != nil {
				t.Fatalf("removing the destination: %v", err)
			}
			if err := os.Symlink(built.dossier.Path("projects/Alpha"), built.dossier.Path(destination)); err != nil {
				t.Fatalf("creating a link: %v", err)
			}
		}},
		{"the source became a folder", func(t *testing.T, built *harness) {
			if err := os.Remove(built.dossier.Path(source)); err != nil {
				t.Fatalf("removing the source: %v", err)
			}
			built.dossier.Write(source+"/inside.md", content)
		}},
		{"a PDF appeared beside the note", func(t *testing.T, built *harness) {
			built.dossier.Write("projects/Alpha/Plan.pdf", "%PDF-1.4")
		}},
		{"the destination joined a project", func(t *testing.T, built *harness) {
			built.projects.roots[destination] = domain.Project{ID: "beta", DisplayName: "Beta"}
		}},
		{"the project of the destination was renamed", func(t *testing.T, built *harness) {
			built.projects.impact = func(string, bool, string, string) (domain.MoveImpact, error) {
				return domain.MoveImpact{TargetProject: &domain.Project{ID: "beta", DisplayName: "Renamed meanwhile"}}, nil
			}
		}},
		{"the move now replaces inherited fields", func(t *testing.T, built *harness) {
			built.projects.impact = func(string, bool, string, string) (domain.MoveImpact, error) {
				return domain.MoveImpact{ReplacesInherited: true, Folders: 1}, nil
			}
		}},
		{"the move is now refused by the project", func(t *testing.T, built *harness) {
			built.projects.impact = func(string, bool, string, string) (domain.MoveImpact, error) {
				return domain.MoveImpact{Blocked: "Projects cannot be nested."}, nil
			}
		}},
		{"another dossier was opened and this one opened again", func(t *testing.T, built *harness) {
			built.dossier.Holder.Swap(built.dossier.Session)
		}},
		{"the preview is older than its lifetime", func(t *testing.T, built *harness) {
			built.service.plansMutex.Lock()
			defer built.service.plansMutex.Unlock()
			for _, stored := range built.service.plans {
				stored.created = time.Now().Add(-planLifetime - time.Second)
			}
		}},
	}
	for _, scenario := range expiring {
		t.Run(scenario.label, func(t *testing.T) {
			built, plan := setup(t)
			scenario.change(t, built)
			_, err := built.service.CommitMove(built.change(), plan.ID, options)
			requireKind(t, err, failures.KindPlanExpired)
			if scenario.label != "the source became a folder" {
				requireNotMoved(t, built)
			}
			if built.dossier.Exists(destination + "/Plan.md/inside.md") {
				t.Fatalf("something was moved with an expired preview")
			}
		})
	}

	t.Run("the source is gone", func(t *testing.T) {
		built, plan := setup(t)
		if err := os.Remove(built.dossier.Path(source)); err != nil {
			t.Fatalf("removing the source: %v", err)
		}
		_, err := built.service.CommitMove(built.change(), plan.ID, options)
		requireKind(t, err, failures.KindNotFound)
		requireStrings(t, "the destination", entryNames(t, built.dossier, destination))
	})

	t.Run("a preview is used once", func(t *testing.T) {
		built, plan := setup(t)
		if _, err := built.service.CommitMove(built.change(), plan.ID, options); err != nil {
			t.Fatalf("committing the move: %v", err)
		}
		_, err := built.service.CommitMove(built.change(), plan.ID, options)
		requireKind(t, err, failures.KindPlanExpired)
		_, err = built.service.CommitMove(built.change(), "no-such-preview", options)
		requireKind(t, err, failures.KindPlanExpired)
		if built.dossier.Read(destination+"/Plan.md") != content {
			t.Fatalf("the moved note changed")
		}
	})

	t.Run("a repeated request moves once", func(t *testing.T) {
		built, plan := setup(t)
		repeated := built.change()
		repeated.IdempotencyKey = "move-plan"
		first, err := built.service.CommitMove(repeated, plan.ID, options)
		if err != nil {
			t.Fatalf("committing the move: %v", err)
		}
		second, err := built.service.CommitMove(repeated, plan.ID, options)
		if err != nil || second.OperationID != first.OperationID {
			t.Fatalf("the repeated request did not return the first result: %+v (%v)", second, err)
		}
	})

	t.Run("an unchanged dossier keeps the preview valid", func(t *testing.T) {
		built, plan := setup(t)
		// Unrelated changes do not expire it.
		built.dossier.Write("projects/Alpha/Other.md", "# Other\n")
		built.dossier.Write(destination+"/Elsewhere.md", "# Elsewhere\n")
		result, err := built.service.CommitMove(built.change(), plan.ID, options)
		if err != nil || result.Path != destination+"/Plan.md" || built.dossier.Read(destination+"/Plan.md") != content {
			t.Fatalf("the preview must still be valid: %+v (%v)", result, err)
		}
	})
}

func TestRecoverFinishesAnInterruptedMove(t *testing.T) {
	const (
		source      = "projects/Alpha/Plan.md"
		destination = "projects/Beta/Plan.md"
	)
	// interrupted records a move the way commit does, before anything else.
	interrupted := func(t *testing.T, built *harness, payload movePayload) string {
		t.Helper()
		operationID, err := operationsOf(built.dossier).Begin(operationMove, built.dossier.Session.WorkspaceID, "Move Plan.md", payload,
			[]journal.Step{{Action: stepMove, Source: payload.Source, Destination: payload.Destination}})
		if err != nil {
			t.Fatalf("recording the move: %v", err)
		}
		return operationID
	}

	t.Run("renamed on disk, catalog not committed", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Write(source, "# Plan\n")
		dossier.Write("projects/Alpha/Plan.pdf", "%PDF-1.4")
		dossier.Mkdir("projects/Beta")
		reindex(t, dossier)
		noteID, documentID := mustFileID(t, dossier, source), mustFileID(t, dossier, "projects/Alpha/Plan.pdf")
		operationID := interrupted(t, built, movePayload{Source: source, Destination: destination,
			PartnerSource: "projects/Alpha/Plan.pdf", PartnerDestination: "projects/Beta/Plan.pdf"})
		for from, to := range map[string]string{source: destination, "projects/Alpha/Plan.pdf": "projects/Beta/Plan.pdf"} {
			if err := os.Rename(dossier.Path(from), dossier.Path(to)); err != nil {
				t.Fatalf("renaming %s: %v", from, err)
			}
		}

		built.service.Recover(dossier.Session)

		if operationState(t, dossier, operationID) != journal.StateComplete {
			t.Fatalf("the move is recorded as %q", operationState(t, dossier, operationID))
		}
		for path, wanted := range map[string]int64{destination: noteID, "projects/Beta/Plan.pdf": documentID} {
			if identifier, stored, found := fileRow(t, dossier, path); !found || identifier != wanted || stored != path {
				t.Fatalf("the row of %s did not follow: %d at %q", path, identifier, stored)
			}
		}
		if dossier.Read(destination) != "# Plan\n" || dossier.Exists(source) {
			t.Fatalf("recovery moved the file again")
		}
		// Recovering again does nothing.
		calls := len(built.index.changed)
		built.service.Recover(dossier.Session)
		if len(built.index.changed) != calls {
			t.Fatalf("a finished move was recovered twice")
		}
	})

	t.Run("folder renamed on disk", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Write("projects/Alpha/Pack/A.md", "# A\n")
		dossier.Mkdir("projects/Beta")
		reindex(t, dossier)
		noteID := mustFileID(t, dossier, "projects/Alpha/Pack/A.md")
		operationID := interrupted(t, built, movePayload{Folder: true, Source: "projects/Alpha/Pack", Destination: "projects/Beta/Pack"})
		if err := os.Rename(dossier.Path("projects/Alpha/Pack"), dossier.Path("projects/Beta/Pack")); err != nil {
			t.Fatalf("renaming the folder: %v", err)
		}

		built.service.Recover(dossier.Session)

		if operationState(t, dossier, operationID) != journal.StateComplete || mustFileID(t, dossier, "projects/Beta/Pack/A.md") != noteID {
			t.Fatalf("the rows under the folder did not follow the interrupted move")
		}
		requireStrings(t, "the membership changes", built.projects.afterMoves, "projects/Beta/Pack")
	})

	t.Run("never renamed", func(t *testing.T) {
		built := open(t)
		dossier := built.dossier
		dossier.Write(source, "# Plan\n")
		dossier.Mkdir("projects/Beta")
		reindex(t, dossier)
		operationID := interrupted(t, built, movePayload{Source: source, Destination: destination})

		built.service.Recover(dossier.Session)

		if operationState(t, dossier, operationID) != journal.StateFailed {
			t.Fatalf("the move is recorded as %q", operationState(t, dossier, operationID))
		}
		if _, stored, found := fileRow(t, dossier, source); !found || stored != source || dossier.Read(source) != "# Plan\n" {
			t.Fatalf("recovery changed a file that never moved")
		}
		// A move that failed is not offered for undo.
		_, err := built.service.Undo(built.change(), operationID)
		requireKind(t, err, failures.KindConflict)
	})

	t.Run("read-only dossier is left alone", func(t *testing.T) {
		built := open(t, sessiontest.ReadOnly())
		operationID := interrupted(t, built, movePayload{Source: source, Destination: destination})
		built.service.Recover(built.dossier.Session)
		if operationState(t, built.dossier, operationID) != journal.StatePending {
			t.Fatalf("a read-only session recovered a move")
		}
	})
}

func TestOpeningFilesGoesThroughTheSystemCommand(t *testing.T) {
	built := open(t)
	dossier, service := built.dossier, built.service
	absolute := dossier.Write("projects/Alpha/Plan with spaces.md", "# Plan\n")
	dossier.Write("projects/Alpha/_.md", "---\n---\n")
	dossier.Write("inbox/unknown/Dropped.md", "# Dropped\n")

	if err := service.Reveal("projects/Alpha/Plan with spaces.md"); err != nil {
		t.Fatalf("revealing the note: %v", err)
	}
	if err := service.OpenExternally("projects/Alpha/Plan with spaces.md"); err != nil {
		t.Fatalf("opening the note: %v", err)
	}
	if service.Editor() != EditorSystem {
		t.Fatalf("the default editor must be the system one, got %q", service.Editor())
	}
	if err := service.EditExternally("projects/Alpha/Plan with spaces.md"); err != nil {
		t.Fatalf("editing the note: %v", err)
	}
	if len(built.opened) != 3 || !sameStrings(built.opened[0], []string{"-R", absolute}) || !sameStrings(built.opened[1], []string{absolute}) ||
		!sameStrings(built.opened[2], []string{absolute}) {
		t.Fatalf("unexpected open commands: %q", built.opened)
	}

	// The editor is chosen per device and takes effect at once.
	requireKind(t, service.SetEditor("vim"), failures.KindInvalidInput)
	if err := service.SetEditor(EditorObsidian); err != nil || service.Editor() != EditorObsidian {
		t.Fatalf("choosing Obsidian: %v", err)
	}
	if len(dossier.Events.Named(domain.EventSettingsChanged)) != 1 {
		t.Fatalf("the choice of editor must be announced once")
	}
	if err := service.EditExternally("projects/Alpha/Plan with spaces.md"); err != nil {
		t.Fatalf("editing the note in Obsidian: %v", err)
	}
	address := built.opened[len(built.opened)-1]
	if len(address) != 1 || !strings.HasPrefix(address[0], "obsidian://open?path=") || strings.Contains(address[0], " ") ||
		!strings.Contains(address[0], "Plan+with+spaces.md") {
		t.Fatalf("unexpected Obsidian address: %q", address)
	}

	// Nothing hidden, missing or outside the dossier reaches the command.
	commands := len(built.opened)
	refused := map[string]failures.Kind{
		"projects/Alpha/_.md":      failures.KindTargetProtected,
		"inbox/unknown/Dropped.md": failures.KindTargetProtected,
		"../elsewhere/secret.md":   failures.KindTargetProtected,
		"/etc/hosts":               failures.KindTargetProtected,
		"projects/Alpha/Gone.md":   failures.KindNotFound,
	}
	for path, wanted := range refused {
		for _, command := range []func(string) error{service.Reveal, service.OpenExternally, service.EditExternally} {
			requireKind(t, command(path), wanted)
		}
	}
	if len(built.opened) != commands {
		t.Fatalf("a refused path reached the system command: %q", built.opened[commands:])
	}
}
