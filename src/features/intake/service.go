// Package intake handles the inbox: a capture can arrive while the app is
// closed, so the inbox is read at startup, on change and after a scan. A
// stable file whose metadata identifies exactly one project is filed
// there; everything else waits in the review queue with a reason. Intake
// never executes what a file says and never treats its content as a path.
package intake

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/cloudfiles"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Projects gives intake the enrolled projects to resolve references.
type Projects interface {
	ProjectsOf(current *session.Session) ([]domain.Project, error)
}

// Index refreshes the file index after a file was filed.
type Index interface {
	Changed(current *session.Session, relativePaths []string)
}

const (
	operationFiling = "filing"
	// stabilityInterval separates the two samples that must agree before
	// a file is considered completely written.
	stabilityInterval = 2 * time.Second
	// pollInterval is how often the inbox is checked, whether or not the
	// file watcher reported anything.
	pollInterval = 10 * time.Second
	// probeBytes is the bounded read that proves a file is readable.
	probeBytes         = 64 * 1024
	maximumNumberedTry = 999
	// linkLifetime is how long the project of a filed meeting waits for
	// the index to hold its file.
	linkLifetime = 30 * time.Minute
)

// meetingLink is the project of a meeting filed in the central folder,
// kept until the index holds the file and the relationship is recorded.
type meetingLink struct {
	projectID string
	since     time.Time
}

// sample is one size and modification time observation of an arrival.
type sample struct {
	size  int64
	mtime int64
	at    time.Time
}

// Status tells the footer about intake.
type Status struct {
	// Waiting counts arrivals still being written or sampled.
	Waiting int `json:"waiting"`
	// Blocked counts arrivals that cannot be read: cloud placeholders and
	// permission failures.
	Blocked int `json:"blocked"`
	// Review is the number of files waiting for a destination.
	Review int `json:"review"`
}

// Service is bound to the frontend as Intake.
type Service struct {
	holder         *session.Holder
	publisher      eventbus.Publisher
	requestPublish func(catalogMutation bool)
	projects       Projects
	// records creates the tags and projects a meeting names.
	records Records
	// failures are the captures that could not be processed, by path.
	failures map[string]captureFailure
	// examined are the journal files imported or refused since examinedFor
	// was opened, as they were then; passing guards both.
	examined    map[string]journalStamp
	examinedFor *session.Session
	// downloader brings the online-only journal files to this Mac; dataless
	// is replaceable in tests.
	downloader *cloudfiles.Downloader
	dataless   func(fs.FileInfo) bool
	index      Index

	// interval, poll and now are replaceable in tests.
	interval time.Duration
	poll     time.Duration
	// stopPolling ends the background check and polling waits for it.
	stopPolling chan struct{}
	polling     sync.WaitGroup
	now         func() time.Time

	mutex   sync.Mutex
	samples map[string]sample
	// links are the meeting relationships not recorded yet, by path.
	links  map[string]meetingLink
	status Status
	timer  *time.Timer
	// passing serialises intake passes.
	passing sync.Mutex
	stopped bool
	// device holds the processing rules of this device.
	device *preferences.DeviceStore
	// processing are the arrivals a rule is working on.
	processing map[string]bool
	// seen is the arrivals of the last pass, to tell when they change.
	seen    string
	running context.Context
	cancel  context.CancelFunc
}

// NewService returns the intake service.
func NewService(holder *session.Holder, publisher eventbus.Publisher, requestPublish func(bool), projects Projects, index Index) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, publisher: publisher, requestPublish: requestPublish, projects: projects, index: index,
		interval: stabilityInterval, poll: pollInterval, now: time.Now, samples: map[string]sample{}, links: map[string]meetingLink{},
		processing: map[string]bool{}, failures: map[string]captureFailure{},
		downloader: cloudfiles.NewDownloader(), dataless: atomicfile.Dataless}
}

// SetIndex wires the index refresh, which is created after this service.
//
//wails:ignore
func (service *Service) SetIndex(index Index) {
	service.index = index
}

// SetRecords wires what creates the tags and projects a meeting names.
//
//wails:ignore
func (service *Service) SetRecords(records Records) {
	service.records = records
}

// SetStabilityInterval replaces the delay between samples, for tests.
//
//wails:ignore
func (service *Service) SetStabilityInterval(interval time.Duration) {
	service.interval = interval
}

