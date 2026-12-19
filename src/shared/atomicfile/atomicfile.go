// Package atomicfile writes and moves files so a crash or a concurrent
// editor never leaves a half-written file or a silently replaced one: content
// is staged beside its destination, flushed, then published by a rename.
package atomicfile

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/google/uuid"
)

// StagingPrefix starts the name of every staging file and folder. The
// visibility rules hide it at every depth.
const StagingPrefix = ".dossier-staging-"

const (
	defaultFileMode      fs.FileMode = 0o644
	defaultDirectoryMode fs.FileMode = 0o755
	copyBufferBytes                  = 256 * 1024
)

// ErrExists tells the destination already exists: nothing was replaced.
var ErrExists = errors.New("the destination already exists")

// ErrChanged tells the file no longer has the content the caller expected.
var ErrChanged = errors.New("the file changed on disk")

// StagingName returns a new unique staging name.
func StagingName() string {
	return StagingPrefix + uuid.NewString()
}

// MD5File streams a file and returns its lowercase MD5, the change detector
// of the index. It never buffers the whole file.
func MD5File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := md5.New()
	if _, err := io.CopyBuffer(hash, file, make([]byte, copyBufferBytes)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// SHA256File streams a file and returns its lowercase SHA-256, the digest
// used for write conflicts and publication.
func SHA256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.CopyBuffer(hash, file, make([]byte, copyBufferBytes)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// SHA256 returns the lowercase SHA-256 of bytes.
func SHA256(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// MD5 returns the lowercase MD5 of bytes.
func MD5(content []byte) string {
	sum := md5.Sum(content)
	return hex.EncodeToString(sum[:])
}

// stage writes content to a staging file beside destination and flushes it.
func stage(destination string, content []byte, mode fs.FileMode) (string, error) {
	staging := filepath.Join(filepath.Dir(destination), StagingName())
	file, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	_, writeError := file.Write(content)
	syncError := file.Sync()
	closeError := file.Close()
	if err := errors.Join(writeError, syncError, closeError); err != nil {
		_ = os.Remove(staging)
		return "", err
	}
	return staging, nil
}

// WriteNew creates a file that must not exist yet. A file created by
// someone else in the meantime wins: the call fails with ErrExists.
func WriteNew(destination string, content []byte) error {
	staging, err := stage(destination, content, defaultFileMode)
	if err != nil {
		return fmt.Errorf("staging %s: %w", filepath.Base(destination), err)
	}
	if err := MoveNoReplace(staging, destination); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
}

// Replace rewrites an existing file with its original permissions. When
// expectedSHA256 is not empty the file must still have that digest, checked
// right before the rename; otherwise the call fails with ErrChanged and the
// file on disk is left as it is.
func Replace(destination string, content []byte, expectedSHA256 string) error {
	mode, existing := defaultFileMode, false
	if information, err := os.Lstat(destination); err == nil {
		if !information.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", filepath.Base(destination))
		}
		mode, existing = information.Mode().Perm(), true
	} else if expectedSHA256 != "" {
		return fmt.Errorf("%w: %s is missing", ErrChanged, filepath.Base(destination))
	}
	staging, err := stage(destination, content, mode)
	if err != nil {
		return fmt.Errorf("staging %s: %w", filepath.Base(destination), err)
	}
	if existing {
		// The process mask trims the mode of a new file; the original
		// permissions are set again, group and other bits included.
		if err := os.Chmod(staging, mode); err != nil {
			_ = os.Remove(staging)
			return fmt.Errorf("staging %s: %w", filepath.Base(destination), err)
		}
	}
	if expectedSHA256 != "" {
		current, err := SHA256File(destination)
		if err != nil || current != expectedSHA256 {
			_ = os.Remove(staging)
			return fmt.Errorf("%w: %s", ErrChanged, filepath.Base(destination))
		}
	}
	if err := os.Rename(staging, destination); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
}

// MoveNoReplace renames source to destination on the same volume and fails
// with ErrExists instead of replacing anything.
func MoveNoReplace(source string, destination string) error {
	err := renameExclusive(source, destination)
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.ENOTEMPTY) {
		return ErrExists
	}
	return err
}

// MoveCaseOnly renames an item to a name that differs only by case or
// Unicode form, through a unique temporary name: on a case-insensitive
// volume the destination "exists" as the source itself.
func MoveCaseOnly(source string, destination string) error {
	temporary := filepath.Join(filepath.Dir(source), StagingName())
	if err := os.Rename(source, temporary); err != nil {
		return err
	}
	if err := MoveNoReplace(temporary, destination); err != nil {
		_ = os.Rename(temporary, source)
		return err
	}
	return nil
}

// CopyFileNoReplace copies a regular file to a destination that must not
// exist, through a staging file. The source is left untouched.
func CopyFileNoReplace(source string, destination string) error {
	information, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !information.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", filepath.Base(source))
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	staging := filepath.Join(filepath.Dir(destination), StagingName())
	output, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, information.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	_, copyError := io.CopyBuffer(output, input, make([]byte, copyBufferBytes))
	syncError := output.Sync()
	closeError := output.Close()
	if err := errors.Join(copyError, syncError, closeError); err != nil {
		_ = os.Remove(staging)
		return err
	}
	if err := MoveNoReplace(staging, destination); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
}

// MakeDirectory creates one directory that must not exist yet.
func MakeDirectory(path string) error {
	if err := os.Mkdir(path, defaultDirectoryMode); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		return err
	}
	return nil
}

// DiskID identifies a file on its volume, so an app move or an unambiguous
// external rename can keep its identity. Empty where unsupported.
func DiskID(information fs.FileInfo) string {
	if status, available := information.Sys().(*syscall.Stat_t); available {
		return fmt.Sprintf("%d:%d", status.Dev, status.Ino)
	}
	return ""
}

// SameVolume reports whether two existing paths sit on the same volume.
func SameVolume(first string, second string) bool {
	firstInformation, firstError := os.Stat(first)
	secondInformation, secondError := os.Stat(second)
	if firstError != nil || secondError != nil {
		return false
	}
	firstStatus, firstAvailable := firstInformation.Sys().(*syscall.Stat_t)
	secondStatus, secondAvailable := secondInformation.Sys().(*syscall.Stat_t)
	return firstAvailable && secondAvailable && firstStatus.Dev == secondStatus.Dev
}

// CaseSensitive probes whether the volume holding an existing directory
// tells names apart by case. It writes nothing: it looks up the directory
// under the other case of its own name.
func CaseSensitive(directory string) bool {
	current := filepath.Clean(directory)
	for current != "/" && current != "." {
		name := filepath.Base(current)
		swapped := swapCase(name)
		if swapped != name {
			original, originalError := os.Stat(current)
			other, otherError := os.Stat(filepath.Join(filepath.Dir(current), swapped))
			if originalError != nil {
				break
			}
			if otherError != nil {
				return true
			}
			return !os.SameFile(original, other)
		}
		current = filepath.Dir(current)
	}
	// No letter in the path: fall back on the usual default of the system.
	return runtime.GOOS != "darwin" && runtime.GOOS != "windows"
}

func swapCase(name string) string {
	upper, lower := strings.ToUpper(name), strings.ToLower(name)
	if name != upper {
		return upper
	}
	return lower
}

// Writable reports whether files can be created in an existing directory,
// by creating and removing a staging file.
func Writable(directory string) bool {
	probe := filepath.Join(directory, StagingName())
	file, err := os.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, defaultFileMode)
	if err != nil {
		return false
	}
	_ = file.Close()
	return os.Remove(probe) == nil
}
