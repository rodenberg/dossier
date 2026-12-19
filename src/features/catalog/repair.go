package catalog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

const groupingFolderPrefix = "#"

// Duplicate is a folder whose sidecar carries the identifier of a project
// enrolled somewhere else: a copied project. It needs an explicit choice.
type Duplicate struct {
	FolderPath   string `json:"folderPath"`
	ProjectID    string `json:"projectId"`
	ProjectName  string `json:"projectName"`
	OriginalPath string `json:"originalPath"`
}

// duplicates are found during reconciliation and kept in memory per
// dossier.
var (
	duplicatesMutex sync.Mutex
	duplicatesFound = map[string][]Duplicate{}
)

// Duplicates lists the copied projects waiting for Relink or Assign new ID.
func (service *Service) Duplicates() []Duplicate {
	current := service.holder.Peek()
	if current == nil {
		return []Duplicate{}
	}
	duplicatesMutex.Lock()
	defer duplicatesMutex.Unlock()
	return append([]Duplicate{}, duplicatesFound[current.WorkspaceID]...)
}

// projectLocations lists the folders where a project root may live: the
// direct children of the projects folder and of its grouping folders.
func projectLocations(current *session.Session) []string {
	projectsPath := current.Paths().Projects
	if projectsPath == "" {
		return nil
	}
	rules := current.Rules()
	var locations []string
	list := func(folder string) []string {
		absolute, err := current.Absolute(folder)
		if err != nil {
			return nil
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			return nil
		}
		var children []string
		for _, entry := range entries {
			information, err := entry.Info()
			if err != nil || !information.IsDir() || !visibility.AllowedEntry(entry.Name(), information.Mode()) {
				continue
			}
			child := pathkeys.Join(folder, entry.Name())
			if rules.Eligible(child, true) {
				children = append(children, child)
			}
		}
		sort.Slice(children, func(first, second int) bool {
			return pathkeys.Compare(pathkeys.Base(children[first]), pathkeys.Base(children[second])) < 0
		})
		return children
	}
	for _, child := range list(projectsPath) {
		if strings.HasPrefix(pathkeys.Base(child), groupingFolderPrefix) {
			locations = append(locations, list(child)...)
			continue
		}
		locations = append(locations, child)
	}
	return locations
}

// RecognizedLocation reports whether a folder path is a place a project
// root may sit: a direct child of the projects folder or of one of its
// grouping folders.
//
//wails:ignore
func RecognizedLocation(current *session.Session, folderPath string) bool {
	projectsKey := current.Key(current.Paths().Projects)
	if projectsKey == "" {
		return false
	}
	parent := pathkeys.Parent(pathkeys.Normalize(folderPath))
	if current.Key(parent) == projectsKey {
		return true
	}
	return current.Key(pathkeys.Parent(parent)) == projectsKey && strings.HasPrefix(pathkeys.Base(parent), groupingFolderPrefix)
}

// Reconcile brings the catalog and the sidecars in line with the folder
// after a scan or a change on disk: it discovers managed project folders,
// relinks a renamed one, flags a copied one, marks a missing one detached,
// takes in an external edit of a project file and gives every new
// subfolder its copy. It writes to the folder only on a writable dossier.
// With full set every project is verified; otherwise only the projects
// that contain one of the changed folders.
//
//wails:ignore
func (service *Service) Reconcile(current *session.Session, changedFolders []string, full bool) {
	changedProjects := service.discover(current)
	if !current.Writable() {
		if changedProjects {
			service.publisher.Publish(domain.EventCatalogChanged, domain.CatalogChangedEvent{Kind: "projects"})
		}
		return
	}
	projects, err := loadProjects(current.Catalog, "")
	if err != nil {
		slog.Warn("loading the projects to reconcile", "error", err.Error())
		return
	}
	for _, project := range projects {
		if project.Detached || project.RootPath == "" {
			continue
		}
		if !full && !touches(current, project.RootPath, changedFolders) {
			continue
		}
		summary, err := service.rewriteProject(current, project.ID)
		if err != nil {
			service.noteFailure(current, project.ID, err)
			continue
		}
		if summary.Created+summary.Rewritten > 0 {
			changedProjects = true
		}
	}
	if changedProjects {
		service.changed("projects")
	}
}

func touches(current *session.Session, rootPath string, changedFolders []string) bool {
	rootKey := current.Key(rootPath)
	for _, folder := range changedFolders {
		key := current.Key(folder)
		if pathkeys.Within(key, rootKey) || pathkeys.Within(rootKey, key) {
			return true
		}
	}
	return false
}

