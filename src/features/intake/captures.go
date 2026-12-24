package intake

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/journal"
	"dossier/src/shared/logbook"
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

// journalStamp tells whether a journal file changed since it was examined.
type journalStamp struct {
	size, modified int64
}

// importJournal records the meetings and digests of the journal folder that
// the catalog does not hold: those another Mac filed, or all of them after it
// was rebuilt. No file is moved and no project is created: its folder is in the
// dossier already, or on its way. An online-only file is downloaded first, and
// imported by a later pass.
func (service *Service) importJournal(current *session.Session) int {
	root, information, err := current.Locate(journalFolder)
	if err != nil || information == nil || service.records == nil {
		return 0
	}
	if service.examinedFor != current {
		service.examined, service.examinedFor = map[string]journalStamp{}, current
	}
	known, err := journalPaths(current)
	if err != nil {
		slog.Warn("reading the imported journal", "error", err.Error())
		return 0
	}
	imported := 0
	var missing []string
	_ = filepath.WalkDir(root, func(absolute string, entry fs.DirEntry, walkError error) error {
		if walkError != nil || entry.IsDir() || service.operationContext().Err() != nil || strings.HasPrefix(entry.Name(), ".") ||
			strings.HasPrefix(entry.Name(), "duplicate of ") {
			return nil
		}
		isMeeting := strings.EqualFold(filepath.Ext(entry.Name()), ".json")
		relative, ok := current.Relative(absolute)
		if !ok || known[relative] || !isMeeting && !filedDigestName.MatchString(entry.Name()) {
			return nil
		}
		information, err := entry.Info()
		if err != nil || !information.Mode().IsRegular() || information.Size() > maximumCaptureBytes {
			return nil
		}
		found := journalStamp{information.Size(), information.ModTime().UnixNano()}
		if service.examined[relative] == found {
			return nil
		}
		if service.dataless(information) {
			missing = append(missing, absolute)
			return nil
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			return nil
		}
		service.examined[relative] = found
		if err := service.importFile(current, relative, isMeeting, content); err != nil {
			slog.Warn("importing a journal file", "error", err.Error())
			return nil
		}
		imported++
		return nil
	})
	if added := service.downloader.Request(missing); added > 0 {
		logbook.Add(current.Local, logbook.Inbox, fmt.Sprintf("Downloading %d online-only journal files", added))
	}
	if err := service.linkImported(current); err != nil {
		slog.Warn("linking imported meetings", "error", err.Error())
	}
	if imported > 0 {
		service.requestPublish(true)
		service.changed()
	}
	return imported
}

// journalPaths are the journal files the catalog holds.
func journalPaths(current *session.Session) (map[string]bool, error) {
	rows, err := current.Catalog.Query(`SELECT json_path FROM meetings UNION SELECT source_path FROM activities`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		known[path] = true
	}
	return known, rows.Err()
}

func (service *Service) importFile(current *session.Session, relative string, isMeeting bool, content []byte) error {
	if isMeeting {
		parsed, err := parseMeeting(content)
		if err != nil {
			return err
		}
		_, err = service.saveMeeting(current, parsed, relative, strings.TrimSuffix(relative, filepath.Ext(relative))+".md", false)
		return err
	}
	day, err := journalDate(relative)
	if err != nil {
		return err
	}
	blocks, err := parseDigest(day, filedDigestName.FindStringSubmatch(pathkeys.Base(relative))[1], string(content))
	if err != nil {
		return err
	}
	return service.saveActivities(current, blocks, relative, false)
}

// journalDate reads the date from the year, month and day folders of a path.
func journalDate(relative string) (time.Time, error) {
	day := pathkeys.Parent(relative)
	month := pathkeys.Parent(day)
	year := pathkeys.Parent(month)
	return time.ParseInLocation("2006/January/2", pathkeys.Base(year)+"/"+pathkeys.Base(month)+"/"+pathkeys.Base(day), time.Local)
}
