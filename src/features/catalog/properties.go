package catalog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// FieldChange is one managed field a save would change.
type FieldChange struct {
	Field string `json:"field"`
	Label string `json:"label"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// PropertiesPreview shows the changed fields and the propagation scope of
// a properties save before anything is written.
type PropertiesPreview struct {
	Changes []FieldChange `json:"changes"`
	// FolderCount is the number of folders whose sidecar would be written
	// or created, root included.
	FolderCount int `json:"folderCount"`
	// AffectedFolders is the number of eligible folders of the project.
	AffectedFolders int              `json:"affectedFolders"`
	Conflicts       []FolderConflict `json:"conflicts"`
	// RootChanged tells the project file changed on disk since the form
	// was loaded.
	RootChanged bool   `json:"rootChanged"`
	ProjectPath string `json:"projectPath"`
}

var fieldLabels = map[string]string{
	sidecar.FieldProject: "Name", sidecar.FieldOrg: "Entity", sidecar.FieldPersonal: "Personal",
	sidecar.FieldStatus: "Status", sidecar.FieldPriority: "Priority", sidecar.FieldTags: "Tags",
	sidecar.FieldColor: "Color", sidecar.FieldIcon: "Icon", sidecar.FieldAliases: "Aliases",
	sidecar.FieldTicket: "Ticket", sidecar.FieldRepo: "Code folder",
	sidecar.FieldConfluence: "Confluence space", sidecar.FieldCustom: "Custom properties",
}

func describeField(properties sidecar.Properties, field string) string {
	switch field {
	case sidecar.FieldProject:
		return properties.Project
	case sidecar.FieldOrg:
		if properties.OrgKey == "" {
			return "Unassigned"
		}
		return properties.OrgKey
	case sidecar.FieldPersonal:
		if properties.Personal {
			return "Yes"
		}
		return "No"
	case sidecar.FieldStatus:
		return properties.Status
	case sidecar.FieldPriority:
		return properties.Priority
	case sidecar.FieldTags:
		return strings.Join(properties.Tags, ", ")
	case sidecar.FieldColor:
		if properties.Color == "" {
			return "Inherited"
		}
		return properties.Color
	case sidecar.FieldIcon:
		if properties.Icon == "" {
			return "None"
		}
		return "Image"
	case sidecar.FieldAliases:
		return strings.Join(properties.Aliases, ", ")
	case sidecar.FieldTicket:
		return properties.Ticket
	case sidecar.FieldRepo:
		return properties.Repo
	case sidecar.FieldConfluence:
		return properties.Confluence
	case sidecar.FieldCustom:
		encoded, _ := json.Marshal(properties.Custom)
		return string(encoded)
	}
	return ""
}

// PreviewProperties computes the managed field delta of a properties form,
// removed keys included, and collects every folder it would touch with any
// conflict. Nothing is written.
func (service *Service) PreviewProperties(projectID string, input ProjectInput) (PropertiesPreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return PropertiesPreview{}, err
	}
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return PropertiesPreview{}, err
	}
	before := propertiesOf(project)
	after, err := service.propertiesFromInput(current.Catalog, input, sidecar.Properties{ProjectID: project.ID})
	if err != nil {
		return PropertiesPreview{}, err
	}
	preview := PropertiesPreview{Changes: []FieldChange{}, Conflicts: []FolderConflict{}, ProjectPath: project.RootPath}
	drafts := draftsOf(input)
	for _, field := range sidecar.Delta(before, after) {
		preview.Changes = append(preview.Changes, FieldChange{Field: field, Label: fieldLabels[field],
			From: service.readable(current, before, field, nil), To: service.readable(current, after, field, drafts)})
	}
	if project.Detached {
		return preview, nil
	}
	rootAbsolute, _ := current.Absolute(pathkeys.Join(project.RootPath, visibility.SidecarName))
	rootBefore, readError := readSidecar(rootAbsolute)
	if readError != nil && !errors.Is(readError, fs.ErrNotExist) {
		return preview, failures.Wrap(failures.KindUnavailable, "The project file cannot be read right now.", readError)
	}
	preview.RootChanged = rootBefore != nil && atomicfile.SHA256(rootBefore) != sourceHash(current, projectID)
	rootAfter, err := sidecar.Apply(rootBefore, after)
	if err != nil {
		preview.Conflicts = append(preview.Conflicts, FolderConflict{FolderPath: project.RootPath, Reason: actionInvalid,
			Message: "The project file is not valid and cannot be rewritten safely."})
		return preview, nil
	}
	plans, _ := planPropagation(current, project.RootPath, after, rootAfter, service.heldBefore(current, projectID, rootBefore))
	preview.AffectedFolders = len(plans)
	for _, plan := range plans {
		switch plan.action {
		case actionCreate, actionRewrite:
			preview.FolderCount++
		case actionConflict, actionInvalid, actionBlocked:
			preview.Conflicts = append(preview.Conflicts, FolderConflict{FolderPath: plan.path, Reason: plan.action,
				Message: plan.message, Differences: plan.differences})
		}
	}
	return preview, nil
}

// draftNames are the names typed in a form for the entity and the tags
// that do not exist yet, by the key they will be stored under.
type draftNames struct {
	entity string
	tags   map[string]string
}

func draftsOf(input ProjectInput) *draftNames {
	drafts := &draftNames{tags: map[string]string{}}
	if input.NewEntity != nil {
		drafts.entity = strings.TrimSpace(input.NewEntity.Name)
	}
	for _, label := range input.Tags {
		if key := sidecar.TagKey(label); key != "" && drafts.tags[key] == "" {
			drafts.tags[key] = strings.TrimLeft(strings.TrimSpace(label), "#@")
		}
	}
	return drafts
}

// readable describes a field with the names people see: the entity name
// instead of its key, tag labels instead of tag keys. An entity or tag
// drafted inline is shown by what was typed.
func (service *Service) readable(current *session.Session, properties sidecar.Properties, field string, drafts *draftNames) string {
	switch field {
	case sidecar.FieldOrg:
		var name string
		if properties.OrgKey != "" && current.Catalog.QueryRow(`SELECT name FROM entities WHERE org_key = ?`, properties.OrgKey).Scan(&name) == nil {
			return name
		}
		if properties.OrgKey != "" && drafts != nil && drafts.entity != "" {
			return drafts.entity
		}
	case sidecar.FieldTags:
		labels := make([]string, 0, len(properties.Tags))
		for _, key := range properties.Tags {
			label := key
			if current.Catalog.QueryRow(`SELECT label FROM tags WHERE key = ?`, key).Scan(&label) != nil && drafts != nil && drafts.tags[key] != "" {
				label = drafts.tags[key]
			}
			labels = append(labels, label)
		}
		return strings.Join(labels, ", ")
	}
	return describeField(properties, field)
}

// FolderCount returns the number of eligible folders the properties of a
// project reach, its own folder included.
func (service *Service) FolderCount(projectID string) (int, error) {
	current, err := service.holder.Current()
	if err != nil {
		return 0, err
	}
	project, err := loadProject(current.Catalog, projectID)
	if err != nil || project.Detached {
		return 0, err
	}
	folders, _ := projectFolders(current, project.RootPath)
	return len(folders), nil
}

func sourceHash(current *session.Session, projectID string) string {
	var hash string
	_ = current.Catalog.QueryRow(`SELECT source_hash FROM projects WHERE id = ?`, projectID).Scan(&hash)
	return hash
}

// SaveProperties saves the properties of a project and propagates them:
// the root sidecar first, then every eligible descendant folder. Changing
// the display name leaves the folder path and the first heading alone.
// Unknown local fields of a folder sidecar stay local; a folder whose
// managed values were edited is reported as a conflict instead of being
// overwritten.
func (service *Service) SaveProperties(mutation domain.Mutation, projectID string, input ProjectInput) (PropagationSummary, error) {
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
		properties, err := service.propertiesFromInput(current.Catalog, input, sidecar.Properties{ProjectID: project.ID})
		if err != nil {
			return PropagationSummary{}, err
		}
		if !project.Detached {
			// An external edit of the project file is taken in first; the
			// form is then stale and must be reloaded.
			rootAbsolute, _ := current.Absolute(pathkeys.Join(project.RootPath, visibility.SidecarName))
			if rootBefore, readError := readSidecar(rootAbsolute); readError == nil &&
				atomicfile.SHA256(rootBefore) != sourceHash(current, projectID) {
				if newerSchema(rootBefore) {
					// Saving would change the catalog and leave the file behind.
					return PropagationSummary{}, failures.New(failures.KindConflict, newerSchemaMessage)
				}
				if _, _, parseError := sidecar.Parse(rootBefore); parseError == nil {
					return PropagationSummary{}, failures.New(failures.KindSourceChanged,
						"The project file changed on disk. Reload the properties and try again.")
				}
			}
		}
		if len(sidecar.Delta(propertiesOf(project), properties)) == 0 && !project.Detached {
			// Nothing to change; still verify the folders converge.
			return service.rewriteProject(current, projectID)
		}
		if err := service.commitProperties(current, project, properties, input); err != nil {
			return PropagationSummary{}, err
		}
		summary, err := service.rewriteProject(current, projectID)
		service.changed("projects")
		if err != nil {
			service.noteFailure(current, projectID, err)
			return summary, err
		}
		return summary, nil
	})
}

// commitProperties writes the new values to the catalog in one
// transaction: the project row, its tags and its aliases.
func (service *Service) commitProperties(current *session.Session, project domain.Project, properties sidecar.Properties, input ProjectInput) error {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if input.NewEntity != nil && strings.TrimSpace(input.NewEntity.Name) != "" {
		var existing string
		if err := transaction.QueryRow(`SELECT id FROM entities WHERE org_key = ?`, properties.OrgKey).Scan(&existing); err != nil {
			draft := *input.NewEntity
			draft.ID = ""
			if _, _, err := saveEntity(transaction, domain.Mutation{}, draft); err != nil {
				return err
			}
		}
	}
	// Inline tags keep the label as typed.
	for _, label := range input.Tags {
		if _, err := ensureTag(transaction, label); err != nil {
			return err
		}
	}
	entityID, err := ensureEntity(transaction, properties.OrgKey, "")
	if err != nil {
		return err
	}
	custom, err := json.Marshal(properties.Custom)
	if err != nil {
		return err
	}
	if _, err := transaction.Exec(`UPDATE projects SET display_name = ?, entity_id = ?, personal = ?, status = ?, priority = ?,
		color = ?, icon_id = ?, ticket = ?, repo = ?, confluence_space = ?, custom_json = ?, revision = revision + 1 WHERE id = ?`,
		properties.Project, nullable(entityID), properties.Personal, properties.Status, nullable(properties.Priority),
		nullable(properties.Color), nullable(existingAsset(transaction, properties.Icon)), nullable(properties.Ticket),
		nullable(properties.Repo), nullable(properties.Confluence), string(custom), project.ID); err != nil {
		return err
	}
	if err := replaceRelations(transaction, properties); err != nil {
		return err
	}
	return transaction.Commit()
}

// Conflicts lists the folders of a project whose sidecar needs a decision.
func (service *Service) Conflicts(projectID string) ([]FolderConflict, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return nil, err
	}
	conflicts := []FolderConflict{}
	if project.Detached {
		return conflicts, nil
	}
	intended := propertiesOf(project)
	rootAbsolute, _ := current.Absolute(pathkeys.Join(project.RootPath, visibility.SidecarName))
	rootContent, _ := readSidecar(rootAbsolute)
	plans, _ := planPropagation(current, project.RootPath, intended, rootContent, service.heldBefore(current, projectID, rootContent))
	for _, plan := range plans {
		if plan.action == actionConflict || plan.action == actionInvalid || plan.action == actionBlocked {
			conflicts = append(conflicts, FolderConflict{FolderPath: plan.path, Reason: plan.action, Message: plan.message, Differences: plan.differences})
		}
	}
	return conflicts, nil
}

// Conflict resolutions.
const (
	// ResolveRestore rewrites the folder sidecar with the project values,
	// keeping its unknown local fields.
	ResolveRestore = "restoreInherited"
	// ResolveApply takes the managed values of the folder as the new
	// project values and propagates them everywhere.
	ResolveApply = "applyToProject"
)

// ResolveConflict settles a folder whose managed values diverged from the
// project: Restore inherited, or Apply to project.
func (service *Service) ResolveConflict(mutation domain.Mutation, folderPath string, choice string) (PropagationSummary, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return PropagationSummary{}, err
	}
	context, err := service.ContextFor(current, folderPath, true)
	if err != nil {
		return PropagationSummary{}, err
	}
	if context == nil {
		return PropagationSummary{}, failures.New(failures.KindNotFound, "This folder does not belong to a project.")
	}
	project := context.Project
	absolute, _ := current.Absolute(pathkeys.Join(folderPath, visibility.SidecarName))
	content, err := readSidecar(absolute)
	if err != nil {
		return PropagationSummary{}, failures.Wrap(failures.KindUnavailable, "The _.md file of this folder cannot be read.", err)
	}
	switch choice {
	case ResolveRestore:
		release := service.lockProject(project.ID)
		rewritten, applyError := sidecar.Apply(content, propertiesOf(project))
		if applyError != nil {
			release()
			return PropagationSummary{}, failures.Wrap(failures.KindConflict,
				"This _.md file is not valid YAML. Repair it in an editor, then retry.", applyError)
		}
		writeError := atomicfile.Replace(absolute, rewritten, atomicfile.SHA256(content))
		release()
		if writeError != nil {
			return PropagationSummary{}, failures.Wrap(failures.KindSourceChanged, "The file changed again. Nothing was overwritten.", writeError)
		}
		return service.rewriteProject(current, project.ID)
	case ResolveApply:
		edited, _, parseError := sidecar.Parse(content)
		if parseError != nil {
			return PropagationSummary{}, failures.Wrap(failures.KindConflict,
				"This _.md file is not valid, so its values cannot be applied to the project.", parseError)
		}
		if edited.ProjectID != project.ID {
			return PropagationSummary{}, failures.New(failures.KindConflict,
				"This folder names another project. Move it instead of applying its values.")
		}
		var previousSnapshot string
		_ = current.Catalog.QueryRow(`SELECT snapshot FROM projects WHERE id = ?`, project.ID).Scan(&previousSnapshot)
		transaction, err := current.Catalog.Begin()
		if err != nil {
			return PropagationSummary{}, err
		}
		rootContent := []byte{}
		if applied, applyError := sidecar.Render(edited); applyError == nil {
			rootContent = applied
		}
		if err := applyToCatalog(transaction, current, project.RootPath, edited, rootContent); err != nil {
			transaction.Rollback()
			return PropagationSummary{}, err
		}
		// The verified snapshot stays the previous root until it is rewritten.
		if _, err := transaction.Exec(`UPDATE projects SET snapshot = ?, source_hash = '' WHERE id = ?`, previousSnapshot, project.ID); err != nil {
			transaction.Rollback()
			return PropagationSummary{}, err
		}
		if err := transaction.Commit(); err != nil {
			return PropagationSummary{}, err
		}
		summary, err := service.rewriteProject(current, project.ID)
		service.changed("projects")
		return summary, err
	}
	return PropagationSummary{}, failures.New(failures.KindInvalidInput, "Choose Restore inherited or Apply to project.")
}

// RetryPropagation runs the propagation of a project again, after a
// conflict was repaired or a folder became writable.
func (service *Service) RetryPropagation(mutation domain.Mutation, projectID string) (PropagationSummary, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return PropagationSummary{}, err
	}
	return service.rewriteProject(current, projectID)
}

// sidecarExists reports whether a folder has a "_.md".
func sidecarExists(current *session.Session, folderPath string) bool {
	absolute, err := current.Absolute(pathkeys.Join(folderPath, visibility.SidecarName))
	if err != nil {
		return false
	}
	_, err = os.Lstat(absolute)
	return err == nil
}
