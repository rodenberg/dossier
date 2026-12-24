package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// The catalog lives on this Mac. "Publishing" it advances its generation and
// keeps a local backup.

// States of the backup of the catalog.
const (
	// PublicationNone: no dossier is open, or it is read-only.
	PublicationNone = "none"
	// PublicationCurrent: every change is saved.
	PublicationCurrent = "current"
	// PublicationPending: a change waits to be backed up.
	PublicationPending = "pending"
)

const (
	pendingMessage = "Changes saved. Backup of the dossier database pending."
	// backupInterval keeps a busy index from copying the database over and
	// over.
	backupInterval = time.Hour
	// rollingBackups is how many successful local backups are kept.
	rollingBackups      = 7
	preMigrationBackup  = "pre-migration.db"
	beforeSplitBackup   = "before-split.db"
	backupPrefix        = "generation-"
	snapshotStagingName = "snapshot-staging.db"
	// catalogPublishDelay coalesces a burst of catalog mutations.
	catalogPublishDelay = 2 * time.Second
	// filePublishDelay coalesces file-only changes over a short idle time.
	filePublishDelay = 45 * time.Second
)

// Publication describes how current the backup of the catalog is.
type Publication struct {
	State   string `json:"state"`
	Message string `json:"message"`
	// Generation counts the saved versions of the catalog.
	Generation  int       `json:"generation"`
	PublishedAt time.Time `json:"publishedAt"`
	// SizeBytes is the size of the last snapshot.
	SizeBytes int64 `json:"sizeBytes"`
}

// Backup is one local catalog backup.
type Backup struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	SizeBytes int64     `json:"sizeBytes"`
}

// Publication returns the state of the catalog backup.
func (service *Service) Publication() Publication {
	service.publicationMutex.Lock()
	defer service.publicationMutex.Unlock()
	return service.publication
}

func (service *Service) setPublication(publication Publication) {
	service.publicationMutex.Lock()
	changed := service.publication.State != publication.State || service.publication.Message != publication.Message
	service.publication = publication
	service.publicationMutex.Unlock()
	if changed {
		service.publisher.Publish(domain.EventPublicationChanged, domain.PublicationChangedEvent{
			State: publication.State, Message: publication.Message})
	}
}

// prepareCatalog makes the catalog on this Mac ready. Earlier versions kept it
// in the dossier folder, or a working copy under another name: it moves to its
// place once, and a backup of what was there is kept.
func (service *Service) prepareCatalog(root string, preview Preview, files applicationpaths.WorkspacePaths) error {
	if _, err := os.Stat(files.CatalogFile()); err == nil {
		header, err := database.ProbeHeader(files.CatalogFile())
		if err == nil && int(header.UserVersion) < database.SchemaVersion(database.SchemaCatalog) {
			return copyFile(files.CatalogFile(), filepath.Join(files.BackupsDirectory(), preMigrationBackup))
		}
		return nil
	}
	source, folderCatalog := "", ""
	if preview.Database.LegacyName != "" {
		folderCatalog = filepath.Join(root, preview.Database.LegacyName)
		source = folderCatalog
		if err := copyFile(folderCatalog, filepath.Join(files.BackupsDirectory(), beforeSplitBackup)); err != nil {
			return fmt.Errorf("backing up the folder database: %w", err)
		}
	}
	device := service.device.For(preview.Database.WorkspaceID)
	if _, err := os.Stat(files.LegacyCatalogFile()); err == nil {
		// The working copy wins unless it was clean and the folder changed.
		base := preferences.Text(device, baseDigestKey, "")
		useWorking := source == "" || preferences.Bool(device, dirtyKey, false) || base == ""
		if !useWorking {
			digest, err := database.FileDigest(folderCatalog)
			if err != nil {
				return err
			}
			useWorking = base == digest
		}
		if useWorking {
			working, err := database.Open(files.LegacyCatalogFile(), database.SchemaCatalog)
			if err != nil {
				return err
			}
			kept := filepath.Join(files.BackupsDirectory(), "before-move-working.db")
			err = privateSnapshot(working, kept)
			_ = working.Close()
			if err != nil {
				return err
			}
			source = kept
		}
	}
	if source == "" {
		// Lost from this Mac: the newest backup brings it back.
		if source = newestBackup(files); source == "" {
			return failures.New(failures.KindUnavailable, "The dossier database is missing and there is no backup of it.")
		}
	}
	staging := files.StagingFile(snapshotStagingName)
	defer os.Remove(staging)
	if err := copyFile(source, staging); err != nil {
		return err
	}
	if err := database.Verify(staging); err != nil {
		return failures.Wrap(failures.KindUnavailable, "The dossier database is damaged or still downloading.", err)
	}
	// Opening migrates it: the old files go only once that has worked.
	catalog, err := database.Open(staging, database.SchemaCatalog)
	if err != nil {
		return err
	}
	err = privateSnapshot(catalog, files.CatalogFile())
	_ = catalog.Close()
	if err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(staging + suffix)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(files.LegacyCatalogFile() + suffix)
	}
	if folderCatalog != "" {
		_ = os.Remove(folderCatalog + "-journal")
		return os.Remove(folderCatalog)
	}
	return nil
}

