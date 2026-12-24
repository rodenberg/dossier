package indexing

import (
	"dossier/src/shared/database"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/mentions"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// coalesceWindow gathers the events of a burst, such as a temporary save
// followed by its rename, into one pass.
const coalesceWindow = 500 * time.Millisecond

// watchLoop receives the changes of one dossier folder.
type watchLoop struct {
	current *session.Session
	stop    func()
	mutex   sync.Mutex
	pending map[string]bool
	// overflow tells events were dropped: only a scan can catch up.
	overflow bool
	timer    *time.Timer
	closed   bool
	working  sync.WaitGroup
}

// startWatching subscribes to the changes of the dossier folder. A
// folder that cannot be watched still works: the scans keep it current.
func (service *Service) startWatching(current *session.Session) {
	loop := &watchLoop{current: current, pending: map[string]bool{}}
	stop, err := newWatcher(current.Root, func(paths []string, overflow bool) {
		service.enqueue(loop, paths, overflow)
	})
	if err != nil {
		slog.Warn("watching the dossier folder", "error", err.Error())
		return
	}
	loop.stop = stop
	service.mutex.Lock()
	service.watch = loop
	service.mutex.Unlock()
}

// stopWatching disposes the watcher and waits for the pass in progress.
func (service *Service) stopWatching() {
	service.mutex.Lock()
	loop := service.watch
	service.watch = nil
	service.mutex.Unlock()
	if loop == nil {
		return
	}
	loop.mutex.Lock()
	loop.closed = true
	if loop.timer != nil {
		loop.timer.Stop()
	}
	loop.mutex.Unlock()
	if loop.stop != nil {
		loop.stop()
	}
	loop.working.Wait()
}

// enqueue records changed paths and restarts the coalescing timer.
func (service *Service) enqueue(loop *watchLoop, absolutePaths []string, overflow bool) {
	loop.mutex.Lock()
	defer loop.mutex.Unlock()
	if loop.closed {
		return
	}
	for _, absolute := range absolutePaths {
		relative, inside := loop.current.Relative(absolute)
		if !inside {
			// A path that cannot be placed is treated as lost coverage.
			loop.overflow = true
			continue
		}
		loop.pending[relative] = true
	}
	loop.overflow = loop.overflow || overflow
	if loop.timer != nil {
		loop.timer.Stop()
	}
	loop.timer = time.AfterFunc(coalesceWindow, func() { service.drain(loop) })
}

// drain handles the coalesced changes.
func (service *Service) drain(loop *watchLoop) {
	loop.mutex.Lock()
	if loop.closed {
		loop.mutex.Unlock()
		return
	}
	paths := make([]string, 0, len(loop.pending))
	for changed := range loop.pending {
		paths = append(paths, changed)
	}
	overflow := loop.overflow
	loop.pending, loop.overflow = map[string]bool{}, false
	loop.working.Add(1)
	loop.mutex.Unlock()
	defer loop.working.Done()

	if service.holder.Peek() != loop.current {
		return
	}
	if overflow {
		// Dropped events, or a wake after disconnection: queue a scan.
		service.launch(loop.current, ScopeQuick)
		return
	}
	service.Changed(loop.current, paths)
}

// Changed takes in a set of dossier paths that changed on disk: the
// affected parent folders are rescanned, the inbox and the project
// sidecars are handed to their features, and the window is told.
//
//wails:ignore
func (service *Service) Changed(current *session.Session, relativePaths []string) {
	rules := current.Rules()
	folders := map[string]bool{}
	sidecarFolders := map[string]bool{}
	inboxChanged := false
	for _, changed := range relativePaths {
		name := pathkeys.Base(changed)
		parent := pathkeys.Parent(changed)
		switch class := rules.Classify(changed, false); {
		case name == visibility.SidecarName && rules.Eligible(parent, true):
			sidecarFolders[parent] = true
		case class == visibility.ClassInbox:
			inboxChanged = true
		case class == visibility.ClassVisible:
			folders[parent] = true
			if _, information, err := current.Locate(changed); err == nil && information != nil && information.IsDir() {
				folders[changed] = true
			}
		case rules.InInbox(changed):
			inboxChanged = true
		}
	}
	if inboxChanged && service.intake != nil {
		service.intake.Notify(current)
	}
	if len(folders) == 0 && len(sidecarFolders) == 0 {
		return
	}
	service.mutex.Lock()
	scanning := service.running != nil
	service.mutex.Unlock()
	if scanning {
		// The changes wait for the running scan instead of two writers
		// racing on the same rows.
		service.retryAfterScan(current, relativePaths)
		return
	}
	run := newScanRun(current, ScopeQuick)
	defer run.cancel()
	list := make([]string, 0, len(folders))
	for folder := range folders {
		list = append(list, folder)
	}
	sort.Strings(list)
	pdfOrNote := service.rescanFolders(run, list)

	reconcile := make([]string, 0, len(run.changedFolders)+len(sidecarFolders))
	for folder := range run.changedFolders {
		reconcile = append(reconcile, folder)
	}
	for folder := range sidecarFolders {
		reconcile = append(reconcile, folder)
	}
	if len(reconcile) > 0 && service.sidecars != nil {
		service.sidecars.Reconcile(current, reconcile, false)
	}
	if pdfOrNote && service.converter != nil {
		service.converter.Reconcile(current)
	}
	if len(run.changedFolders) > 0 || len(run.changedFiles) > 0 {
		changedFolders := make([]string, 0, len(run.changedFolders))
		for folder := range run.changedFolders {
			changedFolders = append(changedFolders, folder)
		}
		service.resolvePendingLinks(run)
		if err := mentions.Relink(current); err != nil {
			slog.Warn("linking mentions", "error", err.Error())
		}
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: changedFolders, Files: run.changedFiles})
		service.requestPublish(false)
	}
}

