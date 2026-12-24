package intake

import (
	"encoding/json"
	"log/slog"
	"os"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// States of a history entry.
const (
	runProcessed = "processed"
	runReview    = "review"
	runFailed    = "failed"
	runUndone    = "undone"
)

const (
	maximumHistory = 500
	recentHistory  = 100
)

// run is one history entry to record.
type run struct {
	source, current, name, digest, rule, status, message string
	details                                              runDetails
	pending                                              bool
}

// ProcessedItem is one document that left the inbox or was held back.
type ProcessedItem struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	SourcePath  string          `json:"sourcePath"`
	CurrentPath string          `json:"currentPath"`
	Rule        string          `json:"rule"`
	Status      string          `json:"status"`
	Message     string          `json:"message"`
	ProcessedAt time.Time       `json:"processedAt"`
	Size        int64           `json:"size"`
	People      []linkedPerson  `json:"people"`
	Projects    []linkedProject `json:"projects"`
	Tags        []string        `json:"tags"`
	Unmatched   []string        `json:"unmatched"`
	Summary     string          `json:"summary"`
}

// InboxFile is one file in the inbox now.
type InboxFile struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// State is waiting, processing or review.
	State string `json:"state"`
	// Rule names the processing rule that matches the file.
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
	// ReviewID is set for a file waiting for a decision.
	ReviewID string `json:"reviewId"`
}

// Inbox is what the inbox holds now.
type Inbox struct {
	Folder string      `json:"folder"`
	Files  []InboxFile `json:"files"`
	// Blocked counts files that cannot be read.
	Blocked int `json:"blocked"`
}

// Contents lists the files in the inbox, including those waiting for review.
func (service *Service) Contents() (Inbox, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Inbox{}, err
	}
	inbox := Inbox{Folder: current.Paths().Inbox, Files: []InboxFile{}}
	captured, unreadable := captures(current)
	for _, kind := range []string{kindMeeting, kindActivity} {
		for _, found := range captured[kind] {
			file := InboxFile{Path: found.path, Name: pathkeys.Base(found.path), Size: found.information.Size(),
				Modified: found.information.ModTime(), State: "waiting", Rule: kind}
			if reason, failed := service.failureOf(found); failed {
				file.State, file.Reason = "failed", reason
			}
			service.mutex.Lock()
			if service.processing[found.path] {
				file.State = "processing"
			}
			service.mutex.Unlock()
			inbox.Files = append(inbox.Files, file)
		}
	}
	inbox.Blocked = unreadable
	if inbox.Folder == "" {
		return inbox, nil
	}
	rules := service.rulesOf(current)
	arrivals, blocked := service.arrivals(current)
	inbox.Blocked += blocked
	service.mutex.Lock()
	for _, found := range arrivals {
		file := InboxFile{Path: found.path, Name: pathkeys.Base(found.path), Size: found.information.Size(),
			Modified: found.information.ModTime(), State: "waiting"}
		if service.processing[found.path] {
			file.State = "processing"
		}
		if rule, ok := matchRule(rules, inbox.Folder, found.path); ok {
			file.Rule = rule.Name
		}
		inbox.Files = append(inbox.Files, file)
	}
	service.mutex.Unlock()
	items, err := service.ListReview()
	if err != nil {
		return Inbox{}, err
	}
	for _, item := range items {
		file := InboxFile{Path: item.Path, Name: item.Name, Modified: item.FirstSeen, State: "review", Reason: item.Reason, ReviewID: item.ID}
		if _, information, err := current.Locate(item.Path); err == nil {
			file.Size = information.Size()
		}
		inbox.Files = append(inbox.Files, file)
	}
	return inbox, nil
}

// History lists what was recently processed, newest first.
func (service *Service) History() ([]ProcessedItem, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	items := []ProcessedItem{}
	rows, err := current.Catalog.Query(`SELECT id, original_name, source_path, current_path, rule_name, status, message, details,
		processed_at FROM inbox_runs ORDER BY processed_at DESC, rowid DESC LIMIT ?`, recentHistory)
	if err != nil {
		// A dossier open read-only may predate the history.
		slog.Warn("reading the inbox history", "error", err.Error())
		return items, nil
	}
	defer rows.Close()
	for rows.Next() {
		var item ProcessedItem
		var details, processedAt string
		if err := rows.Scan(&item.ID, &item.Name, &item.SourcePath, &item.CurrentPath, &item.Rule, &item.Status, &item.Message,
			&details, &processedAt); err != nil {
			return nil, err
		}
		var parsed runDetails
		_ = json.Unmarshal([]byte(details), &parsed)
		item.Size, item.Summary, item.ProcessedAt = parsed.Size, parsed.Summary, database.ParseTime(processedAt)
		item.People = append([]linkedPerson{}, parsed.People...)
		item.Projects = append([]linkedProject{}, parsed.Projects...)
		item.Tags = append([]string{}, parsed.Tags...)
		item.Unmatched = append([]string{}, parsed.Unmatched...)
		items = append(items, item)
	}
	return items, rows.Err()
}

