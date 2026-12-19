package workspace

import (
	"context"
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

// States of the dossier database in the folder.
const (
	// PublicationNone: no dossier is open, or it is read-only.
	PublicationNone = "none"
	// PublicationCurrent: the folder holds the latest catalog.
	PublicationCurrent = "current"
	// PublicationPending: changes are saved locally and will be published.
	PublicationPending = "pending"
	// PublicationPaused: a conflict must be resolved before publishing.
	PublicationPaused = "paused"
)

const (
	pendingMessage = "Changes saved locally. Dossier database update pending."
	// rollingBackups is how many successful local backups are kept.
	rollingBackups       = 7
	preMigrationBackup   = "pre-migration.db"
	backupPrefix         = "generation-"
	snapshotStagingName  = "snapshot-staging.db"
	conflictedCopyMarker = "conflicted copy"
	// catalogPublishDelay coalesces a burst of catalog mutations.
	catalogPublishDelay = 2 * time.Second
	// filePublishDelay coalesces file-only changes over a short idle time.
	filePublishDelay = 45 * time.Second
)

// Publication describes the dossier database in the folder.
type Publication struct {
	State   string `json:"state"`
	Message string `json:"message"`
	// Generation is the last generation known to be in the folder.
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

// Publication returns the state of the dossier database in the folder.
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

// reconcileWorkingCopy compares the snapshot in the folder with what this
// device last published. It restores a newer valid generation when the
// working copy is clean and returns a message when publication must pause:
// divergent edits, a conflicted copy, an incomplete download.
func (service *Service) reconcileWorkingCopy(root string, preview Preview, files applicationpaths.WorkspacePaths) (string, error) {
	device := service.device.For(preview.Database.WorkspaceID)
	rootFile := filepath.Join(root, preview.Database.Name)
	staging := files.StagingFile(snapshotStagingName)
	defer os.Remove(staging)
	if err := copyFile(rootFile, staging); err != nil {
		return "", failures.Wrap(failures.KindUnavailable, "The dossier database in this folder cannot be read right now.", err)
	}
	if err := database.Verify(staging); err != nil {
		if _, missing := os.Stat(files.CatalogFile()); missing != nil {
			return "", failures.Wrap(failures.KindUnavailable, "The dossier database in this folder is damaged or still downloading.", err)
		}
		return "The dossier database in this folder is damaged or still downloading. Your local copy is in use.", nil
	}
	rootDigest, err := database.FileDigest(staging)
	if err != nil {
		return "", err
	}
	baseDigest := preferences.Text(device, baseDigestKey, "")
	dirty := preferences.Bool(device, dirtyKey, false)
	_, workingError := os.Stat(files.CatalogFile())
	hasWorking := workingError == nil

	paused := ""
	if preview.Database.Conflicted {
		paused = "Dropbox made a conflicted copy of the dossier database. Compare the two before changes are published."
	}
	switch {
	case !hasWorking:
		// First time on this device: start from the verified snapshot.
		if err := service.restoreInto(staging, files, false); err != nil {
			return "", err
		}
		service.recordBase(device, rootDigest, preview.Database.Generation)
	case rootDigest == baseDigest:
		// Nothing changed in the folder since this device published.
	case !dirty:
		// A newer valid generation and a clean working copy: take it.
		if err := service.restoreInto(staging, files, true); err != nil {
			return "", err
		}
		service.recordBase(device, rootDigest, preview.Database.Generation)
	default:
		paused = "The dossier database changed in the folder while this Mac had unpublished changes. Choose which one to keep."
	}
	return paused, nil
}

func (service *Service) recordBase(device *preferences.DeviceStore, digest string, generation int) {
	_ = device.Set(baseDigestKey, digest)
	_ = preferences.SetInt(device, baseGenerationK, generation)
	_ = preferences.SetBool(device, dirtyKey, false)
}

// restoreInto replaces the working catalog with a verified snapshot. The
// derived search cache belongs to the previous generation and is dropped.
func (service *Service) restoreInto(snapshot string, files applicationpaths.WorkspacePaths, keepBackup bool) error {
	if keepBackup {
		if _, err := os.Stat(files.CatalogFile()); err == nil {
			_ = copyFile(files.CatalogFile(), filepath.Join(files.BackupsDirectory(), "before-restore.db"))
		}
	}
	header, err := database.ProbeHeader(snapshot)
	if err == nil && int(header.UserVersion) < database.SchemaVersion(database.SchemaCatalog) {
		// The last snapshot before a migration is kept on its own.
		_ = copyFile(snapshot, filepath.Join(files.BackupsDirectory(), preMigrationBackup))
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(files.CatalogFile() + suffix)
		_ = os.Remove(files.LocalFile() + suffix)
	}
	if err := copyFile(snapshot, files.CatalogFile()); err != nil {
		return fmt.Errorf("restoring the dossier catalog: %w", err)
	}
	return nil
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

// PublishSnapshot publishes the catalog into the dossier folder now.
func (service *Service) PublishSnapshot() (Publication, error) {
	service.switching.Lock()
	defer service.switching.Unlock()
	current, err := service.holder.Writable("")
	if err != nil {
		return service.Publication(), err
	}
	return service.publish(current, false)
}

// publish writes a closed, verified snapshot of the working catalog and
// replaces the database in the dossier folder with it. It refuses when
// the folder copy is no longer the one this device last published: another
// writer changed it, and nothing is merged or overwritten automatically.
func (service *Service) publish(current *session.Session, first bool) (Publication, error) {
	device := service.device.For(current.WorkspaceID)
	rootFile := filepath.Join(current.Root, current.DatabaseName)
	if state := service.Publication(); state.State == PublicationPaused {
		return state, failures.New(failures.KindPublicationPaused, state.Message)
	}
	if err := current.Online(); err != nil {
		return service.pending(pendingMessage), err
	}
	if !first {
		if reason := service.conflict(current, device, rootFile); reason != "" {
			paused := service.Publication()
			paused.State, paused.Message = PublicationPaused, reason
			service.setPublication(paused)
			return paused, failures.New(failures.KindPublicationPaused, reason)
		}
	}

	var generation int
	now := time.Now()
	if err := current.Catalog.QueryRow(`UPDATE workspace SET generation = generation + 1, published_at = ? RETURNING generation`,
		database.FormatTime(now)).Scan(&generation); err != nil {
		return service.pending(pendingMessage), fmt.Errorf("advancing the catalog generation: %w", err)
	}
	staging := current.Files.StagingFile(snapshotStagingName)
	digest, err := database.Snapshot(context.Background(), current.Catalog, staging)
	if err != nil {
		return service.pending(pendingMessage), err
	}
	defer os.Remove(staging)

	// Staged beside its destination on the dossier volume, then renamed:
	// the folder never holds a half-written database.
	hidden := filepath.Join(current.Root, atomicfile.StagingName())
	if err := copyFile(staging, hidden); err != nil {
		_ = os.Remove(hidden)
		return service.pending(pendingMessage), failures.Wrap(failures.KindUnavailable, pendingMessage, err)
	}
	if !first {
		// The base is checked again right before publication.
		if reason := service.conflict(current, device, rootFile); reason != "" {
			_ = os.Remove(hidden)
			paused := service.Publication()
			paused.State, paused.Message = PublicationPaused, reason
			service.setPublication(paused)
			return paused, failures.New(failures.KindPublicationPaused, reason)
		}
	}
	if err := os.Rename(hidden, rootFile); err != nil {
		_ = os.Remove(hidden)
		return service.pending(pendingMessage), failures.Wrap(failures.KindUnavailable, pendingMessage, err)
	}
	service.recordBase(device, digest, generation)
	size := int64(0)
	if information, err := os.Stat(staging); err == nil {
		size = information.Size()
	}
	service.keepBackup(current.Files, staging, generation)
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

// conflict returns why publication must pause, or an empty string.
func (service *Service) conflict(current *session.Session, device *preferences.DeviceStore, rootFile string) string {
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return ""
	}
	stem := strings.TrimSuffix(strings.ToLower(current.DatabaseName), ".db")
	for _, entry := range entries {
		lowered := strings.ToLower(entry.Name())
		if strings.HasPrefix(lowered, stem+" (") && strings.Contains(lowered, conflictedCopyMarker) {
			return "Dropbox made a conflicted copy of the dossier database. Compare the two before changes are published."
		}
	}
	base := preferences.Text(device, baseDigestKey, "")
	information, err := os.Lstat(rootFile)
	if errors.Is(err, fs.ErrNotExist) {
		if base == "" {
			return ""
		}
		return "The dossier database is missing from the folder. Restore it or publish this Mac's copy."
	}
	if err != nil {
		return ""
	}
	if atomicfile.Dataless(information) {
		return "The dossier database in the folder is still downloading."
	}
	digest, err := database.FileDigest(rootFile)
	if err != nil || base == "" || digest == base {
		return ""
	}
	return "Another device changed the dossier database in the folder. Choose which one to keep."
}

// keepBackup stores the published snapshot and prunes to the rolling count.
func (service *Service) keepBackup(files applicationpaths.WorkspacePaths, snapshot string, generation int) {
	name := fmt.Sprintf("%s%08d.db", backupPrefix, generation)
	if err := copyFile(snapshot, filepath.Join(files.BackupsDirectory(), name)); err != nil {
		return
	}
	entries, err := os.ReadDir(files.BackupsDirectory())
	if err != nil {
		return
	}
	var rolling []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), backupPrefix) {
			rolling = append(rolling, entry.Name())
		}
	}
	sort.Strings(rolling)
	for len(rolling) > rollingBackups {
		_ = os.Remove(filepath.Join(files.BackupsDirectory(), rolling[0]))
		rolling = rolling[1:]
	}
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

// ResolvePublication ends a paused publication with an explicit choice.
// "keepLocal" publishes this Mac's catalog; "useFolder" takes the one in
// the folder. Either way the other version is kept as a local backup, so
// both stay recoverable and nothing is merged automatically.
func (service *Service) ResolvePublication(mutation domain.Mutation, choice string) (State, error) {
	service.switching.Lock()
	defer service.switching.Unlock()
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return State{}, err
	}
	device := service.device.For(current.WorkspaceID)
	rootFile := filepath.Join(current.Root, current.DatabaseName)
	kept := filepath.Join(current.Files.BackupsDirectory(), "folder-version-"+time.Now().UTC().Format("20060102-150405")+".db")
	switch choice {
	case "keepLocal":
		if _, err := os.Stat(rootFile); err == nil {
			if err := copyFile(rootFile, kept); err != nil {
				return State{}, failures.Wrap(failures.KindUnavailable, "The folder version could not be backed up first.", err)
			}
		}
		shelveConflictedCopies(current)
		service.setPublication(Publication{State: PublicationPending, Message: pendingMessage})
		if _, err := service.publish(current, true); err != nil {
			return service.State(), err
		}
		return service.State(), nil
	case "useFolder":
		shelveConflictedCopies(current)
		staging := current.Files.StagingFile(snapshotStagingName)
		defer os.Remove(staging)
		if err := copyFile(rootFile, staging); err != nil {
			return State{}, failures.Wrap(failures.KindUnavailable, "The dossier database in the folder cannot be read.", err)
		}
		if err := database.Verify(staging); err != nil {
			return State{}, failures.Wrap(failures.KindUnavailable, "The dossier database in the folder is damaged or still downloading.", err)
		}
		return service.swapCatalog(current, device, staging, "local-version-")
	default:
		return State{}, failures.New(failures.KindInvalidInput, "Choose which version to keep.")
	}
}

