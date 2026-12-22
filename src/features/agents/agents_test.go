package agents

import (
	"os"
	"path/filepath"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/sessiontest"
)

func TestAgentsIsCreatedSavedAndNotOverwritten(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder)
	document, err := service.Open()
	if err != nil || document.Path != "agents.md" || document.Content == "" {
		t.Fatal(document, err)
	}
	saved, err := service.Save(domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}, "# New\n", document.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dossier.Root, "agents.md"), []byte("elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Save(domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}, "lost", saved.Hash); err == nil {
		t.Fatal("a change made elsewhere was overwritten")
	}
}
