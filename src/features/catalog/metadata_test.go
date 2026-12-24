package catalog

import (
	"strings"
	"testing"
)

func TestRootMetadataSurvivesASaveOfTheProperties(t *testing.T) {
	dossier, service := openCatalog(t)
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Atlas", Ticket: "ES-1"})
	root := created.FolderPath

	details := map[string]any{"key": "ES-1", "description": "one\ntwo"}
	if err := service.WriteRootMetadata(dossier.Session, created.Project.ID, "ticket_details", details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dossier.Read(sidecarOf(root)), "ticket_details:") {
		t.Fatal(dossier.Read(sidecarOf(root)))
	}

	// The catalog followed the file, so a save is not refused as stale.
	input := formOf(mustProject(t, service, created.Project.ID))
	input.Priority = "high"
	mustSaveProperties(t, dossier, service, created.Project.ID, input)
	if content := dossier.Read(sidecarOf(root)); !strings.Contains(content, "ticket_details:") || !strings.Contains(content, "priority: high") {
		t.Fatal(content)
	}

	if err := service.WriteRootMetadata(dossier.Session, created.Project.ID, "ticket_details", nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dossier.Read(sidecarOf(root)), "ticket_details") {
		t.Fatal("the key stayed")
	}
}
