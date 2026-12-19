package catalog

import (
	"errors"
	"io/fs"
	"os"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// MoveImpact previews the membership change of moving a path into a
// folder. Files carry no sidecar: only folders change.
//
//wails:ignore
func (service *Service) MoveImpact(current *session.Session, sourcePath string, isDirectory bool, destinationFolder string, newName string) (domain.MoveImpact, error) {
	impact := domain.MoveImpact{}
	source, err := service.ContextFor(current, sourcePath, isDirectory)
	if err != nil {
		return impact, err
	}
	target, err := service.ContextFor(current, destinationFolder, true)
	if err != nil {
		return impact, err
	}
	if source != nil {
		impact.SourceProject = &source.Project
	}
	if target != nil {
		impact.TargetProject = &target.Project
	}
	if !isDirectory {
		return impact, nil
	}
	newPath := pathkeys.Join(destinationFolder, newName)
	isRoot := source != nil && current.Key(source.Project.RootPath) == current.Key(sourcePath)
	contained, err := projectIDsWhere(current.Catalog,
		`root_folder_id IN (SELECT id FROM folders WHERE path_key LIKE ? ESCAPE '\')`, catalogrows.EscapeLike(current.Key(sourcePath))+"/%")
	if err != nil {
		return impact, err
	}
	switch {
	case isRoot:
		impact.MovesProject = true
		impact.TargetProject = impact.SourceProject
		if target != nil {
			impact.Blocked = "A project cannot be moved inside another project."
		} else if !RecognizedLocation(current, newPath) {
			impact.Blocked = "A project folder must stay in the projects folder or one of its groups."
		}
		return impact, nil
	case len(contained) > 0:
		if target != nil {
			impact.Blocked = "This folder contains projects, and projects cannot be nested."
		} else if current.Key(destinationFolder) != current.Key(current.Paths().Projects) {
			impact.Blocked = "This folder contains projects, so it must stay in the projects folder."
		}
		return impact, nil
	}
	folders, _ := projectFolders(current, sourcePath)
	sameProject := source != nil && target != nil && source.Project.ID == target.Project.ID
	switch {
	case sameProject:
	case target != nil:
		impact.ReplacesInherited, impact.Folders = true, len(folders)
	case source != nil:
		impact.RemovesInherited, impact.Folders = true, len(folders)
	}
	return impact, nil
}

// AfterMove applies the membership change of a folder that was moved to
// newPath: into a project, the branch takes its properties; out of every
// project, the app-managed fields are removed and local content preserved.
// A project root keeps its identifier.
//
//wails:ignore
func (service *Service) AfterMove(current *session.Session, newPath string) error {
	newPath = pathkeys.Normalize(newPath)
	folderID, found, err := catalogrows.FolderID(current.Catalog, newPath, current.CaseSensitive)
	if err != nil {
		return err
	}
	if found {
		var rootOf string
		if err := current.Catalog.QueryRow(`SELECT id FROM projects WHERE root_folder_id = ?`, folderID).Scan(&rootOf); err == nil {
			// A moved project root: nothing inherited changes.
			return nil
		}
	}
	target, err := service.ContextFor(current, pathkeys.Parent(newPath), true)
	if err != nil {
		return err
	}
	if target != nil {
		if err := service.forceInherit(current, newPath, target.Project.ID); err != nil {
			return err
		}
		service.changed("projects")
		return nil
	}
	return service.removeInherited(current, newPath)
}

// forceInherit writes the properties of a project into every sidecar of a
// branch, whatever they held before, and records the branch as its own.
// It follows a previewed and confirmed move.
func (service *Service) forceInherit(current *session.Session, branchPath string, projectID string) error {
	release := service.lockProject(projectID)
	defer release()
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return err
	}
	intended := propertiesOf(project)
	folders, _ := projectFolders(current, branchPath)
	plans := make([]folderPlan, 0, len(folders))
	results := map[string]folderResult{}
	for _, folder := range folders {
		absolute, _ := current.Absolute(pathkeys.Join(folder, visibility.SidecarName))
		existing, readError := readSidecar(absolute)
		result := folderResult{state: stateCurrent}
		switch {
		case errors.Is(readError, fs.ErrNotExist):
			rendered, err := sidecar.Render(intended)
			if err == nil && atomicfile.WriteNew(absolute, rendered) == nil {
				result.hash = atomicfile.SHA256(rendered)
			} else {
				result.state = stateMissing
			}
		case readError != nil:
			result.state = statePending
		default:
			rewritten, applyError := sidecar.Apply(existing, intended)
			if applyError != nil {
				// A malformed file stays intact and is reported.
				result.state, result.hash = stateInvalid, atomicfile.SHA256(existing)
				break
			}
			result.hash = atomicfile.SHA256(rewritten)
			if result.hash != atomicfile.SHA256(existing) {
				if err := atomicfile.Replace(absolute, rewritten, atomicfile.SHA256(existing)); err != nil {
					result.state, result.hash = stateConflict, atomicfile.SHA256(existing)
				}
			}
		}
		plans = append(plans, folderPlan{path: folder})
		results[folder] = result
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, plan := range plans {
		folderID, err := catalogrows.EnsureFolder(transaction, plan.path, current.CaseSensitive)
		if err != nil {
			return err
		}
		result := results[plan.path]
		if _, err := transaction.Exec(`INSERT INTO folder_context (folder_id, project_id, sidecar_hash, applied_revision, state)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (folder_id) DO UPDATE SET project_id = excluded.project_id,
			sidecar_hash = excluded.sidecar_hash, applied_revision = excluded.applied_revision, state = excluded.state`,
			folderID, projectID, result.hash, project.Revision, result.state); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

// removeInherited takes a branch out of every project: the managed fields
// are removed from its sidecars, whatever else they hold is preserved, and
// a sidecar left with nothing of its own is removed.
func (service *Service) removeInherited(current *session.Session, branchPath string) error {
	folders, _ := projectFolders(current, branchPath)
	for _, folder := range folders {
		absolute, _ := current.Absolute(pathkeys.Join(folder, visibility.SidecarName))
		existing, err := readSidecar(absolute)
		if err != nil {
			continue
		}
		document, err := frontmatter.Parse(existing)
		if err != nil {
			// Malformed: left intact.
			continue
		}
		for _, field := range sidecar.ManagedFields {
			document.Delete(field)
		}
		if len(document.Keys()) == 0 && len(trimSpace(document.Body)) == 0 {
			_ = os.Remove(absolute)
			continue
		}
		stripped, err := document.Bytes()
		if err != nil {
			continue
		}
		_ = atomicfile.Replace(absolute, stripped, atomicfile.SHA256(existing))
	}
	key, pattern := catalogrows.Under(current.Key(branchPath))
	if _, err := current.Catalog.Exec(`DELETE FROM folder_context WHERE folder_id IN
		(SELECT id FROM folders WHERE path_key = ? OR path_key LIKE ? ESCAPE '\')`, key, pattern); err != nil {
		return failures.Wrap(failures.KindConflict, "The project membership of the moved folder could not be updated.", err)
	}
	service.changed("projects")
	return nil
}

func trimSpace(content []byte) []byte {
	start, end := 0, len(content)
	for start < end && (content[start] == ' ' || content[start] == '\n' || content[start] == '\r' || content[start] == '\t') {
		start++
	}
	for end > start && (content[end-1] == ' ' || content[end-1] == '\n' || content[end-1] == '\r' || content[end-1] == '\t') {
		end--
	}
	return content[start:end]
}

// EnsureFolderSidecar gives a folder created by the app inside a project a
// copy of its parent's sidecar before the folder is shown, and records it.
// Outside a project it does nothing.
//
//wails:ignore
func (service *Service) EnsureFolderSidecar(current *session.Session, folderPath string) error {
	context, err := service.ContextFor(current, pathkeys.Parent(folderPath), true)
	if err != nil || context == nil {
		return err
	}
	parentSidecar, _ := current.Absolute(pathkeys.Join(pathkeys.Parent(folderPath), visibility.SidecarName))
	content, err := readSidecar(parentSidecar)
	if err != nil {
		rendered, renderError := sidecar.Render(propertiesOf(context.Project))
		if renderError != nil {
			return renderError
		}
		content = rendered
	}
	absolute, _ := current.Absolute(pathkeys.Join(folderPath, visibility.SidecarName))
	if err := atomicfile.WriteNew(absolute, content); err != nil && !errors.Is(err, atomicfile.ErrExists) {
		return failures.Wrap(failures.KindUnavailable, "The project properties of the new folder could not be written.", err)
	}
	folderID, err := catalogrows.EnsureFolder(current.Catalog, folderPath, current.CaseSensitive)
	if err != nil {
		return err
	}
	_, err = current.Catalog.Exec(`INSERT INTO folder_context (folder_id, project_id, sidecar_hash, applied_revision, state)
		VALUES (?, ?, ?, ?, 'current') ON CONFLICT (folder_id) DO UPDATE SET project_id = excluded.project_id,
		sidecar_hash = excluded.sidecar_hash, applied_revision = excluded.applied_revision, state = 'current'`,
		folderID, context.Project.ID, atomicfile.SHA256(content), context.Project.Revision)
	return err
}
