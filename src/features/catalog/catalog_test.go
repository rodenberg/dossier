package catalog

import (
	"bytes"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/sidecar"
)

func TestA06CreateProjectWithCompanyTagsAndIcon(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	company := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA", Color: "#4A55D9", IsDefault: true})
	icon, err := service.SaveIcon(change(dossier), encoded(pngOf(t, solid(64, 64, red))))
	if err != nil {
		t.Fatalf("saving the icon: %v", err)
	}
	dossier.Events.Reset()

	created := mustCreateProject(t, dossier, service, ProjectInput{
		Name: "  Annual planning  ", CompanyID: company.ID, Personal: true, Tags: []string{"Finance", "Reporting"}, IconID: icon.ID,
	})

	const root = "projects/Annual planning"
	if created.FolderPath != root || created.HomepagePath != root+"/index.md" || created.OperationID == "" {
		t.Fatalf("unexpected result paths: %+v", created)
	}
	if dossier.Read(created.HomepagePath) != homepageOf("Annual planning") {
		t.Fatalf("the homepage does not start with the project name: %q", dossier.Read(created.HomepagePath))
	}
	requireStrings(t, "the project folder", entryNames(t, dossier, root), "_.md", "index.md")
	requireStrings(t, "the projects folder", entryNames(t, dossier, sessiontest.ProjectsPath), "Annual planning")

	// The properties are in the hidden sidecar, in the form of the contract.
	if session.Rules().Eligible(sidecarOf(root), false) || !session.Rules().Internal(sidecarOf(root), false) {
		t.Fatalf("the sidecar must be internal, never ordinary content")
	}
	written := dossier.Read(sidecarOf(root))
	for _, line := range []string{
		"notebook_schema: 1\n", `project_id: "` + created.Project.ID + `"` + "\n", `project: "Annual planning"` + "\n",
		`org: "[[ppfa]]"` + "\n", "personal: true\n", "status: active\n", `icon: "` + icon.ID + `"` + "\n",
	} {
		if !strings.Contains(written, line) {
			t.Fatalf("the sidecar lacks %q:\n%s", line, written)
		}
	}
	properties := propertiesAt(t, dossier, root)
	requireStrings(t, "the sidecar tags", properties.Tags, "finance", "reporting")
	if properties.Priority != "" || properties.Color != "" {
		t.Fatalf("defaults must be omitted, got priority %q and color %q", properties.Priority, properties.Color)
	}

	requireAssociations := func(project domain.Project) {
		t.Helper()
		if project.ID != created.Project.ID || project.DisplayName != "Annual planning" || project.RootPath != root || project.Detached {
			t.Fatalf("unexpected project identity: %+v", project)
		}
		if !project.Personal || project.Status != domain.StatusActive || project.Priority != "" {
			t.Fatalf("unexpected personal, status or priority: %+v", project)
		}
		if project.Company == nil || project.Company.ID != company.ID {
			t.Fatalf("the project lost its company: %+v", project.Company)
		}
		if project.Color != "#4A55D9" || project.ExplicitColor != "" {
			t.Fatalf("the color must default to the company color, got %q (explicit %q)", project.Color, project.ExplicitColor)
		}
		if project.IconID != icon.ID || project.IconAddress != icon.Address || project.Initial != "A" {
			t.Fatalf("unexpected icon: %q at %q, initial %q", project.IconID, project.IconAddress, project.Initial)
		}
		requireStrings(t, "the tag keys", tagKeysOf(project), "finance", "reporting")
		requireStrings(t, "the tag labels", tagLabelsOf(project), "Finance", "Reporting")
	}
	requireAssociations(created.Project)
	requireAssociations(mustProject(t, service, created.Project.ID))

	trees := dossier.Events.Named(domain.EventTreeChanged)
	if len(trees) != 1 || !sameStrings(trees[0].Payload.(domain.TreeChangedEvent).Folders, []string{sessiontest.ProjectsPath}) {
		t.Fatalf("the projects folder must be refreshed once, got %+v", trees)
	}
	if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
		t.Fatalf("creating a project must announce a catalog change")
	}

	// A restart: recovery and a full reconciliation leave everything alone.
	restarted := NewService(dossier.Holder, dossier.Events, nil)
	restarted.Recover(session)
	restarted.Reconcile(session, nil, true)
	requireAssociations(mustProject(t, restarted, created.Project.ID))
	if dossier.Read(sidecarOf(root)) != written || dossier.Read(created.HomepagePath) != homepageOf("Annual planning") {
		t.Fatalf("a restart rewrote the project files")
	}
	if dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 || dossier.Count(`SELECT COUNT(*) FROM assets`) != 1 {
		t.Fatalf("a restart changed the number of projects or icons")
	}
	if operationState(t, dossier, created.OperationID) != journal.StateComplete {
		t.Fatalf("the creation must be recorded as complete")
	}

	// Changing the default affects future projects only.
	other := mustSaveCompany(t, dossier, service, CompanyInput{Name: "CX", IsDefault: true})
	if project := mustProject(t, service, created.Project.ID); project.Company == nil || project.Company.ID != company.ID {
		t.Fatalf("changing the default company reassigned the project to %+v", project.Company)
	}
	if !other.IsDefault || dossier.Count(`SELECT COUNT(*) FROM companies WHERE is_default = 1`) != 1 {
		t.Fatalf("exactly one company must be the default")
	}
	if dossier.Read(sidecarOf(root)) != written {
		t.Fatalf("changing the default company rewrote the project file")
	}
}

func TestCreateProjectRejectsCollisionsAndReservedNames(t *testing.T) {
	dossier, service := openCatalog(t)
	mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning"})
	mustCreateProject(t, dossier, service, ProjectInput{Name: "Café"})
	dossier.Write("projects/Loose notes", "a file, not a folder")
	const tooLong = 256

	rejected := []struct {
		label  string
		name   string
		wanted failures.Kind
	}{
		{"empty", "", failures.KindNameInvalid},
		{"only spaces", "   ", failures.KindNameInvalid},
		{"forward slash", "Plans/2027", failures.KindNameInvalid},
		{"backslash", `Plans\2027`, failures.KindNameInvalid},
		{"current folder segment", ".", failures.KindNameInvalid},
		{"parent folder segment", "..", failures.KindNameInvalid},
		{"leading period", ".plans", failures.KindNameInvalid},
		{"tab", "Plans\t2027", failures.KindNameInvalid},
		{"null byte", "Plans\x002027", failures.KindNameInvalid},
		{"sidecar name", "_.md", failures.KindNameInvalid},
		{"sidecar name in another case", "_.MD", failures.KindNameInvalid},
		{"root database", "index.db", failures.KindNameInvalid},
		{"content database", "content.db", failures.KindNameInvalid},
		{"ignored by the rules", "node_modules", failures.KindNameInvalid},
		{"longer than the file system allows", strings.Repeat("x", tooLong), failures.KindNameInvalid},
		{"same name", "Annual planning", failures.KindNameTaken},
		{"same name after trimming", "  Annual planning ", failures.KindNameTaken},
		{"other case", "ANNUAL Planning", failures.KindNameTaken},
		{"other Unicode form", "Cafe\u0301", failures.KindNameTaken},
		{"name of an existing file", "loose NOTES", failures.KindNameTaken},
	}
	entriesBefore := entryNames(t, dossier, sessiontest.ProjectsPath)
	for _, scenario := range rejected {
		t.Run(scenario.label, func(t *testing.T) {
			_, err := service.CreateProject(change(dossier), ProjectInput{Name: scenario.name})
			requireKind(t, err, scenario.wanted)
			check, err := service.CheckProjectName(scenario.name)
			if err != nil {
				t.Fatalf("checking the name: %v", err)
			}
			if check.Valid || check.Message == "" {
				t.Fatalf("the name field must refuse %q with a message, got %+v", scenario.name, check)
			}
			requireStrings(t, "the projects folder", entryNames(t, dossier, sessiontest.ProjectsPath), entriesBefore...)
			if dossier.Count(`SELECT COUNT(*) FROM projects`) != 2 {
				t.Fatalf("a refused name must not leave a project record")
			}
		})
	}

	// Existing spellings are kept as typed: nothing is turned into a slug.
	accepted := []string{"[ES-785] Data Warehouse", "Q3 → Q4 hand-off", "計画 2027", "Budget (draft) & notes"}
	for _, name := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			check, err := service.CheckProjectName("  " + name + " ")
			if err != nil || !check.Valid || check.FolderPath != "projects/"+name || check.HomepagePath != "projects/"+name+"/index.md" {
				t.Fatalf("the name field must accept %q and show its paths, got %+v (%v)", name, check, err)
			}
			created := mustCreateProject(t, dossier, service, ProjectInput{Name: "  " + name + " "})
			if created.FolderPath != "projects/"+name || created.Project.DisplayName != name {
				t.Fatalf("the name was changed: %+v", created)
			}
			if dossier.Read(created.HomepagePath) != homepageOf(name) {
				t.Fatalf("unexpected homepage %q", dossier.Read(created.HomepagePath))
			}
			found := false
			for _, entry := range entryNames(t, dossier, sessiontest.ProjectsPath) {
				found = found || entry == name
			}
			if !found {
				t.Fatalf("no folder is spelled %q in %q", name, entryNames(t, dossier, sessiontest.ProjectsPath))
			}
		})
	}
}

func TestCreateProjectNeedsAWritableDossierAndItsProjectsFolder(t *testing.T) {
	t.Run("read-only dossier", func(t *testing.T) {
		dossier, service := openCatalog(t, sessiontest.ReadOnly())
		_, err := service.CreateProject(change(dossier), ProjectInput{Name: "Annual planning"})
		requireKind(t, err, failures.KindReadOnly)
		requireStrings(t, "the projects folder", entryNames(t, dossier, sessiontest.ProjectsPath))
	})
	t.Run("another dossier is open", func(t *testing.T) {
		dossier, service := openCatalog(t)
		_, err := service.CreateProject(domain.Mutation{WorkspaceID: "previous-dossier"}, ProjectInput{Name: "Annual planning"})
		requireKind(t, err, failures.KindStaleSession)
		requireStrings(t, "the projects folder", entryNames(t, dossier, sessiontest.ProjectsPath))
	})
	t.Run("missing projects folder is never recreated", func(t *testing.T) {
		dossier, service := openCatalog(t)
		if err := os.Remove(dossier.Path(sessiontest.ProjectsPath)); err != nil {
			t.Fatalf("removing the projects folder: %v", err)
		}
		_, err := service.CreateProject(change(dossier), ProjectInput{Name: "Annual planning"})
		requireKind(t, err, failures.KindUnavailable)
		if dossier.Exists(sessiontest.ProjectsPath) {
			t.Fatalf("a replacement projects folder was created")
		}
	})
	t.Run("repeated request runs once", func(t *testing.T) {
		dossier, service := openCatalog(t)
		request := change(dossier)
		request.IdempotencyKey = "create-annual-planning"
		first, err := service.CreateProject(request, ProjectInput{Name: "Annual planning"})
		if err != nil {
			t.Fatalf("creating the project: %v", err)
		}
		second, err := service.CreateProject(request, ProjectInput{Name: "Annual planning"})
		if err != nil {
			t.Fatalf("repeating the request: %v", err)
		}
		if second.Project.ID != first.Project.ID || dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 {
			t.Fatalf("the repeated request created another project")
		}
	})
	t.Run("inline company and tags are created on submit", func(t *testing.T) {
		dossier, service := openCatalog(t)
		if _, err := service.CreateProject(change(dossier), ProjectInput{Name: "Bad/name",
			NewCompany: &CompanyInput{Name: "Acme Corp"}, Tags: []string{"Draft"}}); err == nil {
			t.Fatalf("the name must be refused")
		}
		if dossier.Count(`SELECT COUNT(*) FROM companies`) != 0 || dossier.Count(`SELECT COUNT(*) FROM tags`) != 0 {
			t.Fatalf("a refused form created its drafts")
		}
		created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Launch",
			NewCompany: &CompanyInput{Name: "Acme Corp", Color: "#C0443A"}, Tags: []string{"Draft"}})
		if created.Project.Company == nil || created.Project.Company.Name != "Acme Corp" || created.Project.Company.OrgKey != "acme-corp" {
			t.Fatalf("unexpected inline company: %+v", created.Project.Company)
		}
		if created.Project.Color != "#C0443A" {
			t.Fatalf("the project must take the color of its new company, got %q", created.Project.Color)
		}
		requireStrings(t, "the tag labels", tagLabelsOf(created.Project), "Draft")
		if propertiesAt(t, dossier, created.FolderPath).OrgKey != "acme-corp" {
			t.Fatalf("the sidecar must link the new company by its key")
		}
	})
}

