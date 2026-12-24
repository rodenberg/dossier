package feeds

import (
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

type fakeCatalog struct{ projects []domain.Project }

func (fake *fakeCatalog) EntitiesOf(*session.Session) ([]domain.Entity, error) {
	return []domain.Entity{{ID: "1", OrgKey: "acme", Name: "Acme", IsDefault: true}}, nil
}

func (fake *fakeCatalog) TagsOf(*session.Session) ([]domain.Tag, error) { return nil, nil }

func (fake *fakeCatalog) ProjectsOf(*session.Session) ([]domain.Project, error) {
	return fake.projects, nil
}

func (fake *fakeCatalog) TodosOf(*session.Session) ([]domain.Todo, error) { return nil, nil }

func TestExportWritesAndUpdatesTheFeeds(t *testing.T) {
	dossier := sessiontest.New(t)
	catalog := &fakeCatalog{}
	service := NewService(dossier.Holder, catalog)

	service.Export(dossier.Session)
	for name, expected := range map[string]string{
		"entities.json": `"key": "acme"`,
		"tags.json":     `"tags": []`,
		"projects.json": `"projects": []`,
		"todo.json":     `"todos": []`,
	} {
		if content := dossier.Read("∞/feeds/" + name); !strings.Contains(content, expected) {
			t.Fatalf("%s:\n%s", name, content)
		}
	}

	catalog.projects = []domain.Project{{ID: "2", DisplayName: "A → B", Entity: &domain.Entity{OrgKey: "acme"}}}
	service.Export(dossier.Session)
	if content := dossier.Read("∞/feeds/projects.json"); !strings.Contains(content, `"name": "A → B"`) {
		t.Fatal(content)
	}
}

func TestAFeedIsWrittenOnlyWhenTheRecordsOfThisMacChange(t *testing.T) {
	dossier := sessiontest.New(t)
	catalog := &fakeCatalog{}
	service := NewService(dossier.Holder, catalog)
	const path, other = "∞/feeds/projects.json", `{"projects":["of another Mac"]}`
	dossier.Write(path, other)

	service.Export(dossier.Session)
	if dossier.Read(path) != other {
		t.Fatal("the feed of another Mac was replaced")
	}
	catalog.projects = []domain.Project{{ID: "2", DisplayName: "Merged"}}
	service.Absorb(dossier.Session)
	service.Export(dossier.Session)
	if dossier.Read(path) != other {
		t.Fatal("records taken from another Mac were written")
	}
	catalog.projects = []domain.Project{{ID: "2", DisplayName: "Changed here"}}
	service.Export(dossier.Session)
	if !strings.Contains(dossier.Read(path), "Changed here") {
		t.Fatal("a change of this Mac was not written")
	}
}
