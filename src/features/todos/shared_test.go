package todos

import (
	"encoding/json"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/sessiontest"
)

type mac struct {
	*Service
	t       *testing.T
	dossier *sessiontest.Dossier
}

func newMac(t *testing.T, clock *time.Time) *mac {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder, dossier.Device, dossier.Events, nil)
	service.now = func() time.Time { return *clock }
	service.me = "Ron Rodenberg"
	return &mac{Service: service, t: t, dossier: dossier}
}

// from merges the todos of another Mac, through the text of a file.
func (mac *mac) from(other *mac) int {
	mac.t.Helper()
	records, err := other.ExportShared(other.dossier.Session)
	if err != nil {
		mac.t.Fatal(err)
	}
	content, err := json.Marshal(records)
	if err != nil {
		mac.t.Fatal(err)
	}
	waiting, err := mac.MergeShared(mac.dossier.Session, content)
	if err != nil {
		mac.t.Fatal(err)
	}
	return waiting
}

func (mac *mac) only() domain.Todo {
	mac.t.Helper()
	list, err := mac.List()
	if err != nil || len(list) != 1 {
		mac.t.Fatalf("todos: %+v %v", list, err)
	}
	return list[0]
}

func (mac *mac) set(status string) {
	mac.t.Helper()
	if err := mac.SetStatus(domain.Mutation{}, mac.only().ID, status); err != nil {
		mac.t.Fatal(err)
	}
}

// addMeeting records the same meeting under an identifier of this Mac.
func (mac *mac) addMeeting(id string) {
	mac.t.Helper()
	addMeeting(mac.t, mac.dossier, id, meetingStart)
	if _, err := mac.dossier.Session.Catalog.Exec(`UPDATE meetings SET name = 'Standup' WHERE id = ?`, id); err != nil {
		mac.t.Fatal(err)
	}
}

const meetingStart = "2026-12-22T15:00:00.000000000Z"

func TestTheLatestChangeOfATodoWinsOnBothMacs(t *testing.T) {
	clock := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	first, second := newMac(t, &clock), newMac(t, &clock)
	first.addMeeting("meeting-first")
	second.addMeeting("meeting-second")
	if _, err := first.save(first.dossier.Session, "meeting-first", []actionItem{{Title: "Send the plan", Owner: "Ron"}}); err != nil {
		t.Fatal(err)
	}
	second.from(first)
	if todo := second.only(); todo.MeetingID != "meeting-second" || !todo.New || todo.ID != first.only().ID {
		t.Fatalf("shared todo: %+v", todo)
	}

	clock = clock.Add(time.Minute)
	first.set(domain.TodoDone)
	second.from(first)
	if second.only().Status != domain.TodoDone {
		t.Fatal("done on one Mac must be done on the other")
	}
	// Reopened by a Mac whose clock is behind.
	clock = clock.Add(-time.Hour)
	second.set(domain.TodoOpen)
	first.from(second)
	if todo := first.only(); todo.Status != domain.TodoOpen || todo.ClosedAt != "" {
		t.Fatalf("reopened: %+v", todo)
	}

	// Changed on both before either saw the other: both settle on the latest.
	clock = clock.Add(3 * time.Hour)
	first.set(domain.TodoIgnored)
	clock = clock.Add(time.Minute)
	second.set(domain.TodoDone)
	first.from(second)
	second.from(first)
	if first.only().Status != domain.TodoDone || second.only().Status != domain.TodoDone {
		t.Fatalf("they differ: %s and %s", first.only().Status, second.only().Status)
	}

	first.dossier.Events.Reset()
	first.from(second)
	if len(first.dossier.Events.Named(domain.EventTodosChanged)) != 0 {
		t.Fatal("merging the same todos again must change nothing")
	}
}

func TestATodoIsListedBeforeItsMeetingArrives(t *testing.T) {
	clock := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	first, second := newMac(t, &clock), newMac(t, &clock)
	first.addMeeting("meeting-first")
	if _, err := first.save(first.dossier.Session, "meeting-first", []actionItem{{Title: "Send the plan", Owner: "Ron"}}); err != nil {
		t.Fatal(err)
	}
	if waiting := second.from(first); waiting != 1 || second.only().MeetingID != "" {
		t.Fatalf("waiting: %d, %+v", waiting, second.only())
	}
	second.addMeeting("meeting-second")
	if waiting := second.from(first); waiting != 0 || second.only().MeetingID != "meeting-second" {
		t.Fatalf("waiting: %d, %+v", waiting, second.only())
	}
}

func TestAMeetingBothMacsAskedAboutGivesOneTodo(t *testing.T) {
	clock := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	first, second := newMac(t, &clock), newMac(t, &clock)
	for name, mac := range map[string]*mac{"meeting-first": first, "meeting-second": second} {
		mac.addMeeting(name)
		if _, err := mac.save(mac.dossier.Session, name, []actionItem{{Title: "Send the plan", Owner: "Ron"}}); err != nil {
			t.Fatal(err)
		}
	}
	clock = clock.Add(time.Minute)
	first.set(domain.TodoDone)
	second.from(first)
	first.from(second)
	if first.only().Status != domain.TodoDone || second.only().Status != domain.TodoDone {
		t.Fatal("the same item must be one todo")
	}
}

func TestInvalidSharedTodosAreSkipped(t *testing.T) {
	clock := time.Now()
	mac := newMac(t, &clock)
	content := `[{"id":"1","title":"No status","createdAt":"2026-12-22T15:00:00Z","changedAt":"2026-12-22T15:00:00Z"},
		{"id":"2","title":"No time","status":"open"},{"id":"","title":"No id","status":"open"}]`
	if _, err := mac.MergeShared(mac.dossier.Session, json.RawMessage(content)); err != nil {
		t.Fatal(err)
	}
	if count := mac.dossier.Count(`SELECT COUNT(*) FROM todos`); count != 0 {
		t.Fatalf("%d todos", count)
	}
}