func TestA07PropagationConvergesAndIsIdempotent(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	company := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA"})
	created := mustCreateProject(t, dossier, service, ProjectInput{
		Name: "Annual planning", CompanyID: company.ID, Tags: []string{"Finance"}, Priority: "high", Ticket: "EXAMPLE-42",
	})
	root := created.FolderPath
	meetings, year, month, research := root+"/Meetings", root+"/Meetings/2026", root+"/Meetings/2026/January", root+"/Research"
	all := []string{root, meetings, year, month, research}

	// A folder added through the app gets its copy before it is shown.
	dossier.Mkdir(meetings)
	if err := service.EnsureFolderSidecar(session, meetings); err != nil {
		t.Fatalf("recording the new folder: %v", err)
	}
	requireSameSidecar(t, dossier, meetings, root)
	if state, projectID := folderState(t, dossier, meetings); state != stateCurrent || projectID != created.Project.ID {
		t.Fatalf("the new folder is recorded as %q of %q", state, projectID)
	}

	// Folders added in the Finder get theirs on the next reconciliation,
	// parent first. Folders the dossier hides get none.
	dossier.Mkdir(month)
	dossier.Mkdir(research)
	dossier.Mkdir(root + "/node_modules/package")
	dossier.Mkdir(root + "/.git")
	service.Reconcile(session, []string{year, research}, false)
	requireSameSidecar(t, dossier, year, meetings)
	requireSameSidecar(t, dossier, month, year)
	requireSameSidecar(t, dossier, research, root)
	for _, hidden := range []string{root + "/node_modules", root + "/node_modules/package", root + "/.git"} {
		if dossier.Exists(sidecarOf(hidden)) {
			t.Fatalf("%s is hidden and must not get a sidecar", hidden)
		}
	}

	// Text that belongs to one folder only.
	withLocalContent(t, dossier, research, "# reviewed by Dana\nlocal_owner: Dana\n", "Reading list for this folder.\n")

	// Change fields and remove others.
	project := mustProject(t, service, created.Project.ID)
	input := formOf(project)
	input.CompanyID, input.Priority, input.Ticket = "", "", ""
	input.Tags = []string{"Finance", "Reporting"}
	input.Status = domain.StatusOnHold
	summary := mustSaveProperties(t, dossier, service, project.ID, input)
	if !summary.Complete || len(summary.Conflicts) != 0 {
		t.Fatalf("the propagation must complete without conflicts: %+v", summary)
	}
	if summary.Folders != len(all) || summary.Rewritten != len(all) || summary.Created != 0 || summary.Unchanged != 0 || summary.OperationID == "" {
		t.Fatalf("every folder must be rewritten once: %+v", summary)
	}
	requireConverged(t, dossier, root, all...)
	for _, folder := range all {
		properties := propertiesAt(t, dossier, folder)
		requireStrings(t, "the tags of "+folder, properties.Tags, "finance", "reporting")
		if properties.ProjectID != project.ID || properties.Status != domain.StatusOnHold {
			t.Fatalf("%s did not take the new values: %+v", folder, properties)
		}
		document := documentAt(t, dossier, folder)
		for _, removed := range []string{sidecar.FieldOrg, sidecar.FieldPriority, sidecar.FieldTicket} {
			if _, found := document.Value(removed); found {
				t.Fatalf("%s still carries the removed field %q", folder, removed)
			}
		}
	}
	researchContent := dossier.Read(sidecarOf(research))
	for _, kept := range []string{"# reviewed by Dana\n", "local_owner: Dana\n", "---\nReading list for this folder.\n"} {
		if !strings.Contains(researchContent, kept) {
			t.Fatalf("the folder lost its own %q:\n%s", kept, researchContent)
		}
	}
	if _, found := documentAt(t, dossier, root).Value("local_owner"); found {
		t.Fatalf("a field of one folder leaked into the project file")
	}
	if dossier.Read(created.HomepagePath) != homepageOf("Annual planning") {
		t.Fatalf("propagation changed the homepage")
	}
	if operationState(t, dossier, summary.OperationID) != journal.StateComplete {
		t.Fatalf("the propagation must be recorded as complete")
	}

	// Removing the last tag removes the key everywhere.
	input.Tags = nil
	summary = mustSaveProperties(t, dossier, service, project.ID, input)
	if !summary.Complete || summary.Rewritten != len(all) {
		t.Fatalf("removing the tags must rewrite every folder: %+v", summary)
	}
	for _, folder := range all {
		if _, found := documentAt(t, dossier, folder).Value(sidecar.FieldTags); found {
			t.Fatalf("%s still carries tags", folder)
		}
	}
	requireConverged(t, dossier, root, all...)

	// Repeating the save, a retry and a full reconciliation write nothing.
	before := sidecarContents(t, dossier, all...)
	dossier.Events.Reset()
	repeated := mustSaveProperties(t, dossier, service, project.ID, input)
	if !repeated.Complete || repeated.Rewritten != 0 || repeated.Created != 0 || repeated.Unchanged != len(all) || repeated.OperationID != "" {
		t.Fatalf("repeating the save must change nothing: %+v", repeated)
	}
	retried, err := service.RetryPropagation(change(dossier), project.ID)
	if err != nil || retried.Rewritten+retried.Created != 0 || !retried.Complete {
		t.Fatalf("a retry must change nothing: %+v (%v)", retried, err)
	}
	service.Reconcile(session, nil, true)
	requireUnchanged(t, dossier, before)
	if events := dossier.Events.Named(domain.EventTreeChanged); len(events) != 0 {
		t.Fatalf("nothing was written, yet the tree was refreshed: %+v", events)
	}
}

func TestA08ChildConflictIsReportedNotOverwritten(t *testing.T) {
	// setup creates a project with two subfolders that carry their copies.
	setup := func(t *testing.T) (*sessiontest.Dossier, *Service, domain.Project, string, string) {
		dossier, service := openCatalog(t)
		created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
		meetings, research := created.FolderPath+"/Meetings", created.FolderPath+"/Research"
		dossier.Mkdir(meetings)
		dossier.Mkdir(research)
		service.Reconcile(dossier.Session, nil, true)
		requireSameSidecar(t, dossier, meetings, created.FolderPath)
		requireSameSidecar(t, dossier, research, created.FolderPath)
		return dossier, service, mustProject(t, service, created.Project.ID), meetings, research
	}
	withReporting := func(project domain.Project) ProjectInput {
		input := formOf(project)
		input.Tags = []string{"Finance", "Reporting"}
		return input
	}
	requireOneConflict := func(t *testing.T, summary PropagationSummary, folder string, reason string) FolderConflict {
		t.Helper()
		if summary.Complete {
			t.Fatalf("an unresolved folder was reported as success: %+v", summary)
		}
		if len(summary.Conflicts) != 1 || summary.Conflicts[0].FolderPath != folder || summary.Conflicts[0].Reason != reason || summary.Conflicts[0].Message == "" {
			t.Fatalf("expected one %s conflict naming %s, got %+v", reason, folder, summary.Conflicts)
		}
		return summary.Conflicts[0]
	}

	t.Run("corrupted child", func(t *testing.T) {
		dossier, service, project, meetings, research := setup(t)
		valid := dossier.Read(sidecarOf(meetings))
		const corrupted = "---\nnotebook_schema: 1\nproject: [never closed\n---\nNotes typed under a broken header.\n"
		dossier.Write(sidecarOf(meetings), corrupted)

		summary := mustSaveProperties(t, dossier, service, project.ID, withReporting(project))
		requireOneConflict(t, summary, meetings, actionInvalid)
		if dossier.Read(sidecarOf(meetings)) != corrupted {
			t.Fatalf("the corrupted file was touched:\n%s", dossier.Read(sidecarOf(meetings)))
		}
		requireConverged(t, dossier, project.RootPath, research)
		requireStrings(t, "the project tags", propertiesAt(t, dossier, project.RootPath).Tags, "finance", "reporting")
		if state, _ := folderState(t, dossier, meetings); state != stateInvalid {
			t.Fatalf("the folder is recorded as %q", state)
		}
		if operationState(t, dossier, summary.OperationID) != journal.StateFailed {
			t.Fatalf("an incomplete propagation must not be recorded as complete")
		}
		listed, err := service.Conflicts(project.ID)
		if err != nil || len(listed) != 1 || listed[0].FolderPath != meetings {
			t.Fatalf("the conflict must stay listed, got %+v (%v)", listed, err)
		}

		// Retrying before the repair reports it again and still writes nothing.
		again, err := service.RetryPropagation(change(dossier), project.ID)
		if err != nil {
			t.Fatalf("retrying: %v", err)
		}
		requireOneConflict(t, again, meetings, actionInvalid)
		if dossier.Read(sidecarOf(meetings)) != corrupted {
			t.Fatalf("the retry touched the corrupted file")
		}

		// Repaired by hand to what it held before, then retried.
		dossier.Write(sidecarOf(meetings), valid)
		repaired, err := service.RetryPropagation(change(dossier), project.ID)
		if err != nil {
			t.Fatalf("retrying after the repair: %v", err)
		}
		if !repaired.Complete || len(repaired.Conflicts) != 0 || repaired.Rewritten != 1 {
			t.Fatalf("the retry after the repair must finish the propagation: %+v", repaired)
		}
		requireConverged(t, dossier, project.RootPath, meetings, research)
		if state, _ := folderState(t, dossier, meetings); state != stateCurrent {
			t.Fatalf("the repaired folder is recorded as %q", state)
		}
		if listed, err := service.Conflicts(project.ID); err != nil || len(listed) != 0 {
			t.Fatalf("no conflict must remain, got %+v (%v)", listed, err)
		}
	})

	t.Run("child edited while the project is saved", func(t *testing.T) {
		dossier, service, project, meetings, research := setup(t)
		session := dossier.Session
		input := withReporting(project)
		properties, err := service.propertiesFromInput(session.Catalog, input, sidecar.Properties{ProjectID: project.ID})
		if err != nil {
			t.Fatalf("reading the form: %v", err)
		}
		if err := service.commitProperties(session, project, properties, input); err != nil {
			t.Fatalf("committing the properties: %v", err)
		}
		intended := propertiesOf(mustProject(t, service, project.ID))
		rootAfter, err := sidecar.Apply([]byte(dossier.Read(sidecarOf(project.RootPath))), intended)
		if err != nil {
			t.Fatalf("preparing the project file: %v", err)
		}
		plans, complete := planPropagation(session, project.RootPath, intended, rootAfter,
			service.heldBefore(session, project.ID, []byte(dossier.Read(sidecarOf(project.RootPath)))))

		// Between the plan and the write, someone saves the child.
		edited := withLocalContent(t, dossier, meetings, "agenda_owner: Sam\n", "Typed while the project was being saved.\n")

		summary, err := service.executePropagation(session, project.ID, plans, complete)
		if err != nil {
			t.Fatalf("writing the sidecars: %v", err)
		}
		conflict := requireOneConflict(t, summary, meetings, actionConflict)
		requireStrings(t, "the differing fields", conflict.Differences, sidecar.FieldTags)
		if dossier.Read(sidecarOf(meetings)) != edited {
			t.Fatalf("the concurrent edit was overwritten:\n%s", dossier.Read(sidecarOf(meetings)))
		}
		requireConverged(t, dossier, project.RootPath, research)
		if state, _ := folderState(t, dossier, meetings); state != stateConflict {
			t.Fatalf("the folder is recorded as %q", state)
		}
		if operationState(t, dossier, summary.OperationID) != journal.StateFailed {
			t.Fatalf("an incomplete propagation must not be recorded as complete")
		}

		// The edit did not touch a managed value: a retry finishes the job and
		// keeps what was typed.
		retried, err := service.RetryPropagation(change(dossier), project.ID)
		if err != nil {
			t.Fatalf("retrying: %v", err)
		}
		if !retried.Complete || len(retried.Conflicts) != 0 || retried.Rewritten != 1 {
			t.Fatalf("the retry must finish the propagation: %+v", retried)
		}
		requireConverged(t, dossier, project.RootPath, meetings, research)
		for _, kept := range []string{"agenda_owner: Sam\n", "---\nTyped while the project was being saved.\n"} {
			if !strings.Contains(dossier.Read(sidecarOf(meetings)), kept) {
				t.Fatalf("the retry lost %q:\n%s", kept, dossier.Read(sidecarOf(meetings)))
			}
		}
	})

	t.Run("read-only child folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the superuser writes to read-only folders")
		}
		dossier, service, project, meetings, research := setup(t)
		stale := dossier.Read(sidecarOf(meetings))
		const readOnly, writable = 0o555, 0o755
		if err := os.Chmod(dossier.Path(meetings), readOnly); err != nil {
			t.Fatalf("locking the folder: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(dossier.Path(meetings), writable) })

		summary := mustSaveProperties(t, dossier, service, project.ID, withReporting(project))
		requireOneConflict(t, summary, meetings, actionBlocked)
		if dossier.Read(sidecarOf(meetings)) != stale {
			t.Fatalf("the locked folder was written")
		}
		requireConverged(t, dossier, project.RootPath, research)

		if err := os.Chmod(dossier.Path(meetings), writable); err != nil {
			t.Fatalf("unlocking the folder: %v", err)
		}
		retried, err := service.RetryPropagation(change(dossier), project.ID)
		if err != nil || !retried.Complete || retried.Rewritten != 1 {
			t.Fatalf("the retry must finish once the folder is writable: %+v (%v)", retried, err)
		}
		requireConverged(t, dossier, project.RootPath, meetings, research)
	})
}

