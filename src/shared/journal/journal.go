// Package journal records multi-file operations before they touch the
// dossier folder: one header and its ordered steps, with the bytes of any
// file about to be rewritten. It lives outside the dossier, so an
// interrupted move, creation or propagation can be resumed or undone.
package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"dossier/src/shared/database"
	"dossier/src/shared/logbook"
)

// States of an operation.
const (
	// StatePending is recorded but not finished on disk.
	StatePending = "pending"
	// StatePublished is finished on disk, catalog not committed yet.
	StatePublished = "published"
	// StateComplete is finished on disk and in the catalog.
	StateComplete = "complete"
	// StateUndone was reverted by the user.
	StateUndone = "undone"
	// StateFailed stopped with unresolved steps to show.
	StateFailed = "failed"
)

// Outcomes of a step.
const (
	OutcomePending = "pending"
	OutcomeDone    = "done"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
)

// UndoRetention is how long the undo data of a finished operation is kept.
const UndoRetention = 7 * 24 * time.Hour

const ownerOnlyMode = 0o600

// Step is one file-level action of an operation.
type Step struct {
	Sequence    int    `json:"sequence"`
	Action      string `json:"action"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	BeforeHash  string `json:"beforeHash"`
	AfterHash   string `json:"afterHash"`
	BackupRef   string `json:"backupRef"`
	Outcome     string `json:"outcome"`
}

// Operation is a recorded multi-file change.
type Operation struct {
	ID        string          `json:"id"`
	RootID    string          `json:"rootId"`
	Kind      string          `json:"kind"`
	State     string          `json:"state"`
	CreatedAt time.Time       `json:"createdAt"`
	Summary   string          `json:"summary"`
	Payload   json.RawMessage `json:"payload"`
	Steps     []Step          `json:"steps"`
}

// Journal reads and writes the operations of one dossier.
type Journal struct {
	local     *sql.DB
	preimages string
}

// New returns the journal stored in the local database of a dossier, with
// its preimage files in the given directory.
func New(local *sql.DB, preimagesDirectory string) *Journal {
	return &Journal{local: local, preimages: preimagesDirectory}
}

// Begin records an operation and its steps durably before anything is
// changed on disk, and returns its identifier.
func (journal *Journal) Begin(kind string, rootID string, summary string, payload any, steps []Step) (string, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encoding the operation: %w", err)
	}
	if payload == nil {
		encoded = []byte("{}")
	}
	identifier := uuid.NewString()
	transaction, err := journal.local.Begin()
	if err != nil {
		return "", fmt.Errorf("recording the operation: %w", err)
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(`INSERT INTO operations (operation_id, root_id, kind, state, created_at, summary, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, identifier, rootID, kind, StatePending, database.FormatTime(time.Now()), summary, string(encoded)); err != nil {
		return "", fmt.Errorf("recording the operation: %w", err)
	}
	for index, step := range steps {
		outcome := step.Outcome
		if outcome == "" {
			outcome = OutcomePending
		}
		if _, err := transaction.Exec(`INSERT INTO operation_steps
			(operation_id, sequence, action, source, destination, before_hash, after_hash, backup_ref, outcome)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, identifier, index+1, step.Action, step.Source, step.Destination,
			step.BeforeHash, step.AfterHash, step.BackupRef, outcome); err != nil {
			return "", fmt.Errorf("recording the operation steps: %w", err)
		}
	}
	return identifier, transaction.Commit()
}

// Mark sets the outcome and the resulting hash of one step.
func (journal *Journal) Mark(operationID string, sequence int, outcome string, afterHash string) error {
	_, err := journal.local.Exec(`UPDATE operation_steps SET outcome = ?, after_hash = CASE WHEN ? = '' THEN after_hash ELSE ? END
		WHERE operation_id = ? AND sequence = ?`, outcome, afterHash, afterHash, operationID, sequence)
	return err
}

// SetState moves an operation to another state.
func (journal *Journal) SetState(operationID string, state string) error {
	_, err := journal.local.Exec(`UPDATE operations SET state = ? WHERE operation_id = ?`, state, operationID)
	return err
}

// Get returns an operation with its steps in order.
func (journal *Journal) Get(operationID string) (Operation, error) {
	operation := Operation{ID: operationID}
	var createdAt, payload string
	err := journal.local.QueryRow(`SELECT root_id, kind, state, created_at, summary, payload FROM operations WHERE operation_id = ?`,
		operationID).Scan(&operation.RootID, &operation.Kind, &operation.State, &createdAt, &operation.Summary, &payload)
	if err != nil {
		return Operation{}, err
	}
	operation.CreatedAt = database.ParseTime(createdAt)
	operation.Payload = json.RawMessage(payload)
	rows, err := journal.local.Query(`SELECT sequence, action, source, destination, before_hash, after_hash, backup_ref, outcome
		FROM operation_steps WHERE operation_id = ? ORDER BY sequence`, operationID)
	if err != nil {
		return Operation{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var step Step
		if err := rows.Scan(&step.Sequence, &step.Action, &step.Source, &step.Destination, &step.BeforeHash,
			&step.AfterHash, &step.BackupRef, &step.Outcome); err != nil {
			return Operation{}, err
		}
		operation.Steps = append(operation.Steps, step)
	}
	return operation, rows.Err()
}

// Unfinished returns the operations a crash interrupted, oldest first.
// Recovery handles them before any background work resumes.
func (journal *Journal) Unfinished() ([]Operation, error) {
	rows, err := journal.local.Query(`SELECT operation_id FROM operations WHERE state IN (?, ?) ORDER BY created_at`,
		StatePending, StatePublished)
	if err != nil {
		return nil, err
	}
	var identifiers []string
	for rows.Next() {
		var identifier string
		if err := rows.Scan(&identifier); err != nil {
			rows.Close()
			return nil, err
		}
		identifiers = append(identifiers, identifier)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	operations := make([]Operation, 0, len(identifiers))
	for _, identifier := range identifiers {
		operation, err := journal.Get(identifier)
		if err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	return operations, nil
}

// SavePreimage keeps the bytes of a file before it is rewritten and returns
// the reference to read them back. The file is readable by its owner only.
func (journal *Journal) SavePreimage(content []byte) (string, error) {
	reference := uuid.NewString()
	if err := os.WriteFile(filepath.Join(journal.preimages, reference), content, ownerOnlyMode); err != nil {
		return "", fmt.Errorf("saving the previous version: %w", err)
	}
	return reference, nil
}

// Preimage reads back the bytes saved under a reference.
func (journal *Journal) Preimage(reference string) ([]byte, error) {
	if reference == "" || filepath.Base(reference) != reference {
		return nil, errors.New("no previous version was saved")
	}
	return os.ReadFile(filepath.Join(journal.preimages, reference))
}

// Expire drops the undo data of operations finished longer ago than the
// retention period.
func (journal *Journal) Expire(now time.Time) error {
	cutoff := database.FormatTime(now.Add(-UndoRetention))
	rows, err := journal.local.Query(`SELECT steps.backup_ref FROM operation_steps steps
		JOIN operations ON operations.operation_id = steps.operation_id
		WHERE operations.state IN (?, ?) AND operations.created_at < ? AND steps.backup_ref <> ''`,
		StateComplete, StateUndone, cutoff)
	if err != nil {
		return err
	}
	var references []string
	for rows.Next() {
		var reference string
		if err := rows.Scan(&reference); err == nil {
			references = append(references, reference)
		}
	}
	rows.Close()
	for _, reference := range references {
		if filepath.Base(reference) == reference {
			_ = os.Remove(filepath.Join(journal.preimages, reference))
		}
	}
	_, err = journal.local.Exec(`DELETE FROM operations WHERE state IN (?, ?) AND created_at < ?`,
		StateComplete, StateUndone, cutoff)
	return err
}

// Note adds a line to the activity history of the dossier.
func (journal *Journal) Note(kind string, message string) {
	_, _ = journal.local.Exec(`INSERT INTO activity (at, kind, message) VALUES (?, ?, ?)`,
		database.FormatTime(time.Now()), kind, message)
	if kind == "intake" {
		kind = logbook.Inbox
	}
	logbook.Add(journal.local, kind, message)
}

// Activity is one line of the activity history.
type Activity struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
}

// Recent returns the latest lines of the activity history, newest first.
func (journal *Journal) Recent(limit int) ([]Activity, error) {
	rows, err := journal.local.Query(`SELECT at, kind, message FROM activity ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activities := []Activity{}
	for rows.Next() {
		var activity Activity
		var at string
		if err := rows.Scan(&at, &activity.Kind, &activity.Message); err != nil {
			return nil, err
		}
		activity.At = database.ParseTime(at)
		activities = append(activities, activity)
	}
	return activities, rows.Err()
}
