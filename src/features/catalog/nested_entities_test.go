package catalog

import (
	"strings"
	"testing"
)

func TestEntitiesNestWithoutLoopsAndMoveUpOnDelete(t *testing.T) {
	dossier, service := openCatalog(t)
	top := mustSaveEntity(t, dossier, service, EntityInput{Name: "Acme"})
	middle := mustSaveEntity(t, dossier, service, EntityInput{Name: "Platform", ParentID: top.ID})
	bottom := mustSaveEntity(t, dossier, service, EntityInput{Name: "Loader", ParentID: middle.ID})
	if middle.ParentID != top.ID || bottom.ParentID != middle.ID {
		t.Fatalf("%+v %+v", middle, bottom)
	}
	for _, parent := range []string{top.ID, bottom.ID, "missing"} {
		change := change(dossier)
		change.ExpectedRevision = top.Revision
		if _, err := service.SaveEntity(change, EntityInput{ID: top.ID, Name: top.Name, ParentID: parent}); err == nil {
			t.Fatalf("parent %q was accepted", parent)
		}
	}
	if err := service.DeleteEntity(change(dossier), middle.ID, ""); err != nil {
		t.Fatal(err)
	}
	entities, err := service.ListEntities()
	if err != nil {
		t.Fatal(err)
	}
	for _, entity := range entities {
		if entity.ID == bottom.ID && entity.ParentID != top.ID {
			t.Fatalf("it did not move up: %+v", entity)
		}
	}
}

func TestProjectActivityFollowsTheNewestFile(t *testing.T) {
	dossier, service := openCatalog(t)
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning"})
	activity, err := service.ProjectActivity()
	if err != nil || activity[created.Project.ID] == "" {
		t.Fatalf("%v %v", activity, err)
	}
}

func TestMovingAProjectToAnotherEntityRewritesItsFile(t *testing.T) {
	dossier, service := openCatalog(t)
	first := mustSaveEntity(t, dossier, service, EntityInput{Name: "Acme"})
	second := mustSaveEntity(t, dossier, service, EntityInput{Name: "Globex"})
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning", EntityID: first.ID, Tags: []string{"Kept"}})
	for _, move := range []struct{ entity, want string }{{second.ID, "globex"}, {"", ""}} {
		project := mustProject(t, service, created.Project.ID)
		change := change(dossier)
		change.ExpectedRevision = project.Revision
		if _, err := service.SetProjectEntity(change, project.ID, move.entity); err != nil {
			t.Fatal(err)
		}
		project = mustProject(t, service, project.ID)
		content := dossier.Read(sidecarOf(created.FolderPath))
		if (project.Entity == nil) != (move.want == "") || len(project.Tags) != 1 ||
			strings.Contains(content, "acme") || !strings.Contains(content, move.want) {
			t.Fatalf("%+v\n%s", project, content)
		}
	}
}

func TestRenamingAProjectFolderRenamesTheProject(t *testing.T) {
	dossier, service := openCatalog(t)
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Annual planning"})
	const renamed = "projects/Yearly plan"
	moveOnDisk(t, dossier, created.FolderPath, renamed)
	if err := service.AfterRename(dossier.Session, created.FolderPath, renamed); err != nil {
		t.Fatal(err)
	}
	content := dossier.Read(sidecarOf(renamed))
	if name := mustProject(t, service, created.Project.ID).DisplayName; name != "Yearly plan" ||
		!strings.Contains(content, `project: "Yearly plan"`) {
		t.Fatalf("%q\n%s", name, content)
	}
}