func TestExternalRootEditFansOut(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
	root := created.FolderPath
	meetings, january := root+"/Meetings", root+"/Meetings/January"
	dossier.Mkdir(january)
	service.Reconcile(session, nil, true)
	revisionBefore := mustProject(t, service, created.Project.ID).Revision

	// Another editor changes managed values and adds its own key.
	document := documentAt(t, dossier, root)
	for key, value := range map[string]any{sidecar.FieldStatus: domain.StatusOnHold, sidecar.FieldTags: []string{"finance", "audit"},
		sidecar.FieldOrg: "[[acme]]", sidecar.FieldPriority: "low"} {
		if err := document.Set(key, value); err != nil {
			t.Fatalf("editing %s: %v", key, err)
		}
	}
	rewritten, err := document.Bytes()
	if err != nil {
		t.Fatalf("rendering the edited file: %v", err)
	}
	dossier.Write(sidecarOf(root), string(rewritten))
	edited := withLocalContent(t, dossier, root, "# hand edited\nreviewer: Dana\n", "")
	dossier.Events.Reset()

	service.Reconcile(session, []string{root}, false)

	project := mustProject(t, service, created.Project.ID)
	if project.Status != domain.StatusOnHold || project.Priority != "low" || project.Revision <= revisionBefore {
		t.Fatalf("the catalog did not take the edit in: %+v", project)
	}
	requireStrings(t, "the project tags", tagKeysOf(project), "finance", "audit")
	if project.Company == nil || project.Company.OrgKey != "acme" {
		t.Fatalf("the company named in the file is not linked: %+v", project.Company)
	}
	if dossier.Read(sidecarOf(root)) != edited {
		t.Fatalf("the project file was rewritten:\n%s", dossier.Read(sidecarOf(root)))
	}
	requireConverged(t, dossier, root, meetings, january)
	for _, folder := range []string{meetings, january} {
		if _, found := documentAt(t, dossier, folder).Value("reviewer"); found {
			t.Fatalf("a field of the project file leaked into %s", folder)
		}
	}
	if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
		t.Fatalf("the edit must refresh the catalog")
	}

	// The same pass again writes nothing.
	before := sidecarContents(t, dossier, root, meetings, january)
	service.Reconcile(session, []string{root}, false)
	requireUnchanged(t, dossier, before)

	// A file that cannot be read as a sidecar stays intact, and nothing of
	// the project changes.
	malformed := []struct {
		label   string
		content string
	}{
		{"invalid YAML", "---\nnotebook_schema: 1\nproject: [never closed\n---\n"},
		{"repeated key", strings.Replace(edited, "personal: false\n", "personal: false\npersonal: true\n", 1)},
		{"newer schema", strings.Replace(edited, "notebook_schema: 1\n", "notebook_schema: 2\n", 1)},
	}
	for _, scenario := range malformed {
		t.Run(scenario.label, func(t *testing.T) {
			if scenario.content == edited {
				t.Fatalf("the fixture did not change the file")
			}
			dossier.Write(sidecarOf(root), scenario.content)
			service.Reconcile(session, []string{root}, false)
			service.Reconcile(session, nil, true)
			if dossier.Read(sidecarOf(root)) != scenario.content {
				t.Fatalf("the malformed project file was rewritten:\n%s", dossier.Read(sidecarOf(root)))
			}
			after := mustProject(t, service, created.Project.ID)
			if after.Status != domain.StatusOnHold || after.Detached || !sameStrings(tagKeysOf(after), []string{"finance", "audit"}) {
				t.Fatalf("the project changed with a malformed file: %+v", after)
			}
			requireUnchanged(t, dossier, map[string]string{meetings: before[meetings], january: before[january]})
		})
	}

	// A missing project file comes back from the last verified one, with the
	// keys only that file had.
	dossier.Write(sidecarOf(root), edited)
	service.Reconcile(session, nil, true)
	if err := os.Remove(dossier.Path(sidecarOf(root))); err != nil {
		t.Fatalf("removing the project file: %v", err)
	}
	service.Reconcile(session, nil, true)
	restored, _, err := sidecar.Parse([]byte(dossier.Read(sidecarOf(root))))
	if err != nil || !sidecar.Equal(restored, propertiesOf(mustProject(t, service, created.Project.ID))) || restored.Status != domain.StatusOnHold {
		t.Fatalf("the project file was not restored with the project values (%v):\n%s", err, dossier.Read(sidecarOf(root)))
	}
	for _, kept := range []string{"# hand edited\n", "reviewer: Dana\n"} {
		if !strings.Contains(dossier.Read(sidecarOf(root)), kept) {
			t.Fatalf("the restored project file lost %q:\n%s", kept, dossier.Read(sidecarOf(root)))
		}
	}
	if after := mustProject(t, service, created.Project.ID); after.Detached || after.ID != created.Project.ID {
		t.Fatalf("the project lost its identity: %+v", after)
	}
	requireUnchanged(t, dossier, map[string]string{meetings: before[meetings], january: before[january]})
}

func TestA15RenamedProjectStaysLinkedAndCopyIsFlagged(t *testing.T) {
	// setup creates a project with a subfolder, then renames its folder in
	// the Finder and duplicates it.
	const renamed, copied = "projects/Planning 2027", "projects/Planning 2027 copy"
	setup := func(t *testing.T) (*sessiontest.Dossier, *Service, domain.Project) {
		dossier, service := openCatalog(t)
		created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
		dossier.Mkdir(created.FolderPath + "/Meetings")
		service.Reconcile(dossier.Session, nil, true)
		before := sidecarContents(t, dossier, created.FolderPath, created.FolderPath+"/Meetings")

		if err := os.Rename(dossier.Path(created.FolderPath), dossier.Path(renamed)); err != nil {
			t.Fatalf("renaming the project folder: %v", err)
		}
		service.Reconcile(dossier.Session, nil, true)

		project := mustProject(t, service, created.Project.ID)
		if project.RootPath != renamed || project.Detached || project.DisplayName != "Annual planning" {
			t.Fatalf("the renamed project is not linked to its folder: %+v", project)
		}
		if dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 || len(service.Duplicates()) != 0 {
			t.Fatalf("a rename must not make another project or a duplicate")
		}
		if dossier.Read(sidecarOf(renamed)) != before[created.FolderPath] || dossier.Read(sidecarOf(renamed+"/Meetings")) != before[created.FolderPath+"/Meetings"] {
			t.Fatalf("a rename must not rewrite the sidecars")
		}
		context, err := service.ContextFor(dossier.Session, renamed+"/Meetings/Agenda.md", false)
		if err != nil || context == nil || context.Project.ID != project.ID || context.IsRoot {
			t.Fatalf("files under the renamed folder lost their project: %+v (%v)", context, err)
		}
		if stale, err := service.ContextFor(dossier.Session, created.FolderPath, true); err != nil || stale != nil {
			t.Fatalf("the old path still belongs to the project: %+v (%v)", stale, err)
		}

		copyTree(t, dossier, renamed, copied)
		dossier.Events.Reset()
		service.Reconcile(dossier.Session, nil, true)
		duplicates := service.Duplicates()
		if len(duplicates) != 1 || duplicates[0] != (Duplicate{FolderPath: copied, ProjectID: project.ID, ProjectName: "Annual planning", OriginalPath: renamed}) {
			t.Fatalf("the copy must be flagged once, got %+v", duplicates)
		}
		if dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 || mustProject(t, service, project.ID).RootPath != renamed {
			t.Fatalf("the copy changed the project without a decision")
		}
		if context, err := service.ContextFor(dossier.Session, copied, true); err != nil || context != nil {
			t.Fatalf("the copy was given a project without a decision: %+v (%v)", context, err)
		}
		if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
			t.Fatalf("a new duplicate must be announced")
		}
		// Reconciling again keeps exactly one entry.
		service.Reconcile(dossier.Session, nil, true)
		if len(service.Duplicates()) != 1 {
			t.Fatalf("the duplicate must stay listed once, got %+v", service.Duplicates())
		}
		return dossier, service, project
	}

	t.Run("assign a new identifier", func(t *testing.T) {
		dossier, service, project := setup(t)
		if err := service.ResolveDuplicate(change(dossier), copied, "assignNew"); err != nil {
			t.Fatalf("assigning a new identifier: %v", err)
		}
		fresh := propertiesAt(t, dossier, copied)
		if fresh.ProjectID == project.ID || fresh.ProjectID == "" {
			t.Fatalf("the copy kept the identifier %q", fresh.ProjectID)
		}
		requireConverged(t, dossier, copied, copied+"/Meetings")
		requireConverged(t, dossier, renamed, renamed+"/Meetings")
		if propertiesAt(t, dossier, renamed).ProjectID != project.ID {
			t.Fatalf("the original lost its identifier")
		}
		if dossier.Count(`SELECT COUNT(*) FROM projects`) != 2 || len(service.Duplicates()) != 0 {
			t.Fatalf("expected two projects and no duplicate, got %+v", service.Duplicates())
		}
		enrolled := mustProject(t, service, fresh.ProjectID)
		if enrolled.RootPath != copied || enrolled.Detached {
			t.Fatalf("the copy is not enrolled at its folder: %+v", enrolled)
		}
		if _, projectID := folderState(t, dossier, copied+"/Meetings"); projectID != fresh.ProjectID {
			t.Fatalf("the subfolder of the copy belongs to %q", projectID)
		}
		service.Reconcile(dossier.Session, nil, true)
		if len(service.Duplicates()) != 0 || mustProject(t, service, project.ID).RootPath != renamed {
			t.Fatalf("the decision did not hold after a reconciliation")
		}
	})

	t.Run("relink to the copy", func(t *testing.T) {
		dossier, service, project := setup(t)
		if err := service.ResolveDuplicate(change(dossier), copied, "relink"); err != nil {
			t.Fatalf("relinking: %v", err)
		}
		relinked := mustProject(t, service, project.ID)
		if relinked.RootPath != copied || relinked.Detached || dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 {
			t.Fatalf("the project is not linked to the chosen folder: %+v", relinked)
		}
		// The other folder still carries the identifier: it is the one that
		// now needs a decision.
		duplicates := service.Duplicates()
		if len(duplicates) != 1 || duplicates[0].FolderPath != renamed || duplicates[0].OriginalPath != copied {
			t.Fatalf("the unlinked folder must be the duplicate now, got %+v", duplicates)
		}
	})

	t.Run("refused choices change nothing", func(t *testing.T) {
		dossier, service, project := setup(t)
		before := dossier.Read(sidecarOf(copied))
		requireKind(t, service.ResolveDuplicate(change(dossier), copied, "merge"), failures.KindInvalidInput)
		dossier.Mkdir("reference/Elsewhere")
		dossier.Write("reference/Elsewhere/_.md", before)
		requireKind(t, service.ResolveDuplicate(change(dossier), "reference/Elsewhere", "assignNew"), failures.KindTargetProtected)
		if dossier.Read(sidecarOf(copied)) != before || dossier.Read("reference/Elsewhere/_.md") != before {
			t.Fatalf("a refused choice rewrote a file")
		}
		if len(service.Duplicates()) != 1 || mustProject(t, service, project.ID).RootPath != renamed {
			t.Fatalf("a refused choice changed the project")
		}
	})
}

