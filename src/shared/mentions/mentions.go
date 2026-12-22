// Package mentions links records to projects by the tags of the projects: a
// meeting, activity or note that says "@atlas" belongs to every
// project tagged @atlas. The links are derived, so they are made again from
// scratch each time and follow changes of tags and text.
package mentions

import (
	"database/sql"
	"regexp"
	"strings"

	"dossier/src/shared/session"
)

// mention finds "@name" that is not part of an address or a longer word.
var mention = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_.@/-])@([\p{L}\p{N}][\p{L}\p{N}_-]*)`)

// Names returns the lower case names mentioned in a text.
func Names(text string) []string {
	var names []string
	for _, found := range mention.FindAllStringSubmatch(text, -1) {
		names = append(names, strings.TrimRight(strings.ToLower(found[1]), "-_"))
	}
	return names
}

// TagName is the name a project tag is mentioned by.
func TagName(key string) string {
	return strings.ToLower(strings.TrimLeft(key, "@"))
}

type link struct {
	record  any
	project string
}

// Relink makes the links of the dossier again.
func Relink(current *session.Session) error {
	projects := map[string][]string{}
	if err := each(current.Catalog, `SELECT t.key, pt.project_id FROM project_tags pt JOIN tags t ON t.id = pt.tag_id`, 2,
		func(values []string) {
			name := TagName(values[0])
			projects[name] = append(projects[name], values[1])
		}); err != nil {
		return err
	}
	var meetings, activities, notes []link
	matched := func(into *[]link, record any, text string) {
		for _, name := range Names(text) {
			for _, project := range projects[name] {
				*into = append(*into, link{record, project})
			}
		}
	}
	if err := each(current.Catalog, `SELECT id, name || char(10) || document FROM meetings`, 2,
		func(values []string) { matched(&meetings, values[0], values[1]) }); err != nil {
		return err
	}
	if err := each(current.Catalog, `SELECT id, summary || char(10) || work_items FROM activities`, 2,
		func(values []string) { matched(&activities, values[0], values[1]) }); err != nil {
		return err
	}
	if len(projects) > 0 {
		if err := each(current.Index, `SELECT rowid, title || char(10) || body FROM search_documents
			WHERE instr(body, '@') > 0 OR instr(title, '@') > 0`, 2,
			func(values []string) { matched(&notes, values[0], values[1]) }); err != nil {
			return err
		}
	}

	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, statement := range []string{
		`DELETE FROM meeting_projects WHERE origin = 'mention'`, `DELETE FROM file_projects WHERE origin = 'mention'`,
		`DELETE FROM activity_projects`,
	} {
		if _, err := transaction.Exec(statement); err != nil {
			return err
		}
	}
	for statement, links := range map[string][]link{
		`INSERT OR IGNORE INTO meeting_projects (meeting_id, project_id, origin) VALUES (?, ?, 'mention')`: meetings,
		`INSERT OR IGNORE INTO activity_projects (activity_id, project_id) VALUES (?, ?)`:                  activities,
		// The index can name a file the catalog no longer has.
		`INSERT OR IGNORE INTO file_projects (file_id, project_id, origin) SELECT id, ?2, 'mention' FROM files WHERE id = ?1`: notes,
	} {
		for _, found := range links {
			if _, err := transaction.Exec(statement, found.record, found.project); err != nil {
				return err
			}
		}
	}
	return transaction.Commit()
}

// each reads every row of a query into texts. The rows are closed before the
// caller writes: the database has a single connection.
func each(connection *sql.DB, query string, columns int, row func(values []string)) error {
	rows, err := connection.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		values, targets := make([]string, columns), make([]any, columns)
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		row(values)
	}
	return rows.Err()
}