// retryAfterScan hands the changes back to the watcher once the running
// scan is over.
func (service *Service) retryAfterScan(current *session.Session, relativePaths []string) {
	go func() {
		service.finished.Wait()
		if service.holder.Peek() == current {
			service.Changed(current, relativePaths)
		}
	}()
}

// rescanFolders checks the direct children of the given folders against
// the index, descending into folders the index does not know yet. It
// reports whether a PDF or a note was added, changed or removed.
func (service *Service) rescanFolders(run *scanRun, folders []string) bool {
	current := run.current
	pdfOrNote := false
	queue := append([]string{}, folders...)
	visited := map[string]bool{}
	var missing []fileRow
	for len(queue) > 0 {
		folder := queue[0]
		queue = queue[1:]
		key := current.Key(folder)
		// Nothing in the sandbox is indexed, but the tree still follows it.
		if run.rules.InSandbox(folder) {
			run.changedFolders[folder] = true
		}
		if visited[key] || !run.rules.Indexed(folder, true) || insidePackage(folder) {
			continue
		}
		visited[key] = true
		known := loadFolderFiles(current, folder)
		absolute, _, err := current.Locate(folder)
		var entries []os.DirEntry
		if err == nil {
			entries, err = os.ReadDir(absolute)
		}
		if err != nil {
			// The folder is gone or unreadable. Gone is confirmed on disk
			// before its rows are dropped; unreadable keeps them.
			if _, statError := os.Lstat(absolute); os.IsNotExist(statError) {
				service.dropFolder(run, folder)
			}
			continue
		}
		if _, err := catalogrows.EnsureFolder(current.Catalog, folder, current.CaseSensitive); err != nil {
			continue
		}
		seen := map[string]bool{}
		var batch []observation
		for _, entry := range entries {
			information, err := entry.Info()
			if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) {
				continue
			}
			child := pathkeys.Join(folder, entry.Name())
			if !run.rules.Indexed(child, information.IsDir()) {
				continue
			}
			if information.IsDir() {
				if _, found, _ := catalogrows.FolderID(current.Catalog, child, current.CaseSensitive); !found {
					run.changedFolders[folder] = true
					queue = append(queue, child)
				}
				continue
			}
			childKey := current.Key(child)
			seen[childKey] = true
			var previous *fileRow
			if row, exists := known[childKey]; exists {
				previous = &row
			}
			observed := observe(current, child, information, previous, false)
			if observed.state != observedReady {
				continue
			}
			if observed.known == nil || observed.changed {
				pdfOrNote = pdfOrNote || isPairMember(entry.Name())
			}
			batch = append(batch, observed)
		}
		if len(batch) > 0 {
			if _, err := applyBatch(run, batch); err != nil {
				slog.Warn("indexing changed files", "error", err.Error())
			}
		}
		for childKey, row := range known {
			if seen[childKey] {
				continue
			}
			// The same presence check a full scan makes.
			if _, information, err := current.Locate(row.path); err == nil && information != nil && run.rules.Indexed(row.path, false) {
				continue
			}
			missing = append(missing, row)
			pdfOrNote = pdfOrNote || isPairMember(pathkeys.Base(row.path))
		}
		service.dropMissingChildren(run, folder)
	}
	run.dropFiles(missing)
	return pdfOrNote
}