func TestA17InterruptedCreationReconcilesSameIdentifier(t *testing.T) {
	const relative = "projects/Interrupted"
	// interrupted records a creation the way createProject does, without
	// publishing or enrolling anything.
	interrupted := func(t *testing.T, dossier *sessiontest.Dossier) (sidecar.Properties, []byte, string, string) {
		t.Helper()
		properties := sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Interrupted", Personal: true, Tags: []string{"finance"}}
		content, err := sidecar.Render(properties)
		if err != nil {
			t.Fatalf("rendering the sidecar: %v", err)
		}
		staging := atomicfile.StagingName()
		operationID, err := operationsOf(dossier).Begin(operationCreateProject, dossier.Session.WorkspaceID, "Create project Interrupted",
			createPayload{ProjectID: properties.ProjectID, Path: relative, Staging: staging},
			[]journal.Step{{Action: "publish", Source: staging, Destination: relative, AfterHash: atomicfile.SHA256(content)}})
		if err != nil {
			t.Fatalf("recording the creation: %v", err)
		}
		return properties, content, staging, operationID
	}

	for _, state := range []string{journal.StatePending, journal.StatePublished} {
		t.Run("published folder, journal "+state, func(t *testing.T) {
			dossier, service := openCatalog(t)
			properties, content, _, operationID := interrupted(t, dossier)
			dossier.Write(sidecarOf(relative), string(content))
			dossier.Write(relative+"/index.md", homepageOf("Interrupted"))
			dossier.Mkdir(relative + "/Added before the restart")
			if err := operationsOf(dossier).SetState(operationID, state); err != nil {
				t.Fatalf("setting the journal state: %v", err)
			}
			if dossier.Count(`SELECT COUNT(*) FROM projects`) != 0 {
				t.Fatalf("the crash is simulated before the catalog commit")
			}

			service.Recover(dossier.Session)

			project := mustProject(t, service, properties.ProjectID)
			if project.RootPath != relative || project.DisplayName != "Interrupted" || !project.Personal || project.Detached {
				t.Fatalf("the project was not enrolled as created: %+v", project)
			}
			requireStrings(t, "the project tags", tagKeysOf(project), "finance")
			if operationState(t, dossier, operationID) != journal.StateComplete {
				t.Fatalf("the creation is recorded as %q", operationState(t, dossier, operationID))
			}
			if dossier.Read(sidecarOf(relative)) != string(content) || dossier.Read(relative+"/index.md") != homepageOf("Interrupted") {
				t.Fatalf("recovery rewrote the published files")
			}
			if !dossier.Exists(relative + "/Added before the restart") {
				t.Fatalf("recovery removed something from the published folder")
			}
			if len(dossier.Events.Named(domain.EventCatalogChanged)) == 0 {
				t.Fatalf("the recovered project must be announced")
			}

			// Recovering and reconciling again keeps one project, same identifier.
			service.Recover(dossier.Session)
			service.Reconcile(dossier.Session, nil, true)
			if dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 || mustProject(t, service, properties.ProjectID).RootPath != relative {
				t.Fatalf("the recovery is not stable")
			}
			if unfinished, err := operationsOf(dossier).Unfinished(); err != nil || len(unfinished) != 0 {
				t.Fatalf("operations are still unfinished: %+v (%v)", unfinished, err)
			}
		})
	}

	t.Run("never published, staging folder left", func(t *testing.T) {
		dossier, service := openCatalog(t)
		_, content, staging, operationID := interrupted(t, dossier)
		dossier.Write("projects/"+staging+"/_.md", string(content))
		dossier.Write("projects/"+staging+"/index.md", homepageOf("Interrupted"))

		service.Recover(dossier.Session)

		requireStrings(t, "the projects folder", entryNames(t, dossier, sessiontest.ProjectsPath))
		if dossier.Count(`SELECT COUNT(*) FROM projects`) != 0 {
			t.Fatalf("a project that was never published was enrolled")
		}
		if operationState(t, dossier, operationID) != journal.StateFailed {
			t.Fatalf("the creation is recorded as %q", operationState(t, dossier, operationID))
		}
		// The name is free again.
		mustCreateProject(t, dossier, service, ProjectInput{Name: "Interrupted"})
	})

	t.Run("another folder took the name", func(t *testing.T) {
		dossier, service := openCatalog(t)
		properties, _, _, operationID := interrupted(t, dossier)
		other, err := sidecar.Render(sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Made elsewhere"})
		if err != nil {
			t.Fatalf("rendering the other sidecar: %v", err)
		}
		dossier.Write(sidecarOf(relative), string(other))
		dossier.Write(relative+"/notes.md", "typed by someone else\n")

		service.Recover(dossier.Session)

		if operationState(t, dossier, operationID) != journal.StateFailed {
			t.Fatalf("the creation is recorded as %q", operationState(t, dossier, operationID))
		}
		if _, err := service.Project(properties.ProjectID); !failures.Is(err, failures.KindNotFound) {
			t.Fatalf("the interrupted identifier was enrolled over another folder: %v", err)
		}
		if dossier.Read(sidecarOf(relative)) != string(other) || dossier.Read(relative+"/notes.md") != "typed by someone else\n" {
			t.Fatalf("recovery touched a folder it did not create")
		}
	})

	t.Run("a name taken by a folder without properties is left alone", func(t *testing.T) {
		dossier, service := openCatalog(t)
		_, _, _, operationID := interrupted(t, dossier)
		dossier.Write(relative+"/notes.md", "typed by someone else\n")

		service.Recover(dossier.Session)

		if operationState(t, dossier, operationID) != journal.StateFailed || dossier.Count(`SELECT COUNT(*) FROM projects`) != 0 {
			t.Fatalf("recovery enrolled a folder it did not create")
		}
		requireStrings(t, "the folder", entryNames(t, dossier, relative), "notes.md")
	})

	t.Run("read-only dossier is not touched", func(t *testing.T) {
		dossier, service := openCatalog(t, sessiontest.ReadOnly())
		_, content, staging, operationID := interrupted(t, dossier)
		dossier.Write("projects/"+staging+"/_.md", string(content))
		service.Recover(dossier.Session)
		if !dossier.Exists("projects/"+staging+"/_.md") || operationState(t, dossier, operationID) != journal.StatePending {
			t.Fatalf("a read-only session recovered by writing")
		}
	})
}

func TestA17InterruptedPropagationResumes(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", Tags: []string{"Finance"}})
	root := created.FolderPath
	meetings, research := root+"/Meetings", root+"/Research"
	dossier.Mkdir(meetings)
	dossier.Mkdir(research)
	service.Reconcile(session, nil, true)
	withLocalContent(t, dossier, research, "local_owner: Dana\n", "")

	// The catalog is committed and the project file written; the app stops
	// before the subfolders are.
	project := mustProject(t, service, created.Project.ID)
	input := formOf(project)
	input.Tags = []string{"Finance", "Reporting"}
	properties, err := service.propertiesFromInput(session.Catalog, input, sidecar.Properties{ProjectID: project.ID})
	if err != nil {
		t.Fatalf("reading the form: %v", err)
	}
	if err := service.commitProperties(session, project, properties, input); err != nil {
		t.Fatalf("committing the properties: %v", err)
	}
	rootBefore := []byte(dossier.Read(sidecarOf(root)))
	rootAfter, err := sidecar.Apply(rootBefore, properties)
	if err != nil {
		t.Fatalf("preparing the project file: %v", err)
	}
	steps := []journal.Step{{Action: actionRewrite, Destination: sidecarOf(root), BeforeHash: atomicfile.SHA256(rootBefore), AfterHash: atomicfile.SHA256(rootAfter)}}
	for _, folder := range []string{meetings, research} {
		steps = append(steps, journal.Step{Action: actionRewrite, Destination: sidecarOf(folder),
			BeforeHash: atomicfile.SHA256([]byte(dossier.Read(sidecarOf(folder))))})
	}
	operationID, err := operationsOf(dossier).Begin(operationPropagate, session.WorkspaceID, "Update project properties",
		map[string]string{"projectId": project.ID}, steps)
	if err != nil {
		t.Fatalf("recording the propagation: %v", err)
	}
	dossier.Write(sidecarOf(root), string(rootAfter))

	service.Recover(session)

	if dossier.Read(sidecarOf(root)) != string(rootAfter) {
		t.Fatalf("recovery rewrote the project file")
	}
	requireConverged(t, dossier, root, meetings, research)
	requireStrings(t, "the tags of a subfolder", propertiesAt(t, dossier, meetings).Tags, "finance", "reporting")
	if !strings.Contains(dossier.Read(sidecarOf(research)), "local_owner: Dana\n") {
		t.Fatalf("recovery lost a field of the folder")
	}
	if operationState(t, dossier, operationID) != journal.StateComplete {
		t.Fatalf("the propagation is recorded as %q", operationState(t, dossier, operationID))
	}
	if unfinished, err := operationsOf(dossier).Unfinished(); err != nil || len(unfinished) != 0 {
		t.Fatalf("operations are still unfinished: %+v (%v)", unfinished, err)
	}

	// Recovering again writes nothing.
	before := sidecarContents(t, dossier, root, meetings, research)
	service.Recover(session)
	service.Reconcile(session, nil, true)
	requireUnchanged(t, dossier, before)
}

func TestCompanyDefaultIsUniqueAndFutureOnly(t *testing.T) {
	dossier, service := openCatalog(t)
	defaults := func() int {
		return dossier.Count(`SELECT COUNT(*) FROM companies WHERE is_default = 1`)
	}
	company := func(identifier string) domain.Company {
		t.Helper()
		companies, err := service.ListCompanies()
		if err != nil {
			t.Fatalf("listing the companies: %v", err)
		}
		for _, candidate := range companies {
			if candidate.ID == identifier {
				return candidate
			}
		}
		t.Fatalf("company %s is not listed", identifier)
		return domain.Company{}
	}

	first := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA", Color: "#4A55D9", IsDefault: true})
	if !first.IsDefault || first.OrgKey != "ppfa" || first.Revision != 1 || defaults() != 1 {
		t.Fatalf("unexpected first company: %+v", first)
	}
	project := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", CompanyID: first.ID})
	writtenBefore := dossier.Read(sidecarOf(project.FolderPath))

	// A second default clears the first in the same save.
	second := mustSaveCompany(t, dossier, service, CompanyInput{Name: "CX", IsDefault: true})
	if !second.IsDefault || company(first.ID).IsDefault || defaults() != 1 {
		t.Fatalf("two companies are the default")
	}
	if color := second.Color; color != domain.DefaultProjectColor {
		t.Fatalf("a company without a color must get teal, got %q", color)
	}
	// The default affects future projects only.
	if owner := mustProject(t, service, project.Project.ID).Company; owner == nil || owner.ID != first.ID {
		t.Fatalf("the existing project was reassigned to %+v", owner)
	}
	if company(first.ID).UsageCount != 1 || company(second.ID).UsageCount != 0 {
		t.Fatalf("unexpected usage counts")
	}
	if dossier.Read(sidecarOf(project.FolderPath)) != writtenBefore {
		t.Fatalf("changing the default rewrote a project file")
	}

	// Editing an existing company into the default clears the other one too.
	edited, err := service.SaveCompany(change(dossier), CompanyInput{ID: first.ID, Name: "PPFA", Color: first.Color, IsDefault: true})
	if err != nil || !edited.IsDefault || company(second.ID).IsDefault || defaults() != 1 {
		t.Fatalf("editing a company into the default: %+v (%v)", edited, err)
	}

	// Set default, and no default at all.
	if err := service.SetDefaultCompany(change(dossier), second.ID); err != nil {
		t.Fatalf("setting the default: %v", err)
	}
	if !company(second.ID).IsDefault || company(first.ID).IsDefault || defaults() != 1 {
		t.Fatalf("set default did not move the flag")
	}
	requireKind(t, service.SetDefaultCompany(change(dossier), "no-such-company"), failures.KindInvalidInput)
	if !company(second.ID).IsDefault || defaults() != 1 {
		t.Fatalf("a refused default cleared the previous one")
	}
	if err := service.SetDefaultCompany(change(dossier), ""); err != nil || defaults() != 0 {
		t.Fatalf("clearing the default: %v", err)
	}

	// An archived company cannot be the default, and archiving the default
	// leaves none.
	if err := service.SetDefaultCompany(change(dossier), first.ID); err != nil {
		t.Fatalf("setting the default: %v", err)
	}
	if err := service.ArchiveCompany(change(dossier), first.ID, true); err != nil {
		t.Fatalf("archiving the default company: %v", err)
	}
	if archived := company(first.ID); !archived.Archived || archived.IsDefault || defaults() != 0 {
		t.Fatalf("the archived company is still the default: %+v", archived)
	}
	requireKind(t, service.SetDefaultCompany(change(dossier), first.ID), failures.KindInvalidInput)
	_, err = service.SaveCompany(change(dossier), CompanyInput{ID: first.ID, Name: "PPFA", Color: first.Color, IsDefault: true})
	requireKind(t, err, failures.KindInvalidInput)
	if owner := mustProject(t, service, project.Project.ID).Company; owner == nil || owner.ID != first.ID || !owner.Archived {
		t.Fatalf("archiving a company must keep its projects: %+v", owner)
	}
	if companies, _ := service.ListCompanies(); len(companies) != 2 || companies[len(companies)-1].ID != first.ID {
		t.Fatalf("archived companies must be listed last: %+v", companies)
	}
	if err := service.ArchiveCompany(change(dossier), first.ID, false); err != nil || company(first.ID).Archived || defaults() != 0 {
		t.Fatalf("restoring the company: %v", err)
	}
	requireKind(t, service.ArchiveCompany(change(dossier), "no-such-company", true), failures.KindNotFound)
}

func TestCompanyNamesKeysAndDeletion(t *testing.T) {
	dossier, service := openCatalog(t)
	ppfa := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA", Color: "#4A55D9"})
	side := mustSaveCompany(t, dossier, service, CompanyInput{Name: "Side Projects"})
	if side.OrgKey != "side-projects" {
		t.Fatalf("the key must be a slug of the name, got %q", side.OrgKey)
	}
	inheriting := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", CompanyID: ppfa.ID})
	explicit := mustCreateProject(t, dossier, service, ProjectInput{Name: "Data Warehouse", CompanyID: ppfa.ID, Color: "#C8851B"})
	dossier.Mkdir(inheriting.FolderPath + "/Meetings")
	service.Reconcile(dossier.Session, nil, true)

	refused := []struct {
		label  string
		input  CompanyInput
		wanted failures.Kind
	}{
		{"empty name", CompanyInput{Name: "  "}, failures.KindInvalidInput},
		{"same name in another case", CompanyInput{Name: "ppfa"}, failures.KindNameTaken},
		{"same name with other spacing", CompanyInput{Name: " side   projects "}, failures.KindNameTaken},
		{"same key under another name", CompanyInput{Name: "Planned Parenthood", OrgKey: "PPFA"}, failures.KindNameTaken},
		{"name without letters or digits", CompanyInput{Name: "!!!"}, failures.KindInvalidInput},
		{"color that is not a hex value", CompanyInput{Name: "Acme", Color: "teal"}, failures.KindInvalidInput},
		{"renaming onto another company", CompanyInput{ID: side.ID, Name: "PPFA"}, failures.KindNameTaken},
		{"taking the key of another company", CompanyInput{ID: side.ID, Name: "Side Projects", OrgKey: "ppfa"}, failures.KindNameTaken},
		{"company that no longer exists", CompanyInput{ID: "no-such-company", Name: "Ghost"}, failures.KindNotFound},
	}
	for _, scenario := range refused {
		t.Run(scenario.label, func(t *testing.T) {
			_, err := service.SaveCompany(change(dossier), scenario.input)
			requireKind(t, err, scenario.wanted)
			if dossier.Count(`SELECT COUNT(*) FROM companies`) != 2 {
				t.Fatalf("a refused save changed the list")
			}
		})
	}

	// A rename keeps the identifier and the key, and touches no file.
	before := sidecarContents(t, dossier, inheriting.FolderPath, inheriting.FolderPath+"/Meetings", explicit.FolderPath)
	renamed, err := service.SaveCompany(domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID, ExpectedRevision: ppfa.Revision},
		CompanyInput{ID: ppfa.ID, Name: "Planned Parenthood", Color: "#9B59B6"})
	if err != nil {
		t.Fatalf("renaming the company: %v", err)
	}
	if renamed.ID != ppfa.ID || renamed.OrgKey != "ppfa" || renamed.Name != "Planned Parenthood" || renamed.Revision != ppfa.Revision+1 {
		t.Fatalf("unexpected renamed company: %+v", renamed)
	}
	requireUnchanged(t, dossier, before)

	// An edit made on a stale copy is refused.
	_, err = service.SaveCompany(domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID, ExpectedRevision: ppfa.Revision},
		CompanyInput{ID: ppfa.ID, Name: "Stale edit"})
	requireKind(t, err, failures.KindRevisionConflict)

	// The new color reaches the projects that inherit it, not the explicit one.
	if color := mustProject(t, service, inheriting.Project.ID).Color; color != "#9B59B6" {
		t.Fatalf("the inheriting project shows %q", color)
	}
	if project := mustProject(t, service, explicit.Project.ID); project.Color != "#C8851B" || project.ExplicitColor != "#C8851B" {
		t.Fatalf("the explicit color was lost: %+v", project)
	}

	// A new key is carried into every sidecar of the company's projects.
	if _, err := service.SaveCompany(change(dossier), CompanyInput{ID: ppfa.ID, Name: "Planned Parenthood", OrgKey: "planned-parenthood", Color: "#9B59B6"}); err != nil {
		t.Fatalf("changing the key: %v", err)
	}
	for _, folder := range []string{inheriting.FolderPath, inheriting.FolderPath + "/Meetings", explicit.FolderPath} {
		if key := propertiesAt(t, dossier, folder).OrgKey; key != "planned-parenthood" {
			t.Fatalf("%s links the company as %q", folder, key)
		}
	}

	// A company with projects is not deleted until they are reassigned.
	requireKind(t, service.DeleteCompany(change(dossier), ppfa.ID, ""), failures.KindInUse)
	requireKind(t, service.DeleteCompany(change(dossier), ppfa.ID, ppfa.ID), failures.KindInvalidInput)
	requireKind(t, service.DeleteCompany(change(dossier), ppfa.ID, "no-such-company"), failures.KindNotFound)
	if dossier.Count(`SELECT COUNT(*) FROM companies`) != 2 || mustProject(t, service, inheriting.Project.ID).Company == nil {
		t.Fatalf("a refused deletion changed the catalog")
	}
	if err := service.DeleteCompany(change(dossier), ppfa.ID, side.ID); err != nil {
		t.Fatalf("deleting with a reassignment: %v", err)
	}
	for _, created := range []ProjectCreated{inheriting, explicit} {
		if owner := mustProject(t, service, created.Project.ID).Company; owner == nil || owner.ID != side.ID {
			t.Fatalf("%s was not reassigned: %+v", created.FolderPath, owner)
		}
	}
	requireConverged(t, dossier, inheriting.FolderPath, inheriting.FolderPath+"/Meetings")
	if key := propertiesAt(t, dossier, inheriting.FolderPath+"/Meetings").OrgKey; key != "side-projects" {
		t.Fatalf("the sidecars link the company as %q", key)
	}
	if err := service.DeleteCompany(change(dossier), side.ID, "unassigned"); err != nil {
		t.Fatalf("deleting and unassigning: %v", err)
	}
	if dossier.Count(`SELECT COUNT(*) FROM companies`) != 0 {
		t.Fatalf("the companies were not deleted")
	}
	for _, folder := range []string{inheriting.FolderPath, inheriting.FolderPath + "/Meetings", explicit.FolderPath} {
		if _, found := documentAt(t, dossier, folder).Value(sidecar.FieldOrg); found {
			t.Fatalf("%s still links a deleted company", folder)
		}
	}
	if project := mustProject(t, service, inheriting.Project.ID); project.Company != nil || project.Color != domain.DefaultProjectColor {
		t.Fatalf("an unassigned project must fall back to teal: %+v", project)
	}
}

