package catalog

import (
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// EnsureTag returns the tag with a label, creating it when the list does not
// have it.
//
//wails:ignore
func (service *Service) EnsureTag(current *session.Session, label string) (string, error) {
	return ensureTag(current.Catalog, label)
}

// EnsureProject returns the project with a name or alias, creating it when
// there is none: a folder of that name in the projects folder is given
// properties, otherwise a new project folder is made.
//
//wails:ignore
func (service *Service) EnsureProject(current *session.Session, name string) (domain.Project, error) {
	name = strings.TrimSpace(name)
	projects, err := loadProjects(current.Catalog, "")
	if err != nil {
		return domain.Project{}, err
	}
	for _, project := range projects {
		if strings.EqualFold(project.DisplayName, name) {
			return project, nil
		}
		for _, alias := range project.Aliases {
			if strings.EqualFold(alias, name) {
				return project, nil
			}
		}
	}
	input := ProjectInput{Name: name, Status: domain.StatusActive}
	folder := pathkeys.Join(current.Paths().Projects, name)
	if _, information, err := current.Locate(folder); err == nil && information != nil && information.IsDir() {
		if _, err := service.addProperties(current, folder, input); err != nil {
			return domain.Project{}, err
		}
	} else if _, err := service.createProject(current, input); err != nil {
		return domain.Project{}, err
	}
	var identifier string
	if err := current.Catalog.QueryRow(`SELECT id FROM projects WHERE display_name = ? COLLATE NOCASE`, name).Scan(&identifier); err != nil {
		return domain.Project{}, err
	}
	return loadProject(current.Catalog, identifier)
}
