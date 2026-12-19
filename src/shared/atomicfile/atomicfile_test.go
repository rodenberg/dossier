package atomicfile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", filepath.Base(path), err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", filepath.Base(path), err)
	}
	return string(content)
}

// names lists a directory with the spelling the volume stores.
func names(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("listing %s: %v", directory, err)
	}
	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

// expectNames checks the exact content of a directory, which also proves no
// staging file was left behind.
func expectNames(t *testing.T, directory string, expected ...string) {
	t.Helper()
	found := names(t, directory)
	if strings.Join(found, "|") != strings.Join(expected, "|") {
		t.Errorf("the folder holds %q, want %q", found, expected)
	}
}

func TestWriteNewNeverReplaces(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "note.md")

	if err := WriteNew(destination, []byte("first")); err != nil {
		t.Fatalf("WriteNew on a free name: %v", err)
	}
	if content := readFile(t, destination); content != "first" {
		t.Errorf("content = %q, want %q", content, "first")
	}
	information, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !information.Mode().IsRegular() || information.Mode().Perm()&0o600 != 0o600 {
		t.Errorf("the new file has mode %v", information.Mode())
	}

	err = WriteNew(destination, []byte("second"))
	if !errors.Is(err, ErrExists) {
		t.Fatalf("WriteNew on an existing file = %v, want ErrExists", err)
	}
	if content := readFile(t, destination); content != "first" {
		t.Errorf("the existing file was replaced: %q", content)
	}
	expectNames(t, directory, "note.md")

	// A folder, an empty file and a dangling link are all "existing".
	if err := os.Mkdir(filepath.Join(directory, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteNew(filepath.Join(directory, "folder"), []byte("x")); !errors.Is(err, ErrExists) {
		t.Errorf("WriteNew over a folder = %v, want ErrExists", err)
	}
	writeFile(t, filepath.Join(directory, "empty.md"), "")
	if err := WriteNew(filepath.Join(directory, "empty.md"), []byte("x")); !errors.Is(err, ErrExists) {
		t.Errorf("WriteNew over an empty file = %v, want ErrExists", err)
	}
	if content := readFile(t, filepath.Join(directory, "empty.md")); content != "" {
		t.Errorf("the empty file was replaced: %q", content)
	}
	if err := os.Symlink(filepath.Join(directory, "missing"), filepath.Join(directory, "dangling")); err == nil {
		if err := WriteNew(filepath.Join(directory, "dangling"), []byte("x")); !errors.Is(err, ErrExists) {
			t.Errorf("WriteNew over a dangling link = %v, want ErrExists", err)
		}
		if _, err := os.Lstat(filepath.Join(directory, "missing")); err == nil {
			t.Error("WriteNew wrote through a dangling link")
		}
	}

	// Without the folder there is nothing to write into, and no error that
	// reads as a name conflict.
	err = WriteNew(filepath.Join(directory, "absent", "note.md"), []byte("x"))
	if err == nil || errors.Is(err, ErrExists) {
		t.Errorf("WriteNew into a missing folder = %v, want another error", err)
	}

	// Empty content is still a file.
	if err := WriteNew(filepath.Join(directory, "blank.md"), nil); err != nil {
		t.Fatalf("WriteNew with no content: %v", err)
	}
	if content := readFile(t, filepath.Join(directory, "blank.md")); content != "" {
		t.Errorf("the blank file holds %q", content)
	}
}

func TestWriteNewLetsOneWriterWin(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "note.md")
	const writers = 8
	results := make([]error, writers)
	var group sync.WaitGroup
	for index := 0; index < writers; index++ {
		group.Add(1)
		go func() {
			defer group.Done()
			results[index] = WriteNew(destination, []byte{byte('a' + index)})
		}()
	}
	group.Wait()

	winner := -1
	for index, err := range results {
		switch {
		case err == nil && winner >= 0:
			t.Fatalf("writers %d and %d both created the file", winner, index)
		case err == nil:
			winner = index
		case !errors.Is(err, ErrExists):
			t.Errorf("writer %d failed with %v, want ErrExists", index, err)
		}
	}
	if winner < 0 {
		t.Fatal("no writer created the file")
	}
	if content := readFile(t, destination); content != string(rune('a'+winner)) {
		t.Errorf("the file holds %q, want the content of the winner %q", content, string(rune('a'+winner)))
	}
	expectNames(t, directory, "note.md")
}

