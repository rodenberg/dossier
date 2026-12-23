package todos

import (
	"context"
	"errors"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

func addMeeting(t *testing.T, dossier *sessiontest.Dossier, id string, started string) {
	t.Helper()
	if _, err := dossier.Session.Catalog.Exec(`INSERT INTO meetings (id, name, started_at, document, json_path,
		markdown_path, created_at, action_items_state) VALUES (?, ?, ?, 'talk', 'a', 'b', ?, 'pending')`,
		id, "Sync "+id, started, started); err != nil {
		t.Fatal(err)
	}
}

func TestActionItemsBecomeTodosOnce(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder, nil, dossier.Events, nil)
	service.me = "Ann"
	reply := "```json\n{\"actionItems\":[{\"title\":\"Send the plan\",\"owner\":\"Ann\"},{\"title\":\"send the plan.\"}]}\n```"
	service.ask = func(context.Context, *session.Session, string, string) (string, error) { return reply, nil }
	run := func(id string) []domain.Todo {
		addMeeting(t, dossier, id, "2026-12-0"+id+"T10:00:00Z")
		service.Process(context.Background(), dossier.Session)
		list, err := service.TodosOf(dossier.Session)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	list := run("1")
	if len(list) != 1 || !list[0].New || list[0].Owner != "Ann" || list[0].MeetingName != "Sync 1" {
		t.Fatalf("%+v", list)
	}
	// Still open, then ignored: not added again.
	if list = run("2"); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	mutation := domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}
	if err := service.SetStatus(mutation, list[0].ID, domain.TodoIgnored); err != nil {
		t.Fatal(err)
	}
	if list = run("3"); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	// Done before: a later meeting adds another.
	if err := service.SetStatus(mutation, list[0].ID, domain.TodoDone); err != nil {
		t.Fatal(err)
	}
	if list = run("4"); len(list) != 2 || list[0].Status != domain.TodoOpen || list[0].MeetingName != "Sync 4" {
		t.Fatalf("%+v", list)
	}
}

func TestAModelThatFailsIsTriedAgainLater(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder, nil, dossier.Events, nil)
	asked := 0
	service.ask = func(context.Context, *session.Session, string, string) (string, error) {
		asked++
		return "", errors.New("offline")
	}
	addMeeting(t, dossier, "1", "2026-12-01T10:00:00Z")
	service.Process(context.Background(), dossier.Session)
	service.Process(context.Background(), dossier.Session)
	var state string
	var attempts int
	if err := dossier.Session.Catalog.QueryRow(`SELECT action_items_state, action_items_attempts FROM meetings`).
		Scan(&state, &attempts); err != nil || state != "pending" || attempts != 1 || asked != 1 {
		t.Fatal(state, attempts, asked, err)
	}
}

func TestOnlyMyTodosAreListedAndIgnoredTogether(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder, nil, dossier.Events, nil)
	service.me = "Ron"
	service.ask = func(context.Context, *session.Session, string, string) (string, error) {
		return `{"actionItems":[{"title":"One","owner":"Ron"},{"title":"Two","owner":"Ann and Ron"},
			{"title":"Three","owner":"Ron Rodenberg"},{"title":"Four","owner":"Ronda"},{"title":"Five","owner":""}]}`, nil
	}
	addMeeting(t, dossier, "1", "2026-12-01T10:00:00Z")
	service.Process(context.Background(), dossier.Session)
	list, err := service.List()
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	if count, err := service.NewCount(); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	mutation := domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}
	if err := service.SetStatus(mutation, list[0].ID, domain.TodoDone); err != nil {
		t.Fatal(err)
	}
	ids := []string{list[0].ID, list[1].ID, list[2].ID}
	if err := service.IgnoreAll(mutation, ids); err != nil {
		t.Fatal(err)
	}
	all, err := service.TodosOf(dossier.Session)
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[string]int{}
	for _, todo := range all {
		statuses[todo.Status]++
	}
	// The done one stays done, and others' todos stay open.
	if statuses[domain.TodoDone] != 1 || statuses[domain.TodoIgnored] != 2 || statuses[domain.TodoOpen] != 2 {
		t.Fatal(statuses)
	}
}

func TestTaggedTo(t *testing.T) {
	for owner, expected := range map[string]bool{
		"Ron Rodenberg": true, "Mira, Ron, Maggie": true, "Ron/David": true, "Ben & Ron": true,
		"": false, "Speaker": false, "All team members": false, "Ron Smith": false, "Aaron": false,
	} {
		if taggedTo(owner, "Ron Rodenberg") != expected {
			t.Error(owner)
		}
	}
}