// Start prepares intake for a dossier that was just opened: interrupted
// filings are finished first, then the inbox is read.
//
//wails:ignore
func (service *Service) Start(current *session.Session) {
	service.mutex.Lock()
	service.stopped = false
	service.samples = map[string]sample{}
	service.links = map[string]meetingLink{}
	service.status = Status{}
	service.failures = map[string]captureFailure{}
	service.mutex.Unlock()
	if current.Writable() {
		service.recover(current)
		if service.records != nil {
			if err := ensureCaptureFolders(current); err != nil {
				slog.Warn("creating the capture folders", "error", err.Error())
			}
		}
	}
	service.Notify(current)
	service.startPolling(current)
}

// startPolling checks the inbox in the background: a synced folder can
// receive a file without any event reaching the watcher.
func (service *Service) startPolling(current *session.Session) {
	service.endPolling()
	stop := make(chan struct{})
	service.mutex.Lock()
	service.stopPolling = stop
	interval := service.poll
	service.mutex.Unlock()
	service.polling.Add(1)
	go func() {
		defer service.polling.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if service.holder.Peek() == current {
					service.Process(current)
				}
			}
		}
	}()
}

func (service *Service) endPolling() {
	service.mutex.Lock()
	if service.stopPolling != nil {
		close(service.stopPolling)
		service.stopPolling = nil
	}
	service.mutex.Unlock()
	service.polling.Wait()
}

// Stop ends intake for a dossier and waits for the pass in progress.
//
//wails:ignore
func (service *Service) Stop(*session.Session) {
	service.mutex.Lock()
	service.stopped = true
	if service.cancel != nil {
		service.cancel()
		service.running, service.cancel = nil, nil
	}
	if service.timer != nil {
		service.timer.Stop()
		service.timer = nil
	}
	service.mutex.Unlock()
	service.endPolling()
	service.downloader.Clear()
	service.passing.Lock()
	//nolint:staticcheck // The lock only waits for the running pass.
	service.passing.Unlock()
}

// Notify tells intake the inbox may hold new files. The pass runs in the
// background.
//
//wails:ignore
func (service *Service) Notify(current *session.Session) {
	service.schedule(current, 0)
}

func (service *Service) schedule(current *session.Session, delay time.Duration) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.stopped {
		return
	}
	if service.timer != nil {
		service.timer.Stop()
	}
	service.timer = time.AfterFunc(delay, func() {
		if service.holder.Peek() != current {
			return
		}
		service.Process(current)
	})
}

// Status returns what intake is waiting on.
func (service *Service) Status() Status {
	service.mutex.Lock()
	status := service.status
	service.mutex.Unlock()
	if current := service.holder.Peek(); current != nil {
		status.Review = reviewCount(current)
	}
	return status
}

// Process runs one intake pass: it rebuilds the review rows from the files
// found in the unknown folder, then handles every stable arrival. Files
// still changing are sampled again later.
//
//wails:ignore
func (service *Service) Process(current *session.Session) {
	service.passing.Lock()
	defer service.passing.Unlock()
	if current.Writable() {
		service.importJournal(current)
	}
	capturing := service.processCaptures(current)
	paths := current.Paths()
	if paths.Inbox == "" {
		if capturing > 0 {
			service.schedule(current, service.interval)
		}
		return
	}
	before := reviewCount(current)
	if current.Writable() {
		service.reconcileReview(current)
	}
	arrivals, blocked := service.arrivals(current)
	listed := strconv.Itoa(blocked) + "\n"
	for _, arrival := range arrivals {
		listed += arrival.path + "\n"
	}
	service.mutex.Lock()
	differs := listed != service.seen
	service.seen = listed
	service.mutex.Unlock()
	if differs {
		service.changed()
	}
	waiting, unreadable := 0, 0
	if current.Writable() {
		for _, arrival := range arrivals {
			switch service.readiness(arrival) {
			case arrivalChanging:
				waiting++
			case arrivalUnreadable:
				unreadable++
			default:
				if !service.handle(current, arrival) {
					blocked++
				}
			}
		}
	} else {
		waiting = len(arrivals)
	}
	service.mutex.Lock()
	service.status = Status{Waiting: waiting, Blocked: blocked + unreadable}
	service.mutex.Unlock()
	if after := reviewCount(current); after != before {
		service.publishCount(current)
		service.changed()
	}
	linking := current.Writable() && service.linkMeetings(current)
	if current.Writable() && service.linkRuns(current) {
		linking = true
	}
	// An unreadable file is tried again like one still being written: a
	// permission can be granted without any event reaching the watcher.
	if (waiting+unreadable+capturing > 0 || linking) && current.Writable() {
		service.schedule(current, service.interval)
	}
}

