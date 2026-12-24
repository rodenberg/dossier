package todos

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/session"
)

// sharedTodo is a todo as the Macs of a dossier exchange it. A meeting has
// another identifier on each Mac: it is known by its start and its name.
type sharedTodo struct {
	ID             string `json:"id"`
	MeetingStarted string `json:"meetingStarted,omitempty"`
	MeetingName    string `json:"meetingName,omitempty"`
	Title          string `json:"title"`
	Owner          string `json:"owner,omitempty"`
	Status         string `json:"status"`
	CreatedAt      string `json:"createdAt"`
	SeenAt         string `json:"seenAt,omitempty"`
	ClosedAt       string `json:"closedAt,omitempty"`
	ChangedAt      string `json:"changedAt"`
}

func (todo sharedTodo) valid() bool {
	return todo.ID != "" && titleKey(todo.Title) != "" && len([]rune(todo.Title)) <= maximumTitle &&
		(todo.Status == domain.TodoOpen || todo.Status == domain.TodoDone || todo.Status == domain.TodoIgnored) &&
		!database.ParseTime(todo.CreatedAt).IsZero() && !database.ParseTime(todo.ChangedAt).IsZero()
}

// newer tells whether the status of a todo replaces another one. Two changes
// of the same instant are settled the same way on every Mac.
func (todo sharedTodo) newer(than sharedTodo) bool {
	if todo.ChangedAt != than.ChangedAt {
		return todo.ChangedAt > than.ChangedAt
	}
	return todo.Status > than.Status
}

type querier interface {
	QueryRow(query string, arguments ...any) *sql.Row
}

// changeTime is the time to give a change of a todo: now, or just after its
// last change when that came from a Mac whose clock is ahead.
func (service *Service) changeTime(catalog querier, todoID string) (string, error) {
	var previous string
	if err := catalog.QueryRow(`SELECT changed_at FROM todos WHERE id = ?`, todoID).Scan(&previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	now := database.FormatTime(service.now())
	if now <= previous {
		now = database.FormatTime(database.ParseTime(previous).Add(time.Millisecond))
	}
	return now, nil
}

// ExportShared returns every todo for the other Macs.
//
//wails:ignore
func (service *Service) ExportShared(current *session.Session) (any, error) {
	rows, err := current.Catalog.Query(`SELECT t.id, COALESCE(m.started_at, ''), COALESCE(m.name, ''), t.title, t.owner, t.status,
		t.created_at, t.seen_at, t.closed_at, t.changed_at FROM todos t LEFT JOIN meetings m ON m.id = t.meeting_id ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sharedTodo{}
	for rows.Next() {
		var todo sharedTodo
		if err := rows.Scan(&todo.ID, &todo.MeetingStarted, &todo.MeetingName, &todo.Title, &todo.Owner, &todo.Status,
			&todo.CreatedAt, &todo.SeenAt, &todo.ClosedAt, &todo.ChangedAt); err != nil {
			return nil, err
		}
		list = append(list, todo)
	}
	return list, rows.Err()
}

// MergeShared takes in the todos of another Mac. One whose meeting is not
// imported here yet is listed without it, and counted as waiting.
//
//wails:ignore
func (service *Service) MergeShared(current *session.Session, records json.RawMessage) (int, error) {
	var list []sharedTodo
	if err := json.Unmarshal(records, &list); err != nil {
		return 0, fmt.Errorf("reading the shared todos: %w", err)
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return 0, err
	}
	defer transaction.Rollback()
	waiting, changed := 0, false
	for _, todo := range list {
		if !todo.valid() {
			continue
		}
		meetingID := ""
		if todo.MeetingName != "" {
			err := transaction.QueryRow(`SELECT id FROM meetings WHERE started_at = ? AND name = ?`,
				todo.MeetingStarted, todo.MeetingName).Scan(&meetingID)
			if errors.Is(err, sql.ErrNoRows) {
				waiting++
			} else if err != nil {
				return 0, err
			}
		}
		merged, err := mergeTodo(transaction, todo, meetingID)
		if err != nil {
			return 0, fmt.Errorf("merging a todo: %w", err)
		}
		changed = changed || merged
	}
	if err := transaction.Commit(); err != nil {
		return 0, err
	}
	if changed {
		service.changed(current)
	}
	return waiting, nil
}

// mergeTodo adds a todo, or updates the one it stands for: the same one, or
// the same title of the same meeting when two Macs asked about that meeting.
func mergeTodo(transaction *sql.Tx, todo sharedTodo, meetingID string) (bool, error) {
	var known sharedTodo
	var knownMeeting string
	err := transaction.QueryRow(`SELECT id, COALESCE(meeting_id, ''), status, seen_at, closed_at, changed_at FROM todos
		WHERE id = ? OR (meeting_id = ? AND title_key = ?) ORDER BY id <> ? LIMIT 1`,
		todo.ID, meetingID, titleKey(todo.Title), todo.ID).
		Scan(&known.ID, &knownMeeting, &known.Status, &known.SeenAt, &known.ClosedAt, &known.ChangedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := transaction.Exec(`INSERT INTO todos (id, meeting_id, title, title_key, owner, status, created_at, seen_at,
			closed_at, changed_at) VALUES (?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?)`, todo.ID, meetingID, todo.Title,
			titleKey(todo.Title), todo.Owner, todo.Status, todo.CreatedAt, todo.SeenAt, todo.ClosedAt, todo.ChangedAt); err != nil {
			return false, err
		}
		// The other Mac asked about this meeting: it is not asked about twice.
		_, err := transaction.Exec(`UPDATE meetings SET action_items_state = 'done' WHERE id = ? AND action_items_state IN ('pending', 'failed')`,
			meetingID)
		return true, err
	}
	if err != nil {
		return false, err
	}
	next, nextMeeting := known, knownMeeting
	if todo.newer(known) {
		next.Status, next.ClosedAt, next.ChangedAt = todo.Status, todo.ClosedAt, todo.ChangedAt
	}
	if known.SeenAt == "" || todo.SeenAt != "" && todo.SeenAt < known.SeenAt {
		next.SeenAt = todo.SeenAt
	}
	if knownMeeting == "" {
		nextMeeting = meetingID
	}
	if next == known && nextMeeting == knownMeeting {
		return false, nil
	}
	_, err = transaction.Exec(`UPDATE todos SET meeting_id = NULLIF(?, ''), status = ?, seen_at = ?, closed_at = ?, changed_at = ? WHERE id = ?`,
		nextMeeting, next.Status, next.SeenAt, next.ClosedAt, next.ChangedAt, known.ID)
	return true, err
}
