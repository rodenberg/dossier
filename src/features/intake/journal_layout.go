package intake

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// The capture folder of a dossier. It is hidden from the tree and the search:
// its records are read in the inbox.
const (
	captureInbox   = visibility.CaptureFolder + "/inbox"
	journalFolder  = visibility.CaptureFolder + "/journal"
	meetingsInbox  = captureInbox + "/meetings"
	activityInbox  = captureInbox + "/activities"
	singularInbox  = captureInbox + "/activity"
	activitySuffix = "_activity.md"
)

// maximumCaptureBytes bounds a meeting or digest that is read whole.
const maximumCaptureBytes = 16 * 1024 * 1024

// captureSources are the folders that are processed; "activity" is accepted
// beside "activities".
var captureSources = []struct{ folder, kind, extension string }{
	{meetingsInbox, kindMeeting, ".json"},
	{activityInbox, kindActivity, ".md"},
	{singularInbox, kindActivity, ".md"},
}

const (
	kindMeeting  = "Meeting"
	kindActivity = "Activity"
)

// ensureCaptureFolders creates the capture folders that are missing. An
// "activity" folder stands for "activities", which is then not made.
func ensureCaptureFolders(current *session.Session) error {
	folders := []string{meetingsInbox, journalFolder}
	if _, information, err := current.Locate(singularInbox); err != nil || information == nil || !information.IsDir() {
		folders = append(folders, activityInbox)
	}
	for _, folder := range folders {
		if _, err := ensureDirectory(current, folder); err != nil {
			return fmt.Errorf("creating %s: %w", folder, err)
		}
	}
	return nil
}

// dayFolder is the journal folder of a date, such as journal/2026/December/22.
func dayFolder(day time.Time) string {
	return fmt.Sprintf("%s/%d/%s/%d", journalFolder, day.Year(), day.Month(), day.Day())
}

// captures lists the files waiting in the capture inbox, and counts those
// that cannot be read.
func captures(current *session.Session) (map[string][]arrival, int) {
	found := map[string][]arrival{}
	blocked := 0
	for _, source := range captureSources {
		absolute, information, err := current.Locate(source.folder)
		if err != nil || information == nil || !information.IsDir() {
			continue
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			blocked++
			continue
		}
		for _, entry := range entries {
			information, err := entry.Info()
			if err != nil || !information.Mode().IsRegular() || strings.HasPrefix(entry.Name(), ".") ||
				!strings.EqualFold(filepath.Ext(entry.Name()), source.extension) {
				continue
			}
			if atomicfile.Dataless(information) {
				blocked++
				continue
			}
			found[source.kind] = append(found[source.kind], arrival{path: pathkeys.Join(source.folder, entry.Name()),
				absolute: filepath.Join(absolute, entry.Name()), information: information})
		}
	}
	return found, blocked
}

// freeTarget returns the path a file takes in a folder: the wanted name, a
// numbered one when other bytes hold it, or the holder when it already has
// exactly these bytes.
func freeTarget(folder string, name string, content []byte) (path string, holds bool, err error) {
	extension := filepath.Ext(name)
	stem := strings.TrimSuffix(name, extension)
	for number := 1; number <= maximumNumberedTry; number++ {
		candidate := filepath.Join(folder, name)
		if number > 1 {
			candidate = filepath.Join(folder, fmt.Sprintf("%s %d%s", stem, number, extension))
		}
		existing, err := os.ReadFile(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			return candidate, false, nil
		}
		if err != nil {
			return "", false, err
		}
		if bytes.Equal(existing, content) {
			return candidate, true, nil
		}
	}
	return "", false, atomicfile.ErrExists
}

// fileAway moves a processed capture into its journal folder without ever
// replacing a file, and returns where it is now.
func fileAway(current *session.Session, found arrival, folder string, name string, content []byte) (string, error) {
	directory, err := ensureDirectory(current, folder)
	if err != nil {
		return "", err
	}
	target, holds, err := freeTarget(directory, name, content)
	if err != nil {
		return "", err
	}
	// The same bytes are already filed: keep both rather than delete one.
	if holds {
		if target, _, err = freeTarget(directory, "duplicate of "+name, nil); err != nil {
			return "", err
		}
	}
	if err := atomicfile.MoveNoReplace(found.absolute, target); err != nil {
		return "", err
	}
	return pathkeys.Join(folder, filepath.Base(target)), nil
}