func (service *Service) publishCount(current *session.Session) {
	service.publisher.Publish(domain.EventReviewCountChanged, domain.ReviewCountChangedEvent{Count: reviewCount(current)})
}

func reviewCount(current *session.Session) int {
	count := 0
	_ = current.Catalog.QueryRow(`SELECT COUNT(*) FROM inbox_items`).Scan(&count)
	return count
}

// arrival is a file found in the inbox, outside the unknown folder.
type arrival struct {
	path        string
	absolute    string
	information fs.FileInfo
}

// arrivals lists the fresh files of the inbox. The unknown folder is never
// watched as fresh intake. Partial downloads, the app's own transaction
// files and anything a user rule ignores are left alone. Placeholders and
// unreadable files are counted as blocked.
func (service *Service) arrivals(current *session.Session) ([]arrival, int) {
	paths := current.Paths()
	rules := current.Rules()
	unknownKey := current.Key(paths.Unknown())
	var found []arrival
	blocked := 0
	var visit func(folder string)
	visit = func(folder string) {
		absolute, _, err := current.Locate(folder)
		if err != nil {
			blocked++
			return
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			blocked++
			return
		}
		for _, entry := range entries {
			child := pathkeys.Join(folder, entry.Name())
			if pathkeys.Within(current.Key(child), unknownKey) {
				continue
			}
			information, err := entry.Info()
			if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) || !rules.Intake(child) {
				continue
			}
			if information.IsDir() {
				visit(child)
				continue
			}
			if atomicfile.Dataless(information) {
				blocked++
				continue
			}
			found = append(found, arrival{path: child, absolute: filepath.Join(absolute, entry.Name()), information: information})
		}
	}
	visit(paths.Inbox)
	sort.Slice(found, func(first, second int) bool {
		return found[first].information.ModTime().Before(found[second].information.ModTime())
	})
	return found, blocked
}

// States of an arrival before it is handled.
const (
	// arrivalChanging is still being written or sampled.
	arrivalChanging = iota
	// arrivalUnreadable is complete but cannot be read: blocked intake.
	arrivalUnreadable
	// arrivalStable can be handled.
	arrivalStable
)

// readiness tells whether an arrival can be handled: two identical size
// and modification samples taken the stability interval apart, then a
// successful bounded read. A file that fails that read is blocked, not
// waiting.
func (service *Service) readiness(found arrival) int {
	observed := sample{size: found.information.Size(), mtime: found.information.ModTime().UnixNano(), at: service.now()}
	service.mutex.Lock()
	previous, sampled := service.samples[found.path]
	if !sampled || previous.size != observed.size || previous.mtime != observed.mtime {
		service.samples[found.path] = observed
		service.mutex.Unlock()
		return arrivalChanging
	}
	service.mutex.Unlock()
	if observed.at.Sub(previous.at) < service.interval {
		return arrivalChanging
	}
	file, err := os.Open(found.absolute)
	if err != nil {
		return arrivalUnreadable
	}
	defer file.Close()
	if _, err := io.CopyN(io.Discard, file, probeBytes); err != nil && !errors.Is(err, io.EOF) {
		return arrivalUnreadable
	}
	return arrivalStable
}

func (service *Service) forget(path string) {
	service.mutex.Lock()
	delete(service.samples, path)
	service.mutex.Unlock()
}

