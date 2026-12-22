package indexing

import (
	"context"
	"dossier/src/shared/logbook"
	"dossier/src/shared/markdown"
	"dossier/src/shared/mentions"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

const (
	// hashWorkers is the number of streaming hash workers.
	hashWorkers = 2
	// queueCapacity bounds the files waiting to be hashed or written.
	queueCapacity = 256
	// batchSize is the number of files written per transaction.
	batchSize = 200
	// progressInterval is how often progress is reported during a scan.
	progressInterval = 500 * time.Millisecond
)

// fileRow is what the index knew about a file before the scan.
type fileRow struct {
	identifier int64
	path       string
	size       int64
	mtime      int64
	md5        string
	diskID     string
	// stale tells the content index has no current entry for the file.
	stale bool
}

// scanRun is one scan of one dossier.
type scanRun struct {
	identifier     string
	scope          string
	current        *session.Session
	rules          *visibility.Rules
	context        context.Context
	cancel         context.CancelFunc
	followWithFull bool
	// abandoned tells the run was cancelled before it finished.
	abandoned bool
	// root is the dossier folder the run was pinned on: a run that ends on
	// another folder at the same path saw the wrong dossier.
	root os.FileInfo

	// previous are the eligible paths indexed before the run, by key.
	previous map[string]fileRow
	// previousFolders are the folder paths indexed before the run, by key.
	previousFolders map[string]string
	// seen are the file keys the run saw, even when the digest matched.
	seen map[string]bool
	// protected are keys whose row must survive the run: unavailable or
	// unstable files, and everything under a folder that could not be
	// listed.
	protected      map[string]bool
	protectedTrees []string
	seenFolders    map[string]bool
	// folderPaths are the folders the walk listed, parent first.
	folderPaths     []string
	changedFolders  map[string]bool
	changedFiles    []string
	inserted        []insertedFile
	listingComplete bool
}

type insertedFile struct {
	identifier int64
	path       string
	diskID     string
	md5        string
}

func newScanRun(current *session.Session, scope string) *scanRun {
	runContext, cancel := context.WithCancel(context.Background())
	// An unreachable root stays nil: its walk fails and the run is partial.
	root, _ := os.Stat(current.Root)
	return &scanRun{
		identifier: domain.NewIdentifier(), scope: scope, current: current, rules: current.Rules(),
		context: runContext, cancel: cancel, seen: map[string]bool{}, protected: map[string]bool{},
		seenFolders: map[string]bool{}, changedFolders: map[string]bool{}, listingComplete: true, root: root,
	}
}

// rootUnchanged reports whether the dossier folder is still the one the
// run was pinned on. An unmounted volume or an empty folder created in its
// place must never look like a dossier whose files were all removed.
func (run *scanRun) rootUnchanged() bool {
	if run.root == nil {
		return false
	}
	now, err := os.Stat(run.current.Root)
	return err == nil && os.SameFile(run.root, now)
}

func (run *scanRun) cancelled() bool {
	return run.context.Err() != nil
}

// candidate is a file the walk found and a worker must verify.
type candidate struct {
	path        string
	information os.FileInfo
}

// execute runs a scan from the snapshot of the previous index to the
// published summary.
func (service *Service) execute(run *scanRun) {
	current := run.current
	started := time.Now()
	if _, err := current.Catalog.Exec(`INSERT INTO scan_runs (id, started_at, scope, state) VALUES (?, ?, ?, 'running')`,
		run.identifier, database.FormatTime(started), run.scope); err != nil {
		slog.Warn("starting the scan", "error", err.Error())
	}
	_, _ = current.Local.Exec(`DELETE FROM scan_seen`)
	// The root is tidied first, so the walk sees the result.
	if service.housekeeper != nil {
		service.housekeeper.Tidy(current)
	}
	previous, err := loadPrevious(current)
	if err != nil {
		service.finish(run, "failed", "The index could not be read.")
		return
	}
	run.previous = previous
	run.previousFolders = loadPreviousFolders(current)

	candidates := make(chan candidate, queueCapacity)
	observations := make(chan observation, queueCapacity)
	var workers sync.WaitGroup
	for index := 0; index < hashWorkers; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for found := range candidates {
				if run.cancelled() {
					continue
				}
				var known *fileRow
				if row, exists := run.previous[current.Key(found.path)]; exists {
					known = &row
				}
				observations <- observe(current, found.path, found.information, known, run.scope == ScopeFull)
			}
		}()
	}
	go func() {
		service.walk(run, candidates)
		close(candidates)
		workers.Wait()
		close(observations)
	}()

	service.write(run, observations)
	service.update(func(status *Status) { status.Phase = "reconciling" })
	service.publishProgress()

	complete := run.listingComplete && !run.cancelled() && service.holder.Peek() == current && current.Rules() == run.rules &&
		run.rootUnchanged()
	if complete {
		service.removeMissing(run)
	} else {
		// Unseen rows are retained: a partial walk never looks like a mass
		// deletion.
		service.update(func(status *Status) { status.Partial = true })
	}
	if !run.cancelled() && service.holder.Peek() == current {
		service.resolvePendingLinks(run)
		service.afterScan(run, complete)
		if service.exporter != nil {
			service.exporter.Export(current)
		}
	}
	switch {
	case run.cancelled():
		run.abandoned = true
		service.finish(run, "cancelled", "The scan was cancelled. Nothing was removed from the index.")
	case !complete:
		service.finish(run, "partial", "Part of the dossier could not be read. Nothing was removed from the index.")
	default:
		service.finish(run, "complete", "")
	}
}

