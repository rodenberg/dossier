// Package sharing keeps what only the catalog holds the same on every Mac that
// opens a dossier. Each Mac writes one file, named after itself, under
// "∞/shared" and merges the files of the others, so no file ever has two
// writers. What is shared, and how it is merged, belongs to the features.
package sharing

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/cloudfiles"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Folder is where the files are, inside the capture folder.
const Folder = visibility.CaptureFolder + "/shared"

const (
	// formatVersion grows when an older app could misread the files.
	formatVersion = 1
	extension     = ".json"
	// settleDelay gathers the changes of one command into one write.
	settleDelay = time.Second
	// pollInterval is how often the files of the other Macs are looked at: the
	// watcher does not report the capture folder.
	pollInterval = 15 * time.Second
	// maximumBytes bounds a file that is read whole.
	maximumBytes = 64 * 1024 * 1024
	// digestSetting is the digest of the last file this Mac wrote.
	digestSetting = "sharing.digest"
)

// Part is one kind of record that is shared.
type Part interface {
	// ExportShared returns every record, in an order that depends only on
	// their content.
	ExportShared(current *session.Session) (any, error)
	// MergeShared takes in the records of another Mac. Merging the same
	// records again changes nothing. It returns how many cannot be taken yet.
	MergeShared(current *session.Session, records json.RawMessage) (waiting int, err error)
}

// document is the file of one Mac.
type document struct {
	Version int                        `json:"version"`
	Parts   map[string]json.RawMessage `json:"parts"`
}

// stamp tells whether a file changed since it was merged.
type stamp struct {
	size, modified int64
}

// Service shares the records of the open dossier.
type Service struct {
	holder     *session.Holder
	parts      map[string]Part
	downloader *cloudfiles.Downloader
	// beforeMerge and afterMerge surround the records of another Mac.
	beforeMerge, afterMerge func(current *session.Session)
	// dataless is replaceable in tests.
	dataless func(fs.FileInfo) bool

	// syncing lets one pass run at a time; it guards the fields below it.
	syncing sync.Mutex
	// open is the dossier being shared.
	open *session.Session
	// merged are the files with nothing more to give; read are all those read
	// since the dossier opened.
	merged map[string]stamp
	read   map[string]bool

	mutex   sync.Mutex
	timer   *time.Timer
	stop    chan struct{}
	polling sync.WaitGroup
}

// NewService returns the sharing service for named parts.
func NewService(holder *session.Holder, parts map[string]Part) *Service {
	nothing := func(*session.Session) {}
	return &Service{holder: holder, parts: parts, downloader: cloudfiles.NewDownloader(), beforeMerge: nothing, afterMerge: nothing,
		dataless: atomicfile.Dataless, merged: map[string]stamp{}, read: map[string]bool{}}
}

// OnMerge wires what runs before and after the records of another Mac are
// taken in.
func (service *Service) OnMerge(before func(*session.Session), after func(*session.Session)) {
	service.beforeMerge, service.afterMerge = before, after
}

// Start shares a dossier that was just opened, now and in the background.
func (service *Service) Start(current *session.Session) {
	if !current.Writable() {
		return
	}
	service.syncing.Lock()
	service.open, service.merged, service.read = current, map[string]stamp{}, map[string]bool{}
	service.syncing.Unlock()
	stop := make(chan struct{})
	service.mutex.Lock()
	service.stop = stop
	service.mutex.Unlock()
	service.polling.Add(1)
	go func() {
		defer service.polling.Done()
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			service.Sync(current)
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
}

// Stop ends the background work of a dossier and writes what changed last.
func (service *Service) Stop(previous *session.Session) {
	service.mutex.Lock()
	if service.stop != nil {
		close(service.stop)
		service.stop = nil
	}
	if service.timer != nil {
		service.timer.Stop()
		service.timer = nil
	}
	service.mutex.Unlock()
	service.polling.Wait()
	service.downloader.Clear()
	service.syncing.Lock()
	defer service.syncing.Unlock()
	if service.open == previous && previous.Online() == nil {
		service.write(previous)
	}
	service.open = nil
}

// Schedule shares the open dossier shortly. It returns at once, so it is safe
// to call from an event handler.
func (service *Service) Schedule() {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.stop == nil {
		return
	}
	if service.timer != nil {
		service.timer.Stop()
	}
	service.timer = time.AfterFunc(settleDelay, func() {
		if current := service.holder.Peek(); current != nil {
			service.Sync(current)
		}
	})
}

// Sync merges the files that changed, then writes the file of this Mac when
// its records changed.
func (service *Service) Sync(current *session.Session) {
	service.syncing.Lock()
	defer service.syncing.Unlock()
	if service.open != current || current.Online() != nil {
		return
	}
	service.merge(current)
	service.write(current)
}

// Peers tells whether another Mac shares this dossier, and whether every file
// was read since it was opened.
func (service *Service) Peers(current *session.Session) (shared bool, settled bool) {
	own := fileName(current)
	service.syncing.Lock()
	defer service.syncing.Unlock()
	settled = true
	for _, entry := range list(current) {
		shared = shared || entry.Name() != own
		settled = settled && service.read[entry.Name()]
	}
	return shared, settled
}

// fileName is the file of this Mac, or empty when it has no identity.
func fileName(current *session.Session) string {
	var device string
	if current.Catalog.QueryRow(`SELECT writer_id FROM workspace`).Scan(&device) != nil || pathkeys.ValidateName(device) != nil {
		return ""
	}
	return device + extension
}

func list(current *session.Session) []fs.DirEntry {
	folder, information, err := current.Locate(Folder)
	if err != nil || !information.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		slog.Warn("listing the shared files", "error", err.Error())
		return nil
	}
	var found []fs.DirEntry
	for _, entry := range entries {
		if entry.Type().IsRegular() && !strings.HasPrefix(entry.Name(), ".") && strings.EqualFold(filepath.Ext(entry.Name()), extension) {
			found = append(found, entry)
		}
	}
	return found
}