// handle evaluates one stable arrival and files it or sends it to review.
func (service *Service) handle(current *session.Session, found arrival) bool {
	name := pathkeys.Base(found.path)
	digest, err := atomicfile.SHA256File(found.absolute)
	if err != nil {
		return false
	}
	projects, err := service.projects.ProjectsOf(current)
	if err != nil {
		return false
	}
	if rule, matched := matchRule(service.rulesOf(current), current.Paths().Inbox, found.path); matched {
		return service.applyRule(current, found, digest, rule, projects)
	}
	outcome := evaluate(current, projects, readHints(found.absolute, name), name)
	if outcome.resolved() && !current.AutoFile() {
		outcome = review(ReasonAutoFilingOff, "Automatic filing is off.", outcome.candidates...)
	}
	if outcome.code == ReasonNameCollision && outcome.project == nil {
		// Same name and same bytes already there: a possible duplicate.
		outcome = service.flagDuplicate(current, outcome, name, digest)
	}
	if !outcome.resolved() {
		destination, ok := service.sendToReview(current, found, digest, outcome)
		if ok {
			service.record(current, run{source: found.path, current: destination, name: name, digest: digest, status: runReview,
				message: outcome.reason, details: runDetails{Size: found.information.Size()}})
		}
		return ok
	}
	destination := pathkeys.Join(outcome.folder, name)
	operationID, err := service.move(current, found.path, destination, name, digest, true)
	if err != nil {
		// The destination became unavailable: the source stays, with Retry.
		slog.Warn("filing an inbox file", "kind", failures.KindOf(err))
		return false
	}
	service.forget(found.path)
	service.afterFiling(current, destination, outcome)
	message := "Moved " + name + " to " + outcome.place
	service.record(current, run{source: found.path, current: destination, name: name, digest: digest, status: runProcessed,
		message: "Moved to " + outcome.place, details: runDetails{Size: found.information.Size(),
			Projects: []linkedProject{{ID: outcome.project.ID, Name: outcome.project.DisplayName}}}})
	journal.New(current.Local, current.Files.PreimagesDirectory()).Note("intake", message)
	service.publisher.Publish(domain.EventNotice, domain.NoticeEvent{Message: message, Tone: "success", OperationID: operationID, Path: destination})
	return true
}

// flagDuplicate turns a name collision into a possible duplicate when the
// file already at the destination, project folder or meetings month, has
// the same bytes. Neither copy is discarded.
func (service *Service) flagDuplicate(current *session.Session, outcome decision, name string, digest string) decision {
	if outcome.folder == "" {
		return outcome
	}
	absolute, _, err := current.Locate(outcome.folder)
	if err != nil {
		return outcome
	}
	taken := sameName(absolute, name)
	if taken == "" {
		return outcome
	}
	path := pathkeys.Join(outcome.folder, taken)
	target, info, err := current.Locate(path)
	if err != nil || !current.Rules().Eligible(path, false) || !info.Mode().IsRegular() || atomicfile.Dataless(info) {
		return outcome
	}
	if existing, err := atomicfile.SHA256File(target); err != nil || existing != digest {
		return outcome
	}
	return review(ReasonDuplicate, "\""+name+"\" with the same content is already in \""+outcome.place+"\".", outcome.candidates...)
}

// afterFiling indexes the final path and records the project relationship
// of a meeting routed to the central folder.
func (service *Service) afterFiling(current *session.Session, destination string, outcome decision) {
	if service.index != nil {
		service.index.Changed(current, []string{destination})
	}
	if outcome.meeting && outcome.project != nil {
		service.mutex.Lock()
		service.links[destination] = meetingLink{projectID: outcome.project.ID, since: service.now()}
		service.mutex.Unlock()
		service.linkMeetings(current)
	}
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(destination)}})
	service.requestPublish(false)
}

// linkMeetings records the project of each meeting filed in the central
// folder once the index holds its file. The index defers a file filed
// during a scan, so a relationship that cannot be recorded yet is tried
// again on the next pass instead of being lost. It reports whether any is
// still waiting.
func (service *Service) linkMeetings(current *session.Session) bool {
	service.mutex.Lock()
	pending := make(map[string]meetingLink, len(service.links))
	for destination, link := range service.links {
		pending[destination] = link
	}
	service.mutex.Unlock()
	for destination, link := range pending {
		settled := false
		_, err := current.Catalog.Exec(`INSERT OR IGNORE INTO file_projects (file_id, project_id, origin)
			SELECT id, ?, 'meeting' FROM files WHERE path_key = ?`, link.projectID, current.Key(destination))
		if err != nil {
			// The project left the catalog: there is nothing to relate.
			slog.Warn("recording the project of a meeting", "error", err.Error())
			settled = true
		} else {
			recorded := 0
			_ = current.Catalog.QueryRow(`SELECT COUNT(*) FROM file_projects fp JOIN files f ON f.id = fp.file_id
				WHERE f.path_key = ? AND fp.project_id = ? AND fp.origin = 'meeting'`, current.Key(destination), link.projectID).Scan(&recorded)
			settled = recorded > 0
		}
		if !settled {
			// A meeting moved away since, or never indexed, stops waiting.
			_, _, locateError := current.Locate(destination)
			settled = locateError != nil || service.now().Sub(link.since) > linkLifetime
		}
		if settled {
			service.mutex.Lock()
			delete(service.links, destination)
			service.mutex.Unlock()
		}
	}
	service.mutex.Lock()
	defer service.mutex.Unlock()
	return len(service.links) > 0
}

