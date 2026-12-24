package app

import (
	"os"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/session"
)

// Two Macs that set the same folder up on their own, the second one before the
// projects folder was renamed, end with the same journal, todos and history.
func TestTwoMacsShareTheirRecords(t *testing.T) {
	root := newRoot(t, "notebook")
	writeFile(t, root+"/"+numberedProjects+"/Atlas/index.md", "# Atlas\n")
	first, second := newDesk(t), newDesk(t)
	first.setUp(root)
	second.setUp(root)
	if first.state.WorkspaceID == second.state.WorkspaceID {
		t.Fatal("each Mac must have its own catalog")
	}
	atlas := first.project("Atlas")
	second.services.Workspace.Close()

	// The other Mac is off while the first renames the folder and files a
	// meeting.
	if err := os.Rename(first.absolute(numberedProjects), first.absolute("projects")); err != nil {
		t.Fatal(err)
	}
	first.useProjectsFolder("projects")
	first.write("∞/inbox/meetings/Standup.json", `{"meetingName":"Standup","start":"2026-12-22T09:00:00-06:00",
		"end":"2026-12-22T09:15:00-06:00","tags":["@Atlas","@Unheard of"],"journal":""}`)
	first.write("∞/inbox/activities/12-22-2026_06:35-06:40.md", "## 06:35 - 06:40\n\nStarted.\n")
	first.eventually("the captures to be filed", func() bool {
		first.services.Intake.Process(first.current())
		return first.count(`SELECT COUNT(*) FROM inbox_runs WHERE status = 'processed'`) == 2
	})
	if _, err := first.current().Catalog.Exec(`INSERT INTO todos (id, meeting_id, title, title_key, owner, created_at, changed_at)
		SELECT 'todo', id, 'Send the plan', 'send the plan', 'Ron', started_at, started_at FROM meetings`); err != nil {
		t.Fatal(err)
	}
	first.share()

	second.open(root)
	second.services.Intake.Process(second.current())
	second.share()
	for query, wanted := range map[string]int{
		`SELECT COUNT(*) FROM meetings`:                                                1,
		`SELECT COUNT(*) FROM activities`:                                              1,
		`SELECT COUNT(*) FROM inbox_runs WHERE status = 'processed'`:                   2,
		`SELECT COUNT(*) FROM todos t JOIN meetings m ON m.id = t.meeting_id`:          1,
		`SELECT COUNT(*) FROM todos WHERE status = 'open' AND title = 'Send the plan'`: 1,
	} {
		if found := second.count(query); found != wanted {
			t.Errorf("%s = %d, want %d", query, found, wanted)
		}
	}
	if second.exists(numberedProjects) {
		t.Fatal("the import brought the old projects folder back")
	}
	feed := second.read("∞/feeds/todo.json")

	// The second Mac is pointed at the renamed folder: the meeting finds its
	// project.
	second.useProjectsFolder("projects")
	second.eventually("the meeting to be linked", func() bool {
		second.services.Intake.Process(second.current())
		return second.count(`SELECT COUNT(*) FROM meeting_projects WHERE project_id = ?`, atlas.ID) == 1
	})

	// A todo closed on the second Mac is closed on the first, which leaves the
	// feed to the Mac that changed it.
	if err := second.services.Todos.SetStatus(second.mutation(), "todo", domain.TodoDone); err != nil {
		t.Fatal(err)
	}
	second.share()
	second.services.Feeds.Export(second.current())
	changed := second.read("∞/feeds/todo.json")
	if changed == feed {
		t.Fatal("the feed does not show the change")
	}
	first.share()
	if first.count(`SELECT COUNT(*) FROM todos WHERE status = 'done'`) != 1 {
		t.Fatal("the change did not reach the first Mac")
	}
	first.services.Feeds.Export(first.current())
	if first.read("∞/feeds/todo.json") != changed {
		t.Fatal("the first Mac wrote the feed over the second")
	}
}

func (table *desk) current() *session.Session { return table.services.holder.Peek() }

func (table *desk) share() { table.services.Sharing.Sync(table.current()) }

func (table *desk) count(query string, arguments ...any) int {
	table.t.Helper()
	count := 0
	if err := table.current().Catalog.QueryRow(query, arguments...).Scan(&count); err != nil {
		table.t.Fatal(err)
	}
	return count
}

func (table *desk) useProjectsFolder(folder string) {
	table.t.Helper()
	paths := table.current().Paths()
	paths.Projects = folder
	if _, err := table.services.Workspace.UpdatePaths(table.mutation(), paths); err != nil {
		table.t.Fatal(err)
	}
	table.idle()
}
