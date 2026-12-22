// Package indexing keeps the file index of a dossier in step with its
// folder: a scan that verifies every eligible file by its bytes, a watcher
// that narrows what to check between scans, and the text extraction behind
// search. A scan that could not see everything never deletes anything.
package indexing

import (
	"dossier/src/shared/database"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/logbook"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Sidecars reconciles project folders after the index changed.
type Sidecars interface {
	Reconcile(current *session.Session, changedFolders []string, full bool)
}

// Intake is told when the inbox may hold new files.
type Intake interface {
	Notify(current *session.Session)
}

// Converter creates the Markdown companions of PDFs.
type Converter interface {
	// Reconcile checks every indexed PDF after a scan.
	Reconcile(current *session.Session)
	// Pending is the number of PDFs waiting for conversion.
	Pending(current *session.Session) int
}

// Scan scopes.
const (
	// ScopeFull verifies every eligible file by computing its MD5 from
	// bytes: the explicit Re-index command.
	ScopeFull = "full"
	// ScopeQuick trusts an unchanged size and modification time: startup
	// and recovery after dropped watcher events.
	ScopeQuick = "quick"
)

// States of the index shown in the footer.
const (
	StateUpToDate  = "upToDate"
	StateScanning  = "scanning"
	StatePaused    = "paused"
	StateAttention = "attention"
)

const maximumReportedFailures = 50

// Failure is one file a scan could not index.
type Failure struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Status describes the index and the scan in progress or last finished.
type Status struct {
	// State is upToDate, scanning, paused or attention.
	State string `json:"state"`
	// Phase is walking, verifying, reconciling or empty.
	Phase string `json:"phase"`
	Scope string `json:"scope"`
	RunID string `json:"runId"`
	// Counters of the run.
	Scanned      int `json:"scanned"`
	Added        int `json:"added"`
	Changed      int `json:"changed"`
	MetadataOnly int `json:"metadataOnly"`
	Unchanged    int `json:"unchanged"`
	Removed      int `json:"removed"`
	Skipped      int `json:"skipped"`
	Unavailable  int `json:"unavailable"`
	Failed       int `json:"failed"`
	// PDFsPending is the number of PDFs waiting for a Markdown companion.
	PDFsPending int `json:"pdfsPending"`
	// Partial tells the run could not see everything: nothing was removed
	// from the index and it is not reported as complete.
	Partial   bool      `json:"partial"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt"`
	// LastCompleteAt is the end of the last run that saw everything.
	LastCompleteAt time.Time `json:"lastCompleteAt"`
	Message        string    `json:"message"`
	Failures       []Failure `json:"failures"`
}

// Housekeeper tidies the dossier folder before it is indexed.
type Housekeeper interface {
	Tidy(current *session.Session)
}

// Exporter publishes what other tools read, once a run has indexed the dossier.
type Exporter interface {
	Export(current *session.Session)
}

// SetExporter wires the exporter.
//
//wails:ignore
//wails:ignore
func (service *Service) SetExporter(exporter Exporter) {
	service.exporter = exporter
}

// SetHousekeeper wires the housekeeper.
//
//wails:ignore
func (service *Service) SetHousekeeper(housekeeper Housekeeper) {
	service.housekeeper = housekeeper
}

// Service is bound to the frontend as Indexing.
type Service struct {
	holder         *session.Holder
	publisher      eventbus.Publisher
	requestPublish func(catalogMutation bool)
	sidecars       Sidecars
	intake         Intake
	converter      Converter

	mutex   sync.Mutex
	status  Status
	running *scanRun
	watch   *watchLoop
	// device holds how often the quick check runs; ticking ends it.
	device  *preferences.DeviceStore
	ticking chan struct{}
	// housekeeper tidies the root before each run.
	housekeeper Housekeeper
	// exporter runs after each run.
	exporter Exporter
	// quiet suppresses the tree events of the app's own writes.
	finished sync.WaitGroup
}

// NewService returns the indexing service.
func NewService(holder *session.Holder, publisher eventbus.Publisher, requestPublish func(bool), sidecars Sidecars, intake Intake, converter Converter) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, publisher: publisher, requestPublish: requestPublish, sidecars: sidecars,
		intake: intake, converter: converter, status: Status{State: StateUpToDate, Failures: []Failure{}}}
}

// Start begins the background work of a dossier that was just opened: it
// subscribes to changes first, then takes the baseline scan, so nothing
// that happens during the scan is missed.
//
//wails:ignore
func (service *Service) Start(current *session.Session) {
	service.mutex.Lock()
	service.status = Status{State: StateUpToDate, Failures: []Failure{}}
	service.loadLastRun(current)
	service.mutex.Unlock()
	service.startWatching(current)
	service.launch(current, ScopeQuick)
	service.schedule(current)
}

