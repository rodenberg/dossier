// Package feeds writes the data feeds of a dossier: JSON files under
// "∞/feeds" that other tools read. They are derived from the catalog, so they
// are rewritten whenever it changes and after every index run. The folder they
// are in is never indexed.
package feeds

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Folder is where the feeds are, inside the capture folder.
const Folder = "feeds"

// settleDelay gathers the changes of one command into one export.
const settleDelay = 500 * time.Millisecond

// writtenSetting holds the digest of each feed as this Mac last made it. A feed
// is written again only when these records change, so that two Macs do not
// keep replacing each other's.
const writtenSetting = "feeds.written"

// Catalog is what the feeds are made from.
type Catalog interface {
	EntitiesOf(current *session.Session) ([]domain.Entity, error)
	TagsOf(current *session.Session) ([]domain.Tag, error)
	ProjectsOf(current *session.Session) ([]domain.Project, error)
	TodosOf(current *session.Session) ([]domain.Todo, error)
}

// Service writes the feeds of the open dossier.
type Service struct {
	holder  *session.Holder
	catalog Catalog

	// writing lets one export run at a time.
	writing sync.Mutex
	pending sync.Mutex
	timer   *time.Timer
}

// NewService builds the feed writer.
func NewService(holder *session.Holder, catalog Catalog) *Service {
	return &Service{holder: holder, catalog: catalog}
}

// Schedule exports the open dossier shortly. It returns at once, so it is safe
// to call from an event handler.
//
//wails:ignore
func (service *Service) Schedule() {
	service.pending.Lock()
	defer service.pending.Unlock()
	if service.timer != nil {
		service.timer.Stop()
	}
	service.timer = time.AfterFunc(settleDelay, func() {
		if current := service.holder.Peek(); current != nil {
			service.Export(current)
		}
	})
}

// Export writes every feed whose content changed.
//
//wails:ignore
func (service *Service) Export(current *session.Session) {
	if current.RequireWritable() != nil || current.Online() != nil {
		return
	}
	service.writing.Lock()
	defer service.writing.Unlock()
	if err := service.export(current, true); err != nil {
		slog.Warn("writing the data feeds", "error", err.Error())
	}
}

// Absorb takes the present records as written, without writing them: the Mac
// they were changed on writes the feeds.
//
//wails:ignore
func (service *Service) Absorb(current *session.Session) {
	service.writing.Lock()
	defer service.writing.Unlock()
	if err := service.export(current, false); err != nil {
		slog.Warn("reading the data feeds", "error", err.Error())
	}
}

type entityRecord struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	ParentID string `json:"parentId"`
	Color    string `json:"color"`
	Default  bool   `json:"default"`
	Archived bool   `json:"archived"`
}

type tagRecord struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Label string `json:"label"`
	Color string `json:"color"`
}

type entityReference struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type projectRecord struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Path            string           `json:"path"`
	Entity          *entityReference `json:"entity"`
	Personal        bool             `json:"personal"`
	Status          string           `json:"status"`
	Priority        string           `json:"priority"`
	Ticket          string           `json:"ticket"`
	CodeFolder      string           `json:"codeFolder"`
	ConfluenceSpace string           `json:"confluenceSpace"`
	Tags            []string         `json:"tags"`
	Aliases         []string         `json:"aliases"`
	Custom          map[string]any   `json:"custom"`
	// Detached tells the folder of the project is missing.
	Detached bool `json:"detached"`
}

type todoRecord struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Owner          string `json:"owner"`
	Status         string `json:"status"`
	CreatedAt      string `json:"createdAt"`
	ClosedAt       string `json:"closedAt"`
	MeetingID      string `json:"meetingId"`
	Meeting        string `json:"meeting"`
	MeetingStarted string `json:"meetingStarted"`
}