func TestA19TagRenameAndMergeRewriteSidecars(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	company := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA", IsDefault: true})
	ledger := mustCreateProject(t, dossier, service, ProjectInput{Name: "Ledger", CompanyID: company.ID, Tags: []string{"Finance", "Reporting"}})
	dashboards := mustCreateProject(t, dossier, service, ProjectInput{Name: "Dashboards", Tags: []string{"Reports"}})
	closing := mustCreateProject(t, dossier, service, ProjectInput{Name: "Close", Tags: []string{"Reports", "Reporting", "Finance"}})
	untagged := mustCreateProject(t, dossier, service, ProjectInput{Name: "Untagged"})
	notes := ledger.FolderPath + "/Notes"
	dossier.Mkdir(notes)
	service.Reconcile(session, nil, true)
	const prose = "# Ledger\n\nThe #finance review stays as it was typed.\n"
	dossier.Write(ledger.HomepagePath, prose)

	tag := func(key string) domain.Tag {
		t.Helper()
		tags, err := service.ListTags()
		if err != nil {
			t.Fatalf("listing the tags: %v", err)
		}
		for _, candidate := range tags {
			if candidate.Key == key {
				return candidate
			}
		}
		t.Fatalf("tag %q is not listed in %+v", key, tags)
		return domain.Tag{}
	}
	finance, reporting, reports := tag("finance"), tag("reporting"), tag("reports")
	if finance.UsageCount != 2 || reporting.UsageCount != 2 || reports.UsageCount != 2 {
		t.Fatalf("unexpected usage counts: %+v %+v %+v", finance, reporting, reports)
	}

	// Rename: the preview names what it touches, the identifier is kept and
	// every copy is refreshed.
	impact, err := service.PreviewTag(TagInput{ID: finance.ID, Label: "Money"})
	if err != nil || impact.Duplicate != "" || !sameStrings(impact.Projects, []string{"Close", "Ledger"}) || impact.Folders != 3 {
		t.Fatalf("unexpected rename preview: %+v (%v)", impact, err)
	}
	if clash, err := service.PreviewTag(TagInput{ID: finance.ID, Label: " reporting "}); err != nil || clash.Duplicate != "Reporting" {
		t.Fatalf("the preview must name the tag that already has the label: %+v (%v)", clash, err)
	}
	untouched := sidecarContents(t, dossier, dashboards.FolderPath, untagged.FolderPath)
	money, err := service.SaveTag(domain.Mutation{WorkspaceID: session.WorkspaceID, ExpectedRevision: finance.Revision},
		TagInput{ID: finance.ID, Label: "Money", Color: "#C8851B"})
	if err != nil {
		t.Fatalf("renaming the tag: %v", err)
	}
	if money.ID != finance.ID || money.Key != "money" || money.Label != "Money" || money.Color != "#C8851B" || money.UsageCount != 2 {
		t.Fatalf("unexpected renamed tag: %+v", money)
	}
	requireStrings(t, "the tags of Ledger", propertiesAt(t, dossier, ledger.FolderPath).Tags, "money", "reporting")
	requireStrings(t, "the tags of Ledger / Notes", propertiesAt(t, dossier, notes).Tags, "money", "reporting")
	requireStrings(t, "the tags of Close", propertiesAt(t, dossier, closing.FolderPath).Tags, "reports", "reporting", "money")
	requireUnchanged(t, dossier, untouched)
	if dossier.Read(ledger.HomepagePath) != prose {
		t.Fatalf("a hashtag in prose was rewritten:\n%s", dossier.Read(ledger.HomepagePath))
	}
	requireStrings(t, "the catalog tags of Ledger", tagKeysOf(mustProject(t, service, ledger.Project.ID)), "money", "reporting")
	_, err = service.SaveTag(domain.Mutation{WorkspaceID: session.WorkspaceID, ExpectedRevision: finance.Revision}, TagInput{ID: finance.ID, Label: "Stale"})
	requireKind(t, err, failures.KindRevisionConflict)

	// A new color alone rewrites nothing.
	beforeRecolor := sidecarContents(t, dossier, ledger.FolderPath, notes, closing.FolderPath)
	if _, err := service.SaveTag(change(dossier), TagInput{ID: money.ID, Label: "Money", Color: "#087565"}); err != nil {
		t.Fatalf("changing the tag color: %v", err)
	}
	requireUnchanged(t, dossier, beforeRecolor)

	// Merge: associations are united, a project that had both keeps one.
	mergeImpact, err := service.PreviewMerge(reports.ID, reporting.ID)
	if err != nil || !sameStrings(mergeImpact.Projects, []string{"Close", "Dashboards"}) || mergeImpact.Folders != 2 {
		t.Fatalf("unexpected merge preview: %+v (%v)", mergeImpact, err)
	}
	merged, err := service.MergeTags(change(dossier), reports.ID, reporting.ID)
	if err != nil {
		t.Fatalf("merging the tags: %v", err)
	}
	if merged.ID != reporting.ID || merged.Key != "reporting" || merged.UsageCount != 3 {
		t.Fatalf("unexpected merged tag: %+v", merged)
	}
	requireStrings(t, "the tags of Dashboards", propertiesAt(t, dossier, dashboards.FolderPath).Tags, "reporting")
	requireStrings(t, "the tags of Close", propertiesAt(t, dossier, closing.FolderPath).Tags, "reporting", "money")
	requireStrings(t, "the tags of Ledger", propertiesAt(t, dossier, ledger.FolderPath).Tags, "money", "reporting")
	requireStrings(t, "the tags of Ledger / Notes", propertiesAt(t, dossier, notes).Tags, "money", "reporting")
	requireStrings(t, "the catalog tags of Close", tagKeysOf(mustProject(t, service, closing.Project.ID)), "reporting", "money")
	if tags, _ := service.ListTags(); len(tags) != 2 {
		t.Fatalf("the merged tag must be retired, got %+v", tags)
	}
	if dossier.Count(`SELECT COUNT(*) FROM project_tags WHERE tag_id = ?`, reports.ID) != 0 {
		t.Fatalf("memberships of the retired tag remain")
	}
	_, err = service.MergeTags(change(dossier), reporting.ID, reporting.ID)
	requireKind(t, err, failures.KindInvalidInput)
	_, err = service.MergeTags(change(dossier), reports.ID, reporting.ID)
	requireKind(t, err, failures.KindNotFound)

	// Every affected copy converged, and a full pass writes nothing more.
	all := []string{ledger.FolderPath, notes, dashboards.FolderPath, closing.FolderPath, untagged.FolderPath}
	before := sidecarContents(t, dossier, all...)
	service.Reconcile(session, nil, true)
	requireUnchanged(t, dossier, before)
	for _, created := range []ProjectCreated{ledger, dashboards, closing, untagged} {
		if conflicts, err := service.Conflicts(created.Project.ID); err != nil || len(conflicts) != 0 {
			t.Fatalf("%s has conflicts: %+v (%v)", created.FolderPath, conflicts, err)
		}
	}

	// Deleting a tag removes it from the copies too.
	if err := service.DeleteTag(change(dossier), money.ID); err != nil {
		t.Fatalf("deleting the tag: %v", err)
	}
	requireStrings(t, "the tags of Ledger", propertiesAt(t, dossier, ledger.FolderPath).Tags, "reporting")
	requireStrings(t, "the tags of Ledger / Notes", propertiesAt(t, dossier, notes).Tags, "reporting")
	requireStrings(t, "the tags of Close", propertiesAt(t, dossier, closing.FolderPath).Tags, "reporting")

	// Archiving the default company leaves no default, never two.
	if err := service.ArchiveCompany(change(dossier), company.ID, true); err != nil {
		t.Fatalf("archiving the default company: %v", err)
	}
	if dossier.Count(`SELECT COUNT(*) FROM companies WHERE is_default = 1`) != 0 {
		t.Fatalf("an archived company is still the default")
	}
	if owner := mustProject(t, service, ledger.Project.ID).Company; owner == nil || owner.ID != company.ID || !owner.Archived {
		t.Fatalf("the project lost its archived company: %+v", owner)
	}
	requireKind(t, service.SetDefaultCompany(change(dossier), company.ID), failures.KindInvalidInput)
}