// merge takes in every file that changed since the last pass. The file of this
// Mac is one of them: it brings back what a rebuilt catalog lost.
func (service *Service) merge(current *session.Session) {
	changed := map[string]stamp{}
	var missing []string
	for _, entry := range list(current) {
		information, err := entry.Info()
		if err != nil {
			continue
		}
		absolute := filepath.Join(current.Root, filepath.FromSlash(Folder), entry.Name())
		found := stamp{information.Size(), information.ModTime().UnixNano()}
		switch {
		case service.merged[entry.Name()] == found:
		case information.Size() > maximumBytes:
			slog.Warn("a shared file is too large", "size", information.Size())
		case service.dataless(information):
			missing = append(missing, absolute)
		default:
			changed[entry.Name()] = found
		}
	}
	service.downloader.Request(missing)
	if len(changed) == 0 {
		return
	}
	service.beforeMerge(current)
	for name, found := range changed {
		content, err := os.ReadFile(filepath.Join(current.Root, filepath.FromSlash(Folder), name))
		if err != nil {
			slog.Warn("reading a shared file", "error", err.Error())
			continue
		}
		service.read[name] = true
		// A file with more to give is merged again by the next pass.
		if service.mergeContent(current, content) {
			service.merged[name] = found
		}
	}
	service.afterMerge(current)
}

// mergeContent hands the records of one file to their features and tells
// whether it is done with. A file that cannot be understood is.
func (service *Service) mergeContent(current *session.Session, content []byte) bool {
	var shared document
	if err := json.Unmarshal(content, &shared); err != nil {
		slog.Warn("a shared file is not valid", "error", err.Error())
		return true
	}
	if shared.Version != formatVersion {
		slog.Warn("a shared file has another format", "version", shared.Version)
		return true
	}
	done := true
	for name, part := range service.parts {
		records, found := shared.Parts[name]
		if !found {
			continue
		}
		waiting, err := part.MergeShared(current, records)
		if err != nil {
			slog.Warn("merging shared records", "part", name, "error", err.Error())
		}
		done = done && err == nil && waiting == 0
	}
	return done
}

// write publishes the records of this Mac when they changed.
func (service *Service) write(current *session.Session) {
	if err := service.export(current); err != nil {
		slog.Warn("writing the shared file", "error", err.Error())
	}
}

func (service *Service) export(current *session.Session) error {
	name := fileName(current)
	if name == "" {
		return nil
	}
	shared := document{Version: formatVersion, Parts: map[string]json.RawMessage{}}
	for partName, part := range service.parts {
		records, err := part.ExportShared(current)
		if err != nil {
			return err
		}
		if shared.Parts[partName], err = json.Marshal(records); err != nil {
			return err
		}
	}
	content, err := json.Marshal(shared)
	if err != nil {
		return err
	}
	absolute, _, err := current.Locate(Folder + "/" + name)
	exists := err == nil
	if err != nil && !failures.Is(err, failures.KindNotFound) {
		return err
	}
	digest := atomicfile.SHA256(content)
	if exists && preferences.String(current.Settings, digestSetting, "") == digest {
		return nil
	}
	// A file not read yet may hold records this catalog lost.
	if exists && !service.read[name] {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		return err
	}
	if err := atomicfile.Replace(absolute, content, ""); err != nil {
		return err
	}
	service.read[name] = true
	if information, err := os.Lstat(absolute); err == nil {
		service.merged[name] = stamp{information.Size(), information.ModTime().UnixNano()}
	}
	return preferences.SetString(current.Settings, digestSetting, digest)
}
