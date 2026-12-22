package catalog

import (
	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// SetProjectEntity moves a project to another entity, or out of any with an
// empty identifier, and writes the change to its project files.
func (service *Service) SetProjectEntity(mutation domain.Mutation, projectID string, entityID string) (PropagationSummary, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return PropagationSummary{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (PropagationSummary, error) {
		defer relink(current)
		project, err := loadProject(current.Catalog, projectID)
		if err != nil {
			return PropagationSummary{}, err
		}
		if err := checkRevision(mutation, project.Revision); err != nil {
			return PropagationSummary{}, err
		}
		properties := propertiesOf(project)
		properties.OrgKey = ""
		if entityID != "" {
			if err := current.Catalog.QueryRow(`SELECT org_key FROM entities WHERE id = ?`, entityID).Scan(&properties.OrgKey); err != nil {
				return PropagationSummary{}, notFound(err, "The chosen entity no longer exists.")
			}
		}
		return service.changeProperties(current, project, properties)
	})
}

// changeProperties writes new properties of a project to the catalog and its
// files. A project file edited outside Dossier is not overwritten.
func (service *Service) changeProperties(current *session.Session, project domain.Project, properties sidecar.Properties) (PropagationSummary, error) {
	if !project.Detached {
		absolute, _ := current.Absolute(pathkeys.Join(project.RootPath, visibility.SidecarName))
		if content, readError := readSidecar(absolute); readError == nil &&
			atomicfile.SHA256(content) != sourceHash(current, project.ID) {
			if newerSchema(content) {
				return PropagationSummary{}, failures.New(failures.KindConflict, newerSchemaMessage)
			}
			if _, _, parseError := sidecar.Parse(content); parseError == nil {
				return PropagationSummary{}, failures.New(failures.KindSourceChanged,
					"The project file changed on disk. Open its properties, then try again.")
			}
		}
	}
	if err := service.commitProperties(current, project, properties, ProjectInput{}); err != nil {
		return PropagationSummary{}, err
	}
	summary, err := service.rewriteProject(current, project.ID)
	service.changed("projects")
	if err != nil {
		service.noteFailure(current, project.ID, err)
	}
	return summary, err
}
