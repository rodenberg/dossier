package catalog

import (
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/sidecar"
)

// The example of the plan: one more tag on a project with four subfolders
// changes five sidecars and no body text, and a subfolder added later
// inherits both tags.
func TestPreviewAndSaveFollowTheExampleOfThePlan(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
	root := created.FolderPath
	folders := []string{root, root + "/Budget", root + "/Meetings", root + "/Meetings/Board", root + "/Research"}
	for _, folder := range folders[1:] {
		dossier.Mkdir(folder)
	}
	service.Reconcile(session, nil, true)
	const homepage = "# Annual planning\n\nThe brief, with #finance in prose.\n"
	dossier.Write(created.HomepagePath, homepage)
	before := sidecarContents(t, dossier, folders...)

	input := formOf(mustProject(t, service, created.Project.ID))
	input.Tags = []string{"Finance", "Reporting"}
	input.NewCompany = &CompanyInput{Name: "Acme Corp"}
	preview, err := service.PreviewProperties(created.Project.ID, input)
	if err != nil {
		t.Fatalf("previewing the save: %v", err)
	}
	wanted := []FieldChange{
		{Field: sidecar.FieldOrg, Label: "Company", From: "Unassigned", To: "Acme Corp"},
		{Field: sidecar.FieldTags, Label: "Tags", From: "Finance", To: "Finance, Reporting"},
	}
	if len(preview.Changes) != len(wanted) {
		t.Fatalf("unexpected changed fields: %+v", preview.Changes)
	}
	for index, change := range wanted {
		if preview.Changes[index] != change {
			t.Fatalf("change %d: got %+v, wanted %+v", index, preview.Changes[index], change)
		}
	}
	if preview.FolderCount != len(folders) || preview.AffectedFolders != len(folders) || len(preview.Conflicts) != 0 ||
		preview.RootChanged || preview.ProjectPath != root {
		t.Fatalf("unexpected propagation scope: %+v", preview)
	}
	// A preview writes nothing and creates no draft.
	requireUnchanged(t, dossier, before)
	if dossier.Count(`SELECT COUNT(*) FROM tags`) != 1 || dossier.Count(`SELECT COUNT(*) FROM companies`) != 0 {
		t.Fatalf("the preview created its drafts")
	}
	if count, err := service.FolderCount(created.Project.ID); err != nil || count != len(folders) {
		t.Fatalf("unexpected affected folder count %d (%v)", count, err)
	}

	summary := mustSaveProperties(t, dossier, service, created.Project.ID, input)
	if !summary.Complete || summary.Rewritten != len(folders) || summary.Folders != len(folders) {
		t.Fatalf("five sidecars must change: %+v", summary)
	}
	if dossier.Read(created.HomepagePath) != homepage {
		t.Fatalf("the save changed body text")
	}
	project := mustProject(t, service, created.Project.ID)
	requireStrings(t, "the tag labels", tagLabelsOf(project), "Finance", "Reporting")
	if project.Company == nil || project.Company.Name != "Acme Corp" {
		t.Fatalf("the inline company was not created: %+v", project.Company)
	}

	// A subfolder added tomorrow inherits both tags.
	const tomorrow = "projects/Annual planning/Meetings/Tomorrow"
	dossier.Mkdir(tomorrow)
	service.Reconcile(session, []string{root + "/Meetings"}, false)
	requireSameSidecar(t, dossier, tomorrow, root+"/Meetings")
	requireStrings(t, "the tags of the new folder", propertiesAt(t, dossier, tomorrow).Tags, "finance", "reporting")

	// The preview names what stands in the way and what changed on disk.
	const corrupted = "---\nproject: [never closed\n---\n"
	dossier.Write(sidecarOf(root+"/Budget"), corrupted)
	edited := strings.Replace(dossier.Read(sidecarOf(root)), "status: active\n", "status: done\n", 1)
	dossier.Write(sidecarOf(root), edited)
	input = formOf(project)
	input.Priority = "low"
	preview, err = service.PreviewProperties(created.Project.ID, input)
	if err != nil {
		t.Fatalf("previewing the save: %v", err)
	}
	if !preview.RootChanged || len(preview.Conflicts) != 1 || preview.Conflicts[0].FolderPath != root+"/Budget" || preview.Conflicts[0].Reason != actionInvalid {
		t.Fatalf("the preview must show the changed project file and the invalid folder: %+v", preview)
	}
	if dossier.Read(sidecarOf(root+"/Budget")) != corrupted || dossier.Read(sidecarOf(root)) != edited {
		t.Fatalf("the preview wrote to the folder")
	}
}

