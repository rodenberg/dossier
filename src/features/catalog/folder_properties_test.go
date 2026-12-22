package catalog

import (
	"strings"
	"testing"

	"dossier/src/shared/failures"
)

func TestAnyFolderCanBeGivenProperties(t *testing.T) {
	dossier, service := openCatalog(t)
	dossier.Mkdir("research/incidents")
	const note = "---\ntags: [old]\nowner: Sam\n---\nKeep this.\n"
	dossier.Write(sidecarOf("research"), note)

	found, err := service.PropertiesOfFolder("research")
	if err != nil || found.ProjectID != "" || found.Folders != 2 {
		t.Fatalf("unexpected answer for a plain folder: %+v (%v)", found, err)
	}
	summary, err := service.AddProperties(change(dossier), "research", ProjectInput{Name: "Research", Tags: []string{"Security"}})
	if err != nil || !summary.Complete {
		t.Fatalf("adding properties: %+v (%v)", summary, err)
	}
	requireStrings(t, "the tags", propertiesAt(t, dossier, "research").Tags, "old", "security")
	requireSameSidecar(t, dossier, "research/incidents", "research")
	if written := dossier.Read(sidecarOf("research")); !strings.Contains(written, "owner: Sam") || !strings.Contains(written, "Keep this.") {
		t.Fatalf("the hand-written content was lost: %s", written)
	}

	below, err := service.PropertiesOfFolder("research/incidents")
	if err != nil || below.ProjectID != summary.ProjectID {
		t.Fatalf("a folder below must share the properties: %+v (%v)", below, err)
	}
	_, err = service.AddProperties(change(dossier), "research/incidents", ProjectInput{Name: "Again"})
	requireKind(t, err, failures.KindConflict)
}

func TestTheProjectsFolderCannotBeGivenProperties(t *testing.T) {
	dossier, service := openCatalog(t)
	dossier.Mkdir("projects")
	for _, folder := range []string{"", "projects"} {
		_, err := service.AddProperties(change(dossier), folder, ProjectInput{Name: "All"})
		requireKind(t, err, failures.KindInvalidInput)
	}
}

func TestAProjectThatLostItsFolderIsTakenInAgain(t *testing.T) {
	dossier, service := openCatalog(t)
	dossier.Mkdir("work/atlas/notes")
	summary, err := service.AddProperties(change(dossier), "work/atlas", ProjectInput{Name: "Atlas"})
	if err != nil {
		t.Fatal(err)
	}
	// As after the folders were reorganized: the record stays, its folder is gone.
	for _, query := range []string{`UPDATE projects SET root_folder_id = NULL`, `DELETE FROM folder_context`} {
		if _, err := dossier.Session.Catalog.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	// Opened from a folder below, the top one still becomes the root.
	found, err := service.PropertiesOfFolder("work/atlas/notes")
	if err != nil || found.ProjectID != summary.ProjectID {
		t.Fatalf("not taken in: %+v (%v)", found, err)
	}
	project, err := service.Project(summary.ProjectID)
	if err != nil || project.RootPath != "work/atlas" || project.Detached {
		t.Fatalf("project is %+v (%v)", project, err)
	}
	// A copy of a project that is where it belongs is still left alone.
	dossier.Write(sidecarOf("copy"), dossier.Read(sidecarOf("work/atlas")))
	if copied, err := service.PropertiesOfFolder("copy"); err != nil || copied.ProjectID != "" {
		t.Fatalf("a copy was taken in: %+v (%v)", copied, err)
	}
}