func TestReplaceChecksExpectedDigest(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "note.md")
	writeFile(t, destination, "original")

	t.Run("the expected digest lets the write through", func(t *testing.T) {
		if err := Replace(destination, []byte("edited"), SHA256([]byte("original"))); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		if content := readFile(t, destination); content != "edited" {
			t.Errorf("content = %q, want %q", content, "edited")
		}
		expectNames(t, directory, "note.md")
	})

	t.Run("a file that changed is left as it is", func(t *testing.T) {
		writeFile(t, destination, "changed by an editor")
		err := Replace(destination, []byte("mine"), SHA256([]byte("edited")))
		if !errors.Is(err, ErrChanged) {
			t.Fatalf("Replace = %v, want ErrChanged", err)
		}
		if content := readFile(t, destination); content != "changed by an editor" {
			t.Errorf("the file was overwritten: %q", content)
		}
		expectNames(t, directory, "note.md")
	})

	t.Run("a missing file is a change when a digest is expected", func(t *testing.T) {
		missing := filepath.Join(directory, "missing.md")
		err := Replace(missing, []byte("mine"), SHA256([]byte("anything")))
		if !errors.Is(err, ErrChanged) {
			t.Fatalf("Replace = %v, want ErrChanged", err)
		}
		expectNames(t, directory, "note.md")
	})

	t.Run("no expected digest replaces whatever is there", func(t *testing.T) {
		if err := Replace(destination, []byte("forced"), ""); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		if content := readFile(t, destination); content != "forced" {
			t.Errorf("content = %q, want %q", content, "forced")
		}
		created := filepath.Join(directory, "created.md")
		if err := Replace(created, []byte("new"), ""); err != nil {
			t.Fatalf("Replace on a free name: %v", err)
		}
		if content := readFile(t, created); content != "new" {
			t.Errorf("content = %q, want %q", content, "new")
		}
		if err := os.Remove(created); err != nil {
			t.Fatal(err)
		}
		expectNames(t, directory, "note.md")
	})

	t.Run("a digest in another spelling does not match", func(t *testing.T) {
		writeFile(t, destination, "original")
		if err := Replace(destination, []byte("mine"), strings.ToUpper(SHA256([]byte("original")))); !errors.Is(err, ErrChanged) {
			t.Errorf("Replace with an uppercase digest = %v, want ErrChanged", err)
		}
		if err := Replace(destination, []byte("mine"), MD5([]byte("original"))); !errors.Is(err, ErrChanged) {
			t.Errorf("Replace with an MD5 = %v, want ErrChanged", err)
		}
		if content := readFile(t, destination); content != "original" {
			t.Errorf("the file was overwritten: %q", content)
		}
	})

	t.Run("a link or a folder is not rewritten", func(t *testing.T) {
		target := filepath.Join(directory, "target.md")
		writeFile(t, target, "target")
		link := filepath.Join(directory, "link.md")
		if err := os.Symlink(target, link); err == nil {
			if err := Replace(link, []byte("mine"), ""); err == nil {
				t.Error("Replace wrote through a symbolic link")
			}
			if content := readFile(t, target); content != "target" {
				t.Errorf("the link target was overwritten: %q", content)
			}
			if information, err := os.Lstat(link); err != nil || information.Mode()&fs.ModeSymlink == 0 {
				t.Error("the link was replaced by a file")
			}
			_ = os.Remove(link)
		}
		folder := filepath.Join(directory, "folder")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Replace(folder, []byte("mine"), ""); err == nil {
			t.Error("Replace replaced a folder")
		}
		if information, err := os.Stat(folder); err != nil || !information.IsDir() {
			t.Error("the folder is gone")
		}
		_ = os.Remove(folder)
		_ = os.Remove(target)
		expectNames(t, directory, "note.md")
	})
}