func TestSavePropertiesGuardsAndValidation(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
	root := created.FolderPath
	dossier.Mkdir(root + "/Meetings")
	service.Reconcile(session, nil, true)
	project := mustProject(t, service, created.Project.ID)
	before := sidecarContents(t, dossier, root, root+"/Meetings")

	invalid := []struct {
		label string
		edit  func(input *ProjectInput)
	}{
		{"empty name", func(input *ProjectInput) { input.Name = "  " }},
		{"unknown status", func(input *ProjectInput) { input.Status = "someday" }},
		{"unknown priority", func(input *ProjectInput) { input.Priority = "urgent" }},
		{"color that is not a hex value", func(input *ProjectInput) { input.Color = "teal" }},
		{"custom property with a built-in name", func(input *ProjectInput) { input.Custom = map[string]any{"status": "late"} }},
		{"custom property that is not a scalar or a list of text", func(input *ProjectInput) {
			input.Custom = map[string]any{"owner": map[string]any{"name": "Dana"}}
		}},
		{"company without letters or digits", func(input *ProjectInput) { input.NewCompany = &CompanyInput{Name: "!!!"} }},
	}
	for _, scenario := range invalid {
		t.Run(scenario.label, func(t *testing.T) {
			input := formOf(project)
			scenario.edit(&input)
			_, err := service.SaveProperties(change(dossier), project.ID, input)
			requireKind(t, err, failures.KindInvalidInput)
			_, err = service.PreviewProperties(project.ID, input)
			requireKind(t, err, failures.KindInvalidInput)
			requireUnchanged(t, dossier, before)
			if mustProject(t, service, project.ID).Revision != project.Revision {
				t.Fatalf("a refused save changed the project")
			}
		})
	}
	t.Run("company that no longer exists", func(t *testing.T) {
		input := formOf(project)
		input.CompanyID = "no-such-company"
		_, err := service.SaveProperties(change(dossier), project.ID, input)
		requireKind(t, err, failures.KindNotFound)
	})
	t.Run("project that no longer exists", func(t *testing.T) {
		_, err := service.SaveProperties(change(dossier), "no-such-project", formOf(project))
		requireKind(t, err, failures.KindNotFound)
	})
	t.Run("stale revision", func(t *testing.T) {
		input := formOf(project)
		input.Status = domain.StatusDone
		_, err := service.SaveProperties(domain.Mutation{WorkspaceID: session.WorkspaceID, ExpectedRevision: project.Revision + 1}, project.ID, input)
		requireKind(t, err, failures.KindRevisionConflict)
		requireUnchanged(t, dossier, before)
	})

	// The display name changes; the folder and the first heading do not.
	input := formOf(project)
	input.Name = "Annual plan 2027"
	input.Aliases = []string{"Annual plan", " annual PLAN ", "AP"}
	input.Custom = map[string]any{"fiscal_year": 2027, "reviewed": true, "owners": []any{"Dana", "Sam"}}
	input.Repo, input.Ticket, input.Color = "~/Work/example", "EXAMPLE-42", "#C0443A"
	request := domain.Mutation{WorkspaceID: session.WorkspaceID, ExpectedRevision: project.Revision, IdempotencyKey: "rename-display-name"}
	summary, err := service.SaveProperties(request, project.ID, input)
	if err != nil || !summary.Complete || summary.Rewritten != 2 {
		t.Fatalf("saving the properties: %+v (%v)", summary, err)
	}
	renamed := mustProject(t, service, project.ID)
	if renamed.DisplayName != "Annual plan 2027" || renamed.RootPath != root || renamed.Revision != project.Revision+1 {
		t.Fatalf("unexpected project after the rename: %+v", renamed)
	}
	requireStrings(t, "the aliases", renamed.Aliases, "Annual plan", "AP")
	if renamed.Color != "#C0443A" || renamed.ExplicitColor != "#C0443A" || renamed.Repo != "~/Work/example" || renamed.Ticket != "EXAMPLE-42" {
		t.Fatalf("unexpected optional fields: %+v", renamed)
	}
	if !dossier.Exists(root) || dossier.Read(created.HomepagePath) != homepageOf("Annual planning") {
		t.Fatalf("changing the display name touched the folder or the heading")
	}
	written := dossier.Read(sidecarOf(root + "/Meetings"))
	for _, line := range []string{`project: "Annual plan 2027"` + "\n", `color: "#C0443A"` + "\n", "custom:\n", "  fiscal_year: 2027\n", "  reviewed: true\n",
		"aliases:\n  - \"Annual plan\"\n  - \"AP\"\n", `repo: "~/Work/example"` + "\n", `ticket: "EXAMPLE-42"` + "\n"} {
		if !strings.Contains(written, line) {
			t.Fatalf("the sidecar lacks %q:\n%s", line, written)
		}
	}
	// The same request again returns the first result and writes nothing.
	afterRename := sidecarContents(t, dossier, root, root+"/Meetings")
	repeated, err := service.SaveProperties(request, project.ID, input)
	if err != nil || repeated.OperationID != summary.OperationID {
		t.Fatalf("the repeated request ran again: %+v (%v)", repeated, err)
	}
	// Loading the form and saving it unchanged is not a change either.
	unchanged := mustSaveProperties(t, dossier, service, project.ID, formOf(renamed))
	if unchanged.Rewritten+unchanged.Created != 0 || mustProject(t, service, project.ID).Revision != renamed.Revision {
		t.Fatalf("saving the form as loaded changed the project: %+v", unchanged)
	}
	requireUnchanged(t, dossier, afterRename)

	// A project file edited on disk since the form was loaded is not
	// overwritten: the form is stale.
	edited := strings.Replace(afterRename[root], "status: active\n", "status: done\n", 1)
	dossier.Write(sidecarOf(root), edited)
	stale := formOf(renamed)
	stale.Priority = "high"
	_, err = service.SaveProperties(change(dossier), project.ID, stale)
	requireKind(t, err, failures.KindSourceChanged)
	if dossier.Read(sidecarOf(root)) != edited || mustProject(t, service, project.ID).Priority != "" {
		t.Fatalf("a stale form overwrote an edit made on disk")
	}
	service.Reconcile(session, nil, true)
	if mustProject(t, service, project.ID).Status != domain.StatusDone {
		t.Fatalf("the edit made on disk was not taken in")
	}

	// A project file of a newer schema is never downgraded by a save.
	newer := strings.Replace(dossier.Read(sidecarOf(root)), "notebook_schema: 1\n", "notebook_schema: 2\n", 1)
	dossier.Write(sidecarOf(root), newer)
	fresh := formOf(mustProject(t, service, project.ID))
	fresh.Priority = "high"
	_, err = service.SaveProperties(change(dossier), project.ID, fresh)
	requireKind(t, err, failures.KindConflict)
	if dossier.Read(sidecarOf(root)) != newer || mustProject(t, service, project.ID).Priority != "" {
		t.Fatalf("a file of a newer schema was changed by a save")
	}
	if conflicts, err := service.Conflicts(project.ID); err != nil || len(conflicts) != 1 || conflicts[0].FolderPath != root {
		t.Fatalf("the project file must be listed as needing attention: %+v (%v)", conflicts, err)
	}
}