func (service *Service) export(current *session.Session, publish bool) error {
	entities, err := service.catalog.EntitiesOf(current)
	if err != nil {
		return err
	}
	tags, err := service.catalog.TagsOf(current)
	if err != nil {
		return err
	}
	projects, err := service.catalog.ProjectsOf(current)
	if err != nil {
		return err
	}

	todos, err := service.catalog.TodosOf(current)
	if err != nil {
		return err
	}
	todoRecords := make([]todoRecord, 0, len(todos))
	for _, todo := range todos {
		todoRecords = append(todoRecords, todoRecord{ID: todo.ID, Title: todo.Title, Owner: todo.Owner, Status: todo.Status,
			CreatedAt: todo.CreatedAt, ClosedAt: todo.ClosedAt, MeetingID: todo.MeetingID, Meeting: todo.MeetingName,
			MeetingStarted: todo.MeetingStarted})
	}

	entityRecords := make([]entityRecord, 0, len(entities))
	for _, entity := range entities {
		entityRecords = append(entityRecords, entityRecord{ID: entity.ID, Key: entity.OrgKey, Name: entity.Name,
			ParentID: entity.ParentID, Color: entity.Color, Default: entity.IsDefault, Archived: entity.Archived})
	}
	tagRecords := make([]tagRecord, 0, len(tags))
	for _, tag := range tags {
		tagRecords = append(tagRecords, tagRecord{ID: tag.ID, Key: tag.Key, Label: tag.Label, Color: tag.Color})
	}
	projectRecords := make([]projectRecord, 0, len(projects))
	for _, project := range projects {
		record := projectRecord{ID: project.ID, Name: project.DisplayName, Path: project.RootPath,
			Personal: project.Personal, Status: project.Status, Priority: project.Priority, Ticket: project.Ticket,
			CodeFolder: project.Repo, ConfluenceSpace: project.Confluence, Detached: project.Detached,
			Tags: []string{}, Aliases: append([]string{}, project.Aliases...), Custom: map[string]any{}}
		if project.Entity != nil {
			record.Entity = &entityReference{ID: project.Entity.ID, Key: project.Entity.OrgKey, Name: project.Entity.Name}
		}
		for _, tag := range project.Tags {
			record.Tags = append(record.Tags, tag.Key)
		}
		for key, value := range project.Custom {
			record.Custom[key] = value
		}
		projectRecords = append(projectRecords, record)
	}

	folder := filepath.Join(current.Root, visibility.CaptureFolder, Folder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	written := map[string]string{}
	preferences.JSON(current.Settings, writtenSetting, &written)
	// Feeds that are there before this Mac made any may be another Mac's: they
	// stay until something changes here.
	adopt := len(written) == 0
	var problems []error
	changed := false
	for _, feed := range []struct {
		name  string
		value any
	}{
		{"entities.json", map[string]any{"entities": entityRecords}},
		{"tags.json", map[string]any{"tags": tagRecords}},
		{"projects.json", map[string]any{"projects": projectRecords}},
		{"todo.json", map[string]any{"todos": todoRecords}},
	} {
		content, err := encode(feed.value)
		if err != nil {
			return err
		}
		path, digest := filepath.Join(folder, feed.name), atomicfile.SHA256(content)
		_, err = os.Lstat(path)
		missing := errors.Is(err, fs.ErrNotExist)
		if publish && (missing || written[feed.name] != digest && !adopt) {
			if err := write(path, content); err != nil {
				problems = append(problems, err)
				continue
			}
		}
		changed = changed || written[feed.name] != digest
		written[feed.name] = digest
	}
	if changed {
		problems = append(problems, preferences.SetJSON(current.Settings, writtenSetting, written))
	}
	return errors.Join(problems...)
}

func encode(value any) ([]byte, error) {
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(value)
	return content.Bytes(), err
}

// write publishes one feed, and leaves a file that already says the same alone
// so that nothing is synced for no reason.
func write(path string, content []byte) error {
	existing, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return atomicfile.WriteNew(path, content)
	case err != nil:
		return err
	case bytes.Equal(existing, content):
		return nil
	}
	return atomicfile.Replace(path, content, atomicfile.SHA256(existing))
}
