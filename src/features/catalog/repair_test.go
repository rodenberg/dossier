package catalog

import (
	"os"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/sidecar"
)

// renderedSidecar writes a managed sidecar by hand, as a folder that was set
// up on another device arrives.
func renderedSidecar(t *testing.T, dossier *sessiontest.Dossier, folder string, properties sidecar.Properties) sidecar.Properties {
	t.Helper()
	if properties.ProjectID == "" {
		properties.ProjectID = domain.NewIdentifier()
	}
	content, err := sidecar.Render(properties)
	if err != nil {
		t.Fatalf("rendering the sidecar of %s: %v", folder, err)
	}
	dossier.Write(sidecarOf(folder), string(content))
	return properties
}

func TestDiscoveryEnrollsManagedProjectFoldersOnly(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	managed := renderedSidecar(t, dossier, "projects/Managed", sidecar.Properties{Project: "Managed", OrgKey: "ppfa", Tags: []string{"finance"}, Personal: true})
	archived := renderedSidecar(t, dossier, "projects/#ARCHIVE/Old", sidecar.Properties{Project: "Old", Status: domain.StatusArchived})
	dossier.Mkdir("projects/Managed/Nested")
	// None of these is a project: no properties, a grouping folder, a place
	// outside the projects folder, the inbox, a hidden folder.
	dossier.Write("projects/Plain/index.md", "---\ntype: project\n---\n# Plain\n")
	dossier.Write("projects/Plain/Deeper/_index.md", "# A nested index\n")
	renderedSidecar(t, dossier, "projects/#POTENTIAL", sidecar.Properties{Project: "A grouping folder"})
	renderedSidecar(t, dossier, "projects/Plain/Deeper/Buried", sidecar.Properties{Project: "Buried"})
	renderedSidecar(t, dossier, "reference/Handbook", sidecar.Properties{Project: "Handbook"})
	renderedSidecar(t, dossier, "inbox/unknown/Dropped", sidecar.Properties{Project: "Dropped"})
	renderedSidecar(t, dossier, "projects/.hidden", sidecar.Properties{Project: "Hidden"})

	service.Reconcile(session, nil, true)

	projects, err := service.ProjectsOf(session)
	if err != nil || len(projects) != 2 || projects[0].ID != managed.ProjectID || projects[1].ID != archived.ProjectID {
		t.Fatalf("expected the two managed project folders by name, got %+v (%v)", projects, err)
	}
	first := projects[0]
	if first.RootPath != "projects/Managed" || !first.Personal || first.Company == nil || first.Company.Name != "PPFA" || first.Detached {
		t.Fatalf("the project was not rebuilt from its file: %+v", first)
	}
	requireStrings(t, "the rebuilt tags", tagLabelsOf(first), "Finance")
	if projects[1].RootPath != "projects/#ARCHIVE/Old" || projects[1].Status != domain.StatusArchived {
		t.Fatalf("a project inside a grouping folder was not enrolled where it is: %+v", projects[1])
	}
	requireSameSidecar(t, dossier, "projects/Managed/Nested", "projects/Managed")
	for _, untouched := range []string{"projects/Plain", "projects/Plain/Deeper"} {
		if dossier.Exists(sidecarOf(untouched)) {
			t.Fatalf("%s was given properties without being selected", untouched)
		}
	}

	// The tree draws tiles for project folders, by parent.
	roots, err := service.ProjectRoots(session, sessiontest.ProjectsPath)
	if err != nil || len(roots) != 1 || roots[session.Key("projects/Managed")].ID != managed.ProjectID {
		t.Fatalf("unexpected project tiles in the projects folder: %+v (%v)", roots, err)
	}
	grouped, err := service.ProjectRoots(session, "projects/#ARCHIVE")
	if err != nil || len(grouped) != 1 || grouped[session.Key("projects/#ARCHIVE/Old")].ID != archived.ProjectID {
		t.Fatalf("unexpected project tiles in the grouping folder: %+v (%v)", grouped, err)
	}

	// Which project a path belongs to.
	memberships := []struct {
		path        string
		isDirectory bool
		projectID   string
		isRoot      bool
	}{
		{"projects/Managed", true, managed.ProjectID, true},
		{"projects/Managed/index.md", false, managed.ProjectID, true},
		{"projects/Managed/Nested", true, managed.ProjectID, false},
		{"projects/Managed/Nested/Later/note.md", false, managed.ProjectID, false},
		{"projects/#ARCHIVE/Old/brief.md", false, archived.ProjectID, true},
		{"projects/#ARCHIVE", true, "", false},
		{"projects/Plain/index.md", false, "", false},
		{"projects", true, "", false},
		{"reference/Handbook", true, "", false},
		{"", true, "", false},
	}
	for _, membership := range memberships {
		context, err := service.ContextFor(session, membership.path, membership.isDirectory)
		if err != nil {
			t.Fatalf("reading the project of %q: %v", membership.path, err)
		}
		if membership.projectID == "" {
			if context != nil {
				t.Fatalf("%q must not belong to a project, got %+v", membership.path, context.Project)
			}
			continue
		}
		if context == nil || context.Project.ID != membership.projectID || context.IsRoot != membership.isRoot {
			t.Fatalf("unexpected project of %q: %+v", membership.path, context)
		}
	}

	// A second pass changes nothing and announces nothing.
	dossier.Events.Reset()
	before := sidecarContents(t, dossier, "projects/Managed", "projects/Managed/Nested", "projects/#ARCHIVE/Old")
	service.Reconcile(session, nil, true)
	requireUnchanged(t, dossier, before)
	if len(dossier.Events.Named(domain.EventCatalogChanged)) != 0 {
		t.Fatalf("a quiet reconciliation announced a change")
	}
}

