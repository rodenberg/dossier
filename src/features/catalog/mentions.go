package catalog

import (
	"log/slog"

	"dossier/src/shared/mentions"
	"dossier/src/shared/session"
)

func relink(current *session.Session) {
	if err := mentions.Relink(current); err != nil {
		slog.Warn("linking mentions", "error", err.Error())
	}
}

// Linked is a record tied to a project.
type Linked struct {
	// Kind is meeting, activity or note.
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// When is a time, empty for notes.
	When string `json:"when"`
	// Path opens a note or journal file, URL a web address.
	Path string `json:"path"`
	URL  string `json:"url"`
}

// LinkedRecords lists what is tied to a project, the latest first.
func (service *Service) LinkedRecords(projectID string) ([]Linked, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`SELECT * FROM (
		SELECT 'meeting' AS kind, m.name, m.started_at AS moment, m.markdown_path AS path, '' AS url
			FROM meeting_projects l JOIN meetings m ON m.id = l.meeting_id WHERE l.project_id = ?1
		UNION ALL SELECT 'activity', a.summary, a.started_at, a.source_path, ''
			FROM activity_projects l JOIN activities a ON a.id = l.activity_id WHERE l.project_id = ?1
		UNION ALL SELECT DISTINCT 'note', f.name, '', f.path, ''
			FROM file_projects l JOIN files f ON f.id = l.file_id WHERE l.project_id = ?1
	) ORDER BY moment DESC, kind LIMIT 200`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	linked := []Linked{}
	for rows.Next() {
		var record Linked
		if err := rows.Scan(&record.Kind, &record.Title, &record.When, &record.Path, &record.URL); err != nil {
			return nil, err
		}
		linked = append(linked, record)
	}
	return linked, rows.Err()
}
