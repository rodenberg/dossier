package intake

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

func TestParseDigest(t *testing.T) {
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	blocks, err := parseDigest(day, "23:55", "---\nmodel: merged\n---\n\n## 23:55 - 00:00\n\nWrapped up.\n\n- **One:** a\n  more\n\n- **Two:** b\n\n## 00:00 – 00:05\n\n- only items\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 {
		t.Fatalf("blocks: %d", len(blocks))
	}
	first, second := blocks[0], blocks[1]
	if first.summary != "Wrapped up." || first.workItems != "- **One:** a\n  more\n\n- **Two:** b" {
		t.Fatalf("first: %q / %q", first.summary, first.workItems)
	}
	if first.end.Day() != 22 || second.start.Day() != 22 || second.summary != "" || second.workItems != "- only items" {
		t.Fatalf("midnight: %v %v %q %q", first.end, second.start, second.summary, second.workItems)
	}
	if _, err := parseDigest(day, "10:00", "no blocks"); err == nil {
		t.Fatal("a digest without blocks must be refused")
	}
}

func TestDayFolder(t *testing.T) {
	if folder := dayFolder(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)); folder != "∞/journal/2026/December/5" {
		t.Fatal(folder)
	}
}

type fakeRecords struct{ created []string }

func (fake *fakeRecords) EnsureTag(current *session.Session, label string) (string, error) {
	_, err := current.Catalog.Exec(`INSERT OR IGNORE INTO tags (id, key, label, color) VALUES (?, ?, ?, '#888888')`, "tag-"+label, label, label)
	return "tag-" + label, err
}

func (fake *fakeRecords) EnsureProject(current *session.Session, name string) (domain.Project, error) {
	fake.created = append(fake.created, name)
	_, err := current.Catalog.Exec(`INSERT OR IGNORE INTO projects (id, display_name) VALUES (?, ?)`, "project-"+name, name)
	return domain.Project{ID: "project-" + name, DisplayName: name}, err
}

const standup = `{"meetingName":"Standup","calendar":"work","start":"2026-12-22T09:00:00-06:00",
"end":"2026-12-22T09:15:00-06:00","tags":["@atlas","weekly"],
"recipients":[{"name":"ada@example.com","email":"ada@example.com"},{"name":"grace.hopper","email":"grace.hopper@example.com"}],
"journal":"## Overview\n\nShipped."}`

func TestCapturesAreRecordedAndFiled(t *testing.T) {
	fixture := newInbox(t)
	records := &fakeRecords{}
	fixture.service.SetRecords(records)
	fixture.service.SetStabilityInterval(0)
	current := fixture.dossier.Session
	if err := ensureCaptureFolders(current); err != nil {
		t.Fatal(err)
	}
	fixture.dossier.Write("∞/inbox/meetings/Standup_09:00.json", standup)
	fixture.dossier.Write("∞/inbox/activity/12-22-2026_06:35-06:45.md", "## 06:35 - 06:40\n\nStarted.\n\n- **Mail:** read\n\n## 06:40 - 06:45\n\n- more\n")
	fixture.dossier.Write("∞/inbox/meetings/broken.json", "{")
	fixture.twoPasses()

	day := "∞/journal/2026/December/22/"
	for _, path := range []string{day + "Standup_09:00.json", day + "Standup_09:00.md", day + "06:35-06:45_activity.md", "∞/inbox/meetings/broken.json"} {
		if !fixture.dossier.Exists(path) {
			t.Errorf("missing %s", path)
		}
	}
	for query, wanted := range map[string]int{
		`SELECT COUNT(*) FROM meetings WHERE document LIKE '%Shipped.'`: 1,
		`SELECT COUNT(*) FROM meeting_people`:                           2,
		`SELECT COUNT(*) FROM meeting_tags`:                             1,
		`SELECT COUNT(*) FROM meeting_projects`:                         1,
		`SELECT COUNT(*) FROM people WHERE first_name = 'Grace'`:        1,
		`SELECT COUNT(*) FROM activities`:                               2,
		`SELECT COUNT(*) FROM inbox_runs WHERE status = 'processed'`:    2,
	} {
		if count := fixture.dossier.Count(query); count != wanted {
			t.Errorf("%s = %d, want %d", query, count, wanted)
		}
	}
	text, err := fixture.service.Document(day + "06:35-06:45_activity.md")
	if err != nil || !strings.Contains(text, "- **Mail:** read") {
		t.Errorf("document: %q %v", text, err)
	}
	contents, err := fixture.service.Contents()
	if err != nil || len(contents.Files) != 1 || contents.Files[0].State != "failed" {
		t.Errorf("contents: %+v %v", contents, err)
	}

	// A rebuilt catalog is filled again from the journal, moving nothing.
	for _, table := range []string{"meetings", "activities"} {
		if _, err := current.Catalog.Exec(`DELETE FROM ` + table); err != nil {
			t.Fatal(err)
		}
	}
	if imported := fixture.service.importJournal(current); imported != 2 {
		t.Errorf("imported %d", imported)
	}
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM activities`); count != 2 {
		t.Errorf("%d activities after the import", count)
	}
}

func TestAnActivityFolderStandsForActivities(t *testing.T) {
	dossier := sessiontest.New(t)
	dossier.Write(singularInbox+"/keep.txt", "")
	if err := ensureCaptureFolders(dossier.Session); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dossier.Path(activityInbox)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("activities was made beside activity")
	}
}