func TestSavePropertiesNeedsAWritableDossier(t *testing.T) {
	dossier, service := openCatalog(t, sessiontest.ReadOnly())
	properties := sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Garden"}
	content, err := sidecar.Render(properties)
	if err != nil {
		t.Fatalf("rendering a sidecar: %v", err)
	}
	dossier.Write(sidecarOf("projects/Garden"), string(content))
	dossier.Mkdir("projects/Garden/Beds")

	// A read-only session learns the project and writes nothing to the folder.
	service.Reconcile(dossier.Session, nil, true)
	project := mustProject(t, service, properties.ProjectID)
	if project.RootPath != "projects/Garden" || dossier.Exists(sidecarOf("projects/Garden/Beds")) {
		t.Fatalf("unexpected discovery on a read-only dossier: %+v", project)
	}
	input := formOf(project)
	input.Status = domain.StatusDone
	_, err = service.SaveProperties(change(dossier), project.ID, input)
	requireKind(t, err, failures.KindReadOnly)
	_, err = service.RetryPropagation(change(dossier), project.ID)
	requireKind(t, err, failures.KindReadOnly)
	_, err = service.ResolveConflict(change(dossier), "projects/Garden/Beds", ResolveRestore)
	requireKind(t, err, failures.KindReadOnly)
	_, err = service.SaveTag(change(dossier), TagInput{Label: "Finance"})
	requireKind(t, err, failures.KindReadOnly)
	_, err = service.SaveCompany(change(dossier), CompanyInput{Name: "PPFA"})
	requireKind(t, err, failures.KindReadOnly)
	if dossier.Read(sidecarOf("projects/Garden")) != string(content) {
		t.Fatalf("a read-only session rewrote a project file")
	}
}