// replaceDatabase puts a closed database file in place of another, staged
// beside it so there is never half a file.
func replaceDatabase(source string, destination string) error {
	hidden := filepath.Join(filepath.Dir(destination), atomicfile.StagingName())
	if err := copyFile(source, hidden); err != nil {
		_ = os.Remove(hidden)
		return fmt.Errorf("staging the dossier database: %w", err)
	}
	// A log of the replaced file must not be applied to the new one.
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		_ = os.Remove(destination + suffix)
	}
	if err := os.Rename(hidden, destination); err != nil {
		_ = os.Remove(hidden)
		return fmt.Errorf("replacing the dossier database: %w", err)
	}
	return nil
}

// newestBackup returns the latest backup of a catalog that verifies.
func newestBackup(files applicationpaths.WorkspacePaths) string {
	entries, err := os.ReadDir(files.BackupsDirectory())
	if err != nil {
		return ""
	}
	newest, newestAt := "", time.Time{}
	for _, entry := range entries {
		information, err := entry.Info()
		path := filepath.Join(files.BackupsDirectory(), entry.Name())
		if err == nil && strings.HasSuffix(entry.Name(), ".db") && information.ModTime().After(newestAt) && database.Verify(path) == nil {
			newest, newestAt = path, information.ModTime()
		}
	}
	return newest
}

// RequestPublish schedules a snapshot after catalog or file changes. A
// catalog mutation publishes soon; file-only changes are coalesced.
//
//wails:ignore
func (service *Service) RequestPublish(catalogMutation bool) {
	current := service.holder.Peek()
	if current == nil || !current.Writable() {
		return
	}
	_ = preferences.SetBool(service.device.For(current.WorkspaceID), dirtyKey, true)
	if state := service.Publication(); state.State == PublicationCurrent {
		state.State, state.Message = PublicationPending, ""
		service.setPublication(state)
	}
	delay := filePublishDelay
	if catalogMutation {
		delay = catalogPublishDelay
	}
	service.publicationMutex.Lock()
	defer service.publicationMutex.Unlock()
	if service.publishTimer != nil {
		service.publishTimer.Stop()
	}
	sequence := current.Sequence
	service.publishTimer = time.AfterFunc(delay, func() {
		service.switching.Lock()
		defer service.switching.Unlock()
		active := service.holder.Peek()
		if active == nil || active.Sequence != sequence {
			return
		}
		if _, err := service.publish(active, false); err != nil {
			slog.Warn("publishing the dossier database", "kind", failures.KindOf(err))
		}
	})
}

func (service *Service) cancelScheduledPublish() {
	service.publicationMutex.Lock()
	defer service.publicationMutex.Unlock()
	if service.publishTimer != nil {
		service.publishTimer.Stop()
		service.publishTimer = nil
	}
}

// PublishSnapshot backs up the catalog now.
func (service *Service) PublishSnapshot() (Publication, error) {
	service.switching.Lock()
	defer service.switching.Unlock()
	current, err := service.holder.Writable("")
	if err != nil {
		return service.Publication(), err
	}
	return service.publish(current, true)
}

// publish advances the generation of the catalog and keeps a backup of it.
func (service *Service) publish(current *session.Session, backUpNow bool) (Publication, error) {
	var generation int
	now := time.Now()
	if err := current.Catalog.QueryRow(`UPDATE workspace SET generation = generation + 1, published_at = ? RETURNING generation`,
		database.FormatTime(now)).Scan(&generation); err != nil {
		return service.pending(pendingMessage), fmt.Errorf("advancing the catalog generation: %w", err)
	}
	if err := service.keepBackup(current, generation, now, backUpNow); err != nil {
		return service.pending(pendingMessage), err
	}
	_ = preferences.SetBool(service.device.For(current.WorkspaceID), dirtyKey, false)
	size := int64(0)
	if information, err := os.Stat(current.Files.CatalogFile()); err == nil {
		size = information.Size()
	}
	published := Publication{State: PublicationCurrent, Generation: generation, PublishedAt: now, SizeBytes: size}
	service.setPublication(published)
	return published, nil
}

func (service *Service) pending(message string) Publication {
	state := service.Publication()
	state.State, state.Message = PublicationPending, message
	service.setPublication(state)
	return state
}

// keepBackup stores a verified copy of the catalog, unless the newest one is
// recent enough, and prunes to the rolling count.
func (service *Service) keepBackup(current *session.Session, generation int, now time.Time, backUpNow bool) error {
	directory := current.Files.BackupsDirectory()
	entries, err := os.ReadDir(directory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var rolling []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), backupPrefix) {
			rolling = append(rolling, entry.Name())
		}
	}
	sort.Strings(rolling)
	if len(rolling) > 0 && !backUpNow {
		information, err := os.Stat(filepath.Join(directory, rolling[len(rolling)-1]))
		if err == nil && now.Sub(information.ModTime()) < service.backupEvery {
			return nil
		}
	}
	name := fmt.Sprintf("%s%08d.db", backupPrefix, generation)
	if err := privateSnapshot(current.Catalog, filepath.Join(directory, name)); err != nil {
		return err
	}
	rolling = append(rolling, name)
	for len(rolling) > rollingBackups {
		_ = os.Remove(filepath.Join(directory, rolling[0]))
		rolling = rolling[1:]
	}
	return nil
}

