package intake

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/mentions"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// meetingFile is the JSON a meeting recorder writes.
type meetingFile struct {
	Name       string   `json:"meetingName"`
	Calendar   string   `json:"calendar"`
	Start      string   `json:"start"`
	End        string   `json:"end"`
	Tags       []string `json:"tags"`
	Projects   []string `json:"projects"`
	Recipients []any    `json:"recipients"`
	Journal    string   `json:"journal"`
}

// meeting is a parsed meeting file.
type meeting struct {
	meetingFile
	start, end time.Time
}

func parseMeeting(content []byte) (meeting, error) {
	var parsed meeting
	if err := json.Unmarshal(content, &parsed.meetingFile); err != nil {
		return parsed, fmt.Errorf("it is not valid meeting JSON: %w", err)
	}
	var err error
	if parsed.start, err = time.Parse(time.RFC3339, parsed.Start); err != nil {
		return parsed, errors.New("it has no usable \"start\" time")
	}
	parsed.end, _ = time.Parse(time.RFC3339, parsed.End)
	if parsed.Name = strings.TrimSpace(parsed.Name); parsed.Name == "" {
		return parsed, errors.New("it has no \"meetingName\"")
	}
	return parsed, nil
}

// references splits the tags of a meeting: "@name" names a project, anything
// else is a tag.
func (parsed meeting) references() (tags []string, projects []string) {
	projects = append(projects, parsed.Projects...)
	for _, tag := range parsed.Tags {
		tag = strings.TrimSpace(tag)
		if name, found := strings.CutPrefix(tag, "@"); found {
			projects = append(projects, name)
		} else if tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags, projects
}

// saveMeeting records a meeting with its people, tags and projects, creating
// those that are new. Recording the same meeting again updates it.
func (service *Service) saveMeeting(current *session.Session, parsed meeting, jsonPath string, markdownPath string) (runDetails, error) {
	details := runDetails{}
	tags, projectNames := parsed.references()

	var peopleIDs []string
	for _, value := range parsed.Recipients {
		reference, ok := parsePerson(value)
		if !ok {
			continue
		}
		identifier, err := savePerson(current.Catalog, reference)
		if err != nil {
			return details, fmt.Errorf("saving a recipient: %w", err)
		}
		peopleIDs = append(peopleIDs, identifier)
		person := linkedPerson{ID: identifier, Name: strings.TrimSpace(reference.firstName + " " + reference.lastName)}
		if len(reference.emails) > 0 {
			person.Email = reference.emails[0]
		}
		details.People = append(details.People, person)
	}

	var tagIDs []string
	for _, tag := range tags {
		identifier, err := service.records.EnsureTag(current, tag)
		if err != nil {
			return details, fmt.Errorf("saving the tag %q: %w", tag, err)
		}
		if identifier != "" {
			tagIDs = append(tagIDs, identifier)
			details.Tags = append(details.Tags, tag)
		}
	}
	existing, err := service.projects.ProjectsOf(current)
	if err != nil {
		return details, err
	}
	var projectIDs []string
	for _, name := range projectNames {
		if tagged := taggedProjects(existing, name); len(tagged) > 0 {
			for _, project := range tagged {
				projectIDs = append(projectIDs, project.ID)
				details.Projects = append(details.Projects, linkedProject{ID: project.ID, Name: project.DisplayName})
			}
			continue
		}
		project, err := service.records.EnsureProject(current, name)
		if err != nil {
			// The meeting is still recorded; the name is reported.
			slog.Warn("saving a meeting project", "error", err.Error())
			details.Unmatched = append(details.Unmatched, name)
			continue
		}
		projectIDs = append(projectIDs, project.ID)
		details.Projects = append(details.Projects, linkedProject{ID: project.ID, Name: project.DisplayName})
	}
	// A plain tag that names a project ties the meeting to it too.
	if existing, err = service.projects.ProjectsOf(current); err != nil {
		return details, err
	}
	for _, tag := range tags {
		for _, project := range existing {
			if strings.EqualFold(project.DisplayName, tag) {
				projectIDs = append(projectIDs, project.ID)
				details.Projects = append(details.Projects, linkedProject{ID: project.ID, Name: project.DisplayName})
			}
		}
	}

	transaction, err := current.Catalog.Begin()
	if err != nil {
		return details, err
	}
	defer transaction.Rollback()
	startedAt := database.FormatTime(parsed.start)
	var identifier string
	if err := transaction.QueryRow(`INSERT INTO meetings (id, name, calendar, started_at, ended_at, document, json_path,
		markdown_path, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (started_at, name) DO UPDATE SET calendar = excluded.calendar, ended_at = excluded.ended_at,
		document = excluded.document, json_path = excluded.json_path, markdown_path = excluded.markdown_path RETURNING id`,
		domain.NewIdentifier(), parsed.Name, parsed.Calendar, startedAt, database.FormatTime(parsed.end), parsed.Journal,
		jsonPath, markdownPath, database.FormatTime(service.now())).Scan(&identifier); err != nil {
		return details, fmt.Errorf("saving the meeting: %w", err)
	}
	for table, links := range map[string]struct {
		column string
		ids    []string
	}{"meeting_people": {"person_id", peopleIDs}, "meeting_tags": {"tag_id", tagIDs}, "meeting_projects": {"project_id", projectIDs}} {
		if _, err := transaction.Exec(`DELETE FROM `+table+` WHERE meeting_id = ?`, identifier); err != nil {
			return details, err
		}
		for _, linked := range links.ids {
			if _, err := transaction.Exec(`INSERT OR IGNORE INTO `+table+` (meeting_id, `+links.column+`) VALUES (?, ?)`,
				identifier, linked); err != nil {
				return details, err
			}
		}
	}
	if err := transaction.Commit(); err != nil {
		return details, err
	}
	relink(current)
	return details, nil
}

// taggedProjects are the projects with the tag "@name".
func taggedProjects(projects []domain.Project, name string) []domain.Project {
	var tagged []domain.Project
	for _, project := range projects {
		for _, tag := range project.Tags {
			if mentions.TagName(tag.Key) == mentions.TagName(name) {
				tagged = append(tagged, project)
				break
			}
		}
	}
	return tagged
}

func relink(current *session.Session) {
	if err := mentions.Relink(current); err != nil {
		slog.Warn("linking mentions", "error", err.Error())
	}
}

// processMeeting records one meeting file, moves it into the journal and
// writes its journal text beside it as Markdown.
func (service *Service) processMeeting(current *session.Session, found arrival, content []byte) (string, runDetails, error) {
	parsed, err := parseMeeting(content)
	if err != nil {
		return "", runDetails{}, err
	}
	name := pathkeys.Base(found.path)
	folder := dayFolder(parsed.start)
	// The same meeting recorded again is only asked about when its text changed.
	var previous string
	recorded := current.Catalog.QueryRow(`SELECT document FROM meetings WHERE started_at = ? AND name = ?`,
		database.FormatTime(parsed.start), parsed.Name).Scan(&previous) == nil
	details, err := service.saveMeeting(current, parsed, found.path, "")
	if err != nil {
		return "", details, err
	}
	filed, err := fileAway(current, found, folder, name, content)
	if err != nil {
		return "", details, fmt.Errorf("moving it into the journal: %w", err)
	}
	directory, err := ensureDirectory(current, folder)
	if err != nil {
		return "", details, err
	}
	stem := strings.TrimSuffix(pathkeys.Base(filed), filepath.Ext(filed))
	target, holds, err := freeTarget(directory, stem+".md", []byte(parsed.Journal))
	if err == nil && !holds {
		err = atomicfile.WriteNew(target, []byte(parsed.Journal))
	}
	if err != nil {
		return "", details, fmt.Errorf("writing its Markdown: %w", err)
	}
	_, err = current.Catalog.Exec(`UPDATE meetings SET json_path = ?, markdown_path = ? WHERE started_at = ? AND name = ?`,
		filed, pathkeys.Join(folder, filepath.Base(target)), database.FormatTime(parsed.start), parsed.Name)
	if err == nil && (!recorded || previous != parsed.Journal) && strings.TrimSpace(parsed.Journal) != "" {
		// The action items are asked for later: filing never waits for a model.
		_, err = current.Catalog.Exec(`UPDATE meetings SET action_items_state = 'pending', action_items_attempts = 0
			WHERE started_at = ? AND name = ?`, database.FormatTime(parsed.start), parsed.Name)
	}
	return filed, details, err
}