// discover reads the sidecars of the project locations and reconciles the
// project records with them. It reports whether a record changed.
func (service *Service) discover(current *session.Session) bool {
	changed := false
	var found []Duplicate
	seen := map[string]bool{}
	for _, location := range projectLocations(current) {
		absolute, _ := current.Absolute(pathkeys.Join(location, visibility.SidecarName))
		content, err := readSidecar(absolute)
		if err != nil {
			continue
		}
		properties, _, err := sidecar.Parse(content)
		if err != nil {
			// Unmanaged or malformed: left intact, adopted only on request.
			continue
		}
		known, err := loadProject(current.Catalog, properties.ProjectID)
		sameFolder := err == nil && current.Key(known.RootPath) == current.Key(location)
		switch {
		case err != nil:
			// A managed project the catalog does not know yet.
			if service.enrollFromDisk(current, location, properties, content) {
				changed = true
			}
		case sameFolder && !known.Detached:
			if atomicfile.SHA256(content) != sourceHash(current, known.ID) {
				// An external edit of the project file: same validation,
				// then the same fan-out.
				if service.enrollFromDisk(current, location, properties, content) {
					changed = true
				}
			}
		case seen[known.ID] || !sameFolder && rootPresent(current, known):
			found = append(found, Duplicate{FolderPath: location, ProjectID: known.ID, ProjectName: known.DisplayName, OriginalPath: known.RootPath})
			continue
		case atomicfile.SHA256(content) == sourceHash(current, known.ID):
			// The known folder is gone, or was and came back, and this one
			// carries its identifier with the file the app last verified:
			// the project folder was renamed or moved. It stays linked, and
			// properties saved while it was missing are kept to be written.
			if service.attach(current, location, known.ID, atomicfile.SHA256(content)) {
				changed = true
			}
		default:
			// Found again with a file edited meanwhile: the edit is taken in.
			if service.enrollFromDisk(current, location, properties, content) {
				changed = true
			}
		}
		seen[properties.ProjectID] = true
	}
	// A project whose folder is missing is detached, never retired here.
	projects, err := loadProjects(current.Catalog, "")
	if err == nil {
		for _, project := range projects {
			if !project.Detached && !rootPresent(current, project) {
				if _, err := current.Catalog.Exec(`UPDATE projects SET state = 'detached' WHERE id = ?`, project.ID); err == nil {
					changed = true
				}
			}
		}
	}
	duplicatesMutex.Lock()
	previous := len(duplicatesFound[current.WorkspaceID])
	duplicatesFound[current.WorkspaceID] = found
	duplicatesMutex.Unlock()
	return changed || previous != len(found)
}

func rootPresent(current *session.Session, project domain.Project) bool {
	if project.RootPath == "" {
		return false
	}
	_, information, err := current.Locate(project.RootPath)
	return err == nil && information != nil && information.IsDir()
}

func (service *Service) enrollFromDisk(current *session.Session, location string, properties sidecar.Properties, content []byte) bool {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return false
	}
	defer transaction.Rollback()
	// The snapshot of the previous root is kept for the fan-out, so stale
	// children are told apart from edited ones.
	var previous string
	_ = transaction.QueryRow(`SELECT snapshot FROM projects WHERE id = ?`, properties.ProjectID).Scan(&previous)
	if err := applyToCatalog(transaction, current, location, properties, content); err != nil {
		slog.Warn("enrolling a project from its file", "error", err.Error())
		return false
	}
	if previous != "" {
		if _, err := transaction.Exec(`UPDATE projects SET snapshot = ? WHERE id = ?`, previous, properties.ProjectID); err != nil {
			return false
		}
	}
	return transaction.Commit() == nil
}

// attach links a project to the folder it was found in again, leaving its
// catalog record as it is: the next propagation writes it to the folder.
func (service *Service) attach(current *session.Session, location string, projectID string, sidecarHash string) bool {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return false
	}
	defer transaction.Rollback()
	folderID, err := catalogrows.EnsureFolder(transaction, location, current.CaseSensitive)
	if err != nil {
		return false
	}
	// Another project may still hold this folder.
	if _, err := transaction.Exec(`UPDATE projects SET root_folder_id = NULL, state = 'detached' WHERE root_folder_id = ? AND id <> ?`,
		folderID, projectID); err != nil {
		return false
	}
	if _, err := transaction.Exec(`UPDATE projects SET root_folder_id = ?, state = 'enrolled' WHERE id = ?`, folderID, projectID); err != nil {
		return false
	}
	if _, err := transaction.Exec(`INSERT INTO folder_context (folder_id, project_id, sidecar_hash, applied_revision, state)
		VALUES (?, ?, ?, 0, 'pending') ON CONFLICT (folder_id) DO UPDATE SET project_id = excluded.project_id,
		sidecar_hash = excluded.sidecar_hash, state = 'pending'`, folderID, projectID, sidecarHash); err != nil {
		return false
	}
	return transaction.Commit() == nil
}

