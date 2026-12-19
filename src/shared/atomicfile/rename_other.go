//go:build !darwin

package atomicfile

import (
	"io/fs"
	"os"
)

// renameExclusive renames without replacing. A file is published with a
// hard link, which fails when the destination exists; a directory is checked
// first, as these systems offer no exclusive directory rename everywhere.
func renameExclusive(source string, destination string) error {
	information, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !information.IsDir() {
		if err := os.Link(source, destination); err != nil {
			return err
		}
		return os.Remove(source)
	}
	if _, err := os.Lstat(destination); err == nil {
		return fs.ErrExist
	}
	return os.Rename(source, destination)
}
