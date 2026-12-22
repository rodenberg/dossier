package catalog

import (
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// WriteRootMetadata sets a key of the project's own _.md, or removes it when
// the value is nil. The key is not a managed property: it stays in the root
// folder and is kept when the properties are rewritten.
//
//wails:ignore
func (service *Service) WriteRootMetadata(current *session.Session, projectID string, key string, value any) error {
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return err
	}
	if project.Detached {
		return failures.New(failures.KindConflict, "The project folder is missing.")
	}
	relative := pathkeys.Join(project.RootPath, visibility.SidecarName)
	absolute, err := current.Absolute(relative)
	if err != nil {
		return err
	}
	before, err := readSidecar(absolute)
	if err != nil {
		return failures.Wrap(failures.KindUnavailable, "The _.md file of this project cannot be read.", err)
	}
	if _, _, err := sidecar.Parse(before); err != nil {
		return failures.Wrap(failures.KindConflict, "The _.md file of this project cannot be changed safely.", err)
	}
	document, err := frontmatter.Parse(before)
	if err != nil {
		return err
	}
	if value == nil {
		if _, found := document.Node(key); !found {
			return nil
		}
		document.Delete(key)
	} else if err := document.Set(key, value); err != nil {
		return err
	}
	content, err := document.Bytes()
	if err != nil {
		return err
	}
	// An edit made outside is still taken in by the next scan: the catalog
	// only follows the file when it was up to date with it.
	known := sourceHash(current, projectID) == atomicfile.SHA256(before)
	if err := atomicfile.Replace(absolute, content, atomicfile.SHA256(before)); err != nil {
		return failures.Wrap(failures.KindUnavailable, "The _.md file could not be written. Nothing was overwritten.", err)
	}
	if known {
		hash := atomicfile.SHA256(content)
		if _, err := current.Catalog.Exec(`UPDATE projects SET source_hash = ?, snapshot = ? WHERE id = ?`,
			hash, string(content), projectID); err != nil {
			return err
		}
		if _, err := current.Catalog.Exec(`UPDATE folder_context SET sidecar_hash = ? WHERE project_id = ? AND folder_id =
			(SELECT root_folder_id FROM projects WHERE id = ?)`, hash, projectID, projectID); err != nil {
			return err
		}
		service.requestPublish(true)
	}
	return nil
}