// Files and sidecars rebuild project instances and the tags in use; an icon
// image cannot come back from Markdown.
func TestCatalogIsRebuiltFromTheFolder(t *testing.T) {
	original, service := openCatalog(t)
	company := mustSaveCompany(t, original, service, CompanyInput{Name: "Planned Parenthood", OrgKey: "ppfa", IsDefault: true})
	icon, err := service.SaveIcon(change(original), encoded(pngOf(t, solid(32, 32, red))))
	if err != nil {
		t.Fatalf("saving the icon: %v", err)
	}
	created := mustCreateProject(t, original, service, ProjectInput{Name: "Annual planning", CompanyID: company.ID, Personal: true,
		Tags: []string{"Finance", "Year End"}, IconID: icon.ID, Priority: "high", Aliases: []string{"AP"}, Custom: map[string]any{"fiscal_year": 2027}})
	original.Mkdir(created.FolderPath + "/Meetings")
	service.Reconcile(original.Session, nil, true)

	// Another catalog over the same folder, as after losing the database.
	rebuilt := sessiontest.New(t, sessiontest.AtRoot(original.Root))
	rebuiltService := NewService(rebuilt.Holder, rebuilt.Events, nil)
	if rebuilt.Count(`SELECT COUNT(*) FROM projects`) != 0 {
		t.Fatalf("the second catalog must start empty")
	}
	rebuiltService.Reconcile(rebuilt.Session, nil, true)

	project := mustProject(t, rebuiltService, created.Project.ID)
	if project.DisplayName != "Annual planning" || project.RootPath != created.FolderPath || !project.Personal || project.Priority != "high" {
		t.Fatalf("the project was not rebuilt: %+v", project)
	}
	requireStrings(t, "the rebuilt tag keys", tagKeysOf(project), "finance", "year-end")
	requireStrings(t, "the rebuilt tag labels", tagLabelsOf(project), "Finance", "Year end")
	requireStrings(t, "the rebuilt aliases", project.Aliases, "AP")
	if project.Company == nil || project.Company.OrgKey != "ppfa" || project.Company.IsDefault {
		t.Fatalf("the company link must be rebuilt, without a default selection: %+v", project.Company)
	}
	if project.IconID != "" || project.IconAddress != "" {
		t.Fatalf("an icon image cannot be rebuilt from Markdown, got %q", project.IconID)
	}
	if _, projectID := folderState(t, rebuilt, created.FolderPath+"/Meetings"); projectID != project.ID {
		t.Fatalf("the subfolder belongs to %q", projectID)
	}
	requireConverged(t, rebuilt, created.FolderPath, created.FolderPath+"/Meetings")
	if propertiesAt(t, rebuilt, created.FolderPath).ProjectID != created.Project.ID {
		t.Fatalf("the project file lost its identifier")
	}
}

