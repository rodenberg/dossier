package intake

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/session"
)

func mergeHistory(t *testing.T, from *inbox, into *inbox) {
	t.Helper()
	records, err := from.service.ExportShared(from.dossier.Session)
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := into.service.MergeShared(into.dossier.Session, content); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryIsSharedAndFollowsChanges(t *testing.T) {
	first, second := newInbox(t), newInbox(t)
	first.service.record(first.dossier.Session, run{source: "inbox/a.md", current: "projects/a.md", name: "a.md", digest: "d",
		status: runProcessed, message: "Filed", details: runDetails{Tags: []string{"weekly"}}})
	mergeHistory(t, first, second)
	history, err := second.service.History()
	if err != nil || len(history) != 1 || history[0].CurrentPath != "projects/a.md" || len(history[0].Tags) != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}

	second.service.recordUndone(second.dossier.Session, "projects/a.md", "inbox/a.md")
	mergeHistory(t, second, first)
	if history, _ = first.service.History(); len(history) != 1 || history[0].Status != runUndone || history[0].CurrentPath != "inbox/a.md" {
		t.Fatalf("undone: %+v", history)
	}
	first.dossier.Events.Reset()
	mergeHistory(t, second, first)
	if len(first.dossier.Events.Named(domain.EventInboxChanged)) != 0 {
		t.Fatal("merging the same history again must change nothing")
	}
}

func TestSharedPathsStayInTheDossier(t *testing.T) {
	fixture := newInbox(t)
	content := `[{"id":"1","sourcePath":"inbox/a.md","currentPath":"../../secret","name":"a.md","status":"processed","details":{},
		"processedAt":"2026-12-22T15:00:00Z","changedAt":"2026-12-22T15:00:00Z"}]`
	if _, err := fixture.service.MergeShared(fixture.dossier.Session, json.RawMessage(content)); err != nil {
		t.Fatal(err)
	}
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM inbox_runs`); count != 0 {
		t.Fatal("a path outside the dossier was taken in")
	}
}

// The regression: journal files kept online-only were skipped for good.
func TestJournalFilesOfAnotherMacAreImportedOnceDownloaded(t *testing.T) {
	fixture := newInbox(t)
	records := &fakeRecords{}
	fixture.service.SetRecords(records)
	current := fixture.dossier.Session
	day := "∞/journal/2026/December/22/"
	fixture.dossier.Write(day+"Standup_09:00.json", standup)
	fixture.dossier.Write(day+"06:35-06:45_activity.md", "## 06:35 - 06:40\n\nStarted.\n")

	online := true
	fixture.service.dataless = func(information fs.FileInfo) bool { return online && strings.HasSuffix(information.Name(), ".json") }
	if imported := fixture.service.importJournal(current); imported != 1 {
		t.Fatalf("imported %d files with one online-only", imported)
	}
	online = false
	if imported := fixture.service.importJournal(current); imported != 1 || fixture.dossier.Count(`SELECT COUNT(*) FROM meetings`) != 1 {
		t.Fatalf("imported %d files once downloaded", imported)
	}
	if imported := fixture.service.importJournal(current); imported != 0 {
		t.Fatalf("imported %d files again", imported)
	}
	if len(records.created) != 0 {
		t.Fatalf("an import created the projects %v", records.created)
	}

	// Its project joins the catalog later.
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM meeting_projects`); count != 0 {
		t.Fatalf("%d links", count)
	}
	project, _ := (&fakeRecords{}).EnsureProject(current, "atlas")
	fixture.service.projects = projectList{project}
	fixture.service.importJournal(current)
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM meeting_projects`); count != 1 {
		t.Fatalf("%d links once the project is there", count)
	}
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM meetings WHERE unlinked_projects <> '[]'`); count != 0 {
		t.Fatal("the meeting still waits for its project")
	}
}

type projectList []domain.Project

func (list projectList) ProjectsOf(*session.Session) ([]domain.Project, error) { return list, nil }
