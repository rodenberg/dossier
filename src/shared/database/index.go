package database

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// IndexApplicationID marks a database file as a Dossier content index
// ("NBKI").
const IndexApplicationID = 0x4E424B49

// OpenIndex opens the content index in the dossier folder, creating it when
// missing. The index is derived from the files, so one that is damaged is
// replaced by an empty one. A file that is not a Dossier index is refused.
func OpenIndex(path string) (*sql.DB, error) {
	header, probeError := ProbeHeader(path)
	if probeError == nil && !header.IsIndex() {
		if information, err := os.Stat(path); err == nil && information.Size() > 0 {
			return nil, fmt.Errorf("%s is not a Dossier index", path)
		}
	}
	connection, err := open(path, SchemaIndex, folderOptions)
	if err == nil || errors.Is(err, ErrNewerSchema) || probeError != nil || !header.IsIndex() {
		return connection, err
	}
	for _, suffix := range []string{"", "-journal"} {
		_ = os.Remove(path + suffix)
	}
	return open(path, SchemaIndex, folderOptions)
}

// RemoveDocument drops what the index holds about a file.
func RemoveDocument(index *sql.DB, fileID int64) error {
	_, textError := index.Exec(`DELETE FROM search_documents WHERE rowid = ?`, fileID)
	_, rowError := index.Exec(`DELETE FROM documents WHERE file_id = ?`, fileID)
	return errors.Join(textError, rowError)
}

// ClearIndex empties the index so the next scan rebuilds it.
func ClearIndex(index *sql.DB) error {
	transaction, err := index.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, statement := range []string{`DELETE FROM search_documents`, `DELETE FROM documents`} {
		if _, err := transaction.Exec(statement); err != nil {
			return err
		}
	}
	return transaction.Commit()
}