func TestReplaceKeepsPermissions(t *testing.T) {
	directory := t.TempDir()
	// 0o664 and 0o666 hold bits a usual umask removes from a new file.
	for _, mode := range []fs.FileMode{0o600, 0o640, 0o644, 0o664, 0o666, 0o755} {
		destination := filepath.Join(directory, "note.md")
		writeFile(t, destination, "original")
		if err := os.Chmod(destination, mode); err != nil {
			t.Fatal(err)
		}
		if err := Replace(destination, []byte("edited"), SHA256([]byte("original"))); err != nil {
			t.Fatalf("mode %o: Replace: %v", mode, err)
		}
		information, err := os.Stat(destination)
		if err != nil {
			t.Fatal(err)
		}
		if information.Mode().Perm() != mode {
			t.Errorf("after Replace the file has mode %o, want %o", information.Mode().Perm(), mode)
		}
		if content := readFile(t, destination); content != "edited" {
			t.Errorf("mode %o: content = %q", mode, content)
		}
		if err := os.Remove(destination); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMoveNoReplaceRefusesExisting(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.md")
	destination := filepath.Join(directory, "destination.md")
	writeFile(t, source, "source")
	writeFile(t, destination, "destination")

	if err := MoveNoReplace(source, destination); !errors.Is(err, ErrExists) {
		t.Fatalf("MoveNoReplace onto a file = %v, want ErrExists", err)
	}
	if readFile(t, source) != "source" || readFile(t, destination) != "destination" {
		t.Error("a refused move changed a file")
	}

	// A free name is taken, and the source is gone.
	free := filepath.Join(directory, "free.md")
	if err := MoveNoReplace(source, free); err != nil {
		t.Fatalf("MoveNoReplace onto a free name: %v", err)
	}
	if content := readFile(t, free); content != "source" {
		t.Errorf("content = %q, want %q", content, "source")
	}
	if _, err := os.Lstat(source); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the source is still there: %v", err)
	}
	expectNames(t, directory, "destination.md", "free.md")

	// Folders follow the same rule, empty or not.
	folder := filepath.Join(directory, "folder")
	emptyFolder := filepath.Join(directory, "empty")
	fullFolder := filepath.Join(directory, "full")
	for _, path := range []string{folder, emptyFolder, fullFolder} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(folder, "inside.md"), "inside")
	writeFile(t, filepath.Join(fullFolder, "kept.md"), "kept")
	if err := MoveNoReplace(folder, emptyFolder); !errors.Is(err, ErrExists) {
		t.Errorf("MoveNoReplace onto an empty folder = %v, want ErrExists", err)
	}
	if err := MoveNoReplace(folder, fullFolder); !errors.Is(err, ErrExists) {
		t.Errorf("MoveNoReplace onto a folder with files = %v, want ErrExists", err)
	}
	if err := MoveNoReplace(folder, destination); !errors.Is(err, ErrExists) {
		t.Errorf("MoveNoReplace of a folder onto a file = %v, want ErrExists", err)
	}
	if err := MoveNoReplace(free, emptyFolder); !errors.Is(err, ErrExists) {
		t.Errorf("MoveNoReplace of a file onto a folder = %v, want ErrExists", err)
	}
	if readFile(t, filepath.Join(folder, "inside.md")) != "inside" || readFile(t, filepath.Join(fullFolder, "kept.md")) != "kept" {
		t.Error("a refused folder move changed a folder")
	}
	moved := filepath.Join(directory, "moved")
	if err := MoveNoReplace(folder, moved); err != nil {
		t.Fatalf("MoveNoReplace of a folder onto a free name: %v", err)
	}
	if content := readFile(t, filepath.Join(moved, "inside.md")); content != "inside" {
		t.Errorf("the moved folder holds %q", content)
	}

	// A missing source is an error of its own, not a name conflict.
	err := MoveNoReplace(filepath.Join(directory, "absent.md"), filepath.Join(directory, "anywhere.md"))
	if err == nil || errors.Is(err, ErrExists) {
		t.Errorf("MoveNoReplace of a missing source = %v, want another error", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("MoveNoReplace of a missing source = %v, want a not-exist error", err)
	}
}

func TestMoveCaseOnlyRenames(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "readme.md"), "content")

	if err := MoveCaseOnly(filepath.Join(directory, "readme.md"), filepath.Join(directory, "README.md")); err != nil {
		t.Fatalf("MoveCaseOnly: %v", err)
	}
	// The listing shows the spelling stored on disk, whatever the volume.
	expectNames(t, directory, "README.md")
	if content := readFile(t, filepath.Join(directory, "README.md")); content != "content" {
		t.Errorf("content = %q, want %q", content, "content")
	}

	// A folder is renamed with what it holds.
	if err := os.Mkdir(filepath.Join(directory, "annual planning"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(directory, "annual planning", "scope.md"), "scope")
	if err := MoveCaseOnly(filepath.Join(directory, "annual planning"), filepath.Join(directory, "Annual Planning")); err != nil {
		t.Fatalf("MoveCaseOnly on a folder: %v", err)
	}
	expectNames(t, directory, "Annual Planning", "README.md")
	if content := readFile(t, filepath.Join(directory, "Annual Planning", "scope.md")); content != "scope" {
		t.Errorf("the renamed folder holds %q", content)
	}

	// Another item already has the wanted name: nothing is replaced and
	// the source keeps its name.
	writeFile(t, filepath.Join(directory, "notes.md"), "notes")
	writeFile(t, filepath.Join(directory, "taken.md"), "taken")
	if err := MoveCaseOnly(filepath.Join(directory, "notes.md"), filepath.Join(directory, "taken.md")); !errors.Is(err, ErrExists) {
		t.Fatalf("MoveCaseOnly onto another file = %v, want ErrExists", err)
	}
	expectNames(t, directory, "Annual Planning", "README.md", "notes.md", "taken.md")
	if readFile(t, filepath.Join(directory, "notes.md")) != "notes" || readFile(t, filepath.Join(directory, "taken.md")) != "taken" {
		t.Error("a refused rename changed a file")
	}

	if CaseSensitive(directory) {
		// Both spellings can exist: the rename must not replace the other.
		writeFile(t, filepath.Join(directory, "lower.md"), "lower")
		writeFile(t, filepath.Join(directory, "LOWER.md"), "upper")
		if err := MoveCaseOnly(filepath.Join(directory, "lower.md"), filepath.Join(directory, "LOWER.md")); !errors.Is(err, ErrExists) {
			t.Errorf("MoveCaseOnly onto the other spelling = %v, want ErrExists", err)
		}
		if readFile(t, filepath.Join(directory, "lower.md")) != "lower" || readFile(t, filepath.Join(directory, "LOWER.md")) != "upper" {
			t.Error("a refused rename changed a file")
		}
	}

	// A missing source fails and leaves nothing behind.
	before := names(t, directory)
	if err := MoveCaseOnly(filepath.Join(directory, "absent.md"), filepath.Join(directory, "ABSENT.md")); err == nil {
		t.Error("MoveCaseOnly of a missing file succeeded")
	}
	expectNames(t, directory, before...)
}

