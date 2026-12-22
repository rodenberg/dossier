package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"modernc.org/sqlite"
)

// headerLength is the size of the SQLite file header.
const headerLength = 100

// Offsets of the fields of the SQLite header this package reads.
const (
	headerMagic              = "SQLite format 3\x00"
	headerUserVersionOffset  = 60
	headerApplicationIDStart = 68
)

// Header is what the first bytes of a file tell about it, read without
// opening it as a database: no journal, lock or timestamp changes.
type Header struct {
	// SQLite tells the file starts like an SQLite database.
	SQLite bool
	// ApplicationID is the application identifier of the header.
	ApplicationID uint32
	// UserVersion is the schema version of the header.
	UserVersion uint32
}

// Owned tells the file is a Dossier catalog.
func (header Header) Owned() bool {
	return header.SQLite && header.ApplicationID == ApplicationID
}

// IsIndex tells the file is a Dossier content index.
func (header Header) IsIndex() bool {
	return header.SQLite && header.ApplicationID == IndexApplicationID
}

// ProbeHeader reads the header of a file. A file too short to hold one is
// reported as not SQLite.
func ProbeHeader(path string) (Header, error) {
	file, err := os.Open(path)
	if err != nil {
		return Header{}, err
	}
	defer file.Close()
	buffer := make([]byte, headerLength)
	if _, err := io.ReadFull(file, buffer); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return Header{}, nil
		}
		return Header{}, err
	}
	if string(buffer[:len(headerMagic)]) != headerMagic {
		return Header{}, nil
	}
	return Header{
		SQLite:        true,
		ApplicationID: binary.BigEndian.Uint32(buffer[headerApplicationIDStart:]),
		UserVersion:   binary.BigEndian.Uint32(buffer[headerUserVersionOffset:]),
	}, nil
}

// backupSource is the part of the driver connection that starts a backup.
type backupSource interface {
	NewBackup(destination string) (*sqlite.Backup, error)
}

// Snapshot writes a standalone copy of the database to destination with the
// SQLite online backup API, leaves it in rollback journal mode, closes it and
// verifies its integrity and foreign keys. An open WAL database is never
// copied as a single file. It returns the SHA-256 of the finished file.
func Snapshot(ctx context.Context, source *sql.DB, destination string) (string, error) {
	if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("clearing the snapshot staging file: %w", err)
	}
	connection, err := source.Conn(ctx)
	if err != nil {
		return "", fmt.Errorf("reserving a connection for the snapshot: %w", err)
	}
	err = connection.Raw(func(driverConnection any) error {
		backupConnection, supported := driverConnection.(backupSource)
		if !supported {
			return errors.New("the database driver cannot take snapshots")
		}
		backup, err := backupConnection.NewBackup(destination)
		if err != nil {
			return err
		}
		if _, err := backup.Step(-1); err != nil {
			_ = backup.Finish()
			return err
		}
		return backup.Finish()
	})
	_ = connection.Close()
	if err != nil {
		return "", fmt.Errorf("copying the database: %w", err)
	}
	if err := Seal(destination); err != nil {
		return "", err
	}
	return FileDigest(destination)
}

// Seal puts a database file in rollback journal mode, checks its integrity
// and foreign keys and closes it, leaving one self-contained file.
func Seal(path string) error {
	copyConnection, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("opening the snapshot: %w", err)
	}
	defer copyConnection.Close()
	copyConnection.SetMaxOpenConns(1)

	var mode string
	if err := copyConnection.QueryRow(`PRAGMA journal_mode = DELETE`).Scan(&mode); err != nil {
		return fmt.Errorf("sealing the snapshot: %w", err)
	}
	return verify(copyConnection)
}

// Verify checks the integrity and the foreign keys of a closed database
// file. The file is opened read-only.
func Verify(path string) error {
	connection, err := sql.Open("sqlite", "file:"+escapeURIPath(path)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("opening the database to verify it: %w", err)
	}
	defer connection.Close()
	connection.SetMaxOpenConns(1)
	return verify(connection)
}

func verify(connection *sql.DB) error {
	var result string
	if err := connection.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		return fmt.Errorf("checking the database integrity: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("the database failed its integrity check: %s", result)
	}
	rows, err := connection.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("checking the foreign keys: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("the database has rows that break a foreign key")
	}
	return rows.Err()
}

// FileDigest returns the lowercase SHA-256 of a file.
func FileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// escapeURIPath escapes the characters that end the path of an SQLite URI.
func escapeURIPath(path string) string {
	escaped := make([]byte, 0, len(path))
	for index := 0; index < len(path); index++ {
		character := path[index]
		switch character {
		case '?', '#', '%':
			escaped = append(escaped, fmt.Sprintf("%%%02X", character)...)
		default:
			escaped = append(escaped, character)
		}
	}
	return string(escaped)
}
