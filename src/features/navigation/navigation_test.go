package navigation

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/visibility"
)

const (
	placeholderDigest = "0123456789abcdef0123456789abcdef"
	pngBytes          = "\x89PNG\r\n\x1a\n not really an image, only bytes to serve"
	outsideSecret     = "bytes that live outside the dossier"
	unreadableMode    = 0o000
	readableMode      = 0o644
	readableFolder    = 0o755
)

// fakeProjects stands in for the catalog feature.
type fakeProjects struct {
	// roots are the project folders, by dossier path.
	roots map[string]domain.Project
	// contexts are the folders that belong to a project, by dossier path.
	contexts map[string]*domain.ProjectContext
}

func (projects *fakeProjects) ProjectRoots(current *session.Session, parentPath string) (map[string]domain.Project, error) {
	found := map[string]domain.Project{}
	for folder, project := range projects.roots {
		if pathkeys.Parent(folder) == parentPath {
			found[current.Key(folder)] = project
		}
	}
	return found, nil
}

func (projects *fakeProjects) ContextFor(_ *session.Session, relativePath string, isDirectory bool) (*domain.ProjectContext, error) {
	folder := relativePath
	if !isDirectory {
		folder = pathkeys.Parent(relativePath)
	}
	return projects.contexts[folder], nil
}

// fixture is a temporary dossier with the navigation service over it.
type fixture struct {
	*sessiontest.Dossier
	service  *Service
	projects *fakeProjects
}

func newFixture(t *testing.T, options ...sessiontest.Option) *fixture {
	t.Helper()
	dossier := sessiontest.New(t, options...)
	projects := &fakeProjects{roots: map[string]domain.Project{}, contexts: map[string]*domain.ProjectContext{}}
	return &fixture{Dossier: dossier, projects: projects, service: NewService(dossier.Holder, dossier.Device, projects)}
}

// withPatterns adds ignore patterns to the default ones.
func withPatterns(patterns ...string) sessiontest.Option {
	return sessiontest.WithSetting(session.SettingIgnorePatterns, append(visibility.DefaultPatterns(), patterns...))
}

// index adds a file row to the catalog, as a scan would have.
func (dossier *fixture) index(relativePath string) {
	dossier.T.Helper()
	current := dossier.Session
	folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relativePath), current.CaseSensitive)
	if err != nil {
		dossier.T.Fatalf("creating the folder row of %s: %v", relativePath, err)
	}
	name := pathkeys.Base(relativePath)
	if _, err := current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, size, mtime_ns, md5, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, 1, ?, ?)`, folderID, relativePath, current.Key(relativePath), name, pathkeys.NameKey(name),
		pathkeys.Extension(name), placeholderDigest, database.FormatTime(time.Now())); err != nil {
		dossier.T.Fatalf("creating the file row of %s: %v", relativePath, err)
	}
}

// folderRow adds a folder row to the catalog and returns its identifier.
func (dossier *fixture) folderRow(relativePath string) string {
	dossier.T.Helper()
	identifier, err := catalogrows.EnsureFolder(dossier.Session.Catalog, relativePath, dossier.Session.CaseSensitive)
	if err != nil {
		dossier.T.Fatalf("creating the folder row of %s: %v", relativePath, err)
	}
	return identifier
}

func (dossier *fixture) execute(query string, arguments ...any) {
	dossier.T.Helper()
	if _, err := dossier.Session.Catalog.Exec(query, arguments...); err != nil {
		dossier.T.Fatalf("running %q: %v", query, err)
	}
}

// outside writes a file beside the dossier folder, still inside the
// temporary directory of the test.
func (dossier *fixture) outside(name string, content string) string {
	dossier.T.Helper()
	path := filepath.Join(filepath.Dir(dossier.Root), name)
	if err := os.WriteFile(path, []byte(content), readableMode); err != nil {
		dossier.T.Fatalf("writing %s outside the dossier: %v", name, err)
	}
	return path
}

func (dossier *fixture) symlink(target string, relativePath string) {
	dossier.T.Helper()
	if err := os.Symlink(target, dossier.Path(relativePath)); err != nil {
		dossier.T.Fatalf("linking %s: %v", relativePath, err)
	}
}

// lock makes a file or folder unreadable until the test ends.
func (dossier *fixture) lock(relativePath string) {
	dossier.T.Helper()
	absolute := dossier.Path(relativePath)
	information, err := os.Stat(absolute)
	if err != nil {
		dossier.T.Fatalf("reading the mode of %s: %v", relativePath, err)
	}
	if err := os.Chmod(absolute, unreadableMode); err != nil {
		dossier.T.Fatalf("locking %s: %v", relativePath, err)
	}
	dossier.T.Cleanup(func() { _ = os.Chmod(absolute, information.Mode().Perm()) })
}

func (dossier *fixture) list(folder string) []Entry {
	dossier.T.Helper()
	listing, err := dossier.service.ListChildren(folder, 0, 0)
	if err != nil {
		dossier.T.Fatalf("listing %q: %v", folder, err)
	}
	return listing.Entries
}

func (dossier *fixture) preview(relativePath string) Preview {
	dossier.T.Helper()
	preview, err := dossier.service.ReadPreview(relativePath)
	if err != nil {
		dossier.T.Fatalf("previewing %s: %v", relativePath, err)
	}
	return preview
}

func entryNames(entries []Entry) []string {
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name
	}
	return names
}

func entryPaths(entries []Entry) []string {
	paths := make([]string, len(entries))
	for index, entry := range entries {
		paths[index] = entry.Path
	}
	return paths
}

func assertKind(t *testing.T, label string, err error, kind failures.Kind) {
	t.Helper()
	if !failures.Is(err, kind) {
		t.Errorf("%s: got error %v, want a %s failure", label, err, kind)
	}
}

func assertNotListed(t *testing.T, entries []Entry, names ...string) {
	t.Helper()
	for _, entry := range entries {
		for _, hidden := range names {
			if strings.EqualFold(entry.Name, hidden) {
				t.Errorf("%s is listed at %s", hidden, entry.Path)
			}
		}
	}
}

var (
	tagPattern       = regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9]*)((?:\s[^<>]*)?)>`)
	attributePattern = regexp.MustCompile(`([a-zA-Z-]+)="([^"]*)"`)
)

var forbiddenTags = map[string]bool{
	"script": true, "iframe": true, "object": true, "embed": true, "style": true, "link": true, "meta": true,
	"form": true, "base": true, "svg": true, "video": true, "audio": true, "source": true, "button": true, "textarea": true,
}

// assertSafeHTML reads every element of a rendered note: no active
// element, no event handler, no address that leaves the dossier unasked.
func assertSafeHTML(t *testing.T, rendered string) {
	t.Helper()
	for _, tag := range tagPattern.FindAllStringSubmatch(rendered, -1) {
		name := strings.ToLower(tag[1])
		if forbiddenTags[name] {
			t.Errorf("the page holds an active element: %s", tag[0])
		}
		for _, attribute := range attributePattern.FindAllStringSubmatch(tag[2], -1) {
			key, value := strings.ToLower(attribute[1]), strings.ToLower(html.UnescapeString(attribute[2]))
			switch {
			case strings.HasPrefix(key, "on") || key == "srcdoc" || key == "style":
				t.Errorf("the page holds the active attribute %s in %s", key, tag[0])
			case key == "src" && !strings.HasPrefix(value, fileRoute):
				t.Errorf("the page loads %q, which is not a dossier file", value)
			case key == "href" && value != "#" && !strings.HasPrefix(value, "#") &&
				!strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") && !strings.HasPrefix(value, "mailto:"):
				t.Errorf("the page links to %q", value)
			}
		}
		if name == "input" && !strings.Contains(tag[2], "disabled") {
			t.Errorf("the page holds an editable control: %s", tag[0])
		}
	}
}

