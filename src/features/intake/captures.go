package intake

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// Records creates what a meeting names and the catalog does not have yet.
type Records interface {
	EnsureTag(current *session.Session, label string) (string, error)
	EnsureProject(current *session.Session, name string) (domain.Project, error)
}

// captureFailure is why a capture stays in the inbox, until the file changes.
type captureFailure struct {
	size, mtime int64
	reason      string
}

// processCaptures handles every stable file of the capture inbox and reports
// how many are still being written.
func (service *Service) processCaptures(current *session.Session) int {
	if service.records == nil || !current.Writable() {
		return 0
	}
	waiting := 0
	found, _ := captures(current)
	for _, kind := range []string{kindMeeting, kindActivity} {
		for _, file := range found[kind] {
			if service.operationContext().Err() != nil {
				return waiting
			}
			if failed, ok := service.failureOf(file); ok && failed != "" {
				continue
			}
			if service.readiness(file) != arrivalStable {
				waiting++
				continue
			}
			service.capture(current, kind, file)
		}
	}
	return waiting
}

func (service *Service) failureOf(file arrival) (string, bool) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	failed, found := service.failures[file.path]
	if !found || failed.size != file.information.Size() || failed.mtime != file.information.ModTime().UnixNano() {
		return "", false
	}
	return failed.reason, true
}

// capture processes one file. A file that cannot be processed stays where it
// is, with the reason.
func (service *Service) capture(current *session.Session, kind string, file arrival) {
	name := pathkeys.Base(file.path)
	service.setProcessing(file.path, true)
	defer service.setProcessing(file.path, false)
	var filed string
	var details runDetails
	content, err := readCapture(file)
	if err == nil {
		if kind == kindMeeting {
			filed, details, err = service.processMeeting(current, file, content)
		} else {
			filed, details, err = service.processActivity(current, file, content)
		}
	}
	// A file that was already moved has left the inbox: the history says what
	// could not be finished.
	if err != nil && filed != "" {
		service.record(current, run{source: file.path, current: filed, name: name, digest: atomicfile.SHA256(content),
			rule: kind, status: runFailed, message: "Filed, but not finished: " + err.Error(), details: details})
		return
	}
	if err != nil {
		service.mutex.Lock()
		service.failures[file.path] = captureFailure{size: file.information.Size(),
			mtime: file.information.ModTime().UnixNano(), reason: "Not processed: " + err.Error()}
		service.mutex.Unlock()
		slog.Warn("processing a capture", "kind", kind, "error", err.Error())
		return
	}
	service.forget(file.path)
	details.Size = file.information.Size()
	message := "Filed in " + pathkeys.Parent(filed)
	service.record(current, run{source: file.path, current: filed, name: name, digest: atomicfile.SHA256(content),
		rule: kind, status: runProcessed, message: message, details: details})
	journal.New(current.Local, current.Files.PreimagesDirectory()).Note("intake", "Filed "+name+" in "+pathkeys.Parent(filed))
	service.requestPublish(true)
}

func readCapture(file arrival) ([]byte, error) {
	if file.information.Size() > maximumCaptureBytes {
		return nil, errors.New("it is too large")
	}
	return os.ReadFile(file.absolute)
}

// importJournal records the meetings and digests of the journal folder that
// the catalog does not hold, as after it was rebuilt. No file is moved.
func (service *Service) importJournal(current *session.Session) int {
	root, information, err := current.Locate(journalFolder)
	if err != nil || information == nil || service.records == nil {
		return 0
	}
	known := map[string]bool{}
	rows, err := current.Catalog.Query(`SELECT json_path FROM meetings UNION SELECT source_path FROM activities`)
	if err != nil {
		return 0
	}
	for rows.Next() {
		var path string
		if rows.Scan(&path) == nil {
			known[path] = true
		}
	}
	rows.Close()
	imported := 0
	_ = filepath.WalkDir(root, func(absolute string, entry fs.DirEntry, walkError error) error {
		if walkError != nil || entry.IsDir() || service.operationContext().Err() != nil {
			return nil
		}
		relative, ok := current.Relative(absolute)
		information, err := entry.Info()
		if !ok || err != nil || known[relative] || !information.Mode().IsRegular() || atomicfile.Dataless(information) ||
			information.Size() > maximumCaptureBytes || strings.HasPrefix(entry.Name(), "duplicate of ") {
			return nil
		}
		match := filedDigestName.FindStringSubmatch(entry.Name())
		isMeeting := strings.EqualFold(filepath.Ext(entry.Name()), ".json")
		if !isMeeting && match == nil {
			return nil
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			return nil
		}
		if isMeeting {
			parsed, err := parseMeeting(content)
			if err != nil {
				return nil
			}
			markdown := strings.TrimSuffix(relative, filepath.Ext(relative)) + ".md"
			if _, err := service.saveMeeting(current, parsed, relative, markdown); err != nil {
				slog.Warn("importing a meeting", "error", err.Error())
				return nil
			}
		} else {
			day, err := journalDate(relative)
			if err != nil {
				return nil
			}
			blocks, err := parseDigest(day, match[1], string(content))
			if err != nil || service.saveActivities(current, blocks, relative, false) != nil {
				return nil
			}
		}
		imported++
		return nil
	})
	if imported > 0 {
		service.requestPublish(true)
		service.changed()
	}
	return imported
}

// journalDate reads the date from the year, month and day folders of a path.
func journalDate(relative string) (time.Time, error) {
	day := pathkeys.Parent(relative)
	month := pathkeys.Parent(day)
	year := pathkeys.Parent(month)
	return time.ParseInLocation("2006/January/2", pathkeys.Base(year)+"/"+pathkeys.Base(month)+"/"+pathkeys.Base(day), time.Local)
}
