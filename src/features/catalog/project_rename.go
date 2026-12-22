package catalog

import (
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// AfterRename gives a project the new name of its folder, in the catalog and
// its _.md files. A folder that only moved keeps the name the project has,
// and so does any folder that is not a project root.
//
//wails:ignore
func (service *Service) AfterRename(current *session.Session, from string, to string) error {
	name := pathkeys.Base(pathkeys.Normalize(to))
	if name == pathkeys.Base(pathkeys.Normalize(from)) {
		return nil
	}
	folderID, found, err := catalogrows.FolderID(current.Catalog, pathkeys.Normalize(to), current.CaseSensitive)
	if err != nil || !found {
		return err
	}
	projectIDs, err := projectIDsWhere(current.Catalog, `root_folder_id = ?`, folderID)
	if err != nil {
		return err
	}
	for _, projectID := range projectIDs {
		project, err := loadProject(current.Catalog, projectID)
		if err != nil {
			return err
		}
		properties := propertiesOf(project)
		properties.Project = name
		if _, err := service.changeProperties(current, project, properties); err != nil {
			return err
		}
	}
	return nil
}