func TestA03HiddenItemsNeverSurface(t *testing.T) {
	dossier := newFixture(t, withPatterns("private", "*.secret"))
	const source = "projects/Alpha/index.md"
	dossier.Write(source, strings.Join([]string{
		"# Alpha",
		"The words secret-plan stay readable in this note.",
		"[[secret-plan]] and [[private/secret-plan|the plan]] and [side](_.md) and [environment](.env)",
		"[database](../../index.db) and [draft](draft.tmp) and [module](node_modules/package/readme.md)",
		"![diagram](private/diagram.png) and ![[private/diagram.png]] and ![[budget.secret]]",
		"[visible](visible.md) and ![shown](shown.png)",
	}, "\n\n"))
	hidden := []string{
		"projects/Alpha/_.md",
		"projects/Alpha/draft.tmp",
		"projects/Alpha/budget.secret",
		"projects/Alpha/.env",
		"projects/Alpha/.git/config",
		"projects/Alpha/node_modules/package/readme.md",
		"projects/Alpha/private/secret-plan.md",
		"projects/Alpha/private/diagram.png",
		"projects/Alpha/_ (Ron's conflicted copy 2026-12-18).md",
		"projects/Alpha/.dossier-staging-0001/index.md",
		"projects/Alpha/id_rsa",
		"projects/Alpha/server.pem",
		"index.db",
		"index.db-wal",
		"content.db",
		"dossier.db",
		"inbox/unknown/arrived.md",
	}
	for _, relativePath := range hidden {
		dossier.Write(relativePath, "hidden content of "+relativePath)
	}
	dossier.Write("projects/Alpha/visible.md", "# Visible\n")
	dossier.Write("projects/Alpha/shown.png", pngBytes)
	dossier.Mkdir("projects/Alpha/Bundle.app/Contents")
	dossier.symlink(dossier.outside("outside.md", outsideSecret), "projects/Alpha/linked.md")
	// Stale rows a scan left behind before the rules hid these paths.
	for _, relativePath := range []string{"projects/Alpha/private/secret-plan.md", "projects/Alpha/budget.secret", "inbox/unknown/arrived.md"} {
		dossier.index(relativePath)
	}
	for _, folder := range []string{"projects/Alpha/private", "projects/Alpha/node_modules", "projects/Alpha/.git", "inbox/unknown", "projects/Alpha/docs"} {
		dossier.folderRow(folder)
	}
	dossier.Mkdir("projects/Alpha/docs")

	t.Run("listings", func(t *testing.T) {
		entries := dossier.list("projects/Alpha")
		if !reflect.DeepEqual(entryNames(entries), []string{"docs", "index.md", "shown.png", "visible.md"}) {
			t.Errorf("the project folder lists %q", entryNames(entries))
		}
		root := dossier.list("")
		assertNotListed(t, root, "index.db", "index.db-wal", "content.db", "dossier.db", "inbox")
		if !reflect.DeepEqual(entryNames(root), []string{"projects"}) {
			t.Errorf("the dossier lists %q", entryNames(root))
		}
		for _, folder := range []string{
			"projects/Alpha/private", "projects/Alpha/node_modules", "projects/Alpha/node_modules/package", "projects/Alpha/.git",
			"projects/Alpha/.dossier-staging-0001", "inbox", "inbox/unknown",
		} {
			_, err := dossier.service.ListChildren(folder, 0, 0)
			assertKind(t, "listing "+folder, err, failures.KindTargetProtected)
			_, err = dossier.service.ResolveLanding(folder)
			assertKind(t, "landing of "+folder, err, failures.KindTargetProtected)
		}
	})

	t.Run("landing pages", func(t *testing.T) {
		dossier.Write("projects/Beta/_.md", "---\nnotebook_schema: 1\n---\n")
		dossier.Write("projects/Beta/notes.tmp", "temporary")
		dossier.Write("projects/Beta/private/index.md", "# Private\n")
		landing, err := dossier.service.ResolveLanding("projects/Beta")
		if err != nil || landing.State != LandingEmpty || landing.FilePath != "" {
			t.Errorf("a folder with only hidden notes lands on %+v (%v)", landing, err)
		}
	})

	t.Run("previews", func(t *testing.T) {
		for _, relativePath := range hidden {
			preview, err := dossier.service.ReadPreview(relativePath)
			assertKind(t, "previewing "+relativePath, err, failures.KindTargetProtected)
			if preview.Text != "" || preview.HTML != "" || preview.Address != "" {
				t.Errorf("the refused preview of %s carries content", relativePath)
			}
		}
		_, err := dossier.service.ReadPreview("projects/Alpha/linked.md")
		assertKind(t, "previewing a link", err, failures.KindTargetProtected)
	})

	t.Run("links and embeds", func(t *testing.T) {
		rendered := dossier.preview(source).HTML
		assertSafeHTML(t, rendered)
		if !strings.Contains(rendered, "secret-plan stay readable") {
			t.Errorf("hiding a file removed words written in another note")
		}
		for _, leak := range []string{"data-path=\"projects/Alpha/private", "data-path=\"projects/Alpha/_.md", "data-path=\"index.db",
			"data-path=\"projects/Alpha/.env", "data-path=\"projects/Alpha/draft.tmp", "data-path=\"projects/Alpha/node_modules",
			"data-path=\"projects/Alpha/budget.secret", "data-candidates", "private/diagram.png?", "hidden content"} {
			if strings.Contains(rendered, leak) {
				t.Errorf("the rendered note exposes a hidden target: %s", leak)
			}
		}
		if links := strings.Count(rendered, `class="internal-link"`); links != 1 {
			t.Errorf("the note holds %d resolved links, want only the visible one:\n%s", links, rendered)
		}
		if images := strings.Count(rendered, "<img "); images != 1 || !strings.Contains(rendered, "projects/Alpha/shown.png") {
			t.Errorf("the note holds %d images, want only the visible one:\n%s", images, rendered)
		}
		const hiddenReferences = 10
		if broken := strings.Count(rendered, `class="broken-link"`); broken != hiddenReferences {
			t.Errorf("%d references are shown unavailable, want %d:\n%s", broken, hiddenReferences, rendered)
		}
	})

	t.Run("recent files", func(t *testing.T) {
		for _, relativePath := range hidden {
			dossier.service.Opened(relativePath)
		}
		dossier.service.Opened("projects/Alpha/visible.md")
		recents, err := dossier.service.Recents()
		if err != nil || !reflect.DeepEqual(entryPaths(recents), []string{"projects/Alpha/visible.md"}) {
			t.Errorf("recent files are %q (%v)", entryPaths(recents), err)
		}
	})

	t.Run("destinations", func(t *testing.T) {
		destinations, err := dossier.service.Destinations("")
		if err != nil {
			t.Fatalf("listing destinations: %v", err)
		}
		var paths []string
		for _, destination := range destinations {
			paths = append(paths, destination.Path)
		}
		if !reflect.DeepEqual(paths, []string{"projects", "projects/Alpha", "projects/Alpha/docs"}) {
			t.Errorf("selectable destinations are %q", paths)
		}
	})

	t.Run("media route", func(t *testing.T) {
		handler := dossier.service.MediaMiddleware(http.NotFoundHandler())
		for _, relativePath := range []string{"projects/Alpha/private/diagram.png", "projects/Alpha/_.md", "index.db", "projects/Alpha/.env"} {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, mediaAddress(dossier.Session, relativePath), nil))
			if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "hidden content") {
				t.Errorf("the media route answered %d for %s", response.Code, relativePath)
			}
		}
	})
}

func TestA04LandingResolverNeverDescends(t *testing.T) {
	const folder = "reference/topic"
	dossier := newFixture(t)
	dossier.Write(folder+"/_index.md", "# Underscore index\n")
	dossier.Write(folder+"/index.md", "# Index\n")
	dossier.Write(folder+"/A.md", "# A\n")
	dossier.Write(folder+"/nested/B.md", "# B\n")
	dossier.Write(folder+"/nested/index.md", "# Nested index\n")
	dossier.Write(folder+"/data.csv", "name,value\n")
	dossier.Write(folder+"/_.md", "---\nnotebook_schema: 1\n---\n")

	steps := []struct {
		remove string
		state  string
		file   string
	}{
		{"", LandingPage, folder + "/_index.md"},
		{folder + "/_index.md", LandingPage, folder + "/index.md"},
		{folder + "/index.md", LandingPage, folder + "/A.md"},
		{folder + "/A.md", LandingEmpty, ""},
	}
	for _, step := range steps {
		if step.remove != "" {
			if err := os.Remove(dossier.Path(step.remove)); err != nil {
				t.Fatalf("removing %s: %v", step.remove, err)
			}
		}
		landing, err := dossier.service.ResolveLanding(folder)
		if err != nil {
			t.Fatalf("resolving after removing %q: %v", step.remove, err)
		}
		if landing.State != step.state || landing.FilePath != step.file || landing.FolderPath != folder {
			t.Errorf("after removing %q the folder lands on %+v, want %s %q", step.remove, landing, step.state, step.file)
		}
	}
	empty, _ := dossier.service.ResolveLanding(folder)
	if empty.Message != "No Markdown files in this folder yet" {
		t.Errorf("the empty state says %q", empty.Message)
	}
	// Attachments and subfolders stay in the tree of a folder with no page.
	if names := entryNames(dossier.list(folder)); !reflect.DeepEqual(names, []string{"nested", "data.csv"}) {
		t.Errorf("the folder lists %q", names)
	}
	if nested, err := dossier.service.ResolveLanding(folder + "/nested"); err != nil || nested.FilePath != folder+"/nested/index.md" {
		t.Errorf("the subfolder lands on %+v (%v)", nested, err)
	}

	t.Run("case variants match within each priority", func(t *testing.T) {
		cases := []struct {
			name   string
			files  []string
			wanted string
		}{
			{"variant of the first priority beats the second", []string{"_Index.md", "index.md", "A.md"}, "_Index.md"},
			{"variant of the second priority beats the first note", []string{"INDEX.MD", "A.md"}, "INDEX.MD"},
			{"other Markdown extensions are not homepages", []string{"index.markdown", "Z.md"}, "index.markdown"},
			{"first note in natural order", []string{"10 later.md", "2 sooner.md", "b.md"}, "2 sooner.md"},
			{"folders named like a homepage are not notes", []string{"index.md/inside.md", "notes.md"}, "notes.md"},
			{"other file types never land", []string{"index.txt", "index.html", "report.pdf"}, ""},
		}
		for index, testCase := range cases {
			caseFolder := fmt.Sprintf("reference/case-%d", index)
			for _, file := range testCase.files {
				dossier.Write(caseFolder+"/"+file, "# Note\n")
			}
			landing, err := dossier.service.ResolveLanding(caseFolder)
			if err != nil {
				t.Fatalf("%s: %v", testCase.name, err)
			}
			wanted := ""
			if testCase.wanted != "" {
				wanted = caseFolder + "/" + testCase.wanted
			}
			if landing.FilePath != wanted {
				t.Errorf("%s: landed on %q, want %q", testCase.name, landing.FilePath, wanted)
			}
		}
	})

	t.Run("exact spelling wins over a case variant", func(t *testing.T) {
		note := func(name string) Entry { return Entry{Name: name, Path: "folder/" + name} }
		cases := []struct {
			name   string
			notes  []Entry
			wanted string
		}{
			{"exact first priority", []Entry{note("_INDEX.md"), note("_index.md"), note("index.md")}, "folder/_index.md"},
			{"variant of the first priority before exact second", []Entry{note("A.md"), note("_Index.MD"), note("index.md")}, "folder/_Index.MD"},
			{"exact second priority", []Entry{note("Index.md"), note("a.md"), note("index.md")}, "folder/index.md"},
			{"variant of the second priority", []Entry{note("a.md"), note("Index.md")}, "folder/Index.md"},
			{"first in tree order", []Entry{note("a.md"), note("b.md")}, "folder/a.md"},
			{"nothing", nil, ""},
		}
		for _, testCase := range cases {
			if chosen := pickLanding(testCase.notes); chosen != testCase.wanted {
				t.Errorf("%s: picked %q, want %q", testCase.name, chosen, testCase.wanted)
			}
		}
	})

	t.Run("the root folder and refusals", func(t *testing.T) {
		dossier.Write("index.md", "# Dossier\n")
		if landing, err := dossier.service.ResolveLanding(""); err != nil || landing.FilePath != "index.md" || landing.FolderPath != "" {
			t.Errorf("the dossier lands on %+v (%v)", landing, err)
		}
		_, err := dossier.service.ResolveLanding("../outside")
		assertKind(t, "a folder outside the dossier", err, failures.KindTargetProtected)
		_, err = dossier.service.ResolveLanding("reference/missing")
		assertKind(t, "a missing folder", err, failures.KindNotFound)
		_, err = dossier.service.ResolveLanding("index.md")
		assertKind(t, "a file", err, failures.KindNotFound)
	})

	t.Run("an empty note and a read error are states of the page", func(t *testing.T) {
		dossier.Write("reference/blank/index.md", "")
		landing, err := dossier.service.ResolveLanding("reference/blank")
		if err != nil || landing.FilePath != "reference/blank/index.md" {
			t.Fatalf("the folder lands on %+v (%v)", landing, err)
		}
		if preview := dossier.preview(landing.FilePath); preview.Kind != kindEmpty || preview.Message != "This note is empty." {
			t.Errorf("the empty note previews as %q %q", preview.Kind, preview.Message)
		}
		if os.Geteuid() == 0 {
			t.Skip("the superuser can read every file")
		}
		dossier.Write("reference/locked/index.md", "# Locked\n")
		dossier.lock("reference/locked/index.md")
		preview := dossier.preview("reference/locked/index.md")
		if preview.Kind != kindError || !strings.Contains(preview.Message, "index.md") {
			t.Errorf("the unreadable note previews as %q %q, want an error naming the file", preview.Kind, preview.Message)
		}
		dossier.Write("reference/sealed/index.md", "# Sealed\n")
		dossier.lock("reference/sealed")
		sealed, err := dossier.service.ResolveLanding("reference/sealed")
		if err != nil || sealed.State != LandingError || sealed.Message == "" {
			t.Errorf("the unreadable folder lands on %+v (%v), want the error state", sealed, err)
		}
	})
}

