package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"dossier/src/shared/database"
	"dossier/src/shared/sessiontest"
)

// movePayload is what a move records to resume or undo itself.
type movePayload struct {
	Source      string   `json:"source"`
	Destination string   `json:"destination"`
	Rewritten   []string `json:"rewritten"`
}

// newJournal returns the journal of a temporary dossier with the folder
// its preimages go to.
func newJournal(t *testing.T) (*Journal, *sessiontest.Dossier, string) {
	t.Helper()
	dossier := sessiontest.New(t)
	preimages := dossier.Session.Files.PreimagesDirectory()
	return New(dossier.Session.Local, preimages), dossier, preimages
}

func mustBegin(t *testing.T, journal *Journal, kind string, steps []Step) string {
	t.Helper()
	identifier, err := journal.Begin(kind, "test-workspace", "A "+kind, nil, steps)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return identifier
}

func mustGet(t *testing.T, journal *Journal, identifier string) Operation {
	t.Helper()
	operation, err := journal.Get(identifier)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return operation
}

// setCreatedAt moves an operation in time, as if it had been recorded then.
func setCreatedAt(t *testing.T, local *sql.DB, identifier string, moment time.Time) {
	t.Helper()
	if _, err := local.Exec(`UPDATE operations SET created_at = ? WHERE operation_id = ?`, database.FormatTime(moment), identifier); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, local *sql.DB, query string, arguments ...any) int {
	t.Helper()
	count := 0
	if err := local.QueryRow(query, arguments...).Scan(&count); err != nil {
		t.Fatalf("counting with %q: %v", query, err)
	}
	return count
}

