// Package logs shows the history kept in the logbook.
package logs

import (
	"strings"
	"time"

	"dossier/src/shared/database"
	"dossier/src/shared/logbook"
	"dossier/src/shared/session"
)

const pageSize = 200

// Entry is one line of the history.
type Entry struct {
	At       time.Time `json:"at"`
	Category string    `json:"category"`
	Message  string    `json:"message"`
}

// Page is a part of the history, newest first.
type Page struct {
	Entries []Entry `json:"entries"`
	// More tells older lines follow.
	More bool `json:"more"`
}

// Service is bound to the frontend as Logs.
type Service struct {
	holder *session.Holder
}

// NewService returns the logs service.
func NewService(holder *session.Holder) *Service {
	return &Service{holder: holder}
}

// List returns lines of a category, or of all with an empty one, that hold the
// words, skipping the first offset.
func (service *Service) List(category string, query string, offset int) (Page, error) {
	page := Page{Entries: []Entry{}}
	current, err := service.holder.Current()
	if err != nil {
		return page, err
	}
	logbook.Prune(current.Local, time.Now())
	rows, err := current.Local.Query(`SELECT at, category, message FROM logs
		WHERE (?1 = '' OR category = ?1) AND instr(lower(message), lower(?2)) > 0
		ORDER BY id DESC LIMIT ?3 OFFSET ?4`, category, strings.TrimSpace(query), pageSize+1, max(0, offset))
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry Entry
		var at string
		if err := rows.Scan(&at, &entry.Category, &entry.Message); err != nil {
			return page, err
		}
		entry.At = database.ParseTime(at)
		page.Entries = append(page.Entries, entry)
	}
	if len(page.Entries) > pageSize {
		page.Entries, page.More = page.Entries[:pageSize], true
	}
	return page, rows.Err()
}
