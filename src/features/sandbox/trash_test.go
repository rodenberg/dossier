//go:build darwin && cgo

package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// The real Trash, with a file this test makes.
func TestMoveToTrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dossier-trash-test.txt")
	if err := os.WriteFile(path, []byte("test"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveToTrash(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("the file stayed")
	}
}