// loadPrevious snapshots the eligible paths the index holds.
func loadPrevious(current *session.Session) (map[string]fileRow, error) {
	rows, err := current.Catalog.Query(`SELECT id, path, path_key, size, mtime_ns, md5, COALESCE(disk_id, '') FROM files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previous := map[string]fileRow{}
	for rows.Next() {
		var row fileRow
		var key string
		if err := rows.Scan(&row.identifier, &row.path, &key, &row.size, &row.mtime, &row.md5, &row.diskID); err != nil {
			return nil, err
		}
		previous[key] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return previous, markStale(current, previous)
}

// markStale flags the files whose entry in the content index is missing or
// was made from other bytes, another path or an older parser.
func markStale(current *session.Session, files map[string]fileRow) error {
	rows, err := current.Index.Query(`SELECT file_id, path, source_md5 FROM documents WHERE parser_version = ?`, markdown.ParserVersion)
	if err != nil {
		return err
	}
	defer rows.Close()
	type entry struct{ path, md5 string }
	indexed := map[int64]entry{}
	for rows.Next() {
		var identifier int64
		var found entry
		if err := rows.Scan(&identifier, &found.path, &found.md5); err != nil {
			return err
		}
		indexed[identifier] = found
	}
	for key, row := range files {
		row.stale = indexed[row.identifier] != entry{row.path, row.md5}
		files[key] = row
	}
	return rows.Err()
}

// loadPreviousFolders snapshots the folder paths the index holds, by key.
func loadPreviousFolders(current *session.Session) map[string]string {
	folders := map[string]string{}
	rows, err := current.Catalog.Query(`SELECT path, path_key FROM folders`)
	if err != nil {
		return folders
	}
	defer rows.Close()
	for rows.Next() {
		var path, key string
		if err := rows.Scan(&path, &key); err == nil {
			folders[key] = path
		}
	}
	return folders
}

// walk traverses the dossier without following links and hands every
// allowed regular file to the hash workers. It records whether each
// listing completed.
func (service *Service) walk(run *scanRun, candidates chan<- candidate) {
	current := run.current
	lastReport := time.Now()
	var visit func(folder string)
	visit = func(folder string) {
		if run.cancelled() {
			return
		}
		absolute, err := current.Absolute(folder)
		if err != nil {
			return
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			// A denied or interrupted branch protects everything under it.
			run.listingComplete = false
			run.protectedTrees = append(run.protectedTrees, current.Key(folder))
			service.update(func(status *Status) { status.Skipped++ })
			service.addFailure(folder, failures.KindUnavailable, "This folder could not be listed.")
			return
		}
		run.seenFolders[current.Key(folder)] = true
		run.folderPaths = append(run.folderPaths, folder)
		var folders []string
		for _, entry := range entries {
			information, err := entry.Info()
			if err != nil {
				// An entry that cannot be read may be anything: the run is
				// partial and says what it skipped.
				run.listingComplete = false
				service.update(func(status *Status) { status.Skipped++ })
				continue
			}
			if !visibility.AllowedEntry(entry.Name(), information.Mode()) {
				continue
			}
			child := pathkeys.Join(folder, entry.Name())
			if !run.rules.Indexed(child, information.IsDir()) {
				continue
			}
			if information.IsDir() {
				folders = append(folders, child)
				continue
			}
			select {
			case candidates <- candidate{path: child, information: information}:
			case <-run.context.Done():
				return
			}
		}
		if time.Since(lastReport) > progressInterval {
			lastReport = time.Now()
			service.publishProgress()
		}
		sort.Strings(folders)
		for _, child := range folders {
			visit(child)
		}
	}
	visit("")
	service.update(func(status *Status) { status.Phase = "verifying" })
}

// write is the single catalog writer of a scan: it applies observations in
// batched transactions.
func (service *Service) write(run *scanRun, observations <-chan observation) {
	current := run.current
	batch := make([]observation, 0, batchSize)
	lastReport := time.Now()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		counts, err := applyBatch(run, batch)
		if err != nil {
			slog.Warn("writing a scan batch", "error", err.Error())
			service.update(func(status *Status) { status.Failed += len(batch) })
		} else {
			scanned := len(batch)
			service.update(func(status *Status) {
				status.Scanned += scanned
				status.Added += counts.added
				status.Changed += counts.changed
				status.MetadataOnly += counts.metadataOnly
				status.Unchanged += counts.unchanged
			})
		}
		batch = batch[:0]
		if time.Since(lastReport) > progressInterval {
			lastReport = time.Now()
			service.publishProgress()
		}
	}
	for observed := range observations {
		key := current.Key(observed.path)
		run.seen[key] = true
		if observed.state != observedReady {
			// Deferred: the previous row, if any, is protected.
			run.protected[key] = true
			service.recordDeferred(run, observed)
			continue
		}
		batch = append(batch, observed)
		if len(batch) >= batchSize {
			flush()
		}
	}
	flush()
	service.ensureFolders(run)
}

// recordDeferred notes a file the scan could not verify. Its old row stays
// with an unavailable marker, so stale content is not presented as current.
func (service *Service) recordDeferred(run *scanRun, observed observation) {
	current := run.current
	key := current.Key(observed.path)
	_, _ = current.Local.Exec(`INSERT OR REPLACE INTO scan_seen (run_id, path_key, state, error_code) VALUES (?, ?, ?, ?)`,
		run.identifier, key, observed.state, observed.code)
	_, _ = current.Local.Exec(`INSERT OR REPLACE INTO coverage (path_key, state, error_code, updated_at) VALUES (?, ?, ?, ?)`,
		key, observed.state, observed.code, database.FormatTime(time.Now()))
	service.update(func(status *Status) {
		status.Scanned++
		if observed.state == observedFailed {
			status.Failed++
		} else {
			status.Unavailable++
		}
	})
	if observed.state == observedFailed {
		service.addFailure(observed.path, failures.KindUnavailable, observed.message)
	}
}

// ensureFolders creates the folder rows of the folders the walk listed
// and tells the tree about every folder that is new to the index, whether
// its row was created here or with the first file found in it. A folder
// renamed to another spelling of its key takes the spelling of the disk.
// It runs once the walk is over, on the writer goroutine.
func (service *Service) ensureFolders(run *scanRun) {
	current := run.current
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return
	}
	defer transaction.Rollback()
	for _, folder := range run.folderPaths {
		key := current.Key(folder)
		if spelling, known := run.previousFolders[key]; known {
			if spelling != folder {
				if _, err := transaction.Exec(`UPDATE folders SET path = ? WHERE path_key = ?`, folder, key); err == nil {
					run.changedFolders[pathkeys.Parent(folder)] = true
				}
			}
			continue
		}
		if _, err := catalogrows.EnsureFolder(transaction, folder, current.CaseSensitive); err == nil && folder != "" {
			run.changedFolders[pathkeys.Parent(folder)] = true
		}
	}
	_ = transaction.Commit()
}

// removeMissing deletes the rows of files and folders that are gone. It
// runs only after a complete traversal with unchanged root and settings,
// rechecks every proposed missing path on disk and reconnects a file that
// was renamed outside the app when its identity is unambiguous.
func (service *Service) removeMissing(run *scanRun) {
	current := run.current
	var missing []fileRow
	for key, row := range run.previous {
		if run.seen[key] || run.protected[key] || run.underProtectedTree(key) {
			continue
		}
		// The same presence check an external removal gets.
		if _, information, err := current.Locate(row.path); err == nil && information != nil && run.rules.Indexed(row.path, false) {
			continue
		}
		missing = append(missing, row)
	}
	removed := run.dropFiles(missing)
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return
	}
	defer transaction.Rollback()
	// Folder rows whose directory is confirmed gone, deepest first.
	folderRows, err := transaction.Query(`SELECT id, path, path_key FROM folders WHERE path <> '' ORDER BY length(path_key) DESC`)
	if err == nil {
		type folderRow struct{ identifier, path, key string }
		var folders []folderRow
		for folderRows.Next() {
			var row folderRow
			if err := folderRows.Scan(&row.identifier, &row.path, &row.key); err == nil {
				folders = append(folders, row)
			}
		}
		folderRows.Close()
		for _, row := range folders {
			if run.seenFolders[row.key] || run.underProtectedTree(row.key) {
				continue
			}
			if _, information, err := current.Locate(row.path); err == nil && information != nil && information.IsDir() && run.rules.Indexed(row.path, true) {
				continue
			}
			if _, err := transaction.Exec(`DELETE FROM folders WHERE id = ?`, row.identifier); err == nil {
				run.changedFolders[pathkeys.Parent(row.path)] = true
			}
		}
	}
	if err := transaction.Commit(); err != nil {
		return
	}
	service.update(func(status *Status) { status.Removed += removed })
}

// dropFiles deletes the rows of files confirmed missing, with their
// derived text, and returns how many left the index. A file renamed
// outside the app keeps its identifier when its identity is unambiguous.
// Deleting a row never touches a file on disk, and never its partner.
func (run *scanRun) dropFiles(missing []fileRow) int {
	current := run.current
	if len(missing) == 0 {
		return 0
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return 0
	}
	defer transaction.Rollback()
	removed := 0
	var dropped []int64
	for _, row := range missing {
		if moved := run.renamedTo(row); moved != nil {
			if _, err := transaction.Exec(`DELETE FROM files WHERE id = ?`, moved.identifier); err != nil {
				continue
			}
			if err := catalogrows.MoveFile(transaction, row.path, moved.path, current.CaseSensitive); err == nil {
				dropped = append(dropped, moved.identifier)
				run.changedFolders[pathkeys.Parent(row.path)] = true
				continue
			}
		}
		if _, err := transaction.Exec(`DELETE FROM files WHERE id = ?`, row.identifier); err != nil {
			continue
		}
		dropped = append(dropped, row.identifier)
		run.changedFolders[pathkeys.Parent(row.path)] = true
		removed++
	}
	if err := transaction.Commit(); err != nil {
		return 0
	}
	for _, identifier := range dropped {
		_ = database.RemoveDocument(current.Index, identifier)
	}
	return removed
}

func (run *scanRun) underProtectedTree(key string) bool {
	for _, tree := range run.protectedTrees {
		if pathkeys.Within(key, tree) {
			return true
		}
	}
	return false
}

// renamedTo finds the one file inserted by this run that is the missing
// row under a new name: same file identifier on the volume and same bytes.
func (run *scanRun) renamedTo(missing fileRow) *insertedFile {
	if missing.diskID == "" {
		return nil
	}
	var match *insertedFile
	for index := range run.inserted {
		inserted := &run.inserted[index]
		if inserted.diskID == missing.diskID && inserted.md5 == missing.md5 {
			if match != nil {
				return nil
			}
			match = inserted
		}
	}
	if match != nil {
		// Each inserted file reconnects to at most one row.
		match.diskID = ""
	}
	return match
}

// afterScan lets the other features follow the new state of the index.
func (service *Service) afterScan(run *scanRun, complete bool) {
	current := run.current
	if service.sidecars != nil {
		service.sidecars.Reconcile(current, nil, true)
	}
	// Tags and text may have changed: the "@tag" links follow.
	if err := mentions.Relink(current); err != nil {
		slog.Warn("linking mentions", "error", err.Error())
	}
	if service.converter != nil {
		service.converter.Reconcile(current)
	}
	if service.intake != nil {
		service.intake.Notify(current)
	}
	if len(run.changedFolders) > 0 || len(run.changedFiles) > 0 {
		folders := make([]string, 0, len(run.changedFolders))
		for folder := range run.changedFolders {
			folders = append(folders, folder)
		}
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: folders, Files: run.changedFiles})
		service.requestPublish(false)
	}
}

// finish closes the run and publishes its summary. A partial or cancelled
// run is never labelled complete.
func (service *Service) finish(run *scanRun, state string, message string) {
	ended := time.Now()
	service.update(func(status *Status) {
		status.EndedAt, status.Message, status.Phase = ended, message, ""
		if state == "complete" {
			status.Partial = false
			status.LastCompleteAt = ended
		} else {
			status.Partial = true
		}
	})
	status := service.Status()
	_, err := run.current.Catalog.Exec(`UPDATE scan_runs SET ended_at = ?, state = ?, scanned = ?, added = ?, changed = ?,
		metadata_only = ?, unchanged = ?, removed = ?, skipped = ?, unavailable = ?, failed = ? WHERE id = ?`,
		database.FormatTime(ended), state, status.Scanned, status.Added, status.Changed, status.MetadataOnly,
		status.Unchanged, status.Removed, status.Skipped, status.Unavailable, status.Failed, run.identifier)
	if err != nil {
		slog.Warn("closing the scan", "error", err.Error())
	}
	// Only recent summaries are kept.
	_, _ = run.current.Catalog.Exec(`DELETE FROM scan_runs WHERE id NOT IN (SELECT id FROM scan_runs ORDER BY started_at DESC LIMIT 20)`)
	logRun(run, state, status)
	run.cancel()
}

// logRun records a finished run. A quick check that found nothing is left out:
// there is one every few minutes.
func logRun(run *scanRun, state string, status Status) {
	category, name := logbook.Indexing, "Quick check"
	if run.scope == ScopeFull {
		category, name = logbook.Reindex, "Full index"
	} else if state == "complete" && status.Added+status.Changed+status.Removed+status.Failed == 0 {
		return
	}
	logbook.Add(run.current.Local, category, fmt.Sprintf("%s %s: %d files, %d added, %d changed, %d removed, %d failed",
		name, state, status.Scanned, status.Added, status.Changed, status.Removed, status.Failed))
}

// loadLastRun restores the summary of the last run after a restart.
func (service *Service) loadLastRun(current *session.Session) {
	var ended, state string
	status := &service.status
	err := current.Catalog.QueryRow(`SELECT COALESCE(ended_at, ''), state, scope, scanned, added, changed, metadata_only, unchanged,
		removed, skipped, unavailable, failed FROM scan_runs WHERE state <> 'running' ORDER BY started_at DESC LIMIT 1`).
		Scan(&ended, &state, &status.Scope, &status.Scanned, &status.Added, &status.Changed, &status.MetadataOnly,
			&status.Unchanged, &status.Removed, &status.Skipped, &status.Unavailable, &status.Failed)
	if err != nil {
		return
	}
	status.EndedAt = database.ParseTime(ended)
	status.Partial = state != "complete"
	var lastComplete string
	if err := current.Catalog.QueryRow(`SELECT COALESCE(ended_at, '') FROM scan_runs WHERE state = 'complete' ORDER BY started_at DESC LIMIT 1`).
		Scan(&lastComplete); err == nil {
		status.LastCompleteAt = database.ParseTime(lastComplete)
	}
	// A run left "running" by a crash was not complete.
	_, _ = current.Catalog.Exec(`UPDATE scan_runs SET state = 'failed' WHERE state = 'running'`)
}
