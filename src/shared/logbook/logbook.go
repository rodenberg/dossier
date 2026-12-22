// Package logbook keeps the history of what the app did, for 90 days, in the
// logs table of the local database.
package logbook

import (
	"database/sql"
	"log/slog"
	"time"

	"dossier/src/shared/database"
)

// The categories.
const (
	Indexing   = "indexing"
	Reindex    = "reindex"
	Inbox      = "inbox"
	Sandbox    = "sandbox"
	Delete     = "delete"
	Files      = "files"
	Tickets    = "tickets"
	Confluence = "confluence"
)

// Retention is how long a line is kept.
const Retention = 90 * 24 * time.Hour

// Add records one line and drops the expired ones. Logging never fails the
// work it describes.
func Add(local *sql.DB, category string, message string) {
	if local == nil {
		return
	}
	now := time.Now()
	if _, err := local.Exec(`INSERT INTO logs (at, category, message) VALUES (?, ?, ?)`,
		database.FormatTime(now), category, message); err != nil {
		slog.Warn("writing the log", "error", err.Error())
		return
	}
	Prune(local, now)
}

// Prune drops the lines older than the retention.
func Prune(local *sql.DB, now time.Time) {
	_, _ = local.Exec(`DELETE FROM logs WHERE at < ?`, database.FormatTime(now.Add(-Retention)))
}
