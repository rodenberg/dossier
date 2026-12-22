package intake

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/sessiontest"
)

const meetingDocument = `{"title":"Kickoff","recipients":["Ada Lovelace <ada@example.com>",
	{"name":"Grace Hopper","email":"grace@example.com"},"alan.turing@example.com"],"tags":["Atlas","weekly"]}`

func newRuled(t *testing.T, rules ...Rule) *inbox {
	t.Helper()
	fixture := newInbox(t)
	fixture.index.indexing = true
	fixture.service.SetDevice(fixture.dossier.Device)
	fixture.dossier.Mkdir("projects/Atlas")
	const projectID = "0190a000-0000-7000-8000-000000000001"
	fixture.projects.projects = []domain.Project{{ID: projectID, DisplayName: "Atlas", RootPath: "projects/Atlas", Status: domain.StatusActive}}
	if _, err := fixture.dossier.Session.Catalog.Exec(`INSERT INTO projects (id, display_name) VALUES (?, 'Atlas')`, projectID); err != nil {
		t.Fatal(err)
	}
	mutation := domain.Mutation{WorkspaceID: fixture.dossier.Session.WorkspaceID}
	if _, err := fixture.service.SaveRules(mutation, rules); err != nil {
		t.Fatalf("saving the rules: %v", err)
	}
	fixture.service.SetStabilityInterval(0)
	return fixture
}

// twoPasses runs the two passes an arrival needs.
func (fixture *inbox) twoPasses() {
	fixture.service.Process(fixture.dossier.Session)
	fixture.service.Process(fixture.dossier.Session)
}

func (fixture *inbox) latest() ProcessedItem {
	fixture.t.Helper()
	history, err := fixture.service.History()
	if err != nil || len(history) == 0 {
		fixture.t.Fatalf("history is %+v (%v)", history, err)
	}
	return history[0]
}

func meetingRule() Rule {
	return Rule{Name: "Meetings", Pattern: "inbox/meetings/*.json", Kind: KindMeeting, Enabled: true}
}

func TestMeetingRuleTiesPeopleAndProject(t *testing.T) {
	fixture := newRuled(t, meetingRule())
	fixture.dossier.Write("inbox/meetings/kickoff.json", meetingDocument)
	fixture.twoPasses()
	if !fixture.dossier.Exists("projects/Atlas/kickoff.json") {
		t.Fatalf("not filed: %+v", fixture.latest())
	}
	for query, wanted := range map[string]int{
		`SELECT COUNT(*) FROM people`:        3,
		`SELECT COUNT(*) FROM file_people`:   3,
		`SELECT COUNT(*) FROM file_projects`: 1,
		`SELECT COUNT(*) FROM people WHERE first_name = 'Alan' AND last_name = 'Turing'`: 1,
	} {
		if count := fixture.dossier.Count(query); count != wanted {
			t.Errorf("%s = %d, want %d", query, count, wanted)
		}
	}
	if latest := fixture.latest(); latest.Status != runProcessed || len(latest.People) != 3 || len(latest.Projects) != 1 {
		t.Errorf("history is %+v", latest)
	}
}

func TestPersonHoldsFiveAddresses(t *testing.T) {
	fixture := newInbox(t)
	catalog := fixture.dossier.Session.Catalog
	for _, address := range []string{"1", "2", "3", "4", "5", "6"} {
		reference := personReference{firstName: "Ada", lastName: "Lovelace", emails: []string{address + "@example.com"}}
		if _, err := savePerson(catalog, reference); err != nil {
			t.Fatal(err)
		}
	}
	if people, emails := fixture.dossier.Count(`SELECT COUNT(*) FROM people`), fixture.dossier.Count(`SELECT COUNT(*) FROM person_emails`); people != 1 || emails != 5 {
		t.Errorf("%d people with %d addresses, want 1 with 5", people, emails)
	}
}

