package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/sessiontest"
)

type memory map[string]string

func (store memory) Set(account, secret string) error { store[account] = secret; return nil }
func (store memory) Delete(account string)            { delete(store, account) }
func (store memory) Get(account string) (string, error) {
	if secret, found := store[account]; found {
		return secret, nil
	}
	return "", errors.New("none")
}

func TestPagesKeepTheirShape(t *testing.T) {
	for _, storage := range []string{
		`<h2>Plan</h2><p local-id="a">We <strong>ship</strong> the <em>loader</em> &amp; test_it *now* [maybe].</p>`,
		`<ul><li><p>one</p><ul><li><p>nested</p></li></ul></li><li><p>two</p></li></ul>`,
		`<table><tbody><tr><th><p>Name</p></th><th><p>Owner</p></th></tr><tr><td><p>a|b</p></td><td><p><a href="https://example.com">me</a></p></td></tr></tbody></table>`,
		`<p># not a heading</p><p>1. not a list</p><blockquote><p>quoted</p></blockquote>`,
	} {
		if markdown, editable := toMarkdown(storage); !editable {
			t.Errorf("%s\nbecame\n%s", storage, markdown)
		}
	}
	for _, storage := range []string{
		`<ac:structured-macro ac:name="info"><ac:rich-text-body><p>Careful</p></ac:rich-text-body></ac:structured-macro>`,
		`<p><span style="color: red">red</span></p>`,
		`<table><tbody><tr><td><p>no headings</p></td></tr></tbody></table>`,
		`<p><ac:image><ri:attachment ri:filename="a.png"/></ac:image></p>`,
	} {
		if markdown, editable := toMarkdown(storage); editable {
			t.Errorf("%s would be written back as\n%s", storage, markdown)
		}
	}
}

func TestPullAndPushNeverOverwriteTheOtherSide(t *testing.T) {
	dossier := sessiontest.New(t)
	number, text, sent := 1, "<p>first</p>", ""
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if user, token, _ := request.BasicAuth(); user != "me@example.com" || token != "test-token-123" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		page := map[string]any{"id": "9", "title": "Design: loader", "version": map[string]any{"number": number},
			"body": map[string]any{"storage": map[string]any{"value": text}}}
		switch {
		case request.URL.Path == "/wiki/api/v2/spaces":
			_ = json.NewEncoder(writer).Encode(map[string]any{"results": []any{map[string]any{"id": "1"}}})
		case request.URL.Path == "/wiki/api/v2/spaces/1/pages":
			_ = json.NewEncoder(writer).Encode(map[string]any{"results": []any{page}})
		case request.Method == http.MethodPut:
			var update struct {
				Body    struct{ Value string }
				Version struct{ Number int }
			}
			_ = json.NewDecoder(request.Body).Decode(&update)
			number, sent = update.Version.Number, update.Body.Value
			text = sent
			_ = json.NewEncoder(writer).Encode(map[string]any{"id": "9", "version": map[string]any{"number": number}})
		default:
			_ = json.NewEncoder(writer).Encode(page)
		}
	}))
	defer server.Close()
	for _, statement := range []string{
		`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('work', 'work', 'Work', 'work', '#000000')`,
		`INSERT OR IGNORE INTO folders (id, parent_id, path, path_key) VALUES ('top', NULL, '', '')`,
		`INSERT INTO folders (id, parent_id, path, path_key) SELECT 'atlas-folder', id, 'projects/Atlas', 'projects/atlas' FROM folders WHERE path = ''`,
		`INSERT INTO projects (id, root_folder_id, display_name, entity_id, confluence_space) VALUES ('atlas', 'atlas-folder', 'Atlas', 'work', 'ENG')`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	dossier.Write("projects/Atlas/notes.md", "mine")
	service := NewService(dossier.Holder, memory{})
	service.http = server.Client()
	mutation := func() domain.Mutation { return domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID} }
	ctx := context.Background()
	if err := service.SaveSystem(mutation(), System{EntityID: "work", BaseURL: server.URL + "/wiki", Account: "me@example.com"}, "test-token-123"); err != nil {
		t.Fatal(err)
	}
	const path = "projects/Atlas/confluence/Design- loader.md"
	pull := func() Pulled {
		t.Helper()
		result, err := service.Pull(ctx, mutation(), "atlas")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := pull(); result.Created != 1 || !strings.HasSuffix(dossier.Read(path), "first\n") {
		t.Fatalf("%+v", result)
	}
	if err := service.Push(ctx, mutation(), path); err == nil || sent != "" {
		t.Fatal("an unchanged note was sent")
	}
	dossier.Write(path, strings.Replace(dossier.Read(path), "first\n", "first, **edited**\n", 1))
	if err := service.Push(ctx, mutation(), path); err != nil || number != 2 || !strings.Contains(sent, "<strong>edited</strong>") {
		t.Fatal(err, number, sent)
	}
	if note, err := service.Note(path); err != nil || !note.Pulled || note.Edited || !note.Editable {
		t.Fatalf("%+v %v", note, err)
	}
	// Changed there only: the note follows.
	number, text = 3, "<p>theirs</p>"
	if result := pull(); result.Updated != 1 || !strings.Contains(dossier.Read(path), "theirs") {
		t.Fatalf("%+v", result)
	}
	// Changed on both sides: neither is replaced.
	dossier.Write(path, strings.Replace(dossier.Read(path), "theirs", "ours", 1))
	number, text, sent = 4, "<p>newer</p>", ""
	if result := pull(); len(result.Conflicts) != 1 || !strings.Contains(dossier.Read(path), "ours") {
		t.Fatalf("%+v", result)
	}
	if err := service.Push(ctx, mutation(), path); err == nil || sent != "" {
		t.Fatal("a newer page was replaced")
	}
}
