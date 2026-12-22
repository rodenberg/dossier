package catalog

import (
	"errors"
	"io/fs"
	"maps"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// FolderProperties tells what editing the properties of a folder starts from.
type FolderProperties struct {
	// ProjectID is the project the folder belongs to, empty when it has no
	// properties yet.
	ProjectID string `json:"projectId"`
	// Folders is how many folders would get a "_.md", this one included.
	Folders int `json:"folders"`
}

// PropertiesOfFolder finds the properties of any folder. A readable managed
// "_.md" is taken in when the catalog does not know its project, or has lost
// the folder of that project; nothing is written to the dossier.
func (service *Service) PropertiesOfFolder(folderPath string) (FolderProperties, error) {
	current, err := service.holder.Current()
	if err != nil {
		return FolderProperties{}, err
	}
	folder := pathkeys.Normalize(folderPath)
	context, err := service.ContextFor(current, folder, true)
	if err != nil {
		return FolderProperties{}, err
	}
	if context != nil {
		return FolderProperties{ProjectID: context.Project.ID}, nil
	}
	_, content, err := folderSidecar(current, folder)
	if err != nil {
		return FolderProperties{}, err
	}
	if properties, _, parseError := sidecar.Parse(content); content != nil && parseError == nil {
		known, err := loadProject(current.Catalog, properties.ProjectID)
		// A project whose folder is present elsewhere makes this a copy,
		// which needs an explicit choice.
		if err != nil || !rootPresent(current, known) {
			root, content, properties := projectTop(current, folder, content, properties)
			if service.enrollFromDisk(current, root, properties, content) {
				service.changed("projects")
				return FolderProperties{ProjectID: properties.ProjectID}, nil
			}
		}
	}
	folders, _ := projectFolders(current, folder)
	return FolderProperties{Folders: len(folders)}, nil
}

// projectTop finds the highest folder at or above this one whose "_.md" names
// the same project, so a copy further down never becomes its root.
func projectTop(current *session.Session, folder string, content []byte, properties sidecar.Properties) (string, []byte, sidecar.Properties) {
	for parent := pathkeys.Parent(folder); parent != ""; parent = pathkeys.Parent(parent) {
		_, above, err := folderSidecar(current, parent)
		if err != nil || above == nil {
			break
		}
		found, _, err := sidecar.Parse(above)
		if err != nil || found.ProjectID != properties.ProjectID {
			break
		}
		folder, content, properties = parent, above, found
	}
	return folder, content, properties
}

// AddProperties gives a folder that has none its "_.md", which makes it a
// project where it stands, and copies it to the folders below. A "_.md"
// written by hand keeps its own keys, and its values are added to the form.
func (service *Service) AddProperties(mutation domain.Mutation, folderPath string, input ProjectInput) (PropagationSummary, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return PropagationSummary{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (PropagationSummary, error) {
		defer relink(current)
		return service.addProperties(current, pathkeys.Normalize(folderPath), input)
	})
}

func (service *Service) addProperties(current *session.Session, folder string, input ProjectInput) (PropagationSummary, error) {
	context, err := service.ContextFor(current, folder, true)
	if err != nil {
		return PropagationSummary{}, err
	}
	if context != nil {
		return PropagationSummary{}, failures.New(failures.KindConflict, "This folder already has properties. Reopen them to edit.")
	}
	sidecarPath, existing, err := folderSidecar(current, folder)
	if err != nil {
		return PropagationSummary{}, err
	}
	properties, err := service.propertiesFromInput(current.Catalog, input, sidecar.Properties{ProjectID: domain.NewIdentifier()})
	if err != nil {
		return PropagationSummary{}, err
	}
	if existing != nil {
		if properties, err = keepWritten(existing, properties, input.NewEntity != nil); err != nil {
			return PropagationSummary{}, err
		}
	}
	content, err := sidecar.Apply(existing, properties)
	if err != nil {
		return PropagationSummary{}, failures.Wrap(failures.KindConflict, "The _.md file of this folder cannot be changed safely.", err)
	}
	if existing == nil {
		err = atomicfile.WriteNew(sidecarPath, content)
	} else {
		err = atomicfile.Replace(sidecarPath, content, atomicfile.SHA256(existing))
	}
	if err != nil {
		return PropagationSummary{}, failures.Wrap(failures.KindUnavailable, "The _.md file could not be written. Nothing was overwritten.", err)
	}
	if err := service.enroll(current, folder, properties, content, input); err != nil {
		return PropagationSummary{}, err
	}
	summary, err := service.rewriteProject(current, properties.ProjectID)
	service.changed("projects")
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(folder), folder}})
	return summary, err
}

// folderSidecar checks that a folder may carry properties and reads its
// "_.md", nil when there is none.
func folderSidecar(current *session.Session, folder string) (string, []byte, error) {
	if folder == "" || !current.Rules().Eligible(folder, true) {
		return "", nil, failures.New(failures.KindInvalidInput, "This folder cannot have properties.")
	}
	if projects := current.Paths().Projects; projects != "" && pathkeys.Within(current.Key(projects), current.Key(folder)) {
		return "", nil, failures.New(failures.KindInvalidInput, "This folder holds your projects. Add properties to a folder inside it.")
	}
	if inbox := current.Paths().Inbox; inbox != "" && pathkeys.Within(current.Key(folder), current.Key(inbox)) {
		return "", nil, failures.New(failures.KindInvalidInput, "The inbox cannot have properties.")
	}
	if _, information, err := current.Locate(folder); err != nil || information == nil || !information.IsDir() {
		return "", nil, failures.New(failures.KindUnavailable, "This folder is not available right now.")
	}
	absolute, err := current.Absolute(pathkeys.Join(folder, visibility.SidecarName))
	if err != nil {
		return "", nil, err
	}
	content, err := readSidecar(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return absolute, nil, nil
	}
	if err != nil {
		return "", nil, failures.Wrap(failures.KindUnavailable,
			"The _.md file of this folder cannot be read. If it is online-only, download it first.", err)
	}
	return absolute, content, nil
}

// keepWritten adds what a hand-written "_.md" already says to the form, so
// saving never drops it. A file that is managed or not valid is refused.
func keepWritten(existing []byte, properties sidecar.Properties, newEntity bool) (sidecar.Properties, error) {
	if _, _, err := sidecar.Parse(existing); !errors.Is(err, sidecar.ErrUnmanaged) {
		return properties, failures.New(failures.KindConflict,
			"This folder has a _.md file that is not valid or belongs to another project. Repair it in an editor.")
	}
	written, _, err := sidecar.Legacy(existing)
	if err != nil {
		return properties, failures.Wrap(failures.KindConflict, "The _.md file of this folder is not valid.", err)
	}
	if written.OrgKey != "" && !newEntity {
		properties.OrgKey = written.OrgKey
	}
	properties.Personal = properties.Personal || written.Personal
	if written.Status != "" && properties.Status == sidecar.DefaultStatus {
		properties.Status = written.Status
	}
	if properties.Priority == "" {
		properties.Priority = written.Priority
	}
	if properties.Ticket == "" {
		properties.Ticket = written.Ticket
	}
	if properties.Repo == "" {
		properties.Repo = written.Repo
	}
	if properties.Confluence == "" {
		properties.Confluence = written.Confluence
	}
	if properties.Color == "" {
		properties.Color = written.Color
	}
	properties.Tags = append(written.Tags, properties.Tags...)
	properties.Aliases = append(written.Aliases, properties.Aliases...)
	custom := maps.Clone(written.Custom)
	maps.Copy(custom, properties.Custom)
	properties.Custom = custom
	return properties.Normalize(), nil
}
