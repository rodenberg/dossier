// Package confluence pulls the pages of a project's space into notes and
// writes an edited note back. Neither side ever silently overwrites the other.
package confluence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/logbook"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// folderName is the folder of a project that holds its pulled pages.
const folderName = "confluence"

var spaceKey = regexp.MustCompile(`^~?[A-Za-z0-9]{1,255}$`)

// Secrets keeps access tokens out of the databases.
type Secrets interface {
	Set(account string, secret string) error
	Get(account string) (string, error)
	Delete(account string)
}

// Service is bound to the frontend as Confluence.
type Service struct {
	holder  *session.Holder
	secrets Secrets
	http    *http.Client
}

// NewService returns the Confluence service.
func NewService(holder *session.Holder, secrets Secrets) *Service {
	return &Service{holder: holder, secrets: secrets,
		http: &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
			// The token goes to the registered site only.
			return http.ErrUseLastResponse
		}}}
}

// Pulled tells what a pull did.
type Pulled struct {
	Folder    string `json:"folder"`
	Created   int    `json:"created"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
	// Conflicts are pages changed both here and there; they were left alone.
	Conflicts []string `json:"conflicts"`
}

// Note tells whether a file is a pulled page and whether it can be sent back.
type Note struct {
	Pulled   bool `json:"pulled"`
	Editable bool `json:"editable"`
	Edited   bool `json:"edited"`
}

type project struct{ entityID, space, root string }

const projectQuery = `SELECT COALESCE(p.entity_id, ''), COALESCE(p.confluence_space, ''), f.path FROM projects p
	JOIN folders f ON f.id = p.root_folder_id`

func (service *Service) site(current *session.Session, found project) (client, error) {
	system, err := inherited(current, found.entityID)
	if err != nil {
		return client{}, err
	}
	if system.BaseURL == "" {
		return client{}, errors.New("the entity of this project has no Confluence site")
	}
	// The catalog is a file: check what it says before a token goes there.
	if err := validate(&system); err != nil {
		return client{}, err
	}
	token, err := service.secrets.Get(account(current, system))
	if err != nil {
		return client{}, errors.New("enter the Confluence API token again")
	}
	return client{http: service.http, system: system, token: token}, nil
}

// Pull reads the pages of a project's space into its "confluence" folder.
func (service *Service) Pull(ctx context.Context, mutation domain.Mutation, projectID string) (Pulled, error) {
	result := Pulled{Conflicts: []string{}}
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return result, err
	}
	var found project
	err = current.Catalog.QueryRow(projectQuery+` WHERE p.id = ?`, projectID).Scan(&found.entityID, &found.space, &found.root)
	if errors.Is(err, sql.ErrNoRows) {
		return result, failures.New(failures.KindNotFound, "This project has no folder.")
	}
	if err != nil {
		return result, err
	}
	failed := func(err error) error {
		logbook.Add(current.Local, logbook.Confluence, "Not pulled "+found.space+": "+err.Error())
		return failures.New(failures.KindUnavailable, "The pages were not pulled: "+err.Error()+".")
	}
	if !spaceKey.MatchString(found.space) {
		return result, failed(errors.New("enter the key of the space, such as ENG"))
	}
	site, err := service.site(current, found)
	if err != nil {
		return result, failed(err)
	}
	pages, err := site.pages(ctx, found.space)
	if err != nil {
		return result, failed(err)
	}
	result.Folder = pathkeys.Join(found.root, folderName)
	if err := makeFolder(current, result.Folder); err != nil {
		return result, failed(err)
	}
	notes, err := pulled(current, result.Folder)
	if err != nil {
		return result, failed(err)
	}
	for _, remote := range pages {
		if err := keep(current, remote, notes, &result); err != nil {
			return result, failed(err)
		}
	}
	logbook.Add(current.Local, logbook.Confluence, fmt.Sprintf("Pulled %s: %d new, %d updated, %d left alone",
		found.space, result.Created, result.Updated, len(result.Conflicts)))
	return result, nil
}

func makeFolder(current *session.Session, relative string) error {
	absolute, err := current.Absolute(relative)
	if err != nil {
		return err
	}
	information, err := os.Lstat(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return atomicfile.MakeDirectory(absolute)
	}
	if err == nil && !information.IsDir() {
		return errors.New("something else is called \"" + folderName + "\" in this project")
	}
	return err
}

// keep writes one page, unless its note holds edits the page would replace.
func keep(current *session.Session, remote page, notes map[string]note, result *Pulled) error {
	existing, known := notes[remote.ID]
	if known && remote.Version.Number == existing.version {
		result.Unchanged++
		return nil
	}
	markdown, editable := toMarkdown(remote.Body.Storage.Value)
	content := render(remote.ID, remote.Version.Number, markdown, editable)
	if known {
		if existing.edited() {
			result.Conflicts = append(result.Conflicts, remote.Title)
			return nil
		}
		absolute, err := current.Absolute(existing.path)
		if err != nil {
			return err
		}
		result.Updated++
		return atomicfile.Replace(absolute, content, atomicfile.SHA256(existing.content))
	}
	for _, name := range []string{fileName(remote.Title), fileName(remote.Title) + " (" + fileName(remote.ID) + ")"} {
		absolute, err := current.Absolute(pathkeys.Join(result.Folder, name+".md"))
		if err != nil {
			return err
		}
		// Another file of that name, the user's own or not, stays.
		if _, err := os.Lstat(absolute); err == nil {
			continue
		}
		result.Created++
		return atomicfile.WriteNew(absolute, content)
	}
	result.Conflicts = append(result.Conflicts, remote.Title)
	return nil
}

// Note tells what a file is to Confluence.
func (service *Service) Note(path string) (Note, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Note{}, err
	}
	found, ok := readNote(current, path)
	if !ok {
		return Note{}, nil
	}
	return Note{Pulled: true, Editable: found.editable, Edited: found.edited()}, nil
}

// projectHolding is the project whose folder a path is in.
func projectHolding(current *session.Session, path string) (project, error) {
	rows, err := current.Catalog.Query(projectQuery)
	if err != nil {
		return project{}, err
	}
	defer rows.Close()
	var best project
	for rows.Next() {
		var found project
		if err := rows.Scan(&found.entityID, &found.space, &found.root); err != nil {
			return project{}, err
		}
		if strings.HasPrefix(path, found.root+"/") && len(found.root) > len(best.root) {
			best = found
		}
	}
	if best.root == "" {
		return best, errors.New("this note is not inside a project")
	}
	return best, rows.Err()
}

// Push replaces a page with the edited text of its note. It is refused when
// the page changed in Confluence, or holds what Markdown cannot keep.
func (service *Service) Push(ctx context.Context, mutation domain.Mutation, path string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	failed := func(err error) error {
		logbook.Add(current.Local, logbook.Confluence, "Not updated "+path+": "+err.Error())
		return failures.New(failures.KindUnavailable, "Confluence was not updated: "+err.Error()+".")
	}
	found, ok := readNote(current, path)
	if !ok {
		return failed(errors.New("this note was not pulled from Confluence"))
	}
	if !found.edited() {
		return failed(errors.New("the text has not changed"))
	}
	owner, err := projectHolding(current, path)
	if err != nil {
		return failed(err)
	}
	site, err := service.site(current, owner)
	if err != nil {
		return failed(err)
	}
	remote, err := site.page(ctx, found.page)
	if err != nil {
		return failed(err)
	}
	if remote.Version.Number != found.version {
		return failed(errors.New("the page changed in Confluence since it was pulled; move this note aside and pull again"))
	}
	// Judged by the page itself, not by what the note says about it.
	if _, editable := toMarkdown(remote.Body.Storage.Value); !editable {
		return failed(errors.New("the page uses macros or formatting an update would remove; edit it in Confluence"))
	}
	storage, err := toStorage(found.body)
	if err != nil {
		return failed(err)
	}
	updated, err := site.update(ctx, remote, storage)
	if err != nil {
		return failed(err)
	}
	absolute, err := current.Absolute(path)
	if err != nil {
		return err
	}
	content := render(found.page, updated.Version.Number, found.body, true)
	if err := atomicfile.Replace(absolute, content, atomicfile.SHA256(found.content)); err != nil {
		return failed(errors.New("the page was updated, but the note changed meanwhile; move it aside and pull again"))
	}
	logbook.Add(current.Local, logbook.Confluence, "Updated "+remote.Title)
	return nil
}