func assertFoldersFirst(t *testing.T, folder string, entries []Entry) {
	t.Helper()
	seenFile := false
	for index, entry := range entries {
		if entry.Folder && seenFile {
			t.Errorf("in %s the folder %s comes after a file", folder, entry.Name)
		}
		seenFile = seenFile || !entry.Folder
		if index > 0 && entries[index-1].Folder == entry.Folder && pathkeys.Compare(entries[index-1].Name, entry.Name) >= 0 {
			t.Errorf("in %s %q is listed before %q", folder, entries[index-1].Name, entry.Name)
		}
	}
}

func TestA05FoldersPrecedeFilesInNaturalOrder(t *testing.T) {
	dossier := newFixture(t)
	longName := "m" + strings.Repeat("-long-name", 20) + ".md"
	for _, folder := range []string{
		"library/10 Archive", "library/2 Plans/Q1/a-folder", "library/2 Plans/Q1/Z-folder", "library/2 Plans/beta",
		"library/alpha/inner", "library/Beta", "library/notes.pdf", "library/empty",
	} {
		dossier.Mkdir(folder)
	}
	for _, file := range []string{
		"library/only-hidden/_.md", "library/only-hidden/.DS_Store", "library/Beta/kept.md",
		"library/10.md", "library/2.md", "library/1.md", "library/a.txt", "library/B.pdf", "library/c.PNG",
		"library/archive.tar.gz", "library/README", "library/" + longName, "library/x y.md", "library/x  y.md", "library/Éclair.md",
		"library/2 Plans/zeta.md", "library/2 Plans/Alpha.md", "library/2 Plans/10 budget.xlsx", "library/2 Plans/9 budget.xlsx",
		"library/2 Plans/Q1/b.md", "library/2 Plans/Q1/a.csv", "library/2 Plans/Q1/1 summary.pdf", "library/2 Plans/Q1/clip.mp4",
	} {
		dossier.Write(file, "content")
	}
	dossier.projects.roots["library/alpha"] = domain.Project{ID: "project-zeta", DisplayName: "Zeta Display", Color: "#AA0000", Initial: "Z"}

	wanted := map[string][]string{
		"library": {
			"2 Plans", "10 Archive", "alpha", "Beta", "empty", "notes.pdf", "only-hidden",
			"1.md", "2.md", "10.md", "a.txt", "archive.tar.gz", "B.pdf", "c.PNG", longName, "README", "x  y.md", "x y.md", "Éclair.md",
		},
		"library/2 Plans":    {"beta", "Q1", "9 budget.xlsx", "10 budget.xlsx", "Alpha.md", "zeta.md"},
		"library/2 Plans/Q1": {"a-folder", "Z-folder", "1 summary.pdf", "a.csv", "b.md", "clip.mp4"},
	}
	for folder, names := range wanted {
		entries := dossier.list(folder)
		if !reflect.DeepEqual(entryNames(entries), names) {
			t.Errorf("%s lists\n%q, want\n%q", folder, entryNames(entries), names)
		}
		assertFoldersFirst(t, folder, entries)
		for _, entry := range entries {
			if entry.Path != folder+"/"+entry.Name {
				t.Errorf("%s has path %q", entry.Name, entry.Path)
			}
		}
	}

	entries := map[string]Entry{}
	for _, entry := range dossier.list("library") {
		entries[entry.Name] = entry
	}
	types := map[string]string{
		"1.md": "markdown", "a.txt": "text", "B.pdf": "pdf", "c.PNG": "png", "archive.tar.gz": "archive", "README": "text",
		"notes.pdf": "folder", "2 Plans": "folder", longName: "markdown",
	}
	for name, identifier := range types {
		if entries[name].Type.Identifier != identifier {
			t.Errorf("%s has type %q, want %q", name, entries[name].Type.Identifier, identifier)
		}
	}
	if !entries["notes.pdf"].Folder || entries["notes.pdf"].Size != 0 {
		t.Errorf("a folder called notes.pdf is listed as %+v", entries["notes.pdf"])
	}
	if entries[longName].Name != longName || entries[longName].Label != longName {
		t.Errorf("the long name was altered: %q", entries[longName].Name)
	}
	if entries["1.md"].Size != int64(len("content")) || entries["1.md"].Modified.IsZero() {
		t.Errorf("the file row lacks its size or date: %+v", entries["1.md"])
	}
	expandable := map[string]bool{"2 Plans": true, "10 Archive": false, "alpha": true, "Beta": true, "empty": false, "notes.pdf": false, "only-hidden": false}
	for name, expected := range expandable {
		if entries[name].Expandable != expected {
			t.Errorf("%s is expandable %v, want %v", name, entries[name].Expandable, expected)
		}
	}

	// A project shows its display name and stays where its folder name sorts.
	project := entries["alpha"]
	if project.Label != "Zeta Display" || project.Name != "alpha" || project.Project == nil ||
		*project.Project != (ProjectTile{ID: "project-zeta", Name: "Zeta Display", Color: "#AA0000", Initial: "Z"}) {
		t.Errorf("the project folder is listed as %+v with tile %+v", project, project.Project)
	}
	if entries["Beta"].Project != nil || entries["Beta"].Label != "Beta" {
		t.Errorf("an ordinary folder is listed as a project: %+v", entries["Beta"])
	}

	t.Run("order does not change on open or edit", func(t *testing.T) {
		before := entryNames(dossier.list("library"))
		dossier.service.Opened("library/README")
		dossier.preview("library/a.txt")
		dossier.Write("library/10.md", "edited later, and longer than before")
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(dossier.Path("library/1.md"), later, later); err != nil {
			t.Fatalf("touching a file: %v", err)
		}
		for repetition := 0; repetition < 3; repetition++ {
			if again := entryNames(dossier.list("library")); !reflect.DeepEqual(again, before) {
				t.Errorf("the order changed to %q", again)
			}
		}
	})

	t.Run("pages", func(t *testing.T) {
		all := entryNames(dossier.list("library"))
		const offset, limit = 5, 4
		page, err := dossier.service.ListChildren("library", offset, limit)
		if err != nil {
			t.Fatalf("listing a page: %v", err)
		}
		if page.Total != len(all) || page.Offset != offset || page.FolderPath != "library" || page.Sequence != dossier.Session.Sequence ||
			!reflect.DeepEqual(entryNames(page.Entries), all[offset:offset+limit]) {
			t.Errorf("the page is %+v, want %q of %d", page, all[offset:offset+limit], len(all))
		}
		beyond, err := dossier.service.ListChildren("library", len(all)+10, limit)
		if err != nil || len(beyond.Entries) != 0 || beyond.Total != len(all) || beyond.Offset != len(all) {
			t.Errorf("a page past the end is %+v (%v)", beyond, err)
		}
		negative, err := dossier.service.ListChildren("library", -3, 1)
		if err != nil || negative.Offset != 0 || len(negative.Entries) != 1 {
			t.Errorf("a negative offset gives %+v (%v)", negative, err)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		_, err := dossier.service.ListChildren("../library", 0, 0)
		assertKind(t, "a folder outside the dossier", err, failures.KindTargetProtected)
		_, err = dossier.service.ListChildren("library/1.md", 0, 0)
		assertKind(t, "a file", err, failures.KindNotFound)
		_, err = dossier.service.ListChildren("library/missing", 0, 0)
		assertKind(t, "a missing folder", err, failures.KindNotFound)
		closed := NewService(session.NewHolder(), dossier.Device, dossier.projects)
		_, err = closed.ListChildren("", 0, 0)
		assertKind(t, "no dossier", err, failures.KindNoDossier)
	})
}

func TestInboxIsListedOnlyWhenShown(t *testing.T) {
	hidden := newFixture(t)
	hidden.Write("inbox/unknown/arrived.md", "# Arrived\n")
	if names := entryNames(hidden.list("")); !reflect.DeepEqual(names, []string{"projects"}) {
		t.Errorf("with the inbox hidden the dossier lists %q", names)
	}

	shown := newFixture(t, sessiontest.WithSetting(session.SettingShowInbox, true), withPatterns("*.secret"))
	shown.Write("inbox/unknown/arrived.md", "# Arrived\n")
	shown.Write("inbox/unknown/plan.secret", "ignored even here")
	shown.Write("inbox/_.md", "internal even here")
	root := shown.list("")
	if !reflect.DeepEqual(entryNames(root), []string{"inbox", "projects"}) || !root[0].Inbox || root[1].Inbox || !root[0].Expandable {
		t.Errorf("with the inbox shown the dossier lists %+v", root)
	}
	if names := entryNames(shown.list("inbox")); !reflect.DeepEqual(names, []string{"unknown"}) {
		t.Errorf("the inbox lists %q", names)
	}
	waiting := shown.list("inbox/unknown")
	if !reflect.DeepEqual(entryNames(waiting), []string{"arrived.md"}) || !waiting[0].Inbox {
		t.Errorf("the review folder lists %+v, want only the eligible file", waiting)
	}
	if preview := shown.preview("inbox/unknown/arrived.md"); preview.Kind != "markdown" {
		t.Errorf("the shown inbox file previews as %q", preview.Kind)
	}
	// Showing the inbox does not make it ordinary content.
	shown.service.Opened("inbox/unknown/arrived.md")
	if recents, err := shown.service.Recents(); err != nil || len(recents) != 0 {
		t.Errorf("an inbox file became a recent file: %+v (%v)", recents, err)
	}
}

func TestPreviewKinds(t *testing.T) {
	dossier := newFixture(t)
	manyRows := strings.Builder{}
	manyRows.WriteString("number,label\n")
	const rowsWritten = 150
	for row := 1; row <= rowsWritten; row++ {
		fmt.Fprintf(&manyRows, "%d,row %d\n", row, row)
	}
	files := map[string]string{
		"reference/note.md":         "---\nstatus: active\n---\n# The Title\n\nBody text.\n\n## Goals\n\n### Later\n\n- [x] done\n- [ ] open\n",
		"reference/untitled.md":     "Just a paragraph.\n\n## Only a section\n",
		"reference/empty.md":        "",
		"reference/broken.md":       "# Bad \xff\xfe bytes\n",
		"reference/plain.txt":       "plain <b>text</b>\n",
		"reference/data.json":       "{\"key\": \"<script>alert(1)</script>\"}\n",
		"reference/config.yaml":     "key: value\n",
		"reference/page.html":       "<html><script>alert(1)</script></html>\n",
		"reference/run.sh":          "#!/bin/sh\nrm -rf /\n",
		"reference/query.sql":       "SELECT 1;\n",
		"reference/binary.txt":      "text\x00with\x00nulls",
		"reference/table.csv":       "\xef\xbb\xbfname,amount\nrent,=SUM(A1:A2)\n\"quoted, value\",3\n",
		"reference/table.tsv":       "name\tamount\nrent\t12\n",
		"reference/many.csv":        manyRows.String(),
		"reference/picture.png":     pngBytes,
		"reference/drawing.svg":     "<svg xmlns=\"http://www.w3.org/2000/svg\"><script>alert(1)</script></svg>",
		"reference/my image #1.png": pngBytes,
		"reference/paper.pdf":       "%PDF-1.4",
		"reference/voice.mp3":       "ID3",
		"reference/clip.mp4":        "ftyp",
		"reference/report.docx":     "PK",
		"reference/sheet.xlsx":      "PK",
		"reference/letter.rtf":      "{\\rtf1}",
		"reference/bundle.zip":      "PK",
		"reference/site.tar.gz":     "gz",
		"reference/mystery.xyz":     "?",
		"reference/README":          "read me\n",
	}
	for relativePath, content := range files {
		dossier.Write(relativePath, content)
	}

	cases := []struct {
		file    string
		kind    string
		address bool
	}{
		{"note.md", "markdown", false},
		{"untitled.md", "markdown", false},
		{"empty.md", kindEmpty, false},
		{"broken.md", kindError, false},
		{"plain.txt", "text", false},
		{"data.json", "text", false},
		{"config.yaml", "text", false},
		{"page.html", "text", false},
		{"run.sh", "text", false},
		{"query.sql", "text", false},
		{"README", "text", false},
		{"binary.txt", "external", false},
		{"table.csv", "table", false},
		{"table.tsv", "table", false},
		{"many.csv", "table", false},
		{"picture.png", "image", true},
		{"drawing.svg", "image", true},
		{"my image #1.png", "image", true},
		{"paper.pdf", "pdf", true},
		{"voice.mp3", "audio", true},
		{"clip.mp4", "video", true},
		{"report.docx", "external", false},
		{"sheet.xlsx", "external", false},
		{"letter.rtf", "external", false},
		{"bundle.zip", "external", false},
		{"site.tar.gz", "external", false},
		{"mystery.xyz", "external", false},
	}
	previews := map[string]Preview{}
	for _, testCase := range cases {
		relativePath := "reference/" + testCase.file
		preview := dossier.preview(relativePath)
		previews[testCase.file] = preview
		if preview.Kind != testCase.kind {
			t.Errorf("%s previews as %q, want %q", testCase.file, preview.Kind, testCase.kind)
		}
		if (preview.Address != "") != testCase.address {
			t.Errorf("%s has address %q", testCase.file, preview.Address)
		}
		if preview.Path != relativePath || preview.Name != testCase.file || preview.Size != int64(len(files[relativePath])) ||
			preview.Sequence != dossier.Session.Sequence || preview.Revision == "" || preview.Modified.IsZero() {
			t.Errorf("%s is described as %+v", testCase.file, preview)
		}
		if testCase.kind != "markdown" && preview.HTML != "" {
			t.Errorf("%s carries rendered HTML", testCase.file)
		}
		if testCase.kind != "text" && preview.Text != "" {
			t.Errorf("%s carries text", testCase.file)
		}
		wantedCrumbs := []Crumb{{Name: "reference", Path: "reference"}, {Name: testCase.file, Path: relativePath}}
		if !reflect.DeepEqual(preview.Breadcrumb, wantedCrumbs) {
			t.Errorf("%s has breadcrumb %+v", testCase.file, preview.Breadcrumb)
		}
	}

	t.Run("markdown", func(t *testing.T) {
		note := previews["note.md"]
		if note.Title != "The Title" {
			t.Errorf("the title is %q, want the first heading", note.Title)
		}
		if strings.Contains(note.HTML, "<h1") || strings.Contains(note.HTML, "The Title") {
			t.Errorf("the heading used as the title is repeated in the body:\n%s", note.HTML)
		}
		if strings.Contains(note.HTML, "status") {
			t.Errorf("the frontmatter is shown in the body:\n%s", note.HTML)
		}
		wantedHeadings := []markdown.Heading{{Level: 2, Text: "Goals", Identifier: "goals"}, {Level: 3, Text: "Later", Identifier: "later"}}
		if !reflect.DeepEqual(note.Headings, wantedHeadings) {
			t.Errorf("headings are %+v", note.Headings)
		}
		if strings.Count(note.HTML, `<input type="checkbox"`) != 2 || strings.Count(note.HTML, "disabled") != 2 || strings.Count(note.HTML, "checked") != 1 {
			t.Errorf("checkboxes do not show the state on disk, read-only:\n%s", note.HTML)
		}
		untitled := previews["untitled.md"]
		if untitled.Title != "untitled" || !strings.Contains(untitled.HTML, "Only a section") {
			t.Errorf("a note without a first heading is titled %q", untitled.Title)
		}
		if previews["empty.md"].Message != "This note is empty." {
			t.Errorf("the empty note says %q", previews["empty.md"].Message)
		}
		if !strings.Contains(previews["broken.md"].Message, "broken.md") {
			t.Errorf("the unreadable note says %q, want the file name", previews["broken.md"].Message)
		}
	})

	t.Run("text and source are shown as written, never run", func(t *testing.T) {
		for _, file := range []string{"plain.txt", "data.json", "config.yaml", "page.html", "run.sh", "query.sql", "README"} {
			if previews[file].Text != files["reference/"+file] || previews[file].Truncated {
				t.Errorf("%s shows %q", file, previews[file].Text)
			}
		}
		if previews["binary.txt"].Message == "" {
			t.Errorf("the binary file gives no reason for the missing preview")
		}
	})

	t.Run("tables", func(t *testing.T) {
		table := previews["table.csv"].Table
		if table == nil || !reflect.DeepEqual(table.Columns, []string{"name", "amount"}) ||
			!reflect.DeepEqual(table.Rows, [][]string{{"rent", "=SUM(A1:A2)"}, {"quoted, value", "3"}}) || table.Truncated {
			t.Errorf("the CSV table is %+v", table)
		}
		tabbed := previews["table.tsv"].Table
		if tabbed == nil || !reflect.DeepEqual(tabbed.Columns, []string{"name", "amount"}) || !reflect.DeepEqual(tabbed.Rows, [][]string{{"rent", "12"}}) {
			t.Errorf("the TSV table is %+v", tabbed)
		}
		many := previews["many.csv"].Table
		if many == nil || len(many.Rows) != maximumTableRows || !many.Truncated || many.Rows[maximumTableRows-1][0] != "100" {
			t.Errorf("the long table shows %d rows, truncated %v", len(many.Rows), many.Truncated)
		}
	})

	t.Run("media addresses", func(t *testing.T) {
		prefix := fmt.Sprintf("%s%d/reference/", fileRoute, dossier.Session.Sequence)
		for _, file := range []string{"picture.png", "drawing.svg", "paper.pdf", "voice.mp3", "clip.mp4"} {
			if !strings.HasPrefix(previews[file].Address, prefix+file+"?v=") {
				t.Errorf("%s is loaded from %q", file, previews[file].Address)
			}
		}
		spaced := previews["my image #1.png"].Address
		if !strings.HasPrefix(spaced, prefix+"my%20image%20%231.png?v=") {
			t.Errorf("the address of a name with a space and a hash is %q", spaced)
		}
		// The address the reader gets is one the media route serves.
		response := httptest.NewRecorder()
		dossier.service.MediaMiddleware(http.NotFoundHandler()).ServeHTTP(response, httptest.NewRequest(http.MethodGet, spaced, nil))
		if response.Code != http.StatusOK || response.Body.String() != pngBytes {
			t.Errorf("the media route answered %d for %q", response.Code, spaced)
		}
	})

	t.Run("revision follows the file", func(t *testing.T) {
		before := dossier.preview("reference/plain.txt")
		dossier.Write("reference/plain.txt", "changed and longer\n")
		after := dossier.preview("reference/plain.txt")
		if after.Revision == before.Revision || after.Text != "changed and longer\n" {
			t.Errorf("the preview did not follow the change: %q then %q", before.Revision, after.Revision)
		}
	})

	t.Run("large files are bounded", func(t *testing.T) {
		const repeated = "é"
		dossier.Write("reference/huge.json", `{"text":"`+strings.Repeat(repeated, maximumTextBytes)+`"}`)
		preview := dossier.preview("reference/huge.json")
		if preview.Kind != "text" || !preview.Truncated || len(preview.Text) > maximumTextBytes || !utf8.ValidString(preview.Text) {
			t.Errorf("the huge file previews as %q, truncated %v, %d bytes, valid %v", preview.Kind, preview.Truncated,
				len(preview.Text), utf8.ValidString(preview.Text))
		}
		if len(preview.Text) < maximumTextBytes-utf8.UTFMax {
			t.Errorf("the huge file shows only %d bytes", len(preview.Text))
		}
	})

	t.Run("refusals", func(t *testing.T) {
		_, err := dossier.service.ReadPreview("reference")
		assertKind(t, "a folder", err, failures.KindInvalidInput)
		_, err = dossier.service.ReadPreview("reference/missing.md")
		assertKind(t, "a missing file", err, failures.KindNotFound)
		_, err = dossier.service.ReadPreview("../outside.md")
		assertKind(t, "a path outside the dossier", err, failures.KindTargetProtected)
		_, err = dossier.service.ReadPreview("/etc/hosts")
		assertKind(t, "an absolute path", err, failures.KindTargetProtected)
		closed := NewService(session.NewHolder(), dossier.Device, dossier.projects)
		_, err = closed.ReadPreview("reference/note.md")
		assertKind(t, "no dossier", err, failures.KindNoDossier)
	})

	t.Run("project context", func(t *testing.T) {
		dossier.Write("projects/Alpha/index.md", "# Alpha\n")
		dossier.Write("projects/Alpha/other.md", "# Other\n")
		dossier.Write("projects/Alpha/notes/index.md", "# Notes\n")
		project := domain.Project{ID: "project-alpha", DisplayName: "Alpha"}
		dossier.projects.contexts["projects/Alpha"] = &domain.ProjectContext{Project: project, FolderPath: "projects/Alpha", IsRoot: true}
		dossier.projects.contexts["projects/Alpha/notes"] = &domain.ProjectContext{Project: project, FolderPath: "projects/Alpha/notes"}
		cases := []struct {
			file    string
			project bool
			landing bool
		}{
			{"projects/Alpha/index.md", true, true},
			{"projects/Alpha/other.md", true, false},
			{"projects/Alpha/notes/index.md", true, false},
			{"reference/note.md", false, false},
		}
		for _, testCase := range cases {
			preview := dossier.preview(testCase.file)
			if (preview.Project != nil) != testCase.project || preview.ProjectLanding != testCase.landing {
				t.Errorf("%s has project %v and landing %v", testCase.file, preview.Project != nil, preview.ProjectLanding)
			}
		}
	})
}

func TestPreviewBlocksHostileHTMLAndRemoteMedia(t *testing.T) {
	dossier := newFixture(t)
	dossier.Write("reference/local.png", pngBytes)
	dossier.Write("reference/hostile.md", strings.Join([]string{
		"# Hostile",
		"<script>alert('block')</script>",
		"<iframe src=\"https://evil.example/frame\"></iframe>",
		"<img src=\"https://evil.example/pixel.png\" onerror=\"alert('img')\">",
		"<style>body { background: url(https://evil.example/style.png) }</style>",
		"<div onclick=\"alert('div')\">a block</div>",
		"Inline <b onmouseover=\"alert('inline')\">bold</b> and <a href=\"javascript:alert('a')\">anchor</a> and <svg onload=\"alert('svg')\"></svg>.",
		"![remote](https://evil.example/remote.png) ![scheme-less](//evil.example/protocol.png) ![data](data:image/png;base64,AAAA)",
		"![[https://evil.example/embed.png]]",
		"[script link](javascript:alert('link')) [file link](file:///etc/passwd) [data link](data:text/html;base64,PHNjcmlwdD4=)",
		"[reference link][bad] and <javascript:alert('autolink')> and [vbscript](VBScript:msgbox)",
		"[web](https://example.com/page?a=1&b=2) and <https://example.com/auto> and <person@example.com>",
		"![local](local.png)",
		"```dataview\nTABLE file.name FROM \"projects\"\n```",
		"```html\n<script>alert('fenced')</script>\n```",
		"- [x] done\n- [ ] open",
		"[bad]: javascript:alert('reference')",
	}, "\n\n"))

	preview := dossier.preview("reference/hostile.md")
	rendered := preview.HTML
	if preview.Kind != "markdown" || preview.Title != "Hostile" {
		t.Fatalf("the note previews as %q titled %q", preview.Kind, preview.Title)
	}
	assertSafeHTML(t, rendered)

	// Raw HTML is shown as text, not dropped: the author sees what is there.
	for _, shown := range []string{"&lt;script&gt;alert(", "&lt;iframe", "onerror=", "&lt;style&gt;", "&lt;svg"} {
		if !strings.Contains(rendered, shown) {
			t.Errorf("the blocked HTML %q is not shown as source", shown)
		}
	}
	lowered := strings.ToLower(rendered)
	for _, active := range []string{"<script", "<iframe", "<style", "<svg", "<div onclick", "<b onmouseover", "href=\"javascript:", "href=\"vbscript:",
		"href=\"file:", "href=\"data:", "src=\"http", "src=\"//", "src=\"data:"} {
		if strings.Contains(lowered, active) {
			t.Errorf("the page holds %q", active)
		}
	}
	if images := strings.Count(rendered, "<img "); images != 1 || !strings.Contains(rendered, `<img src="`+fileRoute) {
		t.Errorf("the page holds %d images, want only the local one:\n%s", images, rendered)
	}
	if blocked := strings.Count(rendered, `class="blocked-image"`); blocked != 3 {
		t.Errorf("%d remote images are replaced by a notice, want 3", blocked)
	}
	if strings.Contains(rendered, "evil.example/embed.png\"") {
		t.Errorf("a remote embed reached the page")
	}

	// Web links stay usable, on user action, without leaking a referrer.
	for _, link := range []string{
		`<a class="external-link" href="https://example.com/page?a=1&amp;b=2" rel="noreferrer noopener">web</a>`,
		`<a class="external-link" href="https://example.com/auto" rel="noreferrer noopener">`,
		`<a class="external-link" href="mailto:person@example.com" rel="noreferrer noopener">`,
	} {
		if !strings.Contains(rendered, link) {
			t.Errorf("the page lacks %s", link)
		}
	}
	if externals := strings.Count(rendered, `class="external-link"`); externals != 3 {
		t.Errorf("the page holds %d external links, want 3", externals)
	}

	// Plugin blocks and code are displayed as source.
	if !strings.Contains(rendered, "TABLE file.name FROM") || !strings.Contains(rendered, "language-dataview") {
		t.Errorf("the Dataview block is not shown as source:\n%s", rendered)
	}
	if !strings.Contains(rendered, "&lt;script&gt;alert('fenced')&lt;/script&gt;") {
		t.Errorf("the fenced code is not shown as source")
	}
	if strings.Count(rendered, `<input type="checkbox"`) != 2 {
		t.Errorf("the task list lost its checkboxes")
	}
}

// mediaAddress is the address of a dossier file on the media route.
func mediaAddress(current *session.Session, relativePath string) string {
	return fmt.Sprintf("%s%d/%s", fileRoute, current.Sequence, relativePath)
}

func TestA18MediaRouteRefusesTraversalAndLinks(t *testing.T) {
	dossier := newFixture(t, withPatterns("private"))
	outsidePicture := dossier.outside("outside.png", outsideSecret)
	outsideFolder := filepath.Join(filepath.Dir(dossier.Root), "outside-folder")
	if err := os.MkdirAll(outsideFolder, readableFolder); err != nil {
		t.Fatalf("creating a folder outside the dossier: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideFolder, "inside.png"), []byte(outsideSecret), readableMode); err != nil {
		t.Fatalf("writing outside the dossier: %v", err)
	}
	files := map[string]string{
		"reference/picture.png":           pngBytes,
		"reference/drawing.svg":           "<svg xmlns=\"http://www.w3.org/2000/svg\"><script>alert(1)</script></svg>",
		"reference/paper.pdf":             "%PDF-1.4 pages",
		"reference/voice.mp3":             "ID3 sound",
		"reference/clip.mp4":              "ftyp frames",
		"reference/swapped.png":           pngBytes,
		"reference/note.md":               "# Note\n",
		"reference/page.html":             "<script>alert(1)</script>",
		"reference/data.json":             "{}",
		"reference/code.js":               "alert(1)",
		"reference/report.docx":           "PK",
		"reference/private/picture.png":   pngBytes,
		"reference/_.md":                  "sidecar",
		"reference/.env":                  "SECRET=1",
		"index.db":                        "database",
		"inbox/unknown/scan.pdf":          "%PDF-1.4 waiting",
		"inbox/unknown/private/shot.png":  pngBytes,
		"reference/%2e%2e%2foutside.png":  pngBytes,
		"reference/folder.png/inside.txt": "a folder named like a picture",
	}
	for relativePath, content := range files {
		dossier.Write(relativePath, content)
	}
	dossier.symlink(outsidePicture, "reference/link.png")
	dossier.symlink(outsideFolder, "reference/linked-folder")

	passed := 0
	handler := dossier.service.MediaMiddleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		passed++
		writer.WriteHeader(http.StatusTeapot)
	}))
	serve := func(method string, address string, headers ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, address, nil)
		for index := 0; index+1 < len(headers); index += 2 {
			request.Header.Set(headers[index], headers[index+1])
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	address := func(relativePath string) string { return mediaAddress(dossier.Session, relativePath) }

	t.Run("media of the dossier is served sandboxed", func(t *testing.T) {
		served := map[string]string{
			"reference/picture.png": "image/png", "reference/drawing.svg": "image/svg+xml", "reference/paper.pdf": "application/pdf",
			"reference/voice.mp3": "audio/mpeg", "reference/clip.mp4": "video/mp4",
		}
		for relativePath, contentType := range served {
			response := serve(http.MethodGet, address(relativePath))
			if response.Code != http.StatusOK || response.Body.String() != files[relativePath] {
				t.Errorf("%s answered %d with %q", relativePath, response.Code, response.Body.String())
			}
			header := response.Header()
			if header.Get("Content-Type") != contentType || header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s is served as %q, sniffing %q", relativePath, header.Get("Content-Type"), header.Get("X-Content-Type-Options"))
			}
			policy := header.Get("Content-Security-Policy")
			if !strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "sandbox") || strings.Contains(policy, "script-src") {
				t.Errorf("%s is served with the policy %q", relativePath, policy)
			}
		}
		head := serve(http.MethodHead, address("reference/picture.png"))
		if head.Code != http.StatusOK || head.Body.Len() != 0 {
			t.Errorf("HEAD answered %d with %d bytes", head.Code, head.Body.Len())
		}
		part := serve(http.MethodGet, address("reference/clip.mp4"), "Range", "bytes=0-3")
		if part.Code != http.StatusPartialContent || part.Body.String() != "ftyp" {
			t.Errorf("a range request answered %d with %q", part.Code, part.Body.String())
		}
		versioned := serve(http.MethodGet, address("reference/picture.png")+"?v=abc123")
		if versioned.Code != http.StatusOK {
			t.Errorf("an address with its version answered %d", versioned.Code)
		}
		// A name is decoded once: what is left is a file name, not a path.
		literal := serve(http.MethodGet, address("reference/%252e%252e%252foutside.png"))
		if literal.Code != http.StatusOK || literal.Body.String() != pngBytes {
			t.Errorf("a file whose name holds percent signs answered %d with %q", literal.Code, literal.Body.String())
		}
		// The review workspace previews files waiting in the inbox.
		if waiting := serve(http.MethodGet, address("inbox/unknown/scan.pdf")); waiting.Code != http.StatusOK {
			t.Errorf("a file waiting in the inbox answered %d", waiting.Code)
		}
	})

	t.Run("other requests pass through", func(t *testing.T) {
		passed = 0
		for _, other := range []string{"/", "/assets/main.js", "/dossier-asset/icon", "/dossier-file"} {
			if response := serve(http.MethodGet, other); response.Code != http.StatusTeapot {
				t.Errorf("%s answered %d instead of reaching the application", other, response.Code)
			}
		}
		if passed != 4 {
			t.Errorf("%d requests reached the application, want 4", passed)
		}
	})

	t.Run("refused requests", func(t *testing.T) {
		passed = 0
		sequence := dossier.Session.Sequence
		cases := []struct {
			name    string
			method  string
			address string
			status  int
		}{
			{"plain traversal", http.MethodGet, address("../outside.png"), http.StatusNotFound},
			{"deep traversal", http.MethodGet, address("reference/../../outside.png"), http.StatusNotFound},
			{"encoded traversal", http.MethodGet, address("%2e%2e/outside.png"), http.StatusNotFound},
			{"encoded slash traversal", http.MethodGet, address("reference/%2e%2e%2f%2e%2e%2foutside.png"), http.StatusNotFound},
			{"mixed case encoding", http.MethodGet, address("reference/%2E%2e/%2e%2E/outside.png"), http.StatusNotFound},
			{"backslash traversal", http.MethodGet, address("reference/..%5c..%5coutside.png"), http.StatusNotFound},
			{"absolute path", http.MethodGet, address("/") + strings.TrimPrefix(outsidePicture, "/"), http.StatusNotFound},
			{"null byte", http.MethodGet, address("reference/picture.png%00.md"), http.StatusNotFound},
			{"symbolic link to a file", http.MethodGet, address("reference/link.png"), http.StatusNotFound},
			{"file under a linked folder", http.MethodGet, address("reference/linked-folder/inside.png"), http.StatusNotFound},
			{"folder named like a picture", http.MethodGet, address("reference/folder.png"), http.StatusNotFound},
			{"missing file", http.MethodGet, address("reference/missing.png"), http.StatusNotFound},
			{"ignored folder", http.MethodGet, address("reference/private/picture.png"), http.StatusNotFound},
			{"ignored folder in the inbox", http.MethodGet, address("inbox/unknown/private/shot.png"), http.StatusNotFound},
			{"sidecar", http.MethodGet, address("reference/_.md"), http.StatusNotFound},
			{"credentials", http.MethodGet, address("reference/.env"), http.StatusNotFound},
			{"database", http.MethodGet, address("index.db"), http.StatusNotFound},
			{"note", http.MethodGet, address("reference/note.md"), http.StatusForbidden},
			{"HTML page", http.MethodGet, address("reference/page.html"), http.StatusForbidden},
			{"JSON", http.MethodGet, address("reference/data.json"), http.StatusForbidden},
			{"script", http.MethodGet, address("reference/code.js"), http.StatusForbidden},
			{"office document", http.MethodGet, address("reference/report.docx"), http.StatusForbidden},
			{"another dossier's sequence", http.MethodGet, fmt.Sprintf("%s%d/reference/picture.png", fileRoute, sequence+1), http.StatusNotFound},
			{"no sequence", http.MethodGet, fileRoute + "reference/picture.png", http.StatusNotFound},
			{"negative sequence", http.MethodGet, fileRoute + "-1/reference/picture.png", http.StatusNotFound},
			{"sequence only", http.MethodGet, fmt.Sprintf("%s%d", fileRoute, sequence), http.StatusNotFound},
			{"post", http.MethodPost, address("reference/picture.png"), http.StatusMethodNotAllowed},
			{"put", http.MethodPut, address("reference/picture.png"), http.StatusMethodNotAllowed},
			{"delete", http.MethodDelete, address("reference/picture.png"), http.StatusMethodNotAllowed},
		}
		for _, testCase := range cases {
			response := serve(testCase.method, testCase.address)
			if response.Code != testCase.status {
				t.Errorf("%s: answered %d, want %d", testCase.name, response.Code, testCase.status)
			}
			if strings.Contains(response.Body.String(), outsideSecret) {
				t.Errorf("%s: served a file from outside the dossier", testCase.name)
			}
		}
		if passed != 0 {
			t.Errorf("%d refused requests were handed to the application", passed)
		}
		if exists := dossier.Exists("reference/picture.png"); !exists {
			t.Errorf("a refused write method removed the file")
		}
	})

	t.Run("a file replaced by a link stops being served", func(t *testing.T) {
		if response := serve(http.MethodGet, address("reference/swapped.png")); response.Code != http.StatusOK {
			t.Fatalf("the file answered %d before it was replaced", response.Code)
		}
		if err := os.Remove(dossier.Path("reference/swapped.png")); err != nil {
			t.Fatalf("removing the file: %v", err)
		}
		dossier.symlink(outsidePicture, "reference/swapped.png")
		response := serve(http.MethodGet, address("reference/swapped.png"))
		if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), outsideSecret) {
			t.Errorf("the link that replaced the file answered %d", response.Code)
		}
		_, err := dossier.service.ReadPreview("reference/swapped.png")
		assertKind(t, "previewing the link", err, failures.KindTargetProtected)
		assertNotListed(t, dossier.list("reference"), "swapped.png", "link.png", "linked-folder")
		_, err = dossier.service.ListChildren("reference/linked-folder", 0, 0)
		assertKind(t, "listing the linked folder", err, failures.KindTargetProtected)
	})

	t.Run("addresses of a previous dossier stop working", func(t *testing.T) {
		previous := address("reference/picture.png")
		next := sessiontest.New(t)
		next.Write("reference/picture.png", "the picture of the next dossier")
		dossier.Holder.Swap(next.Session)
		t.Cleanup(func() { dossier.Holder.Swap(dossier.Session) })
		if response := serve(http.MethodGet, previous); response.Code != http.StatusNotFound {
			t.Errorf("an address of the previous dossier answered %d with %q", response.Code, response.Body.String())
		}
		if response := serve(http.MethodGet, mediaAddress(next.Session, "reference/picture.png")); response.Code != http.StatusOK {
			t.Errorf("the address of the open dossier answered %d", response.Code)
		}
	})

	t.Run("no dossier", func(t *testing.T) {
		closed := NewService(session.NewHolder(), dossier.Device, dossier.projects)
		response := httptest.NewRecorder()
		closed.MediaMiddleware(http.NotFoundHandler()).ServeHTTP(response, httptest.NewRequest(http.MethodGet, fileRoute+"1/reference/picture.png", nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("without a dossier the route answered %d", response.Code)
		}
	})
}

