package ask

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dossier/src/shared/llm"
	"dossier/src/shared/sessiontest"
)

func open(t *testing.T) (*sessiontest.Dossier, *toolbox) {
	t.Helper()
	dossier := sessiontest.New(t)
	tools, err := openToolbox(context.Background(), dossier.Session)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tools.close)
	return dossier, tools
}

func call(tools *toolbox, name string, key string, value string) string {
	result, _ := tools.call(context.Background(), name, map[string]any{key: value})
	return result
}

func TestTheToolsOnlyRead(t *testing.T) {
	dossier, tools := open(t)
	if _, err := dossier.Session.Catalog.Exec(`INSERT INTO projects (id, display_name) VALUES ('p', 'Atlas')`); err != nil {
		t.Fatal(err)
	}
	if result := call(tools, "query_database", "sql", "SELECT display_name FROM projects;"); !strings.Contains(result, "Atlas") {
		t.Fatal(result)
	}
	for _, statement := range []string{
		"DELETE FROM projects", "ATTACH DATABASE ':memory:' AS other", "PRAGMA query_only=0",
		"WITH x AS (SELECT 1) DELETE FROM projects", "SELECT 1; ATTACH DATABASE ':memory:' AS other; SELECT * FROM other.sqlite_master",
		"SELECT 1; DELETE FROM projects",
	} {
		call(tools, "query_database", "sql", statement)
	}
	if count := dossier.Count(`SELECT COUNT(*) FROM projects`); count != 1 {
		t.Fatal("the database was changed")
	}
	var attached int
	rows, err := tools.pinned.QueryContext(context.Background(), `PRAGMA database_list`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		attached++
	}
	rows.Close()
	if attached != 1 {
		t.Fatal("another database was attached", attached)
	}
}

func TestTheJournalIsSearchedAndOnlyShownFilesAreRead(t *testing.T) {
	dossier, tools := open(t)
	dossier.Write("∞/journal/2026/December/22/standup.md", "We discussed the Coupa loader.")
	dossier.Write("notes/a.md", "A plain note.")
	dossier.Write(".env", "SECRET=1")
	if result := call(tools, "search_journal", "words", "coupa loader"); !strings.Contains(result, "standup.md") {
		t.Fatal(result)
	}
	if result := call(tools, "read_file", "path", "notes/a.md"); !strings.Contains(result, "A plain note") {
		t.Fatal(result)
	}
	for _, path := range []string{".env", "../outside", "/etc/hosts", "∞/journal/../../.env"} {
		if result := call(tools, "read_file", "path", path); !strings.Contains(result, "error") {
			t.Errorf("%s was read: %s", path, result)
		}
	}
}

func TestAskRunsTheToolsOfALocalModel(t *testing.T) {
	dossier := sessiontest.New(t)
	dossier.Write("∞/journal/2026/December/22/standup.md", "We discussed the Coupa loader.")
	asked := 0
	ollama := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var reply any
		switch request.URL.Path {
		case "/api/tags":
			reply = map[string]any{"models": []any{map[string]any{"name": "local:1"}, map[string]any{"name": "big:cloud"},
				map[string]any{"name": "far:1", "remote_host": "https://example.com"}}}
		case "/api/show":
			reply = map[string]any{"capabilities": []string{"tools"}}
		default:
			asked++
			reply = map[string]any{"message": map[string]any{"role": "assistant", "content": "See ∞/journal/2026/December/22/standup.md"}}
			if asked == 1 {
				reply = map[string]any{"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"function": map[string]any{"name": "search_journal", "arguments": map[string]any{"words": "coupa"}}}}}}
			}
		}
		_ = json.NewEncoder(writer).Encode(reply)
	}))
	defer ollama.Close()
	service := NewService(dossier.Holder, dossier.Device)
	ctx := context.Background()
	if err := llm.Save(dossier.Device.For(dossier.Session.WorkspaceID), llm.RoleAsk, llm.Choice{Provider: llm.Ollama, Address: ollama.URL}); err != nil {
		t.Fatal(err)
	}
	setup, err := service.Setup(ctx)
	if err != nil || len(setup.Models) != 1 || setup.Model != "" {
		t.Fatalf("%+v %v", setup, err)
	}
	if err := service.SetModel(ctx, "big:cloud"); err == nil {
		t.Fatal("a cloud model was accepted")
	}
	if err := service.SetModel(ctx, "local:1"); err != nil {
		t.Fatal(err)
	}
	answer, err := service.Ask(ctx, "What about Coupa?", nil, "")
	if err != nil || len(answer.Searches) != 1 || len(answer.Files) != 1 {
		t.Fatalf("%+v %v", answer, err)
	}
}

func TestTheAgentOnlyCreatesNewFilesWhereItMay(t *testing.T) {
	dossier, tools := open(t)
	dossier.Write("projects/a/note.md", "kept")
	tools.folder = "projects/a"
	create := func(path string) string {
		result, _ := tools.call(context.Background(), "create_file", map[string]any{"path": path, "content": "x"})
		return result
	}
	for _, path := range []string{"sandbox/research/report.md", "projects/a/summary.md"} {
		if result := create(path); !strings.Contains(result, "created") || !dossier.Exists(path) {
			t.Error(path, result)
		}
	}
	for _, path := range []string{"projects/a/note.md", "projects/b/x.md", "x.md", "agents.md", "projects/a/.env", "projects/a/_.md",
		"projects/a/run.sh", "../x.md", "sandbox/../x.md", "∞/journal/x.md"} {
		if result := create(path); !strings.Contains(result, "error") {
			t.Error("allowed:", path, result)
		}
	}
	if dossier.Read("projects/a/note.md") != "kept" {
		t.Error("a file was changed")
	}
	if result := call(tools, "list_folder", "path", "sandbox"); strings.Contains(result, "research") {
		t.Error("the sandbox was listed from outside it", result)
	}
}
