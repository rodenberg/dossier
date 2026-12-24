package catalog

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

// HomepageName is the readable first page of a project created by the app.
const HomepageName = "index.md"

const operationCreateProject = "createProject"

// ProjectInput is the form of a project: creation and properties share it.
type ProjectInput struct {
	// Name is the display name; a new project also uses it as its folder.
	Name string `json:"name"`
	// EntityID is empty for an unassigned project.
	EntityID string `json:"entityId"`
	// NewEntity is an entity drafted inline, created only on submit.
	NewEntity *EntityInput `json:"newEntity"`
	Personal  bool         `json:"personal"`
	// Tags are labels; ones the list does not know are created on submit.
	Tags []string `json:"tags"`
	// Color is the explicit override, empty to inherit the entity colour.
	Color    string `json:"color"`
	IconID   string `json:"iconId"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
	Ticket   string `json:"ticket"`
	Repo     string `json:"repo"`
	// Confluence is the key of the project's Confluence space.
	Confluence string         `json:"confluence"`
	Aliases    []string       `json:"aliases"`
	Custom     map[string]any `json:"custom"`
}

const projectColumns = `p.id, p.display_name, COALESCE(f.path, ''), p.personal, p.status, COALESCE(p.priority, ''),
	COALESCE(p.color, ''), COALESCE(p.icon_id, ''), COALESCE(p.ticket, ''), COALESCE(p.repo, ''), COALESCE(p.confluence_space, ''), p.custom_json, p.revision,
	p.state = 'detached' OR f.id IS NULL,
	COALESCE(c.id, ''), COALESCE(c.org_key, ''), COALESCE(c.name, ''), COALESCE(c.color, ''), COALESCE(c.icon_id, ''),
	COALESCE(c.is_default, 0), c.archived_at IS NOT NULL`

const projectTables = `projects p LEFT JOIN folders f ON f.id = p.root_folder_id LEFT JOIN entities c ON c.id = p.entity_id`

// loadProjects reads projects with their entity, tags and aliases.
func loadProjects(executor catalogrows.Executor, condition string, arguments ...any) ([]domain.Project, error) {
	query := `SELECT ` + projectColumns + ` FROM ` + projectTables
	if condition != "" {
		query += ` WHERE ` + condition
	}
	rows, err := executor.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	projects := []domain.Project{}
	for rows.Next() {
		var project domain.Project
		var entity domain.Entity
		var custom string
		if err := rows.Scan(&project.ID, &project.DisplayName, &project.RootPath, &project.Personal, &project.Status,
			&project.Priority, &project.ExplicitColor, &project.IconID, &project.Ticket, &project.Repo, &project.Confluence, &custom,
			&project.Revision, &project.Detached, &entity.ID, &entity.OrgKey, &entity.Name, &entity.Color,
			&entity.IconID, &entity.IsDefault, &entity.Archived); err != nil {
			rows.Close()
			return nil, err
		}
		project.Custom = map[string]any{}
		_ = json.Unmarshal([]byte(custom), &project.Custom)
		project.Color = domain.DefaultProjectColor
		if entity.ID != "" {
			entity.IconAddress = assetAddress(entity.IconID)
			owner := entity
			project.Entity = &owner
			project.Color = entity.Color
		}
		if project.ExplicitColor != "" {
			project.Color = project.ExplicitColor
		}
		project.IconAddress = assetAddress(project.IconID)
		project.Initial = initial(project.DisplayName)
		project.Tags, project.Aliases = []domain.Tag{}, []string{}
		projects = append(projects, project)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range projects {
		if err := loadRelations(executor, &projects[index]); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(projects, func(first, second int) bool {
		return pathkeys.Compare(projects[first].DisplayName, projects[second].DisplayName) < 0
	})
	return projects, nil
}

func loadRelations(executor catalogrows.Executor, project *domain.Project) error {
	tagRows, err := executor.Query(`SELECT t.id, t.key, t.label, t.color, t.revision FROM project_tags pt
		JOIN tags t ON t.id = pt.tag_id WHERE pt.project_id = ? ORDER BY pt.position, t.key`, project.ID)
	if err != nil {
		return err
	}
	for tagRows.Next() {
		var tag domain.Tag
		if err := tagRows.Scan(&tag.ID, &tag.Key, &tag.Label, &tag.Color, &tag.Revision); err != nil {
			tagRows.Close()
			return err
		}
		project.Tags = append(project.Tags, tag)
	}
	tagRows.Close()
	aliasRows, err := executor.Query(`SELECT alias FROM project_aliases WHERE project_id = ? ORDER BY rowid`, project.ID)
	if err != nil {
		return err
	}
	defer aliasRows.Close()
	for aliasRows.Next() {
		var alias string
		if err := aliasRows.Scan(&alias); err != nil {
			return err
		}
		project.Aliases = append(project.Aliases, alias)
	}
	return aliasRows.Err()
}

func loadProject(executor catalogrows.Executor, projectID string) (domain.Project, error) {
	projects, err := loadProjects(executor, `p.id = ?`, projectID)
	if err != nil {
		return domain.Project{}, err
	}
	if len(projects) == 0 {
		return domain.Project{}, failures.New(failures.KindNotFound, "This project no longer exists.")
	}
	return projects[0], nil
}

// ListProjects returns every project of the dossier by display name.
func (service *Service) ListProjects() ([]domain.Project, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return loadProjects(current.Catalog, "")
}

// ProjectsOf returns every project of a dossier, for the features that
// resolve references against the enrolled catalog.
//
//wails:ignore
func (service *Service) ProjectsOf(current *session.Session) ([]domain.Project, error) {
	return loadProjects(current.Catalog, "")
}

// Project returns one project.
func (service *Service) Project(projectID string) (domain.Project, error) {
	current, err := service.holder.Current()
	if err != nil {
		return domain.Project{}, err
	}
	return loadProject(current.Catalog, projectID)
}

// ContextFor tells which project a dossier path belongs to: the project
// of the nearest enrolled folder at or above it. Nil outside any project.
//
//wails:ignore
func (service *Service) ContextFor(current *session.Session, relativePath string, isDirectory bool) (*domain.ProjectContext, error) {
	folder := pathkeys.Normalize(relativePath)
	if !isDirectory {
		folder = pathkeys.Parent(folder)
	}
	keys := []any{}
	for candidate := folder; ; candidate = pathkeys.Parent(candidate) {
		keys = append(keys, current.Key(candidate))
		if candidate == "" {
			break
		}
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
	var projectID, state, folderPath string
	var rootFolder sql.NullString
	err := current.Catalog.QueryRow(`SELECT fc.project_id, fc.state, fo.path, p.root_folder_id = fo.id
		FROM folders fo JOIN folder_context fc ON fc.folder_id = fo.id JOIN projects p ON p.id = fc.project_id
		WHERE fo.path_key IN (`+placeholders+`) ORDER BY length(fo.path_key) DESC LIMIT 1`, keys...).
		Scan(&projectID, &state, &folderPath, &rootFolder)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return nil, err
	}
	return &domain.ProjectContext{Project: project, FolderPath: folder, IsRoot: current.Key(project.RootPath) == current.Key(folder), State: state}, nil
}

// ProjectOf is ContextFor for the window: the project a path belongs to.
func (service *Service) ProjectOf(relativePath string, isDirectory bool) (*domain.ProjectContext, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return service.ContextFor(current, relativePath, isDirectory)
}

// ProjectRoots returns the projects whose folder is a direct child of a
// folder, by the comparison key of the child path. The tree uses it to
// draw project tiles.
//
//wails:ignore
func (service *Service) ProjectRoots(current *session.Session, parentPath string) (map[string]domain.Project, error) {
	projects, err := loadProjects(current.Catalog, `f.parent_id = (SELECT id FROM folders WHERE path_key = ?)`, current.Key(parentPath))
	if err != nil {
		return nil, err
	}
	roots := make(map[string]domain.Project, len(projects))
	for _, project := range projects {
		roots[current.Key(project.RootPath)] = project
	}
	return roots, nil
}

// NameCheck is the live answer of the project name field.
type NameCheck struct {
	Valid   bool   `json:"valid"`
	Message string `json:"message"`
	// FolderPath and HomepagePath show the final relative paths as the
	// user types.
	FolderPath   string `json:"folderPath"`
	HomepagePath string `json:"homepagePath"`
}

// CheckProjectName validates a new project name against the configured
// projects folder, whatever is selected in the tree. Edge whitespace is
// trimmed, the interior spelling is kept; the name is never slugified.
func (service *Service) CheckProjectName(name string) (NameCheck, error) {
	current, err := service.holder.Current()
	if err != nil {
		return NameCheck{}, err
	}
	trimmed := strings.TrimSpace(name)
	projects := current.Paths().Projects
	check := NameCheck{FolderPath: pathkeys.Join(projects, trimmed), HomepagePath: pathkeys.Join(projects, trimmed, HomepageName)}
	if trimmed == "" {
		check.FolderPath, check.HomepagePath = projects, ""
		check.Message = "Enter a project name."
		return check, nil
	}
	if err := validateNewName(current, projects, trimmed); err != nil {
		check.Message = failures.MessageOf(err)
		return check, nil
	}
	check.Valid = true
	return check, nil
}

// validateNewName checks a new name inside a folder: characters, reserved
// names, limits of the whole destination and collisions after case and
// Unicode comparison.
func validateNewName(current *session.Session, parent string, name string) error {
	if err := pathkeys.ValidateName(name); err != nil {
		return err
	}
	relative := pathkeys.Join(parent, name)
	if class := current.Rules().Classify(relative, true); class != visibility.ClassVisible {
		return failures.New(failures.KindNameInvalid, "This name is reserved or hidden by the dossier rules.")
	}
	absolute, err := current.Absolute(pathkeys.Join(relative, HomepageName))
	if err != nil {
		return err
	}
	if err := pathkeys.ValidateDestination(absolute); err != nil {
		return err
	}
	taken, err := nameTaken(current, parent, name)
	if err != nil {
		return err
	}
	if taken {
		return failures.New(failures.KindNameTaken, "\""+name+"\" already exists in this folder.")
	}
	return nil
}

// nameTaken compares a name with the entries of a folder after case and
// Unicode normalisation, whatever the volume does.
func nameTaken(current *session.Session, parent string, name string) (bool, error) {
	absolute, err := current.Absolute(parent)
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, failures.Wrap(failures.KindUnavailable, "This folder cannot be read right now.", err)
	}
	wanted := pathkeys.NameKey(name)
	for _, entry := range entries {
		if pathkeys.NameKey(entry.Name()) == wanted {
			return true, nil
		}
	}
	return false, nil
}

// ProjectCreated is the result of creating a project.
type ProjectCreated struct {
	Project      domain.Project `json:"project"`
	FolderPath   string         `json:"folderPath"`
	HomepagePath string         `json:"homepagePath"`
	OperationID  string         `json:"operationId"`
}

type createPayload struct {
	ProjectID string `json:"projectId"`
	Path      string `json:"path"`
	Staging   string `json:"staging"`
}

// CreateProject creates a project folder in the configured projects folder
// with its "_.md" and an "index.md" that starts with the project name. The
// folder is staged on the same volume and published by a rename that never
// replaces anything; a crash after publication reconciles the same project
// identifier on restart.
func (service *Service) CreateProject(mutation domain.Mutation, input ProjectInput) (ProjectCreated, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return ProjectCreated{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (ProjectCreated, error) {
		created, err := service.createProject(current, input)
		relink(current)
		return created, err
	})
}

func (service *Service) createProject(current *session.Session, input ProjectInput) (ProjectCreated, error) {
	name := strings.TrimSpace(input.Name)
	projectsPath := current.Paths().Projects
	if projectsPath == "" {
		return ProjectCreated{}, failures.New(failures.KindInvalidInput, "Choose a projects folder in Settings first.")
	}
	projectsDirectory, information, err := current.Locate(projectsPath)
	if err != nil || information == nil || !information.IsDir() {
		return ProjectCreated{}, failures.New(failures.KindUnavailable, "The projects folder is not available right now.")
	}
	if err := validateNewName(current, projectsPath, name); err != nil {
		return ProjectCreated{}, err
	}
	properties, err := service.propertiesFromInput(current.Catalog, input, sidecar.Properties{ProjectID: domain.NewIdentifier()})
	if err != nil {
		return ProjectCreated{}, err
	}
	properties.Project = name
	content, err := sidecar.Render(properties)
	if err != nil {
		return ProjectCreated{}, failures.Wrap(failures.KindInvalidInput, failures.MessageOf(err), err)
	}

	relative := pathkeys.Join(projectsPath, name)
	staging := filepath.Join(projectsDirectory, atomicfile.StagingName())
	final := filepath.Join(projectsDirectory, name)
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	operationID, err := operations.Begin(operationCreateProject, current.WorkspaceID, "Create project "+name,
		createPayload{ProjectID: properties.ProjectID, Path: relative, Staging: filepath.Base(staging)},
		[]journal.Step{{Action: "publish", Source: filepath.Base(staging), Destination: relative, AfterHash: atomicfile.SHA256(content)}})
	if err != nil {
		return ProjectCreated{}, err
	}
	fail := func(cause error) (ProjectCreated, error) {
		_ = os.RemoveAll(staging)
		_ = operations.SetState(operationID, journal.StateFailed)
		return ProjectCreated{}, cause
	}
	if err := atomicfile.MakeDirectory(staging); err != nil {
		return fail(failures.Wrap(failures.KindUnavailable, "The project folder could not be created.", err))
	}
	if err := atomicfile.WriteNew(filepath.Join(staging, visibility.SidecarName), content); err != nil {
		return fail(failures.Wrap(failures.KindUnavailable, "The project properties could not be written.", err))
	}
	if err := atomicfile.WriteNew(filepath.Join(staging, HomepageName), []byte("# "+name+"\n")); err != nil {
		return fail(failures.Wrap(failures.KindUnavailable, "The first page could not be written.", err))
	}
	if err := atomicfile.MoveNoReplace(staging, final); err != nil {
		if err == atomicfile.ErrExists {
			return fail(failures.New(failures.KindNameTaken, "\""+name+"\" was created by something else in the meantime. Nothing was replaced."))
		}
		return fail(failures.Wrap(failures.KindUnavailable, "The project folder could not be published.", err))
	}
	_ = operations.SetState(operationID, journal.StatePublished)

	if err := service.enroll(current, relative, properties, content, input); err != nil {
		// The folder is published and stays: recovery enrolls it from its
		// sidecar. It is never rolled back by deleting it.
		return ProjectCreated{}, err
	}
	_ = operations.Mark(operationID, 1, journal.OutcomeDone, "")
	_ = operations.SetState(operationID, journal.StateComplete)
	operations.Note("project", "Created project "+name)

	project, err := loadProject(current.Catalog, properties.ProjectID)
	if err != nil {
		return ProjectCreated{}, err
	}
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{projectsPath}})
	service.changed("projects")
	return ProjectCreated{Project: project, FolderPath: relative, HomepagePath: pathkeys.Join(relative, HomepageName), OperationID: operationID}, nil
}

// propertiesFromInput turns the form into sidecar properties. The inline
// entity draft is validated here and created by enroll.
func (service *Service) propertiesFromInput(executor catalogrows.Executor, input ProjectInput, base sidecar.Properties) (sidecar.Properties, error) {
	properties := base
	properties.Project = strings.TrimSpace(input.Name)
	properties.Personal = input.Personal
	properties.Status, properties.Priority = input.Status, input.Priority
	properties.Tags, properties.Aliases = input.Tags, input.Aliases
	properties.Color, properties.Icon = input.Color, input.IconID
	properties.Ticket, properties.Repo = input.Ticket, input.Repo
	properties.Confluence = input.Confluence
	properties.Custom = input.Custom
	properties.OrgKey = ""
	switch {
	case input.NewEntity != nil && strings.TrimSpace(input.NewEntity.Name) != "":
		properties.OrgKey = sidecar.OrgKey(input.NewEntity.OrgKey)
		if properties.OrgKey == "" {
			properties.OrgKey = sidecar.OrgKey(input.NewEntity.Name)
		}
		if properties.OrgKey == "" {
			return properties, failures.New(failures.KindInvalidInput, "The entity name needs at least one letter or digit.")
		}
	case input.EntityID != "":
		if err := executor.QueryRow(`SELECT org_key FROM entities WHERE id = ?`, input.EntityID).Scan(&properties.OrgKey); err != nil {
			return properties, notFound(err, "The chosen entity no longer exists.")
		}
	}
	normalized := properties.Normalize()
	if err := normalized.Validate(); err != nil {
		return normalized, failures.Wrap(failures.KindInvalidInput, strings.TrimPrefix(err.Error(), sidecar.ErrInvalid.Error()+": "), err)
	}
	return normalized, nil
}

// enroll commits a project to the catalog from its root sidecar: the
// folder row, the project, its context, tags and aliases, in one
// transaction. Enrolling the same identifier again updates it in place.
func (service *Service) enroll(current *session.Session, relativePath string, properties sidecar.Properties, content []byte, input ProjectInput) error {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if input.NewEntity != nil && strings.TrimSpace(input.NewEntity.Name) != "" {
		draft := *input.NewEntity
		draft.ID = ""
		var existing string
		if err := transaction.QueryRow(`SELECT id FROM entities WHERE org_key = ?`, properties.OrgKey).Scan(&existing); err != nil {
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
	if err := applyToCatalog(transaction, current, relativePath, properties, content); err != nil {
		return err
	}
	return transaction.Commit()
}

// applyToCatalog mirrors a valid root sidecar into the catalog: the last
// valid sidecar of the root defines the project.
func applyToCatalog(executor catalogrows.Executor, current *session.Session, rootPath string, properties sidecar.Properties, content []byte) error {
	folderID, err := catalogrows.EnsureFolder(executor, rootPath, current.CaseSensitive)
	if err != nil {
		return err
	}
	entityID, err := ensureEntity(executor, properties.OrgKey, "")
	if err != nil {
		return err
	}
	custom, err := json.Marshal(properties.Custom)
	if err != nil {
		return err
	}
	hash := atomicfile.SHA256(content)
	// Another project may still hold this folder after a relink.
	if _, err := executor.Exec(`UPDATE projects SET root_folder_id = NULL, state = 'detached' WHERE root_folder_id = ? AND id <> ?`,
		folderID, properties.ProjectID); err != nil {
		return err
	}
	if _, err := executor.Exec(`INSERT INTO projects (id, root_folder_id, display_name, entity_id, personal, status, priority, color,
			icon_id, ticket, repo, confluence_space, custom_json, source_hash, snapshot, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'enrolled')
		ON CONFLICT (id) DO UPDATE SET root_folder_id = excluded.root_folder_id, display_name = excluded.display_name,
			entity_id = excluded.entity_id, personal = excluded.personal, status = excluded.status, priority = excluded.priority,
			color = excluded.color, icon_id = excluded.icon_id, ticket = excluded.ticket, repo = excluded.repo,
			confluence_space = excluded.confluence_space,
			custom_json = excluded.custom_json, source_hash = excluded.source_hash, snapshot = excluded.snapshot,
			state = 'enrolled', revision = projects.revision + 1`,
		properties.ProjectID, folderID, properties.Project, nullable(entityID), properties.Personal, properties.Status,
		nullable(properties.Priority), nullable(properties.Color), nullable(existingAsset(executor, properties.Icon)),
		nullable(properties.Ticket), nullable(properties.Repo), nullable(properties.Confluence), string(custom), hash, string(content)); err != nil {
		return err
	}
	if err := replaceRelations(executor, properties); err != nil {
		return err
	}
	var revision int
	if err := executor.QueryRow(`SELECT revision FROM projects WHERE id = ?`, properties.ProjectID).Scan(&revision); err != nil {
		return err
	}
	_, err = executor.Exec(`INSERT INTO folder_context (folder_id, project_id, sidecar_hash, applied_revision, state)
		VALUES (?, ?, ?, ?, 'current') ON CONFLICT (folder_id) DO UPDATE SET project_id = excluded.project_id,
		sidecar_hash = excluded.sidecar_hash, applied_revision = excluded.applied_revision, state = 'current'`,
		folderID, properties.ProjectID, hash, revision)
	return err
}

// existingAsset returns the asset key when the catalog has it; a sidecar
// may name an icon this catalog never received.
func existingAsset(executor catalogrows.Executor, identifier string) string {
	if identifier == "" {
		return ""
	}
	var found int
	if err := executor.QueryRow(`SELECT COUNT(*) FROM assets WHERE id = ?`, identifier).Scan(&found); err != nil || found == 0 {
		return ""
	}
	return identifier
}

func replaceRelations(executor catalogrows.Executor, properties sidecar.Properties) error {
	if _, err := executor.Exec(`DELETE FROM project_tags WHERE project_id = ?`, properties.ProjectID); err != nil {
		return err
	}
	for position, label := range properties.Tags {
		tagID, err := ensureTag(executor, label)
		if err != nil {
			return err
		}
		if tagID == "" {
			continue
		}
		if _, err := executor.Exec(`INSERT OR IGNORE INTO project_tags (project_id, tag_id, position) VALUES (?, ?, ?)`,
			properties.ProjectID, tagID, position); err != nil {
			return err
		}
	}
	if _, err := executor.Exec(`DELETE FROM project_aliases WHERE project_id = ?`, properties.ProjectID); err != nil {
		return err
	}
	for _, alias := range properties.Aliases {
		if _, err := executor.Exec(`INSERT OR IGNORE INTO project_aliases (project_id, alias, alias_key) VALUES (?, ?, ?)`,
			properties.ProjectID, alias, pathkeys.NameKey(alias)); err != nil {
			return err
		}
	}
	return nil
}

// propertiesOf rebuilds the sidecar properties of a project from the
// catalog, which holds the intent after a catalog edit.
func propertiesOf(project domain.Project) sidecar.Properties {
	properties := sidecar.Properties{
		Schema: sidecar.SchemaVersion, ProjectID: project.ID, Project: project.DisplayName, Personal: project.Personal,
		Status: project.Status, Priority: project.Priority, Color: project.ExplicitColor, Icon: project.IconID,
		Ticket: project.Ticket, Repo: project.Repo, Confluence: project.Confluence, Aliases: project.Aliases, Custom: project.Custom,
	}
	if project.Entity != nil {
		properties.OrgKey = project.Entity.OrgKey
	}
	for _, tag := range project.Tags {
		properties.Tags = append(properties.Tags, tag.Key)
	}
	return properties.Normalize()
}