func TestMissingProjectIsDetachedAndComesBack(t *testing.T) {
	const away = "reference/Moved away"
	// setup creates a project, then takes its folder out of the projects
	// folder behind the app's back.
	setup := func(t *testing.T) (*sessiontest.Dossier, *Service, domain.Project) {
		dossier, service := openCatalog(t)
		created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
		dossier.Mkdir(created.FolderPath + "/Meetings")
		dossier.Mkdir("reference")
		service.Reconcile(dossier.Session, nil, true)
		if err := os.Rename(dossier.Path(created.FolderPath), dossier.Path(away)); err != nil {
			t.Fatalf("moving the project folder away: %v", err)
		}
		dossier.Events.Reset()
		service.Reconcile(dossier.Session, nil, true)

		// The identity is kept; nothing is retired or recreated.
		detached := mustProject(t, service, created.Project.ID)
		if !detached.Detached || detached.DisplayName != "Annual planning" || dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 {
			t.Fatalf("a missing project must be detached, not retired: %+v", detached)
		}
		requireStrings(t, "the tags of the detached project", tagKeysOf(detached), "finance")
		if dossier.Exists(created.FolderPath) {
			t.Fatalf("a replacement folder was created for a missing project")
		}
		if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
			t.Fatalf("detaching a project must be announced")
		}
		return dossier, service, detached
	}

	t.Run("the folder returns where it was", func(t *testing.T) {
		dossier, service, project := setup(t)
		const root = "projects/Annual planning"
		before := dossier.Read(sidecarOf(away))
		if err := os.Rename(dossier.Path(away), dossier.Path(root)); err != nil {
			t.Fatalf("moving the project folder back: %v", err)
		}
		service.Reconcile(dossier.Session, nil, true)
		back := mustProject(t, service, project.ID)
		if back.Detached || back.RootPath != root || dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 {
			t.Fatalf("the project did not come back with its folder: %+v", back)
		}
		if duplicates := service.Duplicates(); len(duplicates) != 0 {
			t.Fatalf("a returning folder was flagged as a copy of itself: %+v", duplicates)
		}
		if dossier.Read(sidecarOf(root)) != before {
			t.Fatalf("the returning project file was rewritten")
		}
		if context, err := service.ContextFor(dossier.Session, root+"/Meetings", true); err != nil || context == nil || context.Project.ID != project.ID {
			t.Fatalf("the subfolder lost its project: %+v (%v)", context, err)
		}
	})

	t.Run("properties saved meanwhile are written when it is found", func(t *testing.T) {
		dossier, service, project := setup(t)
		input := formOf(project)
		input.Status = domain.StatusDone
		input.Tags = []string{"Finance", "Reporting"}
		_, err := service.SaveProperties(change(dossier), project.ID, input)
		requireKind(t, err, failures.KindUnavailable)
		if saved := mustProject(t, service, project.ID); saved.Status != domain.StatusDone || !saved.Detached {
			t.Fatalf("the properties must be saved while the folder is missing: %+v", saved)
		}
		if propertiesAt(t, dossier, away).Status != domain.StatusActive {
			t.Fatalf("a folder outside the projects folder was written")
		}

		// It is found again under another name.
		const found = "projects/Planning 2027"
		if err := os.Rename(dossier.Path(away), dossier.Path(found)); err != nil {
			t.Fatalf("moving the project folder back: %v", err)
		}
		service.Reconcile(dossier.Session, nil, true)
		back := mustProject(t, service, project.ID)
		if back.Detached || back.RootPath != found || back.Status != domain.StatusDone {
			t.Fatalf("the saved properties were lost when the folder was found: %+v", back)
		}
		requireStrings(t, "the saved tags", tagKeysOf(back), "finance", "reporting")
		requireConverged(t, dossier, found, found+"/Meetings")
		if written := propertiesAt(t, dossier, found+"/Meetings"); written.Status != domain.StatusDone || !sameStrings(written.Tags, []string{"finance", "reporting"}) {
			t.Fatalf("the saved properties were not written: %+v", written)
		}
	})

	t.Run("a file edited while it was away is taken in", func(t *testing.T) {
		dossier, service, project := setup(t)
		document := documentAt(t, dossier, away)
		if err := document.Set(sidecar.FieldStatus, domain.StatusOnHold); err != nil {
			t.Fatalf("editing the status: %v", err)
		}
		edited, err := document.Bytes()
		if err != nil {
			t.Fatalf("rendering the edited file: %v", err)
		}
		dossier.Write(sidecarOf(away), string(edited))
		const root = "projects/Annual planning"
		if err := os.Rename(dossier.Path(away), dossier.Path(root)); err != nil {
			t.Fatalf("moving the project folder back: %v", err)
		}
		service.Reconcile(dossier.Session, nil, true)
		back := mustProject(t, service, project.ID)
		if back.Detached || back.Status != domain.StatusOnHold {
			t.Fatalf("the edit made while the folder was away was not taken in: %+v", back)
		}
		requireConverged(t, dossier, root, root+"/Meetings")
	})
}
