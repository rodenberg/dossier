package daybook

import (
	"strings"
	"testing"
	"time"

	"dossier/src/shared/sessiontest"
)

func TestADayHoldsItsMeetingsAndActivities(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder)
	service.location = time.FixedZone("central", -6*3600)
	for _, statement := range []string{
		// 22:00 on the 1st, local time.
		`INSERT INTO meetings (id, name, started_at, document, json_path, markdown_path, created_at)
			VALUES ('1', 'Late', '2026-12-02T04:00:00.000000000Z', 'talk', 'a', 'b', '')`,
		`INSERT INTO activities (id, started_at, ended_at, source_path, created_at)
			VALUES ('2', '2026-12-02T15:00:00.000000000Z', '', 'a', '')`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	first, err := service.Day("2026-12-01")
	if err != nil || len(first.Meetings) != 1 || len(first.Activities) != 0 {
		t.Fatal(first, err)
	}
	second, err := service.Day("2026-12-02")
	if err != nil || len(second.Meetings) != 0 || len(second.Activities) != 1 {
		t.Fatal(second, err)
	}
}

func TestAProjectListsItsLinkedAndTaggedMeetings(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder)
	project := "p"
	for _, statement := range []string{
		`INSERT INTO projects (id, display_name) VALUES ('p', 'Atlas')`,
		`INSERT INTO meetings (id, name, started_at, document, json_path, markdown_path, created_at) VALUES
			('1', 'Linked', '2026-12-01T10:00:00Z', '**hi**', 'a', 'b', ''),
			('2', 'Tagged', '2026-12-02T10:00:00Z', '', 'a', 'b', ''),
			('3', 'Other', '2026-12-03T10:00:00Z', '', 'a', 'b', '')`,
		`INSERT INTO tags (id, key, label, color) VALUES ('t', 'atlas', 'atlas', '#000000')`,
		`INSERT INTO meeting_tags (meeting_id, tag_id) VALUES ('2', 't')`,
		`INSERT INTO meeting_projects (meeting_id, project_id) VALUES ('1', '` + project + `')`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	meetings, err := service.ProjectMeetings(project)
	if err != nil || len(meetings) != 2 || meetings[0].Name != "Tagged" || meetings[1].Name != "Linked" {
		t.Fatal(meetings, err)
	}
	if html, err := service.MeetingHTML("1"); err != nil || !strings.Contains(html, "<strong>hi</strong>") {
		t.Fatal(html, err)
	}
}