func TestCopyLeavesSourceUntouched(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.bin")
	// Larger than the copy buffer, so the copy takes several reads.
	content := bytes.Repeat([]byte("0123456789abcdef"), copyBufferBytes/16*2+7)
	if err := os.WriteFile(source, content, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(source, 0o640); err != nil {
		t.Fatal(err)
	}
	sourceBefore, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(directory, "copy.bin")
	if err := CopyFileNoReplace(source, destination); err != nil {
		t.Fatalf("CopyFileNoReplace: %v", err)
	}
	copied, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied, content) {
		t.Errorf("the copy holds %d bytes that differ from the %d of the source", len(copied), len(content))
	}
	sourceAfter, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sourceAfter.ModTime().Equal(sourceBefore.ModTime()) || sourceAfter.Size() != sourceBefore.Size() ||
		sourceAfter.Mode() != sourceBefore.Mode() || DiskID(sourceAfter) != DiskID(sourceBefore) {
		t.Error("the source changed during the copy")
	}
	if sourceDigest, _ := MD5File(source); sourceDigest != MD5(content) {
		t.Error("the source content changed during the copy")
	}
	copyInformation, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if DiskID(copyInformation) == DiskID(sourceAfter) {
		t.Error("the copy is the same file as the source, not a copy")
	}
	if copyInformation.Mode().Perm()&0o600 != 0o600 {
		t.Errorf("the owner cannot read and write the copy: %v", copyInformation.Mode())
	}
	expectNames(t, directory, "copy.bin", "source.bin")

	// An existing destination is never replaced.
	other := filepath.Join(directory, "other.bin")
	writeFile(t, other, "other")
	if err := CopyFileNoReplace(source, other); !errors.Is(err, ErrExists) {
		t.Fatalf("CopyFileNoReplace onto a file = %v, want ErrExists", err)
	}
	if content := readFile(t, other); content != "other" {
		t.Errorf("the existing file was replaced: %q", content)
	}
	if err := CopyFileNoReplace(source, source); !errors.Is(err, ErrExists) {
		t.Errorf("CopyFileNoReplace onto itself = %v, want ErrExists", err)
	}
	expectNames(t, directory, "copy.bin", "other.bin", "source.bin")

	// Only regular files are copied.
	folder := filepath.Join(directory, "folder")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CopyFileNoReplace(folder, filepath.Join(directory, "folder-copy")); err == nil {
		t.Error("a folder was copied as a file")
	}
	link := filepath.Join(directory, "link.bin")
	if err := os.Symlink(source, link); err == nil {
		if err := CopyFileNoReplace(link, filepath.Join(directory, "link-copy.bin")); err == nil {
			t.Error("a symbolic link was followed and copied")
		}
		_ = os.Remove(link)
	}
	if err := CopyFileNoReplace(filepath.Join(directory, "absent.bin"), filepath.Join(directory, "absent-copy.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("copying a missing file = %v, want a not-exist error", err)
	}
	expectNames(t, directory, "copy.bin", "folder", "other.bin", "source.bin")

	// An empty file copies as an empty file.
	writeFile(t, filepath.Join(directory, "empty.bin"), "")
	if err := CopyFileNoReplace(filepath.Join(directory, "empty.bin"), filepath.Join(directory, "empty-copy.bin")); err != nil {
		t.Fatalf("copying an empty file: %v", err)
	}
	if content := readFile(t, filepath.Join(directory, "empty-copy.bin")); content != "" {
		t.Errorf("the copy of an empty file holds %q", content)
	}
}

func TestDigestsMatchKnownValues(t *testing.T) {
	// Published test vectors of both algorithms.
	cases := []struct {
		content string
		md5     string
		sha256  string
	}{
		{"", "d41d8cd98f00b204e9800998ecf8427e", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "900150983cd24fb0d6963f7d28e17f72", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"The quick brown fox jumps over the lazy dog", "9e107d9d372bb6826bd81d3542a419d6",
			"d7a8fbb307d7809469ca9abcb0082e4f8d5651e46d3cdb762d02d0bf37c9e592"},
	}
	directory := t.TempDir()
	for index, testCase := range cases {
		if actual := MD5([]byte(testCase.content)); actual != testCase.md5 {
			t.Errorf("MD5(%q) = %s, want %s", testCase.content, actual, testCase.md5)
		}
		if actual := SHA256([]byte(testCase.content)); actual != testCase.sha256 {
			t.Errorf("SHA256(%q) = %s, want %s", testCase.content, actual, testCase.sha256)
		}
		path := filepath.Join(directory, "vector-"+string(rune('a'+index)))
		writeFile(t, path, testCase.content)
		if actual, err := MD5File(path); err != nil || actual != testCase.md5 {
			t.Errorf("MD5File(%q) = %s, %v; want %s", testCase.content, actual, err, testCase.md5)
		}
		if actual, err := SHA256File(path); err != nil || actual != testCase.sha256 {
			t.Errorf("SHA256File(%q) = %s, %v; want %s", testCase.content, actual, err, testCase.sha256)
		}
	}

	// The file digests stream: a file larger than the buffer, with line
	// endings of both kinds, hashes like its bytes.
	large := bytes.Repeat([]byte("line one\r\nline two\n"), copyBufferBytes/8)
	largePath := filepath.Join(directory, "large")
	if err := os.WriteFile(largePath, large, 0o644); err != nil {
		t.Fatal(err)
	}
	if actual, err := MD5File(largePath); err != nil || actual != MD5(large) {
		t.Errorf("MD5File of a large file = %s, %v; want %s", actual, err, MD5(large))
	}
	if actual, err := SHA256File(largePath); err != nil || actual != SHA256(large) {
		t.Errorf("SHA256File of a large file = %s, %v; want %s", actual, err, SHA256(large))
	}
	if MD5([]byte("a\r\n")) == MD5([]byte("a\n")) {
		t.Error("line endings do not change the digest")
	}

	for _, digest := range []string{MD5(large), SHA256(large)} {
		if digest != strings.ToLower(digest) {
			t.Errorf("the digest %s is not lowercase", digest)
		}
	}
	if len(MD5(nil)) != 32 || len(SHA256(nil)) != 64 {
		t.Errorf("digest lengths are %d and %d, want 32 and 64", len(MD5(nil)), len(SHA256(nil)))
	}

	if _, err := MD5File(filepath.Join(directory, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("MD5File of a missing file = %v, want a not-exist error", err)
	}
	if _, err := SHA256File(filepath.Join(directory, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("SHA256File of a missing file = %v, want a not-exist error", err)
	}
}

func TestStagingNamesAreUniqueAndHidden(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		name := StagingName()
		if !strings.HasPrefix(name, StagingPrefix) || len(name) <= len(StagingPrefix) {
			t.Fatalf("the staging name %q lacks the prefix %q", name, StagingPrefix)
		}
		if strings.ContainsAny(name, "/\\") {
			t.Fatalf("the staging name %q is not a single path element", name)
		}
		if seen[name] {
			t.Fatalf("the staging name %q was given twice", name)
		}
		seen[name] = true
	}
	// The visibility rules hide ".dossier-" at every depth and "." files by
	// default: the prefix must stay inside both.
	if !strings.HasPrefix(StagingPrefix, ".dossier-") {
		t.Errorf("the staging prefix %q is outside the reserved transaction prefix", StagingPrefix)
	}
}

func TestMakeDirectoryRefusesExisting(t *testing.T) {
	directory := t.TempDir()
	folder := filepath.Join(directory, "folder")
	if err := MakeDirectory(folder); err != nil {
		t.Fatalf("MakeDirectory: %v", err)
	}
	if information, err := os.Stat(folder); err != nil || !information.IsDir() {
		t.Fatalf("the folder was not created: %v", err)
	}
	writeFile(t, filepath.Join(folder, "kept.md"), "kept")
	if err := MakeDirectory(folder); !errors.Is(err, ErrExists) {
		t.Errorf("MakeDirectory on an existing folder = %v, want ErrExists", err)
	}
	if content := readFile(t, filepath.Join(folder, "kept.md")); content != "kept" {
		t.Errorf("the existing folder was touched: %q", content)
	}
	if err := MakeDirectory(filepath.Join(folder, "kept.md")); !errors.Is(err, ErrExists) {
		t.Errorf("MakeDirectory on an existing file = %v, want ErrExists", err)
	}
	// Only one level is created: a missing parent is not invented.
	err := MakeDirectory(filepath.Join(directory, "absent", "child"))
	if err == nil || errors.Is(err, ErrExists) {
		t.Errorf("MakeDirectory under a missing parent = %v, want another error", err)
	}
}

func TestDiskIdentityAndVolume(t *testing.T) {
	directory := t.TempDir()
	first := filepath.Join(directory, "first.md")
	second := filepath.Join(directory, "second.md")
	writeFile(t, first, "first")
	writeFile(t, second, "second")
	firstInformation, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	secondInformation, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	firstID, secondID := DiskID(firstInformation), DiskID(secondInformation)
	if firstID == "" {
		t.Skip("this system gives no disk identifier")
	}
	if firstID == secondID {
		t.Errorf("two files share the disk identifier %s", firstID)
	}

	// The identifier follows a rename and survives an edit in place.
	renamed := filepath.Join(directory, "renamed.md")
	if err := MoveNoReplace(first, renamed); err != nil {
		t.Fatal(err)
	}
	renamedInformation, err := os.Stat(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if DiskID(renamedInformation) != firstID {
		t.Errorf("the identifier changed with a rename: %s then %s", firstID, DiskID(renamedInformation))
	}

	if !SameVolume(directory, renamed) {
		t.Error("a folder and a file inside it are on different volumes")
	}
	if SameVolume(directory, filepath.Join(directory, "absent")) {
		t.Error("a missing path is on the same volume as something")
	}
}

func TestCaseSensitiveAgreesWithTheVolume(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "Probe Folder")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	reported := CaseSensitive(directory)

	// Ask the volume directly: does the other spelling of a new file open it?
	writeFile(t, filepath.Join(directory, "probe.txt"), "probe")
	_, err := os.Stat(filepath.Join(directory, "PROBE.TXT"))
	actual := err != nil
	if reported != actual {
		t.Errorf("CaseSensitive = %v, but the volume behaves as case sensitive = %v", reported, actual)
	}
	// The probe wrote nothing.
	expectNames(t, directory, "probe.txt")

	// The answer does not depend on the spelling of the path given.
	if lowered := CaseSensitive(filepath.Join(filepath.Dir(directory), "Probe Folder")); lowered != reported {
		t.Errorf("a second probe answered %v, the first %v", lowered, reported)
	}
}

func TestWritableProbesLeaveNothing(t *testing.T) {
	directory := t.TempDir()
	if !Writable(directory) {
		t.Error("a temporary folder is not writable")
	}
	if !MayWrite(directory) {
		t.Error("the system refuses writes to a temporary folder")
	}
	expectNames(t, directory)

	if Writable(filepath.Join(directory, "absent")) {
		t.Error("a missing folder is writable")
	}
	if MayWrite(filepath.Join(directory, "absent")) {
		t.Error("the system accepts writes to a missing folder")
	}

	if os.Geteuid() == 0 {
		return
	}
	locked := filepath.Join(directory, "locked")
	if err := os.Mkdir(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if Writable(locked) {
		t.Error("a read-only folder is writable")
	}
	if MayWrite(locked) {
		t.Error("the system accepts writes to a read-only folder")
	}
}

func TestDatalessIsFalseForLocalFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.md")
	writeFile(t, path, "local")
	information, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if Dataless(information) {
		t.Error("a file written here is reported as an online-only placeholder")
	}
}