func TestTagLabelsAreUniqueAfterNormalization(t *testing.T) {
	dossier, service := openCatalog(t)
	yearEnd, err := service.SaveTag(change(dossier), TagInput{Label: "#Year End"})
	if err != nil {
		t.Fatalf("saving the tag: %v", err)
	}
	if yearEnd.Key != "year-end" || yearEnd.Label != "Year End" || yearEnd.Color != DefaultTagColor || yearEnd.Revision != 1 {
		t.Fatalf("unexpected tag: %+v", yearEnd)
	}
	other, err := service.SaveTag(change(dossier), TagInput{Label: "Audit", Color: "#C0443A"})
	if err != nil {
		t.Fatalf("saving the tag: %v", err)
	}

	refused := []struct {
		label  string
		input  TagInput
		wanted failures.Kind
	}{
		{"empty label", TagInput{Label: "  "}, failures.KindInvalidInput},
		{"only a hash sign", TagInput{Label: "#"}, failures.KindInvalidInput},
		{"same label in another case", TagInput{Label: "year end"}, failures.KindNameTaken},
		{"same label with other spacing", TagInput{Label: " Year   End "}, failures.KindNameTaken},
		{"same key written with a hyphen", TagInput{Label: "YEAR-END"}, failures.KindNameTaken},
		{"renaming onto another tag", TagInput{ID: other.ID, Label: "Year end"}, failures.KindNameTaken},
		{"color that is not a hex value", TagInput{Label: "Budget", Color: "purple"}, failures.KindInvalidInput},
		{"tag that no longer exists", TagInput{ID: "no-such-tag", Label: "Ghost"}, failures.KindNotFound},
	}
	for _, scenario := range refused {
		t.Run(scenario.label, func(t *testing.T) {
			_, err := service.SaveTag(change(dossier), scenario.input)
			requireKind(t, err, scenario.wanted)
			if dossier.Count(`SELECT COUNT(*) FROM tags`) != 2 {
				t.Fatalf("a refused save changed the list")
			}
		})
	}

	// A tag no project uses stays in the list.
	if tags, err := service.ListTags(); err != nil || len(tags) != 2 || tags[0].UsageCount != 0 {
		t.Fatalf("unexpected list: %+v (%v)", tags, err)
	}
	if err := service.DeleteTag(change(dossier), other.ID); err != nil || dossier.Count(`SELECT COUNT(*) FROM tags`) != 1 {
		t.Fatalf("deleting an unused tag: %v", err)
	}
}

func TestAdoptionImportsLegacyFrontmatter(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	// The default company must never be applied to existing work.
	mustSaveCompany(t, dossier, service, CompanyInput{Name: "CX", IsDefault: true})

	const warehouse = "projects/[ES-785] Data Warehouse"
	const warehouseHomepage = "---\ntype: project\norg: \"[[orgs/ppfa|PPFA]]\"\nstatus: [In Progress]\npriority: [High]\n" +
		"tags: [finance, Reporting, finance]\naliases: [DW]\nrepo: ~/Work/warehouse\nenv_file: ~/secrets/warehouse.env\n---\n# Data Warehouse\n\nThe brief.\n"
	dossier.Write(warehouse+"/_index.md", warehouseHomepage)
	dossier.Write(warehouse+"/index.md", "---\nstatus: done\n---\n# Not the homepage\n")
	dossier.Mkdir(warehouse + "/Meetings/2026")

	const ticketOnly = "projects/[PPFA-12] Intranet"
	dossier.Write(ticketOnly+"/index.md", "# Intranet\n")

	const someday = "projects/Garden"
	dossier.Write(someday+"/index.md", "---\nstatus: someday-maybe\npersonal: true\n---\n# Garden\n")

	const unmanaged = "projects/#POTENTIAL/Podcast"
	const unmanagedSidecar = "---\n# kept by an older script\nowner: Dana\n---\nNotes about this folder.\n"
	dossier.Write(sidecarOf(unmanaged), unmanagedSidecar)
	dossier.Write(unmanaged+"/_index.md", "---\nstatus: backlog\ntags: audio\n---\n# Podcast\n")

	const managed = "projects/Already managed"
	managedProperties := sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Managed elsewhere", Status: domain.StatusDone}
	managedSidecar, err := sidecar.Render(managedProperties)
	if err != nil {
		t.Fatalf("rendering a sidecar: %v", err)
	}
	dossier.Write(sidecarOf(managed), string(managedSidecar))

	const invalidHomepage = "projects/Broken homepage"
	dossier.Write(invalidHomepage+"/_index.md", "---\nstatus: [never closed\n---\n# Broken\n")
	const repeatedKey = "projects/Repeated key"
	dossier.Write(repeatedKey+"/index.md", "---\nstatus: active\nstatus: done\n---\n# Repeated\n")
	const newerSchema = "projects/Newer schema"
	const newerSidecar = "---\nnotebook_schema: 99\nproject_id: \"63ed93bc-1fa8-4f8c-89ef-042ed90d2a55\"\nproject: \"From the future\"\npersonal: false\n---\n"
	dossier.Write(sidecarOf(newerSchema), newerSidecar)
	const outside = "reference/Handbook"
	dossier.Write(outside+"/index.md", "---\nstatus: active\n---\n# Handbook\n")
	const missing = "projects/Never there"

	selected := []string{warehouse, ticketOnly, someday, unmanaged, managed, invalidHomepage, repeatedKey, newerSchema, outside, missing}
	result := service.Adopt(session, selected, []OrgImport{{Key: "PPFA", Name: "Planned Parenthood"}})

	requireStrings(t, "the enrolled folders", result.Enrolled, warehouse, ticketOnly, someday, unmanaged, managed)
	for _, folder := range []string{invalidHomepage, repeatedKey, newerSchema, outside, missing} {
		if result.Skipped[folder] == "" {
			t.Fatalf("%s must be skipped with a reason, got %+v", folder, result.Skipped)
		}
	}
	if len(result.Skipped) != 5 {
		t.Fatalf("unexpected skipped folders: %+v", result.Skipped)
	}
	projects, err := service.ListProjects()
	if err != nil || len(projects) != len(result.Enrolled) {
		t.Fatalf("expected %d projects, got %+v (%v)", len(result.Enrolled), projects, err)
	}
	byPath := map[string]domain.Project{}
	for _, project := range projects {
		byPath[project.RootPath] = project
	}

	// Valid legacy fields are converted; the homepage is not modified.
	adopted := byPath[warehouse]
	if adopted.DisplayName != "[ES-785] Data Warehouse" || adopted.Status != domain.StatusActive || adopted.Priority != "high" ||
		adopted.Ticket != "ES-785" || adopted.Repo != "~/Work/warehouse" || adopted.Personal || adopted.Initial != "D" {
		t.Fatalf("unexpected adopted project: %+v", adopted)
	}
	if adopted.Company == nil || adopted.Company.OrgKey != "ppfa" || adopted.Company.Name != "Planned Parenthood" {
		t.Fatalf("the org link was not resolved to the imported company: %+v", adopted.Company)
	}
	requireStrings(t, "the adopted tags", tagKeysOf(adopted), "finance", "reporting")
	requireStrings(t, "the adopted aliases", adopted.Aliases, "DW")
	if len(adopted.Custom) != 0 {
		t.Fatalf("nothing else must be imported, got %+v", adopted.Custom)
	}
	written := dossier.Read(sidecarOf(warehouse))
	if strings.Contains(written, "env") || strings.Contains(written, "type:") {
		t.Fatalf("environment keys and the Dataview discriminator must stay out of the sidecar:\n%s", written)
	}
	if dossier.Read(warehouse+"/_index.md") != warehouseHomepage {
		t.Fatalf("the homepage was modified")
	}
	requireSameSidecar(t, dossier, warehouse+"/Meetings", warehouse)
	requireSameSidecar(t, dossier, warehouse+"/Meetings/2026", warehouse)
	if propertiesAt(t, dossier, warehouse).ProjectID != adopted.ID {
		t.Fatalf("the sidecar and the catalog disagree on the identifier")
	}

	// No employer from a ticket prefix, no default company.
	inferred := byPath[ticketOnly]
	if inferred.Company != nil || inferred.Ticket != "PPFA-12" || inferred.Status != domain.StatusActive {
		t.Fatalf("the company must stay unassigned: %+v", inferred)
	}
	if _, found := documentAt(t, dossier, ticketOnly).Value(sidecar.FieldOrg); found {
		t.Fatalf("an org was written for a project that names none")
	}

	// An unknown status is kept for review, not guessed.
	garden := byPath[someday]
	if garden.Status != domain.StatusActive || garden.Custom[sidecar.LegacyStatusField] != "someday-maybe" || !garden.Personal || garden.Company != nil {
		t.Fatalf("unexpected project with a legacy status: %+v", garden)
	}

	// An unmanaged sidecar is merged: its own keys, comment and body stay.
	merged := dossier.Read(sidecarOf(unmanaged))
	for _, kept := range []string{"# kept by an older script\n", "owner: Dana\n", "---\nNotes about this folder.\n", "notebook_schema: 1\n"} {
		if !strings.Contains(merged, kept) {
			t.Fatalf("the merged sidecar lacks %q:\n%s", kept, merged)
		}
	}
	podcast := byPath[unmanaged]
	if podcast.Status != domain.StatusPotential || podcast.DisplayName != "Podcast" {
		t.Fatalf("unexpected project in a grouping folder: %+v", podcast)
	}
	requireStrings(t, "the tags written on one line", tagKeysOf(podcast), "audio")

	// A managed sidecar keeps its identifier and its bytes.
	if kept := byPath[managed]; kept.ID != managedProperties.ProjectID || kept.DisplayName != "Managed elsewhere" || kept.Status != domain.StatusDone {
		t.Fatalf("the managed folder was not enrolled as it is: %+v", kept)
	}
	if dossier.Read(sidecarOf(managed)) != string(managedSidecar) {
		t.Fatalf("a managed sidecar was rewritten")
	}

	// Skipped branches are left exactly as they were.
	for _, folder := range []string{invalidHomepage, repeatedKey, outside} {
		if dossier.Exists(sidecarOf(folder)) {
			t.Fatalf("%s was skipped, yet it got a sidecar", folder)
		}
	}
	if dossier.Read(sidecarOf(newerSchema)) != newerSidecar {
		t.Fatalf("a sidecar of a newer schema was rewritten")
	}
	if dossier.Exists(missing) {
		t.Fatalf("a missing folder was created")
	}

	// Adopting the same selection again changes nothing.
	before := sidecarContents(t, dossier, warehouse, warehouse+"/Meetings", ticketOnly, someday, unmanaged, managed)
	again := service.Adopt(session, selected, nil)
	requireStrings(t, "the enrolled folders", again.Enrolled, warehouse, ticketOnly, someday, unmanaged, managed)
	requireUnchanged(t, dossier, before)
	if dossier.Count(`SELECT COUNT(*) FROM projects`) != len(result.Enrolled) || byPath[warehouse].ID != propertiesAt(t, dossier, warehouse).ProjectID {
		t.Fatalf("adopting again made other projects")
	}
	if dossier.Count(`SELECT COUNT(*) FROM companies`) != 2 {
		t.Fatalf("expected the default company and the imported one only")
	}
}