// Stop ends the background work of a dossier: the watcher is disposed,
// a running scan is cancelled and waited for, so no write of the previous
// dossier lands after the switch.
//
//wails:ignore
func (service *Service) Stop(current *session.Session) {
	service.unschedule()
	service.stopWatching()
	service.mutex.Lock()
	if service.running != nil {
		service.running.cancel()
	}
	service.mutex.Unlock()
	service.finished.Wait()
}

// Rescan runs a quick scan after the visibility rules or the mapped folders
// changed, which restores the files of a removed rule.
//
//wails:ignore
func (service *Service) Rescan(current *session.Session) {
	service.launch(current, ScopeQuick)
}

// StartScan is the Re-index command: every eligible regular file is
// verified again by its bytes, visible PDFs with Markdown siblings
// included. Pressing it during a scan returns the progress of that scan.
func (service *Service) StartScan() (Status, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Status{}, err
	}
	if err := current.Online(); err != nil {
		return service.Status(), err
	}
	service.launch(current, ScopeFull)
	return service.Status(), nil
}

// Regenerate empties the content index and rebuilds everything derived from
// the files. What the user decided, such as people and tags, is kept.
func (service *Service) Regenerate() (Status, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Status{}, err
	}
	if err := current.Online(); err != nil {
		return service.Status(), err
	}
	service.CancelScan()
	service.finished.Wait()
	if err := database.ClearIndex(current.Index); err != nil {
		return service.Status(), failures.Wrap(failures.KindUnavailable, "The content index could not be cleared.", err)
	}
	logbook.Add(current.Local, logbook.Reindex, "The index was emptied to be rebuilt")
	service.launch(current, ScopeFull)
	return service.Status(), nil
}

// CancelScan stops the scan: no new work starts, the current transaction
// finishes and the deletion phase is skipped.
func (service *Service) CancelScan() Status {
	service.mutex.Lock()
	if service.running != nil {
		service.running.cancel()
	}
	service.mutex.Unlock()
	return service.Status()
}

// Status returns the state of the index.
func (service *Service) Status() Status {
	service.mutex.Lock()
	status := service.status
	status.Failures = append([]Failure{}, status.Failures...)
	running := service.running != nil
	service.mutex.Unlock()
	current := service.holder.Peek()
	if current == nil {
		return status
	}
	if service.converter != nil {
		status.PDFsPending = service.converter.Pending(current)
	}
	switch {
	case running:
		status.State = StateScanning
	case current.Online() != nil:
		status.State, status.Message = StatePaused, "The dossier folder is not available right now."
	case status.Partial || status.Failed > 0 || len(status.Failures) > 0:
		status.State = StateAttention
	default:
		status.State = StateUpToDate
	}
	return status
}

// Activity returns the latest lines of the activity history.
func (service *Service) Activity() ([]journal.Activity, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return journal.New(current.Local, current.Files.PreimagesDirectory()).Recent(40)
}

// launch starts a scan unless one is running. A full scan asked for during
// a quick one is queued behind it.
func (service *Service) launch(current *session.Session, scope string) {
	service.mutex.Lock()
	if service.running != nil {
		if scope == ScopeFull && service.running.scope != ScopeFull {
			service.running.followWithFull = true
		}
		service.mutex.Unlock()
		return
	}
	run := newScanRun(current, scope)
	service.running = run
	service.status = Status{State: StateScanning, Phase: "walking", Scope: scope, RunID: run.identifier,
		StartedAt: time.Now(), LastCompleteAt: service.status.LastCompleteAt, Failures: []Failure{}}
	service.finished.Add(1)
	service.mutex.Unlock()
	service.publishProgress()

	go func() {
		defer service.finished.Done()
		service.execute(run)
		service.mutex.Lock()
		service.running = nil
		// The context of a finished run is always done: only a run the
		// user cancelled drops the full scan queued behind it.
		follow := run.followWithFull && !run.abandoned
		service.mutex.Unlock()
		service.publishProgress()
		if follow && service.holder.Peek() == current {
			service.launch(current, ScopeFull)
		}
	}()
}

func (service *Service) publishProgress() {
	status := service.Status()
	service.publisher.Publish(domain.EventScanProgress, domain.ScanProgressEvent{State: status.State, Scanned: status.Scanned})
}

// update changes the status under the lock.
func (service *Service) update(change func(status *Status)) {
	service.mutex.Lock()
	change(&service.status)
	service.mutex.Unlock()
}

func (service *Service) addFailure(path string, code failures.Kind, message string) {
	service.update(func(status *Status) {
		if len(status.Failures) < maximumReportedFailures {
			status.Failures = append(status.Failures, Failure{Path: path, Code: string(code), Message: message})
		}
	})
}