func TestResolveConflictRestoresOrAppliesToProject(t *testing.T) {
	// setup creates a project with two subfolders, one of which then has a
	// managed value and a key of its own edited by hand.
	setup := func(t *testing.T) (*sessiontest.Dossier, *Service, domain.Project, string, string) {
		dossier, service := openCatalog(t)
		created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
		meetings, research := created.FolderPath+"/Meetings", created.FolderPath+"/Research"
		dossier.Mkdir(meetings)
		dossier.Mkdir(research)
		service.Reconcile(dossier.Session, nil, true)
		edited := strings.Replace(dossier.Read(sidecarOf(meetings)), "status: active\n", "status: on-hold\n", 1)
		dossier.Write(sidecarOf(meetings), edited)
		edited = withLocalContent(t, dossier, meetings, "agenda_owner: Sam\n", "")

		service.Reconcile(dossier.Session, nil, true)
		if dossier.Read(sidecarOf(meetings)) != edited {
			t.Fatalf("an edit made in the folder was overwritten:\n%s", dossier.Read(sidecarOf(meetings)))
		}
		conflicts, err := service.Conflicts(created.Project.ID)
		if err != nil || len(conflicts) != 1 || conflicts[0].FolderPath != meetings || conflicts[0].Reason != actionConflict ||
			!sameStrings(conflicts[0].Differences, []string{sidecar.FieldStatus}) {
			t.Fatalf("the edited folder must be listed with its difference: %+v (%v)", conflicts, err)
		}
		context, err := service.ProjectOf(meetings, true)
		if err != nil || context == nil || context.State != stateConflict || context.Project.ID != created.Project.ID {
			t.Fatalf("the folder must show its conflict: %+v (%v)", context, err)
		}
		return dossier, service, mustProject(t, service, created.Project.ID), meetings, research
	}

	t.Run("a later save still does not overwrite it", func(t *testing.T) {
		dossier, service, project, meetings, research := setup(t)
		edited := dossier.Read(sidecarOf(meetings))
		input := formOf(project)
		input.Tags = []string{"Finance", "Reporting"}
		summary := mustSaveProperties(t, dossier, service, project.ID, input)
		if summary.Complete || len(summary.Conflicts) != 1 || summary.Conflicts[0].FolderPath != meetings ||
			!sameStrings(summary.Conflicts[0].Differences, []string{sidecar.FieldStatus, sidecar.FieldTags}) {
			t.Fatalf("the folder must stay in conflict: %+v", summary)
		}
		if dossier.Read(sidecarOf(meetings)) != edited {
			t.Fatalf("the save overwrote the edit")
		}
		requireConverged(t, dossier, project.RootPath, research)
	})

	t.Run("restore inherited", func(t *testing.T) {
		dossier, service, project, meetings, research := setup(t)
		summary, err := service.ResolveConflict(change(dossier), meetings, ResolveRestore)
		if err != nil || !summary.Complete || len(summary.Conflicts) != 0 {
			t.Fatalf("restoring the inherited values: %+v (%v)", summary, err)
		}
		requireConverged(t, dossier, project.RootPath, meetings, research)
		if propertiesAt(t, dossier, meetings).Status != domain.StatusActive || !strings.Contains(dossier.Read(sidecarOf(meetings)), "agenda_owner: Sam\n") {
			t.Fatalf("the folder must take the project values and keep its own key:\n%s", dossier.Read(sidecarOf(meetings)))
		}
		if after := mustProject(t, service, project.ID); after.Status != domain.StatusActive || after.Revision != project.Revision {
			t.Fatalf("restoring a folder changed the project: %+v", after)
		}
		if state, _ := folderState(t, dossier, meetings); state != stateCurrent {
			t.Fatalf("the folder is recorded as %q", state)
		}
	})

	t.Run("apply to project", func(t *testing.T) {
		dossier, service, project, meetings, research := setup(t)
		edited := dossier.Read(sidecarOf(meetings))
		dossier.Events.Reset()
		summary, err := service.ResolveConflict(change(dossier), meetings, ResolveApply)
		if err != nil || !summary.Complete || len(summary.Conflicts) != 0 || summary.Rewritten != 2 {
			t.Fatalf("applying the folder values to the project: %+v (%v)", summary, err)
		}
		after := mustProject(t, service, project.ID)
		if after.Status != domain.StatusOnHold || after.Revision <= project.Revision || !sameStrings(tagKeysOf(after), []string{"finance"}) {
			t.Fatalf("the project did not take the folder values: %+v", after)
		}
		requireConverged(t, dossier, project.RootPath, meetings, research)
		if propertiesAt(t, dossier, research).Status != domain.StatusOnHold {
			t.Fatalf("the other folders did not follow")
		}
		if dossier.Read(sidecarOf(meetings)) != edited {
			t.Fatalf("the folder that was applied must stay as it is")
		}
		if _, found := documentAt(t, dossier, project.RootPath).Value("agenda_owner"); found {
			t.Fatalf("a key of the folder leaked into the project file")
		}
		if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
			t.Fatalf("the change of the project must be announced")
		}
		// Nothing left to do.
		before := sidecarContents(t, dossier, project.RootPath, meetings, research)
		service.Reconcile(dossier.Session, nil, true)
		requireUnchanged(t, dossier, before)
	})

	t.Run("refused choices change nothing", func(t *testing.T) {
		dossier, service, project, meetings, _ := setup(t)
		edited := dossier.Read(sidecarOf(meetings))
		_, err := service.ResolveConflict(change(dossier), meetings, "overwrite")
		requireKind(t, err, failures.KindInvalidInput)
		dossier.Mkdir("reference/Library")
		dossier.Write("reference/Library/_.md", edited)
		_, err = service.ResolveConflict(change(dossier), "reference/Library", ResolveRestore)
		requireKind(t, err, failures.KindNotFound)

		const corrupted = "---\nproject: [never closed\n---\n"
		dossier.Write(sidecarOf(meetings), corrupted)
		for _, choice := range []string{ResolveRestore, ResolveApply} {
			_, err = service.ResolveConflict(change(dossier), meetings, choice)
			requireKind(t, err, failures.KindConflict)
		}
		if dossier.Read(sidecarOf(meetings)) != corrupted || mustProject(t, service, project.ID).Revision != project.Revision {
			t.Fatalf("a refused choice changed the folder or the project")
		}
	})
}