type filingPayload struct {
	Source       string `json:"source"`
	Destination  string `json:"destination"`
	OriginalName string `json:"originalName"`
	Digest       string `json:"digest"`
	Automatic    bool   `json:"automatic"`
}

// move moves a file intact to its destination. The digest is checked again
// right before the move, the destination is never replaced and the move is
// journaled, so a crash or a replayed event cannot file one file twice.
func (service *Service) move(current *session.Session, source string, destination string, originalName string, digest string, automatic bool) (string, error) {
	if !current.Rules().Intake(source) || !current.Rules().Eligible(destination, false) {
		return "", failures.New(failures.KindTargetProtected, "The filing path is hidden.")
	}
	sourceAbsolute, _, err := current.Locate(source)
	if err != nil {
		return "", err
	}
	destinationAbsolute, err := current.Absolute(destination)
	if err != nil {
		return "", err
	}
	if recheck, err := atomicfile.SHA256File(sourceAbsolute); err != nil || recheck != digest {
		return "", errors.New("the file changed while it was being filed")
	}
	parent := pathkeys.Parent(destination)
	if automatic && current.Paths().Meetings != "" && pathkeys.Within(current.Key(parent), current.Key(current.Paths().Meetings)) {
		_, err = ensureDirectory(current, parent)
	} else {
		_, _, err = current.Locate(parent)
	}
	if err != nil {
		return "", err
	}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	operationID, err := operations.Begin(operationFiling, current.WorkspaceID, "File "+originalName,
		filingPayload{Source: source, Destination: destination, OriginalName: originalName, Digest: digest, Automatic: automatic},
		[]journal.Step{{Action: "move", Source: source, Destination: destination, BeforeHash: digest, AfterHash: digest}})
	if err != nil {
		return "", err
	}
	if err := atomicfile.MoveNoReplace(sourceAbsolute, destinationAbsolute); err != nil {
		_ = operations.SetState(operationID, journal.StateFailed)
		return "", err
	}
	// The move is verified before anything else follows it.
	if moved, err := atomicfile.SHA256File(destinationAbsolute); err != nil || moved != digest {
		_ = operations.SetState(operationID, journal.StateFailed)
		return "", errors.New("the moved file could not be verified")
	}
	_ = operations.Mark(operationID, 1, journal.OutcomeDone, digest)
	_ = operations.SetState(operationID, journal.StateComplete)
	return operationID, nil
}

// Create missing components one at a time, refusing links even when a
// synced folder was replaced between the preview and the write.
func ensureDirectory(current *session.Session, folder string) (string, error) {
	absolute, info, err := current.Locate(folder)
	if failures.Is(err, failures.KindNotFound) && folder != "" {
		if _, err := ensureDirectory(current, pathkeys.Parent(folder)); err != nil {
			return "", err
		}
		if err := atomicfile.MakeDirectory(absolute); err != nil && !errors.Is(err, atomicfile.ErrExists) {
			return "", err
		}
		absolute, info, err = current.Locate(folder)
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", failures.New(failures.KindUnavailable, "The destination is not a folder.")
	}
	return absolute, nil
}

// sendToReview moves a stable unresolved arrival to the unknown folder
// under its original basename. A collision gets a numbered suffix and the
// original name is retained.
func (service *Service) sendToReview(current *session.Session, found arrival, digest string, outcome decision) (string, bool) {
	unknown := current.Paths().Unknown()
	if !current.Rules().Intake(pathkeys.Join(unknown, pathkeys.Base(found.path))) {
		return "", false
	}
	unknownAbsolute, err := ensureDirectory(current, unknown)
	if err != nil {
		return "", false
	}
	original := pathkeys.Base(found.path)
	name := freeName(unknownAbsolute, original)
	if name == "" {
		return "", false
	}
	destination := pathkeys.Join(unknown, name)
	if !current.Rules().Intake(destination) {
		return "", false
	}
	if recheck, err := atomicfile.SHA256File(found.absolute); err != nil || recheck != digest {
		return "", false
	}
	if err := atomicfile.MoveNoReplace(found.absolute, filepath.Join(unknownAbsolute, name)); err != nil {
		return "", false
	}
	service.forget(found.path)
	service.addReviewRow(current, destination, original, digest, "unknown", outcome.code, outcome.reason)
	return destination, true
}