// insidePackage reports whether a folder is a package, which macOS presents
// as one document, or sits inside one. The scan never walks into them, so
// a change reported from inside one must not either.
func insidePackage(folder string) bool {
	for _, element := range strings.Split(folder, "/") {
		if visibility.IsPackage(element) {
			return true
		}
	}
	return false
}

func isPairMember(name string) bool {
	return filetypes.IsPDF(name) || filetypes.IsMarkdown(name)
}

// loadFolderFiles returns the indexed files of one folder by key.
func loadFolderFiles(current *session.Session, folder string) map[string]fileRow {
	known := map[string]fileRow{}
	rows, err := current.Catalog.Query(`SELECT f.id, f.path, f.path_key, f.size, f.mtime_ns, f.md5, COALESCE(f.disk_id, '')
		FROM files f JOIN folders fo ON fo.id = f.folder_id WHERE fo.path_key = ?`, current.Key(folder))
	if err != nil {
		return known
	}
	defer rows.Close()
	for rows.Next() {
		var row fileRow
		var key string
		if err := rows.Scan(&row.identifier, &row.path, &key, &row.size, &row.mtime, &row.md5, &row.diskID); err == nil {
			known[key] = row
		}
	}
	rows.Close()
	if err := markStale(current, known); err != nil {
		slog.Warn("reading the content index", "error", err.Error())
	}
	return known
}

// dropMissingChildren removes the rows of the child folders of a folder
// that are no longer on disk.
func (service *Service) dropMissingChildren(run *scanRun, folder string) {
	current := run.current
	rows, err := current.Catalog.Query(`SELECT child.path FROM folders child JOIN folders parent ON parent.id = child.parent_id
		WHERE parent.path_key = ?`, current.Key(folder))
	if err != nil {
		return
	}
	var children []string
	for rows.Next() {
		var child string
		if err := rows.Scan(&child); err == nil {
			children = append(children, child)
		}
	}
	rows.Close()
	for _, child := range children {
		absolute, err := current.Absolute(child)
		if err != nil {
			continue
		}
		if _, statError := os.Lstat(absolute); os.IsNotExist(statError) || !run.rules.Indexed(child, true) {
			service.dropFolder(run, child)
		}
	}
}

// dropFolder removes the rows of a folder that is confirmed gone, with the
// rows of everything that was under it.
func (service *Service) dropFolder(run *scanRun, folder string) {
	current := run.current
	if folder == "" {
		return
	}
	key, pattern := catalogrows.Under(current.Key(folder))
	rows, err := current.Catalog.Query(`SELECT id FROM files WHERE path_key LIKE ? ESCAPE '\'`, pattern)
	var identifiers []int64
	if err == nil {
		for rows.Next() {
			var identifier int64
			if err := rows.Scan(&identifier); err == nil {
				identifiers = append(identifiers, identifier)
			}
		}
		rows.Close()
	}
	if _, err := current.Catalog.Exec(`DELETE FROM folders WHERE path_key = ? OR path_key LIKE ? ESCAPE '\'`, key, pattern); err != nil {
		return
	}
	for _, identifier := range identifiers {
		_ = database.RemoveDocument(current.Index, identifier)
	}
	run.changedFolders[pathkeys.Parent(folder)] = true
}
