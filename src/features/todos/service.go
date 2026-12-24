// Package todos keeps the action items of meetings: it asks a model for those
// of each new meeting and lets a person close them.
package todos

import (
	"context"
	"slices"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Service is bound to the frontend as Todos.
type Service struct {
	holder         *session.Holder
	device         *preferences.DeviceStore
	publisher      eventbus.Publisher
	requestPublish func(catalogMutation bool)
	// ask sends a meeting to the chosen model; tests replace it.
	ask asker
	now func() time.Time
	// me is the name whose todos are shown.
	me string

	// working lets one pass run at a time.
	working sync.Mutex
	mutex   sync.Mutex
	running context.Context
	cancel  context.CancelFunc
	// retryAfter delays a meeting whose model did not answer.
	retryAfter map[string]time.Time
}

// NewService returns the todos service.
func NewService(holder *session.Holder, device *preferences.DeviceStore, publisher eventbus.Publisher, requestPublish func(bool)) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	service := &Service{holder: holder, device: device, publisher: publisher, requestPublish: requestPublish,
		now: time.Now, me: accountName(), retryAfter: map[string]time.Time{}}
	service.ask = service.askModel
	return service
}

// List returns the todos tagged to the person signed in: open ones first,
// the latest meetings first.
func (service *Service) List() ([]domain.Todo, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	all, err := service.TodosOf(current)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(todo domain.Todo) bool { return !taggedTo(todo.Owner, service.me) }), nil
}

// TodosOf returns every todo of a dossier.
//
//wails:ignore
func (service *Service) TodosOf(current *session.Session) ([]domain.Todo, error) {
	rows, err := current.Catalog.Query(`SELECT t.id, t.title, t.owner, t.status, t.seen_at = '' AND t.status = 'open',
		t.created_at, t.closed_at, COALESCE(m.id, ''), COALESCE(m.name, ''), COALESCE(m.started_at, '')
		FROM todos t LEFT JOIN meetings m ON m.id = t.meeting_id
		ORDER BY t.status <> 'open', COALESCE(m.started_at, t.created_at) DESC, t.created_at, t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []domain.Todo{}
	for rows.Next() {
		var todo domain.Todo
		if err := rows.Scan(&todo.ID, &todo.Title, &todo.Owner, &todo.Status, &todo.New, &todo.CreatedAt, &todo.ClosedAt,
			&todo.MeetingID, &todo.MeetingName, &todo.MeetingStarted); err != nil {
			return nil, err
		}
		list = append(list, todo)
	}
	return list, rows.Err()
}

// NewCount is the number of listed open todos not shown yet.
func (service *Service) NewCount() (int, error) {
	current, err := service.holder.Current()
	if err != nil {
		return 0, err
	}
	return service.newCount(current), nil
}

func (service *Service) newCount(current *session.Session) int {
	rows, err := current.Catalog.Query(`SELECT owner FROM todos WHERE status = 'open' AND seen_at = ''`)
	if err != nil {
		return 0
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var owner string
		if rows.Scan(&owner) == nil && taggedTo(owner, service.me) {
			count++
		}
	}
	return count
}

// MarkSeen records that the list was shown.
func (service *Service) MarkSeen(mutation domain.Mutation) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	result, err := current.Catalog.Exec(`UPDATE todos SET seen_at = ? WHERE seen_at = ''`, database.FormatTime(service.now()))
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed > 0 {
		service.changed(current)
	}
	return nil
}

// SetStatus marks a todo done, ignored or open again.
func (service *Service) SetStatus(mutation domain.Mutation, todoID string, status string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	now, err := service.changeTime(current.Catalog, todoID)
	if err != nil {
		return err
	}
	closed := ""
	switch status {
	case domain.TodoDone, domain.TodoIgnored:
		closed = now
	case domain.TodoOpen:
	default:
		return failures.New(failures.KindInvalidInput, "A todo is open, done or ignored.")
	}
	result, err := current.Catalog.Exec(`UPDATE todos SET status = ?, closed_at = ?, changed_at = ? WHERE id = ?`,
		status, closed, now, todoID)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed == 0 {
		return failures.New(failures.KindNotFound, "This todo no longer exists.")
	}
	service.changed(current)
	return nil
}

// IgnoreAll ignores those of the given todos that are still open.
func (service *Service) IgnoreAll(mutation domain.Mutation, todoIDs []string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, todoID := range todoIDs {
		now, err := service.changeTime(transaction, todoID)
		if err != nil {
			return err
		}
		if _, err := transaction.Exec(`UPDATE todos SET status = ?, closed_at = ?, changed_at = ? WHERE id = ? AND status = ?`,
			domain.TodoIgnored, now, now, todoID, domain.TodoOpen); err != nil {
			return err
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	service.changed(current)
	return nil
}

func (service *Service) changed(current *session.Session) {
	service.requestPublish(false)
	service.publisher.Publish(domain.EventTodosChanged, domain.TodosChangedEvent{New: service.newCount(current)})
}