func TestLinksResolveRelativeThenRootThenUniqueName(t *testing.T) {
	const sourceFolder = "projects/Alpha"
	dossier := newFixture(t, withPatterns("private"))
	for _, file := range []string{
		"projects/Alpha/Plan.md", "projects/Alpha/notes/meeting.md", "projects/Alpha/My Note.md", "projects/Alpha/_.md",
		"projects/Beta/index.md", "Plan.md", "reference/Guide.md", "reference/Topic/overview.md",
		"archive/deep/Unique Note.md", "archive/one/Twin.md", "archive/two/Twin.md", "archive/private/Secret.md",
		"archive/only/Report.pdf",
	} {
		dossier.Write(file, "# "+pathkeys.Stem(pathkeys.Base(file))+"\n")
	}
	dossier.Write("projects/Alpha/pic.png", pngBytes)
	for _, indexed := range []string{
		"archive/deep/Unique Note.md", "archive/one/Twin.md", "archive/two/Twin.md", "archive/private/Secret.md",
		"archive/gone/Vanished.md", "archive/only/Report.pdf", "projects/Alpha/Plan.md", "Plan.md",
	} {
		dossier.index(indexed)
	}
	resolver := &linkResolver{current: dossier.Session, sourceFolder: sourceFolder}

	cases := []struct {
		name       string
		target     string
		state      markdown.State
		path       string
		folder     bool
		candidates []string
	}{
		{"relative to the note first", "Plan", markdown.StateResolved, "projects/Alpha/Plan.md", false, nil},
		{"with its extension", "Plan.md", markdown.StateResolved, "projects/Alpha/Plan.md", false, nil},
		{"in a subfolder of the note", "notes/meeting", markdown.StateResolved, "projects/Alpha/notes/meeting.md", false, nil},
		{"up and across", "../Beta/index.md", markdown.StateResolved, "projects/Beta/index.md", false, nil},
		{"up to the root", "../../reference/Guide.md", markdown.StateResolved, "reference/Guide.md", false, nil},
		{"a name with a space", "My Note", markdown.StateResolved, "projects/Alpha/My Note.md", false, nil},
		{"a folder beside the note", "notes", markdown.StateResolved, "projects/Alpha/notes", true, nil},
		{"from the root when not relative", "reference/Guide", markdown.StateResolved, "reference/Guide.md", false, nil},
		{"a folder from the root", "reference/Topic", markdown.StateResolved, "reference/Topic", true, nil},
		{"a leading slash skips the relative step", "/Plan", markdown.StateResolved, "Plan.md", false, nil},
		{"a unique file name anywhere", "Unique Note", markdown.StateResolved, "archive/deep/Unique Note.md", false, nil},
		{"a unique file name in another case", "unique note.MD", markdown.StateResolved, "archive/deep/Unique Note.md", false, nil},
		{"a unique attachment name", "Report.pdf", markdown.StateResolved, "archive/only/Report.pdf", false, nil},
		{"several files with the name", "Twin", markdown.StateAmbiguous, "", false, []string{"archive/one/Twin.md", "archive/two/Twin.md"}},
		{"no such file", "Missing", markdown.StateBroken, "", false, nil},
		{"indexed but gone from disk", "Vanished", markdown.StateBroken, "", false, nil},
		{"a hidden file by name", "Secret", markdown.StateBroken, "", false, nil},
		{"a hidden file by path", "archive/private/Secret.md", markdown.StateBroken, "", false, nil},
		{"a hidden folder", "/archive/private", markdown.StateBroken, "", false, nil},
		{"the sidecar", "_.md", markdown.StateBroken, "", false, nil},
		{"a partial path is not a name", "deep/Unique Note", markdown.StateBroken, "", false, nil},
		{"out of the dossier", "../../../etc/passwd", markdown.StateBroken, "", false, nil},
		{"out of the dossier and back", "../../../" + "dossier/Plan.md", markdown.StateBroken, "", false, nil},
		{"out of the dossier with backslashes", "..\\..\\..\\outside", markdown.StateBroken, "", false, nil},
		{"nothing", "   ", markdown.StateBroken, "", false, nil},
		{"a null byte", "Plan\x00.md", markdown.StateBroken, "", false, nil},
	}
	for _, testCase := range cases {
		resolution := resolver.Link(testCase.target)
		if resolution.State != testCase.state || resolution.Path != testCase.path || resolution.Folder != testCase.folder ||
			!reflect.DeepEqual(resolution.Candidates, testCase.candidates) {
			t.Errorf("%s: %q resolved to %+v, want %s %q", testCase.name, testCase.target, resolution, testCase.state, testCase.path)
		}
	}

	t.Run("images", func(t *testing.T) {
		if address, found := resolver.Image("pic.png"); !found || !strings.HasPrefix(address, mediaAddress(dossier.Session, "projects/Alpha/pic.png")+"?v=") {
			t.Errorf("the local image resolved to %q (%v)", address, found)
		}
		for _, target := range []string{"Plan", "notes", "Missing", "../../../outside.png", "Twin"} {
			if address, found := resolver.Image(target); found {
				t.Errorf("%q was embedded as an image from %q", target, address)
			}
		}
	})

	t.Run("in the rendered note", func(t *testing.T) {
		dossier.Write(sourceFolder+"/index.md", strings.Join([]string{
			"# Alpha",
			"[[Plan#Goals|the plan]] and [guide](../../reference/Guide.md#Scope) and [spaced](My%20Note.md)",
			"[[Twin]] and [[Missing]] and [[notes]] and [[Unique Note]]",
			"![[pic.png]] and ![[Plan]]",
			"[site](https://example.com/page) and [section](#local)",
		}, "\n\n"))
		rendered := dossier.preview(sourceFolder + "/index.md").HTML
		assertSafeHTML(t, rendered)
		for _, wanted := range []string{
			`<a class="internal-link" href="#" data-path="projects/Alpha/Plan.md" data-folder="false" data-anchor="Goals">the plan</a>`,
			`<a class="internal-link" href="#" data-path="reference/Guide.md" data-folder="false" data-anchor="Scope">guide</a>`,
			`<a class="internal-link" href="#" data-path="projects/Alpha/My Note.md" data-folder="false" data-anchor="">spaced</a>`,
			`<a class="internal-link" href="#" data-path="projects/Alpha/notes" data-folder="true" data-anchor="">notes</a>`,
			`<a class="internal-link" href="#" data-path="archive/deep/Unique Note.md" data-folder="false" data-anchor="">Unique Note</a>`,
			`<span class="broken-link" title="This link target is unavailable">Missing</span>`,
			`<a class="external-link" href="https://example.com/page" rel="noreferrer noopener">site</a>`,
			`<a class="anchor-link" href="#local">section</a>`,
			`<img src="` + mediaAddress(dossier.Session, "projects/Alpha/pic.png") + `?v=`,
		} {
			if !strings.Contains(rendered, wanted) {
				t.Errorf("the rendered note lacks %s\n%s", wanted, rendered)
			}
		}
		if strings.Count(rendered, "<img ") != 1 {
			t.Errorf("an embedded note was rendered as an image:\n%s", rendered)
		}
		// An ambiguous link carries its candidates for the path picker.
		found := regexp.MustCompile(`<a class="internal-link ambiguous" href="#" data-candidates="([^"]*)"`).FindStringSubmatch(rendered)
		if found == nil {
			t.Fatalf("the ambiguous link is not marked:\n%s", rendered)
		}
		var candidates []string
		if err := json.Unmarshal([]byte(html.UnescapeString(found[1])), &candidates); err != nil ||
			!reflect.DeepEqual(candidates, []string{"archive/one/Twin.md", "archive/two/Twin.md"}) {
			t.Errorf("the ambiguous link offers %q (%v)", candidates, err)
		}
	})
}