// RestoreBackup replaces the working catalog with a verified local backup.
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
	return service.swapCatalog(current, service.device.For(current.WorkspaceID), staging, "before-restore-")
}

// swapCatalog replaces the working catalog of the open dossier with a
// verified database file and reopens the dossier on it.
func (service *Service) swapCatalog(current *session.Session, device *preferences.DeviceStore, verified string, keepPrefix string) (State, error) {
	root, name, workspaceID, files := current.Root, current.DatabaseName, current.WorkspaceID, current.Files
	// Generations only grow: the catalog put in place continues from the
	// highest one this device knows, so a snapshot or backup published
	// earlier is never mistaken for it or overwritten by it.
	generation := service.Publication().Generation
	var workingGeneration int
	if err := current.Catalog.QueryRow(`SELECT generation FROM workspace`).Scan(&workingGeneration); err == nil {
		generation = max(generation, workingGeneration)
	}
	kept := filepath.Join(files.BackupsDirectory(), keepPrefix+time.Now().UTC().Format("20060102-150405")+".db")
	if _, err := database.Snapshot(context.Background(), current.Catalog, kept); err != nil {
		return State{}, fmt.Errorf("keeping the current catalog: %w", err)
	}
	if service.hooks.Closing != nil {
		service.hooks.Closing(current)
	}
	service.cancelScheduledPublish()
	service.holder.Swap(nil)
	current.Close()
	if err := service.restoreInto(verified, files, false); err != nil {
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
	_ = preferences.SetBool(device, dirtyKey, true)
	service.setPublication(Publication{State: PublicationPending, Message: pendingMessage})
	service.holder.Swap(next)
	service.publisher.Publish(domain.EventWorkspaceChanged, domain.WorkspaceChangedEvent{
		WorkspaceID: next.WorkspaceID, Sequence: next.Sequence, Open: true})
	if service.hooks.Opened != nil {
		service.hooks.Opened(next, nil)
	}
	if _, err := service.publish(next, true); err != nil {
		slog.Warn("publishing the restored catalog", "kind", failures.KindOf(err))
	}
	return service.State(), nil
}
