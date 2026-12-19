// Package catalogrows keeps the folder and file rows of the catalog in step
// with the dossier folder: it creates a folder row with its ancestors,
// looks rows up by path and rewrites the paths under a moved item while
// keeping their identifiers.
package catalogrows

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"dossier/src/shared/pathkeys"
)

// Executor is a database or a transaction.
type Executor interface {
	Exec(query string, arguments ...any) (sql.Result, error)
	Query(query string, arguments ...any) (*sql.Rows, error)
	QueryRow(query string, arguments ...any) *sql.Row
}

// FolderID returns the identifier of the folder row at a path.
func FolderID(executor Executor, relativePath string, caseSensitive bool) (string, bool, error) {
	var identifier string
	err := executor.QueryRow(`SELECT id FROM folders WHERE path_key = ?`, pathkeys.Key(relativePath, caseSensitive)).Scan(&identifier)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading the folder row: %w", err)
	}
	return identifier, true, nil
}

// EnsureFolder returns the identifier of the folder row at a path, creating
// it and its missing ancestors. The root is the empty path.
func EnsureFolder(executor Executor, relativePath string, caseSensitive bool) (string, error) {
	normalized := pathkeys.Normalize(relativePath)
	if identifier, found, err := FolderID(executor, normalized, caseSensitive); err != nil || found {
		return identifier, err
	}
	var parent any
	if normalized != "" {
		parentID, err := EnsureFolder(executor, pathkeys.Parent(normalized), caseSensitive)
		if err != nil {
			return "", err
		}
		parent = parentID
	}
	identifier := uuid.NewString()
	if _, err := executor.Exec(`INSERT INTO folders (id, parent_id, path, path_key, name_key) VALUES (?, ?, ?, ?, ?)`,
		identifier, parent, normalized, pathkeys.Key(normalized, caseSensitive), pathkeys.NameKey(pathkeys.Base(normalized))); err != nil {
		return "", fmt.Errorf("creating the folder row: %w", err)
	}
	return identifier, nil
}

// FileID returns the identifier of the file row at a path.
func FileID(executor Executor, relativePath string, caseSensitive bool) (int64, bool, error) {
	var identifier int64
	err := executor.QueryRow(`SELECT id FROM files WHERE path_key = ?`, pathkeys.Key(relativePath, caseSensitive)).Scan(&identifier)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading the file row: %w", err)
	}
	return identifier, true, nil
}

type movedRow struct {
	identifier any
	path       string
}

// MoveFolder rewrites the rows of a folder and of everything under it to a
// new path. Identifiers are kept, so project membership, links and search
// rows follow the move.
func MoveFolder(executor Executor, oldPath string, newPath string, caseSensitive bool) error {
	oldPath, newPath = pathkeys.Normalize(oldPath), pathkeys.Normalize(newPath)
	oldKey := pathkeys.Key(oldPath, caseSensitive)
	folderID, found, err := FolderID(executor, oldPath, caseSensitive)
	if err != nil || !found {
		return err
	}
	parentID, err := EnsureFolder(executor, pathkeys.Parent(newPath), caseSensitive)
	if err != nil {
		return err
	}
	folders, err := rowsUnder(executor, `SELECT id, path, path_key FROM folders WHERE path_key = ? OR path_key LIKE ? ESCAPE '\'`, oldKey)
	if err != nil {
		return err
	}
	files, err := rowsUnder(executor, `SELECT id, path, path_key FROM files WHERE path_key = ? OR path_key LIKE ? ESCAPE '\'`, oldKey)
	if err != nil {
		return err
	}
	// Free the keys first: a swap inside the subtree must not collide.
	for _, folder := range folders {
		if _, err := executor.Exec(`UPDATE folders SET path_key = ? WHERE id = ?`, "\x00moving/"+fmt.Sprint(folder.identifier), folder.identifier); err != nil {
			return fmt.Errorf("moving the folder rows: %w", err)
		}
	}
	for _, file := range files {
		if _, err := executor.Exec(`UPDATE files SET path_key = ? WHERE id = ?`, "\x00moving/"+fmt.Sprint(file.identifier), file.identifier); err != nil {
			return fmt.Errorf("moving the file rows: %w", err)
		}
	}
	for _, folder := range folders {
		moved := newPath + folder.path[len(oldPath):]
		if _, err := executor.Exec(`UPDATE folders SET path = ?, path_key = ?, name_key = ? WHERE id = ?`,
			moved, pathkeys.Key(moved, caseSensitive), pathkeys.NameKey(pathkeys.Base(moved)), folder.identifier); err != nil {
			return fmt.Errorf("moving the folder rows: %w", err)
		}
	}
	for _, file := range files {
		moved := newPath + file.path[len(oldPath):]
		if _, err := executor.Exec(`UPDATE files SET path = ?, path_key = ? WHERE id = ?`,
			moved, pathkeys.Key(moved, caseSensitive), file.identifier); err != nil {
			return fmt.Errorf("moving the file rows: %w", err)
		}
	}
	if _, err := executor.Exec(`UPDATE folders SET parent_id = ? WHERE id = ?`, parentID, folderID); err != nil {
		return fmt.Errorf("moving the folder row: %w", err)
	}
	return nil
}

