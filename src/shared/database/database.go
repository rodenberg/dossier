// Package database opens the SQLite databases of Dossier and applies their
// embedded schema migrations in order. There are four: the catalog of a
// dossier, its device-local companion, the device preferences and the content
// index kept in the dossier folder.
package database

import (
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	// The pure Go sqlite driver keeps the build free of cgo.
	_ "modernc.org/sqlite"
)

//go:embed migrations/*/*.sql
var migrationFiles embed.FS

// Schema names one of the embedded migration sets.
type Schema string

// The schemas.
const (
	SchemaCatalog Schema = "catalog"
	SchemaLocal   Schema = "local"
	SchemaDevice  Schema = "device"
	SchemaIndex   Schema = "index"
)

// ApplicationID marks a database file as a Dossier catalog ("NBK1"). It is
// stored in the SQLite header, readable without opening the database.
const ApplicationID = 0x4E424B31

const connectionOptions = "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"

// folderOptions keep a rollback journal, so between writes the index in the
// dossier folder is one self-contained file.
const folderOptions = "?_pragma=foreign_keys(1)&_pragma=journal_mode(DELETE)&_pragma=busy_timeout(5000)"

// ErrNewerSchema tells that the database was written by a newer version of
// the application: it opens read-only at most, never downgraded in place.
var ErrNewerSchema = errors.New("this database was made by a newer version of Dossier; update the application to open it")

// ErrChangedMigration tells an applied migration no longer matches the one
// this build embeds.
var ErrChangedMigration = errors.New("an applied schema migration does not match this version of Dossier")

// Open opens the database file, creating it when missing, and migrates it to
// the latest version of its schema.
func Open(path string, schema Schema) (*sql.DB, error) {
	return open(path, schema, connectionOptions)
}

func open(path string, schema Schema, options string) (*sql.DB, error) {
	connection, err := sql.Open("sqlite", path+options)
	if err != nil {
		return nil, fmt.Errorf("opening database %s: %w", path, err)
	}
	// sqlite serialises writers; a single connection avoids busy errors.
	connection.SetMaxOpenConns(1)

	if err := migrate(connection, schema); err != nil {
		connection.Close()
		return nil, err
	}
	if identifier, marked := map[Schema]int{SchemaCatalog: ApplicationID, SchemaIndex: IndexApplicationID}[schema]; marked {
		if err := setPragma(connection, "application_id", identifier); err != nil {
			connection.Close()
			return nil, fmt.Errorf("marking the database: %w", err)
		}
	}
	return connection, nil
}

// OpenInMemory opens a migrated database that lives only in memory, used by
// tests.
func OpenInMemory(schema Schema) (*sql.DB, error) {
	return Open("file::memory:", schema)
}

// SchemaVersion is the number of migrations of a schema in this build.
func SchemaVersion(schema Schema) int {
	names, _ := migrationNames(schema)
	return len(names)
}

func migrationNames(schema Schema) ([]string, error) {
	names, err := fs.Glob(migrationFiles, "migrations/"+string(schema)+"/*.sql")
	if err != nil {
		return nil, fmt.Errorf("listing migrations: %w", err)
	}
	sort.Strings(names)
	return names, nil
}

func migrate(connection *sql.DB, schema Schema) error {
	if _, err := connection.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY, checksum TEXT NOT NULL DEFAULT '', applied_at TEXT NOT NULL DEFAULT '')`); err != nil {
		return fmt.Errorf("creating the migrations table: %w", err)
	}
	names, err := migrationNames(schema)
	if err != nil {
		return err
	}
	if err := checkApplied(connection, names); err != nil {
		return err
	}
	for _, name := range names {
		if err := applyMigration(connection, name); err != nil {
			return err
		}
	}
	if err := setPragma(connection, "user_version", len(names)); err != nil {
		return fmt.Errorf("recording the schema version: %w", err)
	}
	return nil
}

// setPragma writes a header field only when it differs, so opening a current
// database leaves the file in the dossier folder untouched.
func setPragma(connection *sql.DB, name string, value int) error {
	var current int
	if err := connection.QueryRow(`PRAGMA ` + name).Scan(&current); err != nil {
		return err
	}
	if current == value {
		return nil
	}
	_, err := connection.Exec(fmt.Sprintf(`PRAGMA %s = %d`, name, value))
	return err
}

// checkApplied refuses a database with migrations this build does not know,
// as after a downgrade, or whose applied migrations were altered.
func checkApplied(connection *sql.DB, known []string) error {
	checksums := map[string]string{}
	for _, name := range known {
		content, err := migrationFiles.ReadFile(name)
		if err != nil {
			return fmt.Errorf("reading migration %s: %w", name, err)
		}
		checksums[baseName(name)] = checksum(content)
	}
	rows, err := connection.Query(`SELECT name, checksum FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("reading the applied migrations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, applied string
		if err := rows.Scan(&name, &applied); err != nil {
			return fmt.Errorf("reading the applied migrations: %w", err)
		}
		expected, found := checksums[name]
		if !found {
			return ErrNewerSchema
		}
		if applied != "" && applied != expected {
			return fmt.Errorf("%w: %s", ErrChangedMigration, name)
		}
	}
	return rows.Err()
}

func applyMigration(connection *sql.DB, name string) error {
	migrationName := baseName(name)

	var alreadyApplied int
	if err := connection.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, migrationName).Scan(&alreadyApplied); err != nil {
		return fmt.Errorf("checking migration %s: %w", migrationName, err)
	}
	if alreadyApplied > 0 {
		return nil
	}
	statements, err := migrationFiles.ReadFile(name)
	if err != nil {
		return fmt.Errorf("reading migration %s: %w", migrationName, err)
	}
	transaction, err := connection.Begin()
	if err != nil {
		return fmt.Errorf("starting migration %s: %w", migrationName, err)
	}
	defer transaction.Rollback()

	if _, err := transaction.Exec(string(statements)); err != nil {
		return fmt.Errorf("applying migration %s: %w", migrationName, err)
	}
	if _, err := transaction.Exec(`INSERT INTO schema_migrations (name, checksum, applied_at) VALUES (?, ?, ?)`,
		migrationName, checksum(statements), FormatTime(time.Now())); err != nil {
		return fmt.Errorf("recording migration %s: %w", migrationName, err)
	}
	return transaction.Commit()
}

func baseName(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// PendingMigrations reports how many migrations of the schema the database
// at path has not applied yet, without changing it.
func PendingMigrations(connection *sql.DB, schema Schema) (int, error) {
	names, err := migrationNames(schema)
	if err != nil {
		return 0, err
	}
	var applied int
	if err := connection.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		return len(names), nil
	}
	return max(0, len(names)-applied), nil
}
