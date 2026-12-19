package catalog

import (
	"strings"
	"testing"

	"dossier/src/shared/failures"
)

func TestHomepageProjectionIsExplicitAndChecked(t *testing.T) {
	dossier, service := openCatalog(t)
	created := mustCreateProject(t, dossier, service, ProjectInput{Name: "Planning", NewCompany: &CompanyInput{Name: "Acme"}})
	path := created.FolderPath + "/_INDEX.md"
	const original = "---\r\ntags: [finance] # local\r\npriority: high\r\n---\r\n# Keep this heading\r\n"
	dossier.Write(path, original)
	preview, err := service.PreviewHomepage(created.Project.ID)
	if err != nil || preview.Path != path || len(preview.Changes) != 4 || dossier.Read(path) != original {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	mutation := change(dossier)
	mutation.ExpectedRevision = preview.Revision
	apply := func() error { return service.UpdateHomepage(mutation, created.Project.ID, preview.Token) }
	dossier.Write(path, original+"external edit")
	requireKind(t, apply(), failures.KindPlanExpired)
	if dossier.Read(path) != original+"external edit" {
		t.Fatal("lost external edit")
	}
	dossier.Write(path, original)
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	after := dossier.Read(path)
	for _, wanted := range []string{"tags: [finance] # local", "type: \"project\"", "org: \"[[acme]]\"", "status: \"active\"", "---\r\n# Keep this heading\r\n"} {
		if !strings.Contains(after, wanted) {
			t.Errorf("missing %q in %q", wanted, after)
		}
	}
	if strings.Contains(after, "priority:") || dossier.Read(created.HomepagePath) != homepageOf("Planning") {
		t.Fatal("wrong homepage or removed field")
	}
	if next, err := service.PreviewHomepage(created.Project.ID); err != nil || len(next.Changes) > 0 {
		t.Fatalf("repeat preview: %+v %v", next, err)
	}
	dossier.Write(path, "---\nstatus: unfinished\n")
	if _, err := service.PreviewHomepage(created.Project.ID); err == nil {
		t.Fatal("accepted unclosed metadata")
	}
}