func fileNames(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestBeginRecordsStepsDurably(t *testing.T) {
	directory := t.TempDir()
	localPath := filepath.Join(directory, "local.db")
	local, err := database.Open(localPath, database.SchemaLocal)
	if err != nil {
		t.Fatal(err)
	}
	journal := New(local, directory)

	payload := movePayload{Source: "projects/a", Destination: "projects/b", Rewritten: []string{"notes/index.md"}}
	steps := []Step{
		{Action: "move", Source: "projects/a", Destination: "projects/b"},
		{Action: "rewrite", Source: "notes/index.md", BeforeHash: "before-1", AfterHash: "after-1", BackupRef: "preimage-1"},
		{Action: "sidecar", Destination: "projects/b/_.md", Outcome: OutcomeSkipped, Sequence: 99},
	}
	before := time.Now().Add(-time.Second)
	identifier, err := journal.Begin("move", "workspace-1", "Move a to b", payload, steps)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := uuid.Parse(identifier); err != nil {
		t.Errorf("the operation identifier %q is not a UUID", identifier)
	}

	check := func(t *testing.T, journal *Journal) {
		t.Helper()
		operation := mustGet(t, journal, identifier)
		if operation.ID != identifier || operation.RootID != "workspace-1" || operation.Kind != "move" || operation.Summary != "Move a to b" {
			t.Errorf("operation = %+v", operation)
		}
		if operation.State != StatePending {
			t.Errorf("State = %q, want %q: nothing was done on disk yet", operation.State, StatePending)
		}
		if operation.CreatedAt.Before(before) || operation.CreatedAt.After(time.Now().Add(time.Second)) {
			t.Errorf("CreatedAt = %v, want about now", operation.CreatedAt)
		}
		var decoded movePayload
		if err := json.Unmarshal(operation.Payload, &decoded); err != nil || !reflect.DeepEqual(decoded, payload) {
			t.Errorf("Payload = %s (%v), want %+v", operation.Payload, err, payload)
		}
		expected := []Step{
			{Sequence: 1, Action: "move", Source: "projects/a", Destination: "projects/b", Outcome: OutcomePending},
			{Sequence: 2, Action: "rewrite", Source: "notes/index.md", BeforeHash: "before-1", AfterHash: "after-1", BackupRef: "preimage-1", Outcome: OutcomePending},
			// Steps are numbered by their position, whatever the caller set.
			{Sequence: 3, Action: "sidecar", Destination: "projects/b/_.md", Outcome: OutcomeSkipped},
		}
		if !reflect.DeepEqual(operation.Steps, expected) {
			t.Errorf("Steps =\n%+v\nwant\n%+v", operation.Steps, expected)
		}
	}
	check(t, journal)

	// The record survives the process: it is read back from the file after
	// the database was closed, as after a crash before any step ran.
	if err := local.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.Open(localPath, database.SchemaLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	afterRestart := New(reopened, directory)
	check(t, afterRestart)
	unfinished, err := afterRestart.Unfinished()
	if err != nil || len(unfinished) != 1 || unfinished[0].ID != identifier || len(unfinished[0].Steps) != 3 {
		t.Errorf("after a restart Unfinished = %+v, %v", unfinished, err)
	}
}

func TestBeginVariants(t *testing.T) {
	journal, dossier, _ := newJournal(t)
	local := dossier.Session.Local

	t.Run("without payload or steps", func(t *testing.T) {
		identifier, err := journal.Begin("create", "test-workspace", "", nil, nil)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		operation := mustGet(t, journal, identifier)
		if string(operation.Payload) != "{}" {
			t.Errorf("Payload = %s, want {}", operation.Payload)
		}
		if len(operation.Steps) != 0 || operation.State != StatePending {
			t.Errorf("operation = %+v", operation)
		}
	})

	t.Run("identifiers are distinct", func(t *testing.T) {
		first, second := mustBegin(t, journal, "move", nil), mustBegin(t, journal, "move", nil)
		if first == second {
			t.Errorf("two operations share the identifier %s", first)
		}
	})

	t.Run("a payload that cannot be stored records nothing", func(t *testing.T) {
		before := countRows(t, local, `SELECT COUNT(*) FROM operations`)
		identifier, err := journal.Begin("move", "test-workspace", "broken", make(chan int), []Step{{Action: "move"}})
		if err == nil || identifier != "" {
			t.Errorf("Begin = %q, %v; want an error", identifier, err)
		}
		if after := countRows(t, local, `SELECT COUNT(*) FROM operations`); after != before {
			t.Errorf("a failed Begin left %d operations, want %d", after, before)
		}
		if orphans := countRows(t, local, `SELECT COUNT(*) FROM operation_steps WHERE operation_id NOT IN (SELECT operation_id FROM operations)`); orphans != 0 {
			t.Errorf("a failed Begin left %d steps without an operation", orphans)
		}
	})

	t.Run("an unknown operation is not found", func(t *testing.T) {
		if _, err := journal.Get(uuid.NewString()); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("Get = %v, want sql.ErrNoRows", err)
		}
	})

	t.Run("marking a step and moving the state", func(t *testing.T) {
		identifier := mustBegin(t, journal, "propagate", []Step{
			{Action: "write", Destination: "projects/a/_.md", BeforeHash: "old", AfterHash: "intended"},
			{Action: "write", Destination: "projects/a/b/_.md", BeforeHash: "old"},
			{Action: "write", Destination: "projects/a/c/_.md"},
		})
		other := mustBegin(t, journal, "propagate", []Step{{Action: "write"}})

		if err := journal.Mark(identifier, 1, OutcomeDone, ""); err != nil {
			t.Fatal(err)
		}
		if err := journal.Mark(identifier, 2, OutcomeDone, "written"); err != nil {
			t.Fatal(err)
		}
		if err := journal.Mark(identifier, 3, OutcomeFailed, ""); err != nil {
			t.Fatal(err)
		}
		if err := journal.SetState(identifier, StatePublished); err != nil {
			t.Fatal(err)
		}
		operation := mustGet(t, journal, identifier)
		if operation.State != StatePublished {
			t.Errorf("State = %q, want %q", operation.State, StatePublished)
		}
		// An empty hash keeps the intended one recorded at the start.
		expected := []Step{
			{Sequence: 1, Action: "write", Destination: "projects/a/_.md", BeforeHash: "old", AfterHash: "intended", Outcome: OutcomeDone},
			{Sequence: 2, Action: "write", Destination: "projects/a/b/_.md", BeforeHash: "old", AfterHash: "written", Outcome: OutcomeDone},
			{Sequence: 3, Action: "write", Destination: "projects/a/c/_.md", Outcome: OutcomeFailed},
		}
		if !reflect.DeepEqual(operation.Steps, expected) {
			t.Errorf("Steps =\n%+v\nwant\n%+v", operation.Steps, expected)
		}
		// Another operation with the same sequence numbers is untouched.
		untouched := mustGet(t, journal, other)
		if untouched.State != StatePending || untouched.Steps[0].Outcome != OutcomePending {
			t.Errorf("marking one operation changed another: %+v", untouched)
		}
	})
}

func TestUnfinishedListsInterruptedOperations(t *testing.T) {
	journal, dossier, _ := newJournal(t)
	local := dossier.Session.Local

	if unfinished, err := journal.Unfinished(); err != nil || len(unfinished) != 0 {
		t.Fatalf("a new journal has unfinished operations: %+v, %v", unfinished, err)
	}

	states := []string{StatePending, StatePublished, StateComplete, StateUndone, StateFailed, StatePending}
	base := time.Now().Add(-time.Hour)
	identifiers := make([]string, len(states))
	for index, state := range states {
		identifiers[index] = mustBegin(t, journal, "move", []Step{{Action: "move", Source: state}, {Action: "rewrite"}})
		if err := journal.SetState(identifiers[index], state); err != nil {
			t.Fatal(err)
		}
		// Recorded newest first, so the order asked for is not the order
		// of insertion.
		setCreatedAt(t, local, identifiers[index], base.Add(-time.Duration(index)*time.Minute))
	}

	unfinished, err := journal.Unfinished()
	if err != nil {
		t.Fatal(err)
	}
	// Pending and published only, oldest first.
	expected := []string{identifiers[5], identifiers[1], identifiers[0]}
	if len(unfinished) != len(expected) {
		t.Fatalf("Unfinished gave %d operations, want %d: %+v", len(unfinished), len(expected), unfinished)
	}
	for index, operation := range unfinished {
		if operation.ID != expected[index] {
			t.Errorf("position %d holds the operation in state %q created %v, want the identifier %s",
				index, operation.State, operation.CreatedAt, expected[index])
		}
		if operation.State != StatePending && operation.State != StatePublished {
			t.Errorf("the %s operation is listed as interrupted", operation.State)
		}
		// Recovery needs the steps, in order.
		if len(operation.Steps) != 2 || operation.Steps[0].Sequence != 1 || operation.Steps[1].Sequence != 2 {
			t.Errorf("the operation came back with the steps %+v", operation.Steps)
		}
	}

	// Finishing them empties the list.
	for _, identifier := range expected {
		if err := journal.SetState(identifier, StateComplete); err != nil {
			t.Fatal(err)
		}
	}
	if unfinished, err := journal.Unfinished(); err != nil || len(unfinished) != 0 {
		t.Errorf("finished operations are still listed: %+v, %v", unfinished, err)
	}
}

func TestPreimagesRoundTrip(t *testing.T) {
	journal, dossier, preimages := newJournal(t)

	contents := map[string][]byte{
		"text":   []byte("---\nstatus: active\n---\n# Note\r\nwith both line endings\n"),
		"binary": {0x00, 0xFF, 0x00, 0x1B, 0x0A, 0x0D, 0x80},
		"empty":  {},
		"large":  []byte(strings.Repeat("0123456789abcdef", 64*1024)),
	}
	references := map[string]string{}
	for name, content := range contents {
		reference, err := journal.SavePreimage(content)
		if err != nil {
			t.Fatalf("%s: SavePreimage: %v", name, err)
		}
		if reference == "" || filepath.Base(reference) != reference {
			t.Fatalf("%s: the reference %q is not a plain name", name, reference)
		}
		for other, existing := range references {
			if existing == reference {
				t.Fatalf("%s and %s share the reference %s", name, other, reference)
			}
		}
		references[name] = reference

		restored, err := journal.Preimage(reference)
		if err != nil {
			t.Fatalf("%s: Preimage: %v", name, err)
		}
		if string(restored) != string(content) {
			t.Errorf("%s: %d bytes came back, %d were saved, or they differ", name, len(restored), len(content))
		}

		// Owner-only, outside the dossier folder.
		information, err := os.Stat(filepath.Join(preimages, reference))
		if err != nil {
			t.Fatalf("%s: the preimage is not in the preimages folder: %v", name, err)
		}
		if information.Mode().Perm() != 0o600 {
			t.Errorf("%s: the preimage has mode %o, want 600", name, information.Mode().Perm())
		}
	}
	if relative, err := filepath.Rel(dossier.Root, preimages); err != nil || !strings.HasPrefix(relative, "..") {
		t.Errorf("the preimages folder %s is inside the dossier %s", preimages, dossier.Root)
	}
	if names := fileNames(t, preimages); len(names) != len(contents) {
		t.Errorf("the preimages folder holds %d files, want %d", len(names), len(contents))
	}

	// The same bytes saved twice are two independent versions.
	first, err := journal.SavePreimage([]byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := journal.SavePreimage([]byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Error("two saves share one reference: expiring one would lose the other")
	}

	// A reference is a name inside the folder, never a path.
	outside := filepath.Join(filepath.Dir(preimages), "outside.txt")
	if err := os.WriteFile(outside, []byte("not a preimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, reference := range []string{"", "../outside.txt", outside, "sub/" + first, "./" + first, ".."} {
		if content, err := journal.Preimage(reference); err == nil {
			t.Errorf("Preimage(%q) read %q", reference, content)
		}
	}
	if _, err := journal.Preimage(uuid.NewString()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unknown reference gave %v, want a not-exist error", err)
	}

	// A journal whose folder is gone reports the failure instead of
	// pretending the version was kept.
	broken := New(dossier.Session.Local, filepath.Join(preimages, "absent"))
	if reference, err := broken.SavePreimage([]byte("lost")); err == nil {
		t.Errorf("SavePreimage into a missing folder gave the reference %q", reference)
	}
}

func TestExpireDropsOldUndoData(t *testing.T) {
	if UndoRetention != 7*24*time.Hour {
		t.Errorf("UndoRetention = %v, want seven days", UndoRetention)
	}
	journal, dossier, preimages := newJournal(t)
	local := dossier.Session.Local
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// A file beside the preimages folder that a forged reference points at.
	outside := filepath.Join(filepath.Dir(preimages), "outside.txt")
	if err := os.WriteFile(outside, []byte("not a preimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	type recorded struct {
		identifier string
		reference  string
	}
	record := func(state string, age time.Duration, extraSteps ...Step) recorded {
		t.Helper()
		reference, err := journal.SavePreimage([]byte("before " + state))
		if err != nil {
			t.Fatal(err)
		}
		steps := append([]Step{{Action: "rewrite", BackupRef: reference}, {Action: "move"}}, extraSteps...)
		identifier := mustBegin(t, journal, "move", steps)
		if err := journal.SetState(identifier, state); err != nil {
			t.Fatal(err)
		}
		setCreatedAt(t, local, identifier, now.Add(-age))
		return recorded{identifier, reference}
	}
	const day = 24 * time.Hour
	expired := map[string]recorded{
		"old complete":       record(StateComplete, 8*day, Step{Action: "rewrite", BackupRef: "../outside.txt"}, Step{Action: "rewrite", BackupRef: outside}),
		"old undone":         record(StateUndone, 30*day),
		"just over a week":   record(StateComplete, 7*day+time.Second),
		"old, file was lost": record(StateComplete, 9*day),
	}
	kept := map[string]recorded{
		"recent complete":   record(StateComplete, day),
		"recent undone":     record(StateUndone, 6*day),
		"just under a week": record(StateComplete, 7*day-time.Second),
		// Unfinished and failed work is never expired: it is still to be
		// recovered or shown.
		"old pending":   record(StatePending, 30*day),
		"old published": record(StatePublished, 30*day),
		"old failed":    record(StateFailed, 30*day),
	}
	if err := os.Remove(filepath.Join(preimages, expired["old, file was lost"].reference)); err != nil {
		t.Fatal(err)
	}

	if err := journal.Expire(now); err != nil {
		t.Fatalf("Expire: %v", err)
	}

	for name, operation := range expired {
		if _, err := journal.Get(operation.identifier); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s: the operation is still recorded (%v)", name, err)
		}
		if steps := countRows(t, local, `SELECT COUNT(*) FROM operation_steps WHERE operation_id = ?`, operation.identifier); steps != 0 {
			t.Errorf("%s: %d steps outlived the operation", name, steps)
		}
		if _, err := journal.Preimage(operation.reference); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the previous version is still kept (%v)", name, err)
		}
	}
	for name, operation := range kept {
		found := mustGet(t, journal, operation.identifier)
		if len(found.Steps) != 2 {
			t.Errorf("%s: the operation lost steps: %+v", name, found.Steps)
		}
		if content, err := journal.Preimage(operation.reference); err != nil || !strings.HasPrefix(string(content), "before ") {
			t.Errorf("%s: the previous version is gone (%v)", name, err)
		}
	}
	if names := fileNames(t, preimages); len(names) != len(kept) {
		t.Errorf("the preimages folder holds %d files, want %d", len(names), len(kept))
	}
	// A reference that points outside the folder deletes nothing.
	if content, err := os.ReadFile(outside); err != nil || string(content) != "not a preimage" {
		t.Errorf("Expire touched a file outside the preimages folder: %q, %v", content, err)
	}

	// Expiring again changes nothing.
	operationsBefore := countRows(t, local, `SELECT COUNT(*) FROM operations`)
	if err := journal.Expire(now); err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if after := countRows(t, local, `SELECT COUNT(*) FROM operations`); after != operationsBefore || after != len(kept) {
		t.Errorf("%d operations after a second Expire, want %d", after, len(kept))
	}

	// Later, the recent ones expire too; unfinished work still does not.
	if err := journal.Expire(now.Add(30 * day)); err != nil {
		t.Fatal(err)
	}
	if remaining := countRows(t, local, `SELECT COUNT(*) FROM operations`); remaining != 3 {
		t.Errorf("%d operations remain a month later, want the 3 unfinished or failed ones", remaining)
	}
	unfinished, err := journal.Unfinished()
	if err != nil || len(unfinished) != 2 {
		t.Errorf("Unfinished after expiry = %d operations, %v; want 2", len(unfinished), err)
	}
}

func TestActivityIsListedNewestFirst(t *testing.T) {
	journal, _, _ := newJournal(t)
	if recent, err := journal.Recent(10); err != nil || recent == nil || len(recent) != 0 {
		t.Fatalf("a new journal has the activity %+v, %v; want an empty list", recent, err)
	}
	before := time.Now().Add(-time.Second)
	journal.Note("move", "Moved Scope.md to Archive")
	journal.Note("intake", "Filed transcript.md in Annual planning")
	journal.Note("scan", "Re-index complete")

	recent, err := journal.Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 3 {
		t.Fatalf("%d lines, want 3", len(recent))
	}
	expected := []Activity{
		{Kind: "scan", Message: "Re-index complete"},
		{Kind: "intake", Message: "Filed transcript.md in Annual planning"},
		{Kind: "move", Message: "Moved Scope.md to Archive"},
	}
	for index, activity := range recent {
		if activity.Kind != expected[index].Kind || activity.Message != expected[index].Message {
			t.Errorf("line %d = %+v, want %+v", index, activity, expected[index])
		}
		if activity.At.Before(before) || activity.At.After(time.Now().Add(time.Second)) {
			t.Errorf("line %d is dated %v, want about now", index, activity.At)
		}
	}

	limited, err := journal.Recent(2)
	if err != nil || len(limited) != 2 || limited[0].Kind != "scan" || limited[1].Kind != "intake" {
		t.Errorf("Recent(2) = %+v, %v", limited, err)
	}
	if none, err := journal.Recent(0); err != nil || len(none) != 0 {
		t.Errorf("Recent(0) = %+v, %v", none, err)
	}
}