func TestFileWithoutDestinationKeepsItsPeopleUntilFiled(t *testing.T) {
	fixture := newRuled(t, meetingRule())
	fixture.dossier.Mkdir("reference")
	fixture.dossier.Write("inbox/meetings/other.json", `{"attendees":["Ada Lovelace"],"tags":["weekly"]}`)
	fixture.twoPasses()
	items, err := fixture.service.ListReview()
	if err != nil || len(items) != 1 || items[0].ReasonCode != ReasonNoDestination {
		t.Fatalf("review is %+v (%v)", items, err)
	}
	mutation := domain.Mutation{WorkspaceID: fixture.dossier.Session.WorkspaceID, IdempotencyKey: "file"}
	if _, err := fixture.service.FileItems(mutation, []FilingRequest{{ItemID: items[0].ID, FolderPath: "reference"}}); err != nil {
		t.Fatal(err)
	}
	if count := fixture.dossier.Count(`SELECT COUNT(*) FROM file_people`); count != 1 {
		t.Errorf("%d people tied after filing", count)
	}
}

func TestScriptRuleAndReprocess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "process.sh")
	write := func(body string) {
		if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("echo boom >&2; exit 1")
	fixture := newRuled(t, Rule{Name: "Script", Pattern: "**/*.txt", Kind: KindScript, Command: script, Enabled: true})
	fixture.dossier.Write("inbox/notes/a.txt", "hello")
	fixture.twoPasses()
	items, _ := fixture.service.ListReview()
	if len(items) != 1 || items[0].ReasonCode != ReasonProcessingFailed || fixture.latest().Status != runFailed {
		t.Fatalf("review is %+v", items)
	}
	write(`echo '{"destination":"reference/notes","people":["Ada Lovelace"]}'`)
	if err := fixture.service.Reprocess(domain.Mutation{WorkspaceID: fixture.dossier.Session.WorkspaceID}, items[0].ID); err != nil {
		t.Fatal(err)
	}
	if !fixture.dossier.Exists("inbox/notes/a.txt") {
		t.Fatal("not returned to where it arrived")
	}
	fixture.twoPasses()
	if !fixture.dossier.Exists("reference/notes/a.txt") {
		t.Fatalf("not filed: %+v", fixture.latest())
	}
}

func TestInstructionsRuleRunsTheAgentWithoutTools(t *testing.T) {
	folder := t.TempDir()
	agent := filepath.Join(folder, "agent.sh")
	arguments := filepath.Join(folder, "arguments")
	body := "#!/bin/sh\nprintf '%s|' \"$@\" > " + arguments + "\ncat > /dev/null\necho 'Sure: {\"projects\":[\"Atlas\"]}'\n"
	if err := os.WriteFile(agent, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := newRuled(t, Rule{Name: "Ask", Pattern: "*.md", Kind: KindInstructions, Instructions: "Find the project", Command: agent, Enabled: true})
	fixture.dossier.Write("inbox/plan.md", "# Plan\n")
	fixture.twoPasses()
	if !fixture.dossier.Exists("projects/Atlas/plan.md") {
		t.Fatalf("not filed: %+v", fixture.latest())
	}
	passed, err := os.ReadFile(arguments)
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{"--tools||", "Find the project", "--strict-mcp-config"} {
		if !strings.Contains(string(passed), wanted) {
			t.Errorf("the agent did not get %q: %s", wanted, passed)
		}
	}
}

func TestRuleCommandInsideTheDossierIsRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dossier")
	dossier := sessiontest.New(t, sessiontest.AtRoot(root))
	absolute := dossier.Write("tools/run.sh", "#!/bin/sh\n")
	if err := os.Chmod(absolute, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkCommand(dossier.Session.Root, absolute); err == nil {
		t.Error("a program inside the dossier was accepted")
	}
}

func TestInboxIsCheckedInTheBackground(t *testing.T) {
	fixture := newRuled(t, meetingRule())
	fixture.service.poll = 10 * time.Millisecond
	fixture.service.Start(fixture.dossier.Session)
	defer fixture.service.Stop(fixture.dossier.Session)
	// Let the pass of Start finish: nothing announces the file written next.
	time.Sleep(50 * time.Millisecond)
	fixture.dossier.Write("inbox/meetings/late.json", meetingDocument)
	deadline := time.Now().Add(5 * time.Second)
	for !fixture.dossier.Exists("projects/Atlas/late.json") {
		if time.Now().After(deadline) {
			t.Fatal("the file was not picked up")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