func rowsUnder(executor Executor, query string, key string) ([]movedRow, error) {
	rows, err := executor.Query(query, key, EscapeLike(key)+"/%")
	if err != nil {
		return nil, fmt.Errorf("reading the rows to move: %w", err)
	}
	defer rows.Close()
	var found []movedRow
	for rows.Next() {
		var row movedRow
		var rowKey string
		if err := rows.Scan(&row.identifier, &row.path, &rowKey); err != nil {
			return nil, err
		}
		// LIKE ignores the case of ASCII letters: on a case-sensitive
		// volume it also returns the rows under "Notes" for "notes". Keys
		// are compared exactly here.
		if pathkeys.Within(rowKey, key) {
			found = append(found, row)
		}
	}
	return found, rows.Err()
}

// MoveFile rewrites the row of one file to a new path, keeping its
// identifier.
func MoveFile(executor Executor, oldPath string, newPath string, caseSensitive bool) error {
	newPath = pathkeys.Normalize(newPath)
	fileID, found, err := FileID(executor, oldPath, caseSensitive)
	if err != nil || !found {
		return err
	}
	folderID, err := EnsureFolder(executor, pathkeys.Parent(newPath), caseSensitive)
	if err != nil {
		return err
	}
	name := pathkeys.Base(newPath)
	// A stale row at the destination would break the unique key.
	if _, err := executor.Exec(`DELETE FROM files WHERE path_key = ? AND id <> ?`, pathkeys.Key(newPath, caseSensitive), fileID); err != nil {
		return fmt.Errorf("clearing the destination row: %w", err)
	}
	if _, err := executor.Exec(`UPDATE files SET folder_id = ?, path = ?, path_key = ?, name = ?, name_key = ?, extension = ? WHERE id = ?`,
		folderID, newPath, pathkeys.Key(newPath, caseSensitive), name, pathkeys.NameKey(name), pathkeys.Extension(name), fileID); err != nil {
		return fmt.Errorf("moving the file row: %w", err)
	}
	return nil
}

// EscapeLike escapes the wildcards of a LIKE pattern; use with ESCAPE '\'.
func EscapeLike(text string) string {
	escaped := make([]rune, 0, len(text))
	for _, character := range text {
		if character == '%' || character == '_' || character == '\\' {
			escaped = append(escaped, '\\')
		}
		escaped = append(escaped, character)
	}
	return string(escaped)
}

// Under returns the SQL condition arguments that select a path key and
// everything below it: "column = ? OR column LIKE ? ESCAPE '\'".
func Under(key string) (string, string) {
	return key, EscapeLike(key) + "/%"
}