func TestRecentsDropHiddenFiles(t *testing.T) {
	dossier := newFixture(t)
	for _, name := range []string{"a", "b", "c"} {
		dossier.Write("reference/"+name+".md", "# "+name+"\n")
	}
	dossier.Write("reference/_.md", "sidecar")
	dossier.Mkdir("reference/folder")
	recents := func() []string {
		t.Helper()
		entries, err := dossier.service.Recents()
		if err != nil {
			t.Fatalf("reading the recent files: %v", err)
		}
		return entryPaths(entries)
	}

	for _, opened := range []string{"reference/a.md", "reference/b.md", "reference/c.md", "reference/_.md", "../outside.md", "reference/a.md"} {
		dossier.service.Opened(opened)
	}
	if found := recents(); !reflect.DeepEqual(found, []string{"reference/a.md", "reference/c.md", "reference/b.md"}) {
		t.Errorf("recent files are %q, want the latest first without duplicates or hidden files", found)
	}
	entries, _ := dossier.service.Recents()
	if entries[0].Name != "a.md" || entries[0].Type.Identifier != "markdown" || entries[0].Size == 0 || entries[0].Modified.IsZero() {
		t.Errorf("the recent entry is %+v", entries[0])
	}

	t.Run("a new rule hides a recent file at once", func(t *testing.T) {
		if err := preferences.SetJSON(dossier.Session.Settings, session.SettingIgnorePatterns, append(visibility.DefaultPatterns(), "c.md")); err != nil {
			t.Fatalf("saving the patterns: %v", err)
		}
		dossier.Session.Reload()
		if found := recents(); !reflect.DeepEqual(found, []string{"reference/a.md", "reference/b.md"}) {
			t.Errorf("recent files are %q after c.md was hidden", found)
		}
	})

	t.Run("a removed file drops out", func(t *testing.T) {
		if err := os.Remove(dossier.Path("reference/b.md")); err != nil {
			t.Fatalf("removing the file: %v", err)
		}
		if found := recents(); !reflect.DeepEqual(found, []string{"reference/a.md"}) {
			t.Errorf("recent files are %q after b.md was removed", found)
		}
		// A folder or a link that took the place of a file is not a recent file.
		dossier.Mkdir("reference/b.md")
		if err := os.Remove(dossier.Path("reference/a.md")); err != nil {
			t.Fatalf("removing the file: %v", err)
		}
		dossier.symlink(dossier.outside("outside.md", outsideSecret), "reference/a.md")
		if found := recents(); len(found) != 0 {
			t.Errorf("recent files are %q after the files were replaced", found)
		}
	})

	t.Run("the list is bounded and belongs to one dossier", func(t *testing.T) {
		const opened = maximumRecents + 5
		for number := 1; number <= opened; number++ {
			name := fmt.Sprintf("reference/many/%02d.md", number)
			dossier.Write(name, "# Note\n")
			dossier.service.Opened(name)
		}
		found := recents()
		if len(found) != maximumRecents || found[0] != fmt.Sprintf("reference/many/%02d.md", opened) {
			t.Errorf("%d recent files are kept, starting with %q", len(found), found[0])
		}

		other := sessiontest.New(t)
		other.Session.WorkspaceID = "another-dossier"
		other.Write("reference/many/01.md", "# Same path, other dossier\n")
		dossier.Holder.Swap(other.Session)
		t.Cleanup(func() { dossier.Holder.Swap(dossier.Session) })
		if found := recents(); len(found) != 0 {
			t.Errorf("the recent files of one dossier show in another: %q", found)
		}
		dossier.Holder.Swap(dossier.Session)
		if found := recents(); len(found) != maximumRecents {
			t.Errorf("the recent files were lost by switching dossiers: %d left", len(found))
		}
	})

	t.Run("no dossier", func(t *testing.T) {
		closed := NewService(session.NewHolder(), dossier.Device, dossier.projects)
		closed.Opened("reference/a.md")
		_, err := closed.Recents()
		assertKind(t, "recent files", err, failures.KindNoDossier)
	})
}

