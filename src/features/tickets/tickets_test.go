package tickets

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

type memory map[string]string

func (store memory) Set(account, secret string) error { store[account] = secret; return nil }
func (store memory) Delete(account string)            { delete(store, account) }
func (store memory) Get(account string) (string, error) {
	if secret, ok := store[account]; ok {
		return secret, nil
	}
	return "", errors.New("none")
}

// writer stands in for the catalog, which owns the _.md.
type writer struct{ path string }

func (file writer) WriteRootMetadata(_ *session.Session, _ string, key string, value any) error {
	content, err := os.ReadFile(file.path)
	if err != nil {
		return err
	}
	document, err := frontmatter.Parse(content)
	if err != nil {
		return err
	}
	if value == nil {
		document.Delete(key)
	} else if err := document.Set(key, value); err != nil {
		return err
	}
	if content, err = document.Bytes(); err != nil {
		return err
	}
	return os.WriteFile(file.path, content, 0o600)
}

func TestTheTicketOfAProjectIsReadIntoItsSidecar(t *testing.T) {
	dossier := sessiontest.New(t)
	dossier.Mkdir("projects/Atlas")
	sidecar := dossier.Write("projects/Atlas/_.md", "---\nticket: \"ENG-1\"\nmine: kept\n---\nbody\n")
	for _, statement := range []string{
		`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('work', 'work', 'Work', 'work', '#000000')`,
		`INSERT OR IGNORE INTO folders (id, parent_id, path, path_key) VALUES ('top', NULL, '', '')`,
		`INSERT INTO folders (id, parent_id, path, path_key) SELECT 'atlas-folder', id, 'projects/Atlas', 'projects/atlas' FROM folders WHERE path = ''`,
		`INSERT INTO projects (id, root_folder_id, display_name, entity_id, ticket) VALUES ('atlas', 'atlas-folder', 'Atlas', 'work', '[eng-1]')`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var asked struct {
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(request.Body).Decode(&asked)
		var issue any
		if asked.Variables["id"] == "ENG-1" {
			issue = map[string]any{"title": "Loader", "url": "https://linear.app/x/ENG-1", "description": "Line one\nLine two",
				"state": map[string]any{"name": "In progress"}}
		}
		_ = json.NewEncoder(response).Encode(map[string]any{"data": map[string]any{"issue": issue}})
	}))
	defer server.Close()
	service := NewService(dossier.Holder, writer{sidecar})
	service.secrets, service.linearAddress = memory{}, server.URL
	mutation := func() domain.Mutation { return domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID} }

	if _, err := service.Sync(context.Background(), mutation(), "atlas"); err == nil {
		t.Fatal("read without a ticket system")
	}
	if err := service.SaveSystem(mutation(), System{EntityID: "work", Provider: ProviderLinear}, "lin_api_test123"); err != nil {
		t.Fatal(err)
	}
	// The project's entity sits inside the one with the ticket system.
	for _, statement := range []string{
		`INSERT INTO entities (id, org_key, name, name_key, color, parent_id) VALUES ('team', 'team', 'Team', 'team', '#000000', 'work')`,
		`UPDATE projects SET entity_id = 'team' WHERE id = 'atlas'`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if entities, err := service.Entities(); err != nil || len(entities) != 2 {
		t.Fatal(entities, err)
	}
	if _, err := service.Sync(context.Background(), mutation(), "atlas"); err != nil {
		t.Fatal(err)
	}
	details, err := service.Details("atlas")
	if err != nil || details.Title != "Loader" || details.Status != "In progress" || details.Description != "Line one\nLine two" {
		t.Fatalf("%+v %v", details, err)
	}
	if content := dossier.Read("projects/Atlas/_.md"); !strings.Contains(content, "mine: kept") || !strings.Contains(content, "body") {
		t.Fatal(content)
	}

	// Another ticket that cannot be read does not leave the old one behind.
	if _, err := dossier.Session.Catalog.Exec(`UPDATE projects SET ticket = 'ENG-2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Sync(context.Background(), mutation(), "atlas"); err == nil {
		t.Fatal("an unknown ticket was read")
	}
	if strings.Contains(dossier.Read("projects/Atlas/_.md"), detailsKey) {
		t.Error("stale details stayed")
	}
	if err := service.SaveSystem(mutation(), System{EntityID: "work", Provider: ProviderJira, BaseURL: "http://insecure.example",
		Account: "a@b.c"}, ""); err == nil {
		t.Error("an insecure site was accepted")
	}
}

func TestAJiraIssueIsRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if _, token, _ := request.BasicAuth(); token != "secret" || request.URL.Path != "/rest/api/2/issue/ES-785" {
			response.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = response.Write([]byte(`{"key":"ES-785","fields":{"summary":"Warehouse","description":"Text","labels":["a","b"],
			"updated":"2026-12-22T09:00:00.000-0600","status":{"name":"Open"},"assignee":null}}`))
	}))
	defer server.Close()
	details, err := jira(context.Background(), System{BaseURL: server.URL}, "secret", "ES-785")
	if err != nil || details.Title != "Warehouse" || details.Labels != "a b" || details.Updated != "2026-12-22T15:00:00Z" ||
		details.URL != server.URL+"/browse/ES-785" {
		t.Fatalf("%+v %v", details, err)
	}
	if _, err := jira(context.Background(), System{BaseURL: server.URL}, "secret", "ES-1"); err == nil {
		t.Fatal("a missing issue was read")
	}
}
