package intake

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"dossier/src/shared/database"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// sharedRun is a history entry as the Macs of a dossier exchange it.
type sharedRun struct {
	ID          string          `json:"id"`
	SourcePath  string          `json:"sourcePath"`
	CurrentPath string          `json:"currentPath"`
	Name        string          `json:"name"`
	Digest      string          `json:"digest"`
	Rule        string          `json:"rule,omitempty"`
	Status      string          `json:"status"`
	Message     string          `json:"message,omitempty"`
	Details     json.RawMessage `json:"details"`
	ProcessedAt string          `json:"processedAt"`
	ChangedAt   string          `json:"changedAt"`
}

func (entry sharedRun) valid() bool {
	var details runDetails
	return entry.ID != "" && entry.Name != "" && !pathkeys.Escapes(entry.SourcePath) && !pathkeys.Escapes(entry.CurrentPath) &&
		(entry.Status == runProcessed || entry.Status == runReview || entry.Status == runFailed || entry.Status == runUndone) &&
		json.Unmarshal(entry.Details, &details) == nil &&
		!database.ParseTime(entry.ProcessedAt).IsZero() && !database.ParseTime(entry.ChangedAt).IsZero()
}

// ExportShared returns the history of the inbox for the other Macs.
//
//wails:ignore
func (service *Service) ExportShared(current *session.Session) (any, error) {
	rows, err := current.Catalog.Query(`SELECT id, source_path, current_path, original_name, digest, rule_name, status, message, details,
		processed_at, changed_at FROM inbox_runs ORDER BY processed_at DESC, id LIMIT ?`, maximumHistory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sharedRun{}
	for rows.Next() {
		var entry sharedRun
		var details string
		if err := rows.Scan(&entry.ID, &entry.SourcePath, &entry.CurrentPath, &entry.Name, &entry.Digest, &entry.Rule, &entry.Status,
			&entry.Message, &details, &entry.ProcessedAt, &entry.ChangedAt); err != nil {
			return nil, err
		}
		entry.Details = json.RawMessage(details)
		list = append(list, entry)
	}
	return list, rows.Err()
}

// MergeShared takes in the history of another Mac. The latest change of an
// entry wins.
//
//wails:ignore
func (service *Service) MergeShared(current *session.Session, records json.RawMessage) (int, error) {
	var list []sharedRun
	if err := json.Unmarshal(records, &list); err != nil {
		return 0, fmt.Errorf("reading the shared history: %w", err)
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return 0, err
	}
	defer transaction.Rollback()
	// An entry older than a full history would be dropped again at once.
	var oldest string
	if err := transaction.QueryRow(`SELECT processed_at FROM inbox_runs ORDER BY processed_at DESC, id LIMIT 1 OFFSET ?`,
		maximumHistory-1).Scan(&oldest); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	changed := false
	for _, entry := range list {
		if !entry.valid() || entry.ProcessedAt < oldest {
			continue
		}
		result, err := transaction.Exec(`INSERT INTO inbox_runs (id, source_path, current_path, original_name, digest, rule_name, status,
			message, details, processed_at, changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET current_path = excluded.current_path, status = excluded.status, message = excluded.message,
			details = excluded.details, processed_at = excluded.processed_at, changed_at = excluded.changed_at
			WHERE excluded.changed_at > changed_at OR (excluded.changed_at = changed_at AND excluded.status > status)`,
			entry.ID, entry.SourcePath, entry.CurrentPath, entry.Name, entry.Digest, entry.Rule, entry.Status, entry.Message,
			string(entry.Details), entry.ProcessedAt, entry.ChangedAt)
		if err != nil {
			return 0, fmt.Errorf("merging the history: %w", err)
		}
		if count, _ := result.RowsAffected(); count > 0 {
			changed = true
		}
	}
	if err := transaction.Commit(); err != nil {
		return 0, err
	}
	if changed {
		service.requestPublish(false)
		service.changed()
	}
	return 0, nil
}