// freeName returns the name, or the first free numbered variant of it.
func freeName(absoluteFolder string, name string) string {
	if sameName(absoluteFolder, name) == "" {
		return name
	}
	for number := 2; number <= maximumNumberedTry; number++ {
		candidate := pathkeys.NumberedName(name, number)
		if sameName(absoluteFolder, candidate) == "" {
			return candidate
		}
	}
	return ""
}

func (service *Service) addReviewRow(current *session.Session, relativePath string, original string, digest string, state string, code string, reason string) {
	_, err := current.Catalog.Exec(`INSERT INTO inbox_items (id, relative_path, original_name, digest, first_seen, state, reason, reason_code)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (relative_path) DO UPDATE SET digest = excluded.digest,
		reason = excluded.reason, reason_code = excluded.reason_code, state = excluded.state`,
		domain.NewIdentifier(), relativePath, original, digest, database.FormatTime(service.now()), state, reason, code)
	if err != nil {
		slog.Warn("recording a review item", "error", err.Error())
	}
	service.requestPublish(false)
}

// reconcileReview makes the review rows match the files actually in the
// unknown folder: a file found there gets a row, and a row whose file was
// moved by another editor is dropped. The count follows the disk.
func (service *Service) reconcileReview(current *session.Session) {
	unknown := current.Paths().Unknown()
	if unknown == "" {
		return
	}
	absolute, _, err := current.Locate(unknown)
	if err != nil {
		return
	}
	present := map[string]bool{}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return
	}
	rules := current.Rules()
	for _, entry := range entries {
		information, err := entry.Info()
		child := pathkeys.Join(unknown, entry.Name())
		if err != nil {
			return
		}
		if entry.IsDir() || !visibility.AllowedEntry(entry.Name(), information.Mode()) || !rules.Intake(child) {
			continue
		}
		present[current.Key(child)] = true
		var known int
		if err := current.Catalog.QueryRow(`SELECT COUNT(*) FROM inbox_items WHERE relative_path = ?`, child).Scan(&known); err == nil && known == 0 {
			digest := ""
			if !atomicfile.Dataless(information) {
				digest, _ = atomicfile.SHA256File(filepath.Join(absolute, entry.Name()))
			}
			name := pathkeys.Base(child)
			outcome := review(ReasonNoProject, "No project identified")
			if projects, err := service.projects.ProjectsOf(current); err == nil && digest != "" {
				if evaluated := evaluate(current, projects, readHints(filepath.Join(absolute, entry.Name()), name), name); !evaluated.resolved() {
					outcome = evaluated
				} else {
					outcome = review(ReasonManual, "Waiting for a destination", evaluated.candidates...)
				}
			}
			service.addReviewRow(current, child, name, digest, "unknown", outcome.code, outcome.reason)
		}
	}
	rows, err := current.Catalog.Query(`SELECT id, relative_path FROM inbox_items`)
	if err != nil {
		return
	}
	var gone []string
	for rows.Next() {
		var identifier, relativePath string
		if err := rows.Scan(&identifier, &relativePath); err == nil && !present[current.Key(relativePath)] {
			gone = append(gone, identifier)
		}
	}
	rows.Close()
	for _, identifier := range gone {
		_, _ = current.Catalog.Exec(`DELETE FROM inbox_items WHERE id = ?`, identifier)
	}
}

// recover finishes the filings a crash interrupted: a file that reached
// its destination leaves the queue; one that never moved stays put.
func (service *Service) recover(current *session.Session) {
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	unfinished, err := operations.Unfinished()
	if err != nil {
		return
	}
	for _, operation := range unfinished {
		if operation.Kind != operationFiling {
			continue
		}
		var payload filingPayload
		if err := json.Unmarshal(operation.Payload, &payload); err != nil {
			_ = operations.SetState(operation.ID, journal.StateFailed)
			continue
		}
		destinationAbsolute, _ := current.Absolute(payload.Destination)
		sourceAbsolute, _ := current.Absolute(payload.Source)
		_, sourceError := os.Lstat(sourceAbsolute)
		moved, destinationError := atomicfile.SHA256File(destinationAbsolute)
		if destinationError == nil && moved == payload.Digest && sourceError != nil {
			_, _ = current.Catalog.Exec(`DELETE FROM inbox_items WHERE relative_path = ?`, payload.Source)
			_ = operations.SetState(operation.ID, journal.StateComplete)
			if service.index != nil {
				service.index.Changed(current, []string{payload.Destination})
			}
			continue
		}
		_ = operations.SetState(operation.ID, journal.StateFailed)
	}
}