// Reprocess returns a file waiting for review to where it arrived, to run
// the rules on it again.
func (service *Service) Reprocess(mutation domain.Mutation, itemID string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	service.passing.Lock()
	defer service.passing.Unlock()
	item, err := service.item(current, itemID)
	if err != nil {
		return err
	}
	source, err := service.reprocessSource(current, item)
	if err != nil {
		return failures.Wrap(failures.KindUnavailable, "The file could not be moved back into the inbox.", err)
	}
	_, _ = current.Catalog.Exec(`DELETE FROM inbox_items WHERE id = ?`, item.ID)
	service.forget(source)
	service.publishCount(current)
	service.Notify(current)
	return nil
}

func (service *Service) record(current *session.Session, entry run) {
	details, err := json.Marshal(entry.details)
	now := database.FormatTime(service.now())
	if err == nil {
		_, err = current.Catalog.Exec(`INSERT INTO inbox_runs (id, source_path, current_path, original_name, digest, rule_name, status,
			message, details, processed_at, link_pending, changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			domain.NewIdentifier(), entry.source, entry.current, entry.name, entry.digest, entry.rule, entry.status, entry.message,
			string(details), now, entry.pending, now)
	}
	if err != nil {
		slog.Warn("recording the inbox history", "error", err.Error())
		return
	}
	_, _ = current.Catalog.Exec(`DELETE FROM inbox_runs WHERE link_pending = 0 AND id NOT IN
		(SELECT id FROM inbox_runs ORDER BY processed_at DESC, id LIMIT ?)`, maximumHistory)
	service.requestPublish(false)
	service.changed()
}

// recordFiled closes the history of a file the user filed by hand, so what
// its rule found is tied to it at its destination.
func (service *Service) recordFiled(current *session.Session, item ReviewItem, destination string, digest string, size int64, message string) {
	now := database.FormatTime(service.now())
	result, err := current.Catalog.Exec(`UPDATE inbox_runs SET status = ?, current_path = ?, message = ?, processed_at = ?,
		changed_at = ?, link_pending = 1
		WHERE id = (SELECT id FROM inbox_runs WHERE digest = ? AND original_name = ? AND status <> ?
		ORDER BY processed_at DESC, rowid DESC LIMIT 1)`,
		runProcessed, destination, message, now, now, digest, item.Name, runProcessed)
	if err == nil {
		if updated, _ := result.RowsAffected(); updated > 0 {
			service.changed()
			return
		}
	}
	service.record(current, run{source: item.Path, current: destination, name: item.Name, digest: digest, status: runProcessed,
		message: message, details: runDetails{Size: size}})
}

// recordUndone marks the history of a filing that was undone.
func (service *Service) recordUndone(current *session.Session, filed string, returned string) {
	_, _ = current.Catalog.Exec(`UPDATE inbox_runs SET status = ?, current_path = ?, message = 'Returned by Undo', link_pending = 0,
		changed_at = ? WHERE current_path = ? AND status = ?`, runUndone, returned, database.FormatTime(service.now()), filed, runProcessed)
	service.changed()
}

// linkRuns ties the people and projects of filed documents to their index
// rows. It reports whether any is still waiting for the index.
func (service *Service) linkRuns(current *session.Session) bool {
	rows, err := current.Catalog.Query(`SELECT id, current_path, details, processed_at FROM inbox_runs WHERE link_pending = 1`)
	if err != nil {
		return false
	}
	type pending struct{ id, path, details, at string }
	var waiting []pending
	for rows.Next() {
		var entry pending
		if rows.Scan(&entry.id, &entry.path, &entry.details, &entry.at) == nil {
			waiting = append(waiting, entry)
		}
	}
	rows.Close()
	remaining := false
	for _, entry := range waiting {
		var fileID int64
		if current.Catalog.QueryRow(`SELECT id FROM files WHERE path_key = ?`, current.Key(entry.path)).Scan(&fileID) != nil {
			absolute, err := current.Absolute(entry.path)
			if err == nil {
				_, err = os.Lstat(absolute)
			}
			if err == nil && service.now().Sub(database.ParseTime(entry.at)) < linkLifetime {
				remaining = true
				continue
			}
		} else {
			var details runDetails
			_ = json.Unmarshal([]byte(entry.details), &details)
			// A person or project removed since is skipped by the SELECT.
			for _, person := range details.People {
				_, _ = current.Catalog.Exec(`INSERT OR IGNORE INTO file_people (file_id, person_id) SELECT ?, id FROM people WHERE id = ?`, fileID, person.ID)
			}
			for _, project := range details.Projects {
				_, _ = current.Catalog.Exec(`INSERT OR IGNORE INTO file_projects (file_id, project_id, origin)
					SELECT ?, id, 'inbox' FROM projects WHERE id = ?`, fileID, project.ID)
			}
			service.requestPublish(false)
		}
		_, _ = current.Catalog.Exec(`UPDATE inbox_runs SET link_pending = 0 WHERE id = ?`, entry.id)
	}
	return remaining
}

func (service *Service) changed() {
	service.publisher.Publish(domain.EventInboxChanged, domain.InboxChangedEvent{})
}