func TestAdoptionStopsAtAnotherProjectAndNeverWritesReadOnly(t *testing.T) {
	t.Run("copy of an enrolled project", func(t *testing.T) {
		dossier, service := openCatalog(t)
		original := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning"})
		const copied = "projects/Annual planning copy"
		copyTree(t, dossier, original.FolderPath, copied)
		result := service.Adopt(dossier.Session, []string{copied}, nil)
		if len(result.Enrolled) != 0 || !strings.Contains(result.Skipped[copied], "Annual planning") {
			t.Fatalf("a copy must be skipped with the name of its original: %+v", result)
		}
		if dossier.Count(`SELECT COUNT(*) FROM projects`) != 1 || mustProject(t, service, original.Project.ID).RootPath != original.FolderPath {
			t.Fatalf("the copy changed the enrolled project")
		}
	})

	t.Run("nested folder with a second project identifier", func(t *testing.T) {
		dossier, service := openCatalog(t)
		const root, foreign = "projects/Portfolio", "projects/Portfolio/Imported"
		dossier.Write(root+"/index.md", "# Portfolio\n")
		dossier.Mkdir(root + "/Own")
		foreignSidecar, err := sidecar.Render(sidecar.Properties{ProjectID: domain.NewIdentifier(), Project: "Another project"})
		if err != nil {
			t.Fatalf("rendering a sidecar: %v", err)
		}
		dossier.Write(sidecarOf(foreign), string(foreignSidecar))
		dossier.Mkdir(foreign + "/Deeper")

		result := service.Adopt(dossier.Session, []string{root}, nil)
		requireStrings(t, "the enrolled folders", result.Enrolled, root)
		requireSameSidecar(t, dossier, root+"/Own", root)
		// Nothing is changed in the branch that names another project.
		if dossier.Read(sidecarOf(foreign)) != string(foreignSidecar) {
			t.Fatalf("the sidecar of another project was rewritten")
		}
		if dossier.Exists(sidecarOf(foreign + "/Deeper")) {
			t.Fatalf("a sidecar was written inside the branch of another project")
		}
		projectID := propertiesAt(t, dossier, root).ProjectID
		conflicts, err := service.Conflicts(projectID)
		if err != nil || len(conflicts) != 1 || conflicts[0].FolderPath != foreign || conflicts[0].Reason != actionConflict {
			t.Fatalf("the branch must be reported once, got %+v (%v)", conflicts, err)
		}
		_, err = service.ResolveConflict(change(dossier), foreign, ResolveApply)
		requireKind(t, err, failures.KindConflict)
		if mustProject(t, service, projectID).DisplayName != "Portfolio" {
			t.Fatalf("the values of another project were applied")
		}
	})

	t.Run("read-only dossier", func(t *testing.T) {
		dossier, service := openCatalog(t, sessiontest.ReadOnly())
		dossier.Write("projects/Garden/index.md", "# Garden\n")
		result := service.Adopt(dossier.Session, []string{"projects/Garden"}, []OrgImport{{Key: "ppfa"}})
		if len(result.Enrolled) != 0 || dossier.Exists(sidecarOf("projects/Garden")) {
			t.Fatalf("a read-only session adopted a folder: %+v", result)
		}
		if dossier.Count(`SELECT COUNT(*) FROM projects`)+dossier.Count(`SELECT COUNT(*) FROM companies`) != 0 {
			t.Fatalf("a read-only session changed the catalog")
		}
	})
}

func TestIconIsNormalizedAndDeduplicated(t *testing.T) {
	dossier, service := openCatalog(t)
	// Wider than tall, with the middle half green: the centered square is
	// all green.
	const quarter, half, height = 75, 150, 150
	picture := stripes(height, []int{quarter, half, quarter}, []color.RGBA{red, green, blue})
	const secret = "taken at 32.7767 N, 96.7970 W"
	raw := pngWithText(pngOf(t, picture), "Comment", secret)
	if !bytes.Contains(raw, []byte(secret)) {
		t.Fatalf("the fixture lost its metadata")
	}

	asset, err := service.SaveIcon(change(dossier), encoded(raw))
	if err != nil {
		t.Fatalf("saving the icon: %v", err)
	}
	if asset.ID == "" || asset.Address != "/dossier-asset/"+asset.ID {
		t.Fatalf("unexpected asset: %+v", asset)
	}
	var mime, digest string
	var width, height128 int
	var stored []byte
	if err := dossier.Session.Catalog.QueryRow(`SELECT mime, width, height, sha256, png FROM assets WHERE id = ?`, asset.ID).
		Scan(&mime, &width, &height128, &digest, &stored); err != nil {
		t.Fatalf("reading the stored icon: %v", err)
	}
	if mime != "image/png" || width != iconSize || height128 != iconSize || digest != atomicfile.SHA256(stored) {
		t.Fatalf("unexpected stored icon: %s %dx%d", mime, width, height128)
	}
	if bytes.Contains(stored, []byte(secret)) || bytes.Contains(stored, []byte("tEXt")) {
		t.Fatalf("the stored icon kept the metadata of the upload")
	}
	normalized, err := png.Decode(bytes.NewReader(stored))
	if err != nil {
		t.Fatalf("the stored icon is not a PNG: %v", err)
	}
	if bounds := normalized.Bounds(); bounds.Dx() != iconSize || bounds.Dy() != iconSize {
		t.Fatalf("the stored icon is %dx%d", bounds.Dx(), bounds.Dy())
	}
	const tolerance = 0x0800
	for _, point := range [][2]int{{0, 0}, {iconSize - 1, 0}, {0, iconSize - 1}, {iconSize - 1, iconSize - 1}, {iconSize / 2, iconSize / 2}} {
		redPart, greenPart, bluePart, alpha := normalized.At(point[0], point[1]).RGBA()
		if redPart > tolerance || bluePart > tolerance || greenPart < 0xFFFF-tolerance || alpha != 0xFFFF {
			t.Fatalf("pixel %v is outside the centered square: %d %d %d %d", point, redPart, greenPart, bluePart, alpha)
		}
	}

	// The same image is stored once, however it is sent.
	again, err := service.SaveIcon(change(dossier), "data:image/png;base64,"+encoded(raw))
	if err != nil || again.ID != asset.ID || dossier.Count(`SELECT COUNT(*) FROM assets`) != 1 {
		t.Fatalf("the same image was stored twice: %+v (%v)", again, err)
	}
	// The same pixels without the metadata are the same icon.
	stripped, err := service.SaveIcon(change(dossier), encoded(pngOf(t, picture)))
	if err != nil || stripped.ID != asset.ID {
		t.Fatalf("metadata made another icon: %+v (%v)", stripped, err)
	}
	var photograph bytes.Buffer
	if err := jpeg.Encode(&photograph, solid(40, 90, blue), nil); err != nil {
		t.Fatalf("encoding a JPEG: %v", err)
	}
	other, err := service.SaveIcon(change(dossier), encoded(photograph.Bytes()))
	if err != nil || other.ID == asset.ID || dossier.Count(`SELECT COUNT(*) FROM assets`) != 2 {
		t.Fatalf("a JPEG must be accepted as another icon: %+v (%v)", other, err)
	}

	var animation bytes.Buffer
	if err := gif.Encode(&animation, solid(16, 16, red), nil); err != nil {
		t.Fatalf("encoding a GIF: %v", err)
	}
	const megabyte = 1024 * 1024
	refused := []struct {
		label   string
		encoded string
	}{
		{"not base64", "this is not base64!"},
		{"not an image", encoded([]byte("# A note, not a picture\n"))},
		{"format that is not accepted", encoded(animation.Bytes())},
		{"larger than 5 MB", encoded(append(pngOf(t, solid(8, 8, red)), make([]byte, maximumIconBytes)...))},
		{"far larger than 5 MB", encoded(make([]byte, 2*maximumIconBytes+megabyte))},
		{"dimensions too large to decode", encoded(pngHeaderOnly(maximumIconDimension+1, maximumIconDimension+1))},
		{"header without pixels", encoded(pngHeaderOnly(16, 16))},
		{"empty", ""},
	}
	for _, scenario := range refused {
		t.Run(scenario.label, func(t *testing.T) {
			_, err := service.SaveIcon(change(dossier), scenario.encoded)
			requireKind(t, err, failures.KindInvalidInput)
			if dossier.Count(`SELECT COUNT(*) FROM assets`) != 2 {
				t.Fatalf("a refused image was stored")
			}
		})
	}

	// The window reads the icon from the asset route, and only from it.
	handler := service.AssetMiddleware(http.NotFoundHandler())
	served := httptest.NewRecorder()
	handler.ServeHTTP(served, httptest.NewRequest(http.MethodGet, asset.Address, nil))
	if served.Code != http.StatusOK || served.Header().Get("Content-Type") != "image/png" || !bytes.Equal(served.Body.Bytes(), stored) {
		t.Fatalf("the icon is not served as stored: %d %s", served.Code, served.Header().Get("Content-Type"))
	}
	for _, address := range []string{"/dossier-asset/no-such-icon", "/dossier-asset/", "/index.html"} {
		absent := httptest.NewRecorder()
		handler.ServeHTTP(absent, httptest.NewRequest(http.MethodGet, address, nil))
		if absent.Code != http.StatusNotFound {
			t.Fatalf("%s answered %d", address, absent.Code)
		}
	}

	// Icons are used by projects and companies; one nothing references is
	// deleted on the next start, a referenced one never.
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", IconID: asset.ID})
	if created.Project.IconAddress != asset.Address || propertiesAt(t, dossier, created.FolderPath).Icon != asset.ID {
		t.Fatalf("the project does not carry its icon: %+v", created.Project)
	}
	service.Recover(dossier.Session)
	if dossier.Count(`SELECT COUNT(*) FROM assets WHERE id = ?`, asset.ID) != 1 || dossier.Count(`SELECT COUNT(*) FROM assets`) != 1 {
		t.Fatalf("expected the referenced icon alone to remain")
	}
	company := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA", IconID: asset.ID})
	if company.IconAddress != asset.Address {
		t.Fatalf("the company does not carry its icon: %+v", company)
	}
	// Removing the icon from the project drops the key from its sidecar.
	input := formOf(mustProject(t, service, created.Project.ID))
	input.IconID = ""
	mustSaveProperties(t, dossier, service, created.Project.ID, input)
	if _, found := documentAt(t, dossier, created.FolderPath).Value(sidecar.FieldIcon); found {
		t.Fatalf("the sidecar still names an icon")
	}
	service.Recover(dossier.Session)
	if dossier.Count(`SELECT COUNT(*) FROM assets WHERE id = ?`, asset.ID) != 1 {
		t.Fatalf("an icon a company still uses was deleted")
	}

	t.Run("read-only dossier stores nothing", func(t *testing.T) {
		readOnly, readOnlyService := openCatalog(t, sessiontest.ReadOnly())
		_, err := readOnlyService.SaveIcon(change(readOnly), encoded(raw))
		requireKind(t, err, failures.KindReadOnly)
		if readOnly.Count(`SELECT COUNT(*) FROM assets`) != 0 {
			t.Fatalf("a read-only session stored an icon")
		}
	})
}