func TestDestinationsOfferEligibleFoldersProjectsFirst(t *testing.T) {
	const (
		companyColor  = "#112233"
		explicitColor = "#AA0000"
	)
	dossier := newFixture(t, withPatterns("private"))
	dossier.execute(`INSERT INTO companies (id, org_key, name, name_key, color) VALUES ('company-ppfa', 'ppfa', 'PPFA', 'ppfa', ?)`, companyColor)
	projects := []struct {
		identifier string
		folder     string
		name       string
		company    any
		personal   bool
		color      any
		folders    []string
	}{
		{"project-warehouse", "projects/[ES-785] DW", "[ES-785] Data Warehouse", "company-ppfa", false, nil, []string{"projects/[ES-785] DW/notes"}},
		{"project-garden", "projects/Garden", "Garden", nil, true, explicitColor, nil},
		{"project-plain", "projects/Plain", "Plain", nil, false, nil, nil},
	}
	for _, project := range projects {
		rootID := dossier.folderRow(project.folder)
		dossier.execute(`INSERT INTO projects (id, root_folder_id, display_name, company_id, personal, color) VALUES (?, ?, ?, ?, ?, ?)`,
			project.identifier, rootID, project.name, project.company, project.personal, project.color)
		dossier.execute(`INSERT INTO folder_context (folder_id, project_id) VALUES (?, ?)`, rootID, project.identifier)
		for _, folder := range project.folders {
			dossier.execute(`INSERT INTO folder_context (folder_id, project_id) VALUES (?, ?)`, dossier.folderRow(folder), project.identifier)
		}
	}
	for _, folder := range []string{"reference/guides", "reference/private/drafts", "inbox/unknown", "archive"} {
		dossier.folderRow(folder)
	}

	destinations, err := dossier.service.Destinations("")
	if err != nil {
		t.Fatalf("listing destinations: %v", err)
	}
	var paths []string
	byPath := map[string]Destination{}
	for _, destination := range destinations {
		paths = append(paths, destination.Path)
		byPath[destination.Path] = destination
	}
	wanted := []string{
		"projects/[ES-785] DW", "projects/[ES-785] DW/notes", "projects/Garden", "projects/Plain",
		"archive", "projects", "reference", "reference/guides",
	}
	if !reflect.DeepEqual(paths, wanted) {
		t.Errorf("destinations are %q, want %q", paths, wanted)
	}
	warehouse := byPath["projects/[ES-785] DW/notes"]
	if warehouse.Label != "projects / [ES-785] DW / notes" || warehouse.Company != "PPFA" || warehouse.Personal || warehouse.Project == nil ||
		*warehouse.Project != (ProjectTile{ID: "project-warehouse", Name: "[ES-785] Data Warehouse", Color: companyColor, Initial: "D"}) {
		t.Errorf("the project subfolder is offered as %+v with tile %+v", warehouse, warehouse.Project)
	}
	if garden := byPath["projects/Garden"]; !garden.Personal || garden.Company != "" || garden.Project == nil || garden.Project.Color != explicitColor {
		t.Errorf("the personal project is offered as %+v with tile %+v", garden, garden.Project)
	}
	if plain := byPath["projects/Plain"]; plain.Project == nil || plain.Project.Color != domain.DefaultProjectColor {
		t.Errorf("a project without colours is offered with tile %+v", plain.Project)
	}
	if reference := byPath["reference/guides"]; reference.Project != nil || reference.Label != "reference / guides" {
		t.Errorf("an ordinary folder is offered as %+v", reference)
	}

	searches := []struct {
		query  string
		wanted []string
	}{
		{"guid", []string{"reference/guides"}},
		{"WAREHOUSE", []string{"projects/[ES-785] DW", "projects/[ES-785] DW/notes"}},
		{"es-785", []string{"projects/[ES-785] DW", "projects/[ES-785] DW/notes"}},
		{"private", nil},
		{"unknown", nil},
		{"nothing like this", nil},
	}
	for _, search := range searches {
		found, err := dossier.service.Destinations(search.query)
		if err != nil {
			t.Fatalf("searching %q: %v", search.query, err)
		}
		var foundPaths []string
		for _, destination := range found {
			foundPaths = append(foundPaths, destination.Path)
		}
		if !reflect.DeepEqual(foundPaths, search.wanted) {
			t.Errorf("searching %q offers %q, want %q", search.query, foundPaths, search.wanted)
		}
	}

	closed := NewService(session.NewHolder(), dossier.Device, dossier.projects)
	_, err = closed.Destinations("")
	assertKind(t, "destinations without a dossier", err, failures.KindNoDossier)
}

func TestProjectInitialSkipsTicketPrefix(t *testing.T) {
	cases := map[string]string{
		"[ES-785] Data Warehouse": "D",
		"  alpha":                 "A",
		"42 things":               "4",
		"[only]":                  "O",
		"éclair":                  "É",
		"---":                     "?",
		"":                        "?",
	}
	for name, wanted := range cases {
		if found := firstLetter(name); found != wanted {
			t.Errorf("the initial of %q is %q, want %q", name, found, wanted)
		}
	}
}