// privateSnapshot writes a verified copy of a catalog that only its owner
// can read: it names people and projects.
func privateSnapshot(source *sql.DB, destination string) error {
	if _, err := database.Snapshot(context.Background(), source, destination); err != nil {
		return err
	}
	return os.Chmod(destination, 0o600)
}

// ListBackups lists the local catalog backups of the open dossier, newest
// first.
func (service *Service) ListBackups() ([]Backup, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(current.Files.BackupsDirectory())
	if err != nil {
		return []Backup{}, nil
	}
	backups := []Backup{}
	for _, entry := range entries {
		information, err := entry.Info()
		if err != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		backups = append(backups, Backup{Name: entry.Name(), CreatedAt: information.ModTime(), SizeBytes: information.Size()})
	}
	sort.Slice(backups, func(first, second int) bool { return backups[first].CreatedAt.After(backups[second].CreatedAt) })
	return backups, nil
}

// RestoreBackup replaces the catalog with a verified local backup.
// The current catalog is kept as a backup first.
func (service *Service) RestoreBackup(mutation domain.Mutation, name string) (State, error) {
	service.switching.Lock()
	defer service.switching.Unlock()
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return State{}, err
	}
	if filepath.Base(name) != name || !strings.HasSuffix(name, ".db") {
		return State{}, failures.New(failures.KindInvalidInput, "This is not a backup of this dossier.")
	}
	source := filepath.Join(current.Files.BackupsDirectory(), name)
	// The restore is verified in a staging database before it is used.
	staging := current.Files.StagingFile(snapshotStagingName)
	defer os.Remove(staging)
	if err := copyFile(source, staging); err != nil {
		return State{}, failures.Wrap(failures.KindNotFound, "This backup is no longer available.", err)
	}
	if err := database.Verify(staging); err != nil {
		return State{}, failures.Wrap(failures.KindUnavailable, "This backup did not pass its integrity check.", err)
	}
	restored, err := readIdentityFrom(staging)
	if err != nil || restored.WorkspaceID != current.WorkspaceID {
		return State{}, failures.New(failures.KindConflict, "This backup belongs to another dossier.")
	}
	kept := filepath.Join(current.Files.BackupsDirectory(), "before-restore-"+time.Now().UTC().Format("20060102-150405")+".db")
	return service.swapCatalog(current, staging, kept)
}

// swapCatalog keeps a backup of the open catalog, puts the verified database
// in its place and reopens the dossier. The content index is rebuilt, because
// its file identifiers belong to the catalog that was replaced.
func (service *Service) swapCatalog(current *session.Session, verified string, kept string) (State, error) {
	root, name, workspaceID, files := current.Root, current.DatabaseName, current.WorkspaceID, current.Files
	// Generations only grow, so a backup made earlier is never mistaken for
	// the catalog put in place or overwritten by it.
	generation := service.Publication().Generation
	var workingGeneration int
	if err := current.Catalog.QueryRow(`SELECT generation FROM workspace`).Scan(&workingGeneration); err == nil {
		generation = max(generation, workingGeneration)
	}
	if err := privateSnapshot(current.Catalog, kept); err != nil {
		return State{}, fmt.Errorf("keeping the current catalog: %w", err)
	}
	if err := database.ClearIndex(current.Index); err != nil {
		return State{}, err
	}
	if service.hooks.Closing != nil {
		service.hooks.Closing(current)
	}
	service.cancelScheduledPublish()
	service.holder.Swap(nil)
	current.Close()
	if err := replaceDatabase(verified, files.CatalogFile()); err != nil {
		return State{}, err
	}
	next, err := service.newSession(root, workspaceID, files, name, session.ModeReadWrite, "")
	if err != nil {
		return State{}, err
	}
	if _, err := next.Catalog.Exec(`UPDATE workspace SET writer_id = ?, generation = MAX(generation, ?)`, service.deviceID(), generation); err != nil {
		next.Close()
		return State{}, err
	}
	_ = preferences.SetBool(service.device.For(workspaceID), dirtyKey, true)
	service.setPublication(Publication{State: PublicationPending, Message: pendingMessage})
	service.holder.Swap(next)
	service.publisher.Publish(domain.EventWorkspaceChanged, domain.WorkspaceChangedEvent{
		WorkspaceID: next.WorkspaceID, Sequence: next.Sequence, Open: true})
	if service.hooks.Opened != nil {
		service.hooks.Opened(next, nil)
	}
	if _, err := service.publish(next, false); err != nil {
		slog.Warn("publishing the restored catalog", "kind", failures.KindOf(err))
	}
	return service.State(), nil
}
