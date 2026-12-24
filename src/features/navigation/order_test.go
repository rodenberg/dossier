package navigation

import (
	"slices"
	"testing"

	"dossier/src/shared/sessiontest"
)

func TestTheRootFoldersAreInTheirPlaces(t *testing.T) {
	dossier := sessiontest.New(t)
	entries := []Entry{{Name: "sandbox", Folder: true, Sandbox: true}, {Name: "__ARCHIVE__", Folder: true},
		{Name: "projects", Folder: true}, {Name: "Reference", Folder: true}, {Name: "resources", Folder: true},
		{Name: "system", Folder: true}, {Name: "personal", Folder: true}, {Name: "operations", Folder: true}, {Name: "agents.md"}}
	pinRootFolders(dossier.Session, entries)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	want := []string{"system", "projects", "operations", "personal", "resources", "Reference", "__ARCHIVE__", "agents.md", "sandbox"}
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
}