func TestMoveBetweenProjectsReplacesInheritedFields(t *testing.T) {
	dossier, service := openCatalog(t)
	session := dossier.Session
	ppfa := mustSaveCompany(t, dossier, service, CompanyInput{Name: "PPFA"})
	side := mustSaveCompany(t, dossier, service, CompanyInput{Name: "Side Projects"})
	alpha := mustCreateProject(t, dossier, service, ProjectInput{Name: "Alpha", CompanyID: ppfa.ID, Tags: []string{"Finance", "Reporting"}})
	beta := mustCreateProject(t, dossier, service, ProjectInput{Name: "Beta", CompanyID: side.ID, Personal: true, Tags: []string{"Garden"}})
	const branch, deep = "projects/Alpha/Branch", "projects/Alpha/Branch/Deep"
	dossier.Mkdir(deep)
	dossier.Mkdir("projects/Alpha/Other")
	dossier.Mkdir("projects/Beta/Notes")
	dossier.Mkdir("projects/#ARCHIVE")
	dossier.Write("projects/#POTENTIAL/Gamma/index.md", "# Gamma\n")
	dossier.Mkdir("reference/Library/Shelf")
	dossier.Write(branch+"/note.md", "# A note\n")
	if result := service.Adopt(session, []string{"projects/#POTENTIAL/Gamma"}, nil); len(result.Enrolled) != 1 {
		t.Fatalf("enrolling the grouped project: %+v", result)
	}
	service.Reconcile(session, nil, true)
	withLocalContent(t, dossier, branch, "# local to the branch\nagenda_owner: Sam\n", "Branch notes.\n")

	previews := []struct {
		label             string
		source            string
		isDirectory       bool
		destination       string
		name              string
		sourceProject     string
		targetProject     string
		replaces, removes bool
		movesProject      bool
		folders           int
		blocked           bool
	}{
		{label: "branch into another project", source: branch, isDirectory: true, destination: "projects/Beta", name: "Branch",
			sourceProject: alpha.Project.ID, targetProject: beta.Project.ID, replaces: true, folders: 2},
		{label: "branch into a subfolder of another project", source: branch, isDirectory: true, destination: "projects/Beta/Notes", name: "Renamed",
			sourceProject: alpha.Project.ID, targetProject: beta.Project.ID, replaces: true, folders: 2},
		{label: "branch out of every project", source: branch, isDirectory: true, destination: "reference", name: "Branch",
			sourceProject: alpha.Project.ID, removes: true, folders: 2},
		{label: "branch inside its own project", source: branch, isDirectory: true, destination: "projects/Alpha/Other", name: "Branch",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID},
		{label: "ordinary folder into a project", source: "reference/Library", isDirectory: true, destination: "projects/Beta", name: "Library",
			targetProject: beta.Project.ID, replaces: true, folders: 2},
		{label: "ordinary folder between ordinary folders", source: "reference/Library/Shelf", isDirectory: true, destination: "reference", name: "Shelf"},
		{label: "file into another project", source: branch + "/note.md", destination: "projects/Beta", name: "note.md",
			sourceProject: alpha.Project.ID, targetProject: beta.Project.ID},
		{label: "project into another project", source: "projects/Alpha", isDirectory: true, destination: "projects/Beta", name: "Alpha",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID, movesProject: true, blocked: true},
		{label: "project into a subfolder of another project", source: "projects/Alpha", isDirectory: true, destination: "projects/Beta/Notes", name: "Alpha",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID, movesProject: true, blocked: true},
		{label: "project out of the projects folder", source: "projects/Alpha", isDirectory: true, destination: "reference", name: "Alpha",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID, movesProject: true, blocked: true},
		{label: "project into a grouping folder", source: "projects/Alpha", isDirectory: true, destination: "projects/#ARCHIVE", name: "Alpha",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID, movesProject: true},
		{label: "project renamed in place", source: "projects/Alpha", isDirectory: true, destination: "projects", name: "Alpha 2027",
			sourceProject: alpha.Project.ID, targetProject: alpha.Project.ID, movesProject: true},
		{label: "grouping folder into a project", source: "projects/#POTENTIAL", isDirectory: true, destination: "projects/Beta", name: "#POTENTIAL",
			targetProject: beta.Project.ID, blocked: true},
		{label: "grouping folder out of the projects folder", source: "projects/#POTENTIAL", isDirectory: true, destination: "reference", name: "#POTENTIAL",
			blocked: true},
		{label: "grouping folder renamed in place", source: "projects/#POTENTIAL", isDirectory: true, destination: "projects", name: "#SOMEDAY"},
	}
	identifierOf := func(project *domain.Project) string {
		if project == nil {
			return ""
		}
		return project.ID
	}
	for _, scenario := range previews {
		t.Run(scenario.label, func(t *testing.T) {
			impact, err := service.MoveImpact(session, scenario.source, scenario.isDirectory, scenario.destination, scenario.name)
			if err != nil {
				t.Fatalf("previewing the move: %v", err)
			}
			if identifierOf(impact.SourceProject) != scenario.sourceProject || identifierOf(impact.TargetProject) != scenario.targetProject {
				t.Fatalf("unexpected projects: source %q, target %q", identifierOf(impact.SourceProject), identifierOf(impact.TargetProject))
			}
			if impact.ReplacesInherited != scenario.replaces || impact.RemovesInherited != scenario.removes ||
				impact.MovesProject != scenario.movesProject || impact.Folders != scenario.folders || (impact.Blocked != "") != scenario.blocked {
				t.Fatalf("unexpected impact: %+v", impact)
			}
		})
	}
	// The preview shows what the branch would take: company, personal, tags.
	impact, err := service.MoveImpact(session, branch, true, "projects/Beta", "Branch")
	if err != nil || impact.SourceProject.Company.ID != ppfa.ID || impact.TargetProject.Company.ID != side.ID ||
		impact.SourceProject.Personal || !impact.TargetProject.Personal {
		t.Fatalf("the preview lacks the company and personal status of both sides: %+v (%v)", impact, err)
	}

	// Into another project: the whole branch takes its identifier and fields,
	// and keeps what is its own.
	const moved, movedDeep = "projects/Beta/Branch", "projects/Beta/Branch/Deep"
	moveOnDisk(t, dossier, branch, moved)
	if err := service.AfterMove(session, moved); err != nil {
		t.Fatalf("applying the move: %v", err)
	}
	requireConverged(t, dossier, "projects/Beta", moved, movedDeep)
	for _, folder := range []string{moved, movedDeep} {
		properties := propertiesAt(t, dossier, folder)
		if properties.ProjectID != beta.Project.ID || properties.OrgKey != "side-projects" || !properties.Personal {
			t.Fatalf("%s kept fields of the project it left: %+v", folder, properties)
		}
		requireStrings(t, "the tags of "+folder, properties.Tags, "garden")
		if state, projectID := folderState(t, dossier, folder); state != stateCurrent || projectID != beta.Project.ID {
			t.Fatalf("%s is recorded as %q of %q", folder, state, projectID)
		}
	}
	for _, kept := range []string{"# local to the branch\n", "agenda_owner: Sam\n", "---\nBranch notes.\n"} {
		if !strings.Contains(dossier.Read(sidecarOf(moved)), kept) {
			t.Fatalf("the moved branch lost %q:\n%s", kept, dossier.Read(sidecarOf(moved)))
		}
	}
	if context, err := service.ContextFor(session, moved+"/note.md", false); err != nil || context == nil || context.Project.ID != beta.Project.ID {
		t.Fatalf("the moved note belongs to %+v (%v)", context, err)
	}
	// Both projects are consistent afterwards: nothing left to write.
	settled := sidecarContents(t, dossier, "projects/Alpha", "projects/Alpha/Other", "projects/Beta", "projects/Beta/Notes", moved, movedDeep)
	service.Reconcile(session, nil, true)
	requireUnchanged(t, dossier, settled)
	for _, projectID := range []string{alpha.Project.ID, beta.Project.ID} {
		if conflicts, err := service.Conflicts(projectID); err != nil || len(conflicts) != 0 {
			t.Fatalf("the move left conflicts: %+v (%v)", conflicts, err)
		}
	}

	// Out of every project: only the app-managed fields go.
	const outside, outsideDeep = "reference/Branch", "reference/Branch/Deep"
	moveOnDisk(t, dossier, moved, outside)
	if err := service.AfterMove(session, outside); err != nil {
		t.Fatalf("applying the move out: %v", err)
	}
	const localOnly = "---\n# local to the branch\nagenda_owner: Sam\n---\nBranch notes.\n"
	if dossier.Read(sidecarOf(outside)) != localOnly {
		t.Fatalf("the local content was not preserved alone:\n%s", dossier.Read(sidecarOf(outside)))
	}
	if dossier.Exists(sidecarOf(outsideDeep)) {
		t.Fatalf("a sidecar with nothing of its own must be removed")
	}
	if !dossier.Exists(outside + "/note.md") {
		t.Fatalf("the move out lost a note")
	}
	for _, folder := range []string{outside, outsideDeep} {
		if state, projectID := folderState(t, dossier, folder); state != "" || projectID != "" {
			t.Fatalf("%s is still recorded as %q of %q", folder, state, projectID)
		}
		if context, err := service.ContextFor(session, folder, true); err != nil || context != nil {
			t.Fatalf("%s still belongs to a project: %+v (%v)", folder, context, err)
		}
	}

	// A project root keeps its identifier and its files wherever it goes.
	rootBefore := sidecarContents(t, dossier, "projects/Alpha", "projects/Alpha/Other")
	moveOnDisk(t, dossier, "projects/Alpha", "projects/#ARCHIVE/Alpha")
	if err := service.AfterMove(session, "projects/#ARCHIVE/Alpha"); err != nil {
		t.Fatalf("applying the move of the project: %v", err)
	}
	service.Reconcile(session, nil, true)
	archived := mustProject(t, service, alpha.Project.ID)
	if archived.RootPath != "projects/#ARCHIVE/Alpha" || archived.Detached || len(service.Duplicates()) != 0 {
		t.Fatalf("the moved project is not linked to its folder: %+v", archived)
	}
	if dossier.Read(sidecarOf("projects/#ARCHIVE/Alpha")) != rootBefore["projects/Alpha"] ||
		dossier.Read(sidecarOf("projects/#ARCHIVE/Alpha/Other")) != rootBefore["projects/Alpha/Other"] {
		t.Fatalf("moving a project rewrote its sidecars")
	}
	if dossier.Count(`SELECT COUNT(*) FROM projects`) != 3 {
		t.Fatalf("moving a project changed the number of projects")
	}
}