// ResolveDuplicate settles a copied project. "relink" makes the folder the
// project, leaving the other copy unlinked; "assignNew" gives the folder a
// new identifier and enrolls it as a project of its own.
func (service *Service) ResolveDuplicate(mutation domain.Mutation, folderPath string, choice string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	folderPath = pathkeys.Normalize(folderPath)
	if !RecognizedLocation(current, folderPath) {
		return failures.New(failures.KindTargetProtected, "A project folder must sit in the projects folder.")
	}
	absolute, _ := current.Absolute(pathkeys.Join(folderPath, visibility.SidecarName))
	content, err := readSidecar(absolute)
	if err != nil {
		return failures.Wrap(failures.KindUnavailable, "The _.md file of this folder cannot be read.", err)
	}
	properties, _, err := sidecar.Parse(content)
	if err != nil {
		return failures.Wrap(failures.KindConflict, "The _.md file of this folder is not valid.", err)
	}
	switch choice {
	case "relink":
		if !service.enrollFromDisk(current, folderPath, properties, content) {
			return failures.New(failures.KindConflict, "The project could not be relinked.")
		}
	case "assignNew":
		properties.ProjectID = domain.NewIdentifier()
		if properties.Project == "" {
			properties.Project = pathkeys.Base(folderPath)
		}
		rewritten, err := sidecar.Apply(content, properties)
		if err != nil {
			return failures.Wrap(failures.KindConflict, "The _.md file of this folder cannot be rewritten safely.", err)
		}
		if err := atomicfile.Replace(absolute, rewritten, atomicfile.SHA256(content)); err != nil {
			return failures.Wrap(failures.KindSourceChanged, "The file changed on disk. Nothing was overwritten.", err)
		}
		if !service.enrollFromDisk(current, folderPath, properties, rewritten) {
			return failures.New(failures.KindConflict, "The new project could not be enrolled.")
		}
		// The copied branch still names the original project everywhere.
		if err := service.forceInherit(current, folderPath, properties.ProjectID); err != nil {
			return err
		}
	default:
		return failures.New(failures.KindInvalidInput, "Choose Relink or Assign new ID.")
	}
	service.discover(current)
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(folderPath)}})
	service.changed("projects")
	return nil
}

// Recover finishes or reports what a crash interrupted, before background
// work resumes: a project created on disk but not in the catalog is
// enrolled under the same identifier, a leftover staging folder is removed,
// and an interrupted propagation is run again.
//
//wails:ignore
func (service *Service) Recover(current *session.Session) {
	if !current.Writable() {
		return
	}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	_ = operations.Expire(time.Now())
	unfinished, err := operations.Unfinished()
	if err != nil {
		return
	}
	for _, operation := range unfinished {
		switch operation.Kind {
		case operationCreateProject:
			service.recoverCreation(current, operations, operation)
		case operationPropagate:
			var payload struct {
				ProjectID string `json:"projectId"`
			}
			_ = json.Unmarshal(operation.Payload, &payload)
			state := journal.StateFailed
			if summary, err := service.rewriteProject(current, payload.ProjectID); err == nil && summary.Complete {
				state = journal.StateComplete
			}
			_ = operations.SetState(operation.ID, state)
		}
	}
	service.collectAssets(current)
}

func (service *Service) recoverCreation(current *session.Session, operations *journal.Journal, operation journal.Operation) {
	var payload createPayload
	if err := json.Unmarshal(operation.Payload, &payload); err != nil {
		_ = operations.SetState(operation.ID, journal.StateFailed)
		return
	}
	absolute, _ := current.Absolute(pathkeys.Join(payload.Path, visibility.SidecarName))
	content, err := readSidecar(absolute)
	if err == nil {
		properties, _, parseError := sidecar.Parse(content)
		if parseError == nil && properties.ProjectID == payload.ProjectID && service.enrollFromDisk(current, payload.Path, properties, content) {
			_ = operations.SetState(operation.ID, journal.StateComplete)
			service.publisher.Publish(domain.EventCatalogChanged, domain.CatalogChangedEvent{Kind: "projects"})
			return
		}
		// A different folder took the name: reported, never deleted.
		_ = operations.SetState(operation.ID, journal.StateFailed)
		return
	}
	if errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(payload.Staging, atomicfile.StagingPrefix) {
		// Never published: the staging folder holds only the two files the
		// app wrote.
		if directory, locateError := current.Absolute(current.Paths().Projects); locateError == nil {
			_ = os.RemoveAll(filepath.Join(directory, payload.Staging))
		}
	}
	_ = operations.SetState(operation.ID, journal.StateFailed)
}
