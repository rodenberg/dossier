package search

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/visibility"
)

const (
	tagColor     = "#445566"
	parserNumber = "1"
)

// fakeProgress stands in for the indexing feature.
type fakeProgress struct {
	scanning bool
}

func (progress *fakeProgress) Scanning() bool {
	return progress.scanning
}

// fixture is a temporary dossier with the search service over it. The disk bytes match the digests used by the fixture.
type fixture struct {
	*sessiontest.Dossier
	service  *Service
	progress *fakeProgress
	// clock gives each added file a later modification time than the last.
	clock int64
}

func newFixture(t *testing.T, options ...sessiontest.Option) *fixture {
	t.Helper()
	dossier := sessiontest.New(t, options...)
	progress := &fakeProgress{}
	return &fixture{Dossier: dossier, progress: progress, service: NewService(dossier.Holder, progress)}
}

func (dossier *fixture) execute(query string, arguments ...any) {
	dossier.T.Helper()
	if _, err := dossier.Session.Catalog.Exec(query, arguments...); err != nil {
		dossier.T.Fatalf("running %q: %v", query, err)
	}
}

// digestOf is the digest the index holds for a file of the fixture.
func digestOf(relativePath string) string {
	return atomicfile.MD5([]byte(relativePath))
}

// file adds a file row, as a scan would, and returns its identifier.
func (dossier *fixture) file(relativePath string, title string) int64 {
	dossier.T.Helper()
	current := dossier.Session
	folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relativePath), current.CaseSensitive)
	if err != nil {
		dossier.T.Fatalf("creating the folder row of %s: %v", relativePath, err)
	}
	dossier.Write(relativePath, relativePath)
	dossier.clock++
	name := pathkeys.Base(relativePath)
	result, err := current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, size, mtime_ns, md5, title, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`, folderID, relativePath, current.Key(relativePath), name, pathkeys.NameKey(name),
		pathkeys.Extension(name), dossier.clock, digestOf(relativePath), title, database.FormatTime(time.Now()))
	if err != nil {
		dossier.T.Fatalf("creating the file row of %s: %v", relativePath, err)
	}
	identifier, err := result.LastInsertId()
	if err != nil {
		dossier.T.Fatalf("reading the file row of %s: %v", relativePath, err)
	}
	return identifier
}

// text adds the search text of a file, extracted from the given digest.
func (dossier *fixture) text(identifier int64, title string, body string, sourceDigest string) {
	dossier.T.Helper()
	if _, err := dossier.Session.Local.Exec(`INSERT INTO search_documents (rowid, title, headings, body, source_md5, parser_version)
		VALUES (?, ?, '', ?, ?, ?)`, identifier, title, body, sourceDigest, parserNumber); err != nil {
		dossier.T.Fatalf("adding the search text: %v", err)
	}
}

// note adds a Markdown file with current search text.
func (dossier *fixture) note(relativePath string, title string, body string) int64 {
	dossier.T.Helper()
	identifier := dossier.file(relativePath, title)
	dossier.text(identifier, title, body, digestOf(relativePath))
	return identifier
}

func (dossier *fixture) company(identifier string, name string, color string) {
	dossier.T.Helper()
	dossier.execute(`INSERT INTO companies (id, org_key, name, name_key, color) VALUES (?, ?, ?, ?, ?)`,
		identifier, pathkeys.NameKey(name), name, pathkeys.NameKey(name), color)
}

func (dossier *fixture) tag(identifier string, label string) {
	dossier.T.Helper()
	dossier.execute(`INSERT INTO tags (id, key, label, color) VALUES (?, ?, ?, ?)`, identifier, pathkeys.NameKey(label), label, tagColor)
}

// project enrolls a folder as a project with its company and tags.
func (dossier *fixture) project(identifier string, folder string, name string, companyID string, personal bool, tags ...string) {
	dossier.T.Helper()
	var company any
	if companyID != "" {
		company = companyID
	}
	dossier.execute(`INSERT INTO projects (id, display_name, company_id, personal) VALUES (?, ?, ?, ?)`, identifier, name, company, personal)
	for position, tagID := range tags {
		dossier.execute(`INSERT INTO project_tags (project_id, tag_id, position) VALUES (?, ?, ?)`, identifier, tagID, position)
	}
	rootID := dossier.belongs(folder, identifier)
	dossier.execute(`UPDATE projects SET root_folder_id = ? WHERE id = ?`, rootID, identifier)
}

// belongs records that a folder carries the properties of a project.
func (dossier *fixture) belongs(folder string, projectID string) string {
	dossier.T.Helper()
	folderID, err := catalogrows.EnsureFolder(dossier.Session.Catalog, folder, dossier.Session.CaseSensitive)
	if err != nil {
		dossier.T.Fatalf("creating the folder row of %s: %v", folder, err)
	}
	dossier.execute(`INSERT INTO folder_context (folder_id, project_id) VALUES (?, ?)`, folderID, projectID)
	return folderID
}

func (dossier *fixture) pair(pdfID int64, noteID any, state string) {
	dossier.T.Helper()
	dossier.execute(`INSERT INTO pdf_pairs (pdf_id, markdown_id, source_md5, state) VALUES (?, ?, ?, ?)`, pdfID, noteID, digestOf("pdf"), state)
}

func (dossier *fixture) search(request Request) Response {
	dossier.T.Helper()
	response, err := dossier.service.Search(request)
	if err != nil {
		dossier.T.Fatalf("searching %q: %v", request.Query, err)
	}
	return response
}

func resultPaths(response Response) []string {
	paths := make([]string, len(response.Results))
	for index, result := range response.Results {
		paths[index] = result.Path
	}
	return paths
}

func sortedPaths(response Response) []string {
	paths := resultPaths(response)
	sort.Strings(paths)
	return paths
}

func resultAt(t *testing.T, response Response, relativePath string) Result {
	t.Helper()
	for _, result := range response.Results {
		if result.Path == relativePath {
			return result
		}
	}
	t.Fatalf("%s is not among the results %q", relativePath, resultPaths(response))
	return Result{}
}

func TestRanksExactTitleThenPrefixThenNameThenText(t *testing.T) {
	dossier := newFixture(t)
	// Added in an order unrelated to the expected ranking.
	dossier.note("reference/meeting.md", "Meeting", strings.Repeat("Agenda items and attendance and logistics. ", 20)+"The budget came up once.")
	dossier.file("budget/overview.md", "Overview")
	dossier.note("reference/q3.md", "Quarterly budget summary", "Figures for the third quarter.")
	dossier.file("reference/budget-lines.csv", "")
	dossier.note("reference/annual-budget-notes.md", "Annual notes", "Loose thoughts about the year.")
	dossier.note("reference/standup.md", "Standup", "Budget, budget and again the budget.")
	dossier.file("reference/budget.xlsx", "")
	dossier.note("reference/review.md", "Budget review 2027", "What changed since last year.")
	dossier.note("reference/fy27.md", "Budget", "The numbers for fiscal year 2027.")
	dossier.note("reference/unrelated.md", "Unrelated", "Nothing about money here.")
	// Rows a scan left behind before the rules hid these paths.
	dossier.note("inbox/unknown/budget-arrival.md", "Budget", "A budget waiting in the inbox.")
	dossier.note("reference/.obsidian/budget.md", "Budget", "A budget in a hidden folder.")
	dossier.note("reference/budget/_.md", "Budget", "A budget in a sidecar.")

	ranked := []string{
		// Exact title, then exact file name.
		"reference/fy27.md", "reference/budget.xlsx",
		// Title prefix, then file name prefix.
		"reference/review.md", "reference/budget-lines.csv",
		// Title, file name or path that contains the query.
		"reference/q3.md", "budget/overview.md", "reference/annual-budget-notes.md",
		// Full text only, by relevance.
		"reference/standup.md", "reference/meeting.md",
	}
	for _, query := range []string{"budget", "BUDGET", "  Budget  "} {
		response := dossier.search(Request{Query: query})
		if !reflect.DeepEqual(resultPaths(response), ranked) {
			t.Errorf("searching %q ranks\n%q, want\n%q", query, resultPaths(response), ranked)
		}
		if response.Total != len(ranked) || response.Query != query || response.Sequence != dossier.Session.Sequence || response.Partial {
			t.Errorf("searching %q answers %+v", query, response)
		}
	}

	response := dossier.search(Request{Query: "budget"})
	exact := resultAt(t, response, "reference/fy27.md")
	if exact.Title != "Budget" || exact.Name != "fy27.md" || exact.ParentPath != "reference" || exact.Type.Identifier != "markdown" || exact.Companion != nil {
		t.Errorf("the first result is %+v", exact)
	}
	if untitled := resultAt(t, response, "reference/budget.xlsx"); untitled.Title != "budget.xlsx" || untitled.Excerpt != "" {
		t.Errorf("a file without a title is shown as %+v", untitled)
	}
	if top := resultAt(t, response, "budget/overview.md"); top.ParentPath != "budget" {
		t.Errorf("the parent path of budget/overview.md is %q", top.ParentPath)
	}
	if text := resultAt(t, response, "reference/standup.md"); !strings.Contains(strings.ToLower(text.Excerpt), "<mark>budget</mark>") {
		t.Errorf("the full-text result has the excerpt %q", text.Excerpt)
	}

	t.Run("several words", func(t *testing.T) {
		response := dossier.search(Request{Query: "budget review"})
		if len(response.Results) == 0 || response.Results[0].Path != "reference/review.md" {
			t.Errorf("searching two words ranks %q", resultPaths(response))
		}
		if found := resultPaths(dossier.search(Request{Query: "fiscal 20"})); !reflect.DeepEqual(found, []string{"reference/fy27.md"}) {
			t.Errorf("the last word is not matched as a prefix: %q", found)
		}
	})

	t.Run("limit", func(t *testing.T) {
		const limit = 3
		limited := dossier.search(Request{Query: "budget", Limit: limit})
		if !reflect.DeepEqual(resultPaths(limited), ranked[:limit]) || limited.Total != len(ranked) {
			t.Errorf("a limit of %d gives %q of %d", limit, resultPaths(limited), limited.Total)
		}
	})

	t.Run("no match", func(t *testing.T) {
		nothing := dossier.search(Request{Query: "zeppelin"})
		if nothing.Results == nil || len(nothing.Results) != 0 || nothing.Total != 0 {
			t.Errorf("a query without matches answers %+v", nothing)
		}
	})

	t.Run("an empty query lists recent eligible files", func(t *testing.T) {
		recent := dossier.search(Request{})
		wanted := []string{
			"reference/unrelated.md", "reference/fy27.md", "reference/review.md", "reference/budget.xlsx", "reference/standup.md",
			"reference/annual-budget-notes.md", "reference/budget-lines.csv", "reference/q3.md", "budget/overview.md", "reference/meeting.md",
		}
		if !reflect.DeepEqual(resultPaths(recent), wanted) || recent.Total != len(wanted) {
			t.Errorf("the empty query lists\n%q, want the latest change first\n%q", resultPaths(recent), wanted)
		}
		for _, result := range recent.Results {
			if result.Excerpt != "" {
				t.Errorf("%s has an excerpt without a query", result.Path)
			}
		}
	})

	t.Run("no dossier", func(t *testing.T) {
		closed := NewService(session.NewHolder(), nil)
		if _, err := closed.Search(Request{Query: "budget"}); !failures.Is(err, failures.KindNoDossier) {
			t.Errorf("searching without a dossier gave %v", err)
		}
		if _, err := closed.Facets(); !failures.Is(err, failures.KindNoDossier) {
			t.Errorf("reading the filters without a dossier gave %v", err)
		}
	})
}

func TestQueryCharactersAreLiteral(t *testing.T) {
	dossier := newFixture(t)
	dossier.file("reference/100% done.md", "")
	dossier.file("reference/1000.md", "")
	dossier.file("reference/a_b.md", "")
	dossier.file("reference/axb.md", "")
	dossier.note("reference/quotes.md", "Quotes", `She said "hello" and left (quickly).`)

	cases := []struct {
		query  string
		wanted []string
	}{
		{"100%", []string{"reference/100% done.md"}},
		{"%", []string{"reference/100% done.md"}},
		{"a_b", []string{"reference/a_b.md"}},
		{"_", []string{"reference/a_b.md"}},
		{"back\\", nil},
		{`"hello"`, []string{"reference/quotes.md"}},
		{"said AND hello", nil},
		{"hello OR", nil},
		{"NEAR(hello", nil},
		{`"`, nil},
		{"*", nil},
		{"(((", nil},
		{"-hello", []string{"reference/quotes.md"}},
		{"title:quotes", []string{}},
		{"hello NOT said", []string{}},
	}
	for _, testCase := range cases {
		response, err := dossier.service.Search(Request{Query: testCase.query})
		if err != nil {
			t.Errorf("searching %q failed: %v", testCase.query, err)
			continue
		}
		if testCase.wanted == nil {
			continue
		}
		if !reflect.DeepEqual(sortedPaths(response), testCase.wanted) {
			t.Errorf("searching %q finds %q, want %q", testCase.query, sortedPaths(response), testCase.wanted)
		}
	}
}

func TestFiltersAndAcrossOrWithin(t *testing.T) {
	const (
		firstCompany, secondCompany = "company-one", "company-two"
		firstTag, secondTag         = "tag-finance", "tag-reporting"
		first, second, third        = "project-one", "project-two", "project-three"
		firstColor, secondColor     = "#112233", "#AA0000"
	)
	dossier := newFixture(t)
	dossier.company(firstCompany, "PPFA", firstColor)
	dossier.company(secondCompany, "CX", secondColor)
	dossier.tag(firstTag, "Finance")
	dossier.tag(secondTag, "Reporting")
	dossier.project(first, "projects/One", "One", firstCompany, false, firstTag)
	dossier.project(second, "projects/Two", "Two", secondCompany, true, secondTag)
	dossier.project(third, "projects/Three", "Three", firstCompany, false, firstTag, secondTag)
	dossier.belongs("projects/One/sub", first)

	const (
		plan, spec, deep, tagged = "projects/One/plan.md", "projects/One/spec.pdf", "projects/One/sub/deep.md", "projects/One/tagged.md"
		journal, photo           = "projects/Two/journal.md", "projects/Two/photo.png"
		both                     = "projects/Three/both.md"
		loose, routed            = "reference/loose.md", "meetings/2026/sync.md"
	)
	identifiers := map[string]int64{}
	for _, relativePath := range []string{plan, spec, deep, tagged, journal, photo, both, loose, routed} {
		identifiers[relativePath] = dossier.file(relativePath, "")
	}
	// A note tagged in its own frontmatter and a meeting routed to the
	// central folder that still belongs to its project.
	dossier.execute(`INSERT INTO file_tags (file_id, tag_id) VALUES (?, ?)`, identifiers[tagged], secondTag)
	dossier.execute(`INSERT INTO file_projects (file_id, project_id, origin) VALUES (?, ?, 'routed')`, identifiers[routed], second)

	firstProject := []string{plan, spec, deep, tagged}
	everything := []string{plan, spec, deep, tagged, journal, photo, both, loose, routed}
	folderInOtherCase := []string(nil)
	if !dossier.Session.CaseSensitive {
		folderInOtherCase = firstProject
	}
	cases := []struct {
		name    string
		query   string
		filters Filters
		wanted  []string
	}{
		{"no filter", "", Filters{}, everything},
		{"one project", "", Filters{Projects: []string{first}}, firstProject},
		{"either of two projects", "", Filters{Projects: []string{first, second}}, []string{plan, spec, deep, tagged, journal, photo, routed}},
		{"project and type", "", Filters{Projects: []string{first}, Types: []string{"document"}}, []string{spec}},
		{"either of two types", "", Filters{Types: []string{"note", "image"}}, []string{plan, deep, tagged, journal, photo, both, loose, routed}},
		{"one company", "", Filters{Companies: []string{firstCompany}}, []string{plan, spec, deep, tagged, both}},
		{"either of two companies", "", Filters{Companies: []string{firstCompany, secondCompany}}, []string{plan, spec, deep, tagged, journal, photo, both, routed}},
		{"company and tag", "", Filters{Companies: []string{firstCompany}, Tags: []string{secondTag}}, []string{tagged, both}},
		{"inherited tag", "", Filters{Tags: []string{firstTag}}, []string{plan, spec, deep, tagged, both}},
		{"tag of the file or of its project", "", Filters{Tags: []string{secondTag}}, []string{tagged, journal, photo, both, routed}},
		{"either of two tags", "", Filters{Tags: []string{firstTag, secondTag}}, []string{plan, spec, deep, tagged, journal, photo, both, routed}},
		{"personal yes", "", Filters{Personal: "yes"}, []string{journal, photo, routed}},
		{"personal no", "", Filters{Personal: "no"}, []string{plan, spec, deep, tagged, both, loose}},
		{"personal and type", "", Filters{Personal: "yes", Types: []string{"image"}}, []string{photo}},
		{"folder", "", Filters{Folder: "projects/One"}, firstProject},
		{"subfolder", "", Filters{Folder: "projects/One/sub"}, []string{deep}},
		{"folder written with slashes around", "", Filters{Folder: "/projects/One/"}, firstProject},
		{"folder in another case", "", Filters{Folder: "PROJECTS/one"}, folderInOtherCase},
		{"folder name prefix is not a folder", "", Filters{Folder: "projects/On"}, nil},
		{"folder and type", "", Filters{Folder: "projects", Types: []string{"image", "document"}}, []string{spec, photo}},
		{"project and another company", "", Filters{Projects: []string{first}, Companies: []string{secondCompany}}, nil},
		{"every category at once", "", Filters{Projects: []string{first, third}, Companies: []string{firstCompany}, Tags: []string{secondTag},
			Personal: "no", Types: []string{"note"}, Folder: "projects"}, []string{tagged, both}},
		{"unknown project", "", Filters{Projects: []string{"project-gone"}}, nil},
		{"unknown type", "", Filters{Types: []string{"hologram"}}, nil},
		{"query and matching project", "plan", Filters{Projects: []string{first}}, []string{plan}},
		{"query and other project", "plan", Filters{Projects: []string{second}}, nil},
		{"query and type", "o", Filters{Types: []string{"image"}}, []string{photo}},
	}
	for _, testCase := range cases {
		response := dossier.search(Request{Query: testCase.query, Filters: testCase.filters})
		wanted := append([]string{}, testCase.wanted...)
		sort.Strings(wanted)
		if !reflect.DeepEqual(sortedPaths(response), wanted) || response.Total != len(wanted) {
			t.Errorf("%s: found %q (%d), want %q", testCase.name, sortedPaths(response), response.Total, wanted)
		}
		if response.Results == nil {
			t.Errorf("%s: the results are null instead of empty", testCase.name)
		}
	}

	t.Run("results name their project", func(t *testing.T) {
		response := dossier.search(Request{})
		if result := resultAt(t, response, deep); result.ProjectName != "One" || result.ProjectColor != firstColor {
			t.Errorf("a file of the first project shows %q %q", result.ProjectName, result.ProjectColor)
		}
		if result := resultAt(t, response, loose); result.ProjectName != "" || result.ProjectColor != "" {
			t.Errorf("a file outside every project shows %q %q", result.ProjectName, result.ProjectColor)
		}
	})

	t.Run("empty filters", func(t *testing.T) {
		if !(Filters{}).Empty() || !(Filters{Projects: []string{}, Types: nil}).Empty() {
			t.Errorf("filters without values are not reported empty")
		}
		for _, filters := range []Filters{
			{Projects: []string{first}}, {Companies: []string{firstCompany}}, {Tags: []string{firstTag}},
			{Types: []string{"note"}}, {Personal: "no"}, {Folder: "projects"},
		} {
			if filters.Empty() {
				t.Errorf("%+v is reported empty", filters)
			}
		}
	})

	t.Run("facets", func(t *testing.T) {
		dossier.execute(`UPDATE projects SET color = ? WHERE id = ?`, secondColor, third)
		dossier.execute(`INSERT INTO projects (id, display_name, state) VALUES ('project-detached', 'Detached', 'detached')`)
		dossier.execute(`INSERT INTO projects (id, display_name) VALUES ('project-plain', 'alpha plain')`)
		facets, err := dossier.service.Facets()
		if err != nil {
			t.Fatalf("reading the filters: %v", err)
		}
		wantedProjects := []FacetOption{
			{ID: "project-plain", Label: "alpha plain", Color: domain.DefaultProjectColor},
			{ID: first, Label: "One", Color: firstColor},
			{ID: third, Label: "Three", Color: secondColor},
			{ID: second, Label: "Two", Color: secondColor},
		}
		if !reflect.DeepEqual(facets.Projects, wantedProjects) {
			t.Errorf("project filters are %+v, want %+v", facets.Projects, wantedProjects)
		}
		wantedCompanies := []FacetOption{{ID: secondCompany, Label: "CX", Color: secondColor}, {ID: firstCompany, Label: "PPFA", Color: firstColor}}
		if !reflect.DeepEqual(facets.Companies, wantedCompanies) {
			t.Errorf("company filters are %+v", facets.Companies)
		}
		wantedTags := []FacetOption{{ID: firstTag, Label: "Finance", Color: tagColor}, {ID: secondTag, Label: "Reporting", Color: tagColor}}
		if !reflect.DeepEqual(facets.Tags, wantedTags) {
			t.Errorf("tag filters are %+v", facets.Tags)
		}
		if len(facets.Types) != len(filetypes.Categories()) {
			t.Fatalf("type filters are %+v", facets.Types)
		}
		for index, category := range filetypes.Categories() {
			if facets.Types[index].ID != string(category) || facets.Types[index].Label == "" {
				t.Errorf("type filter %d is %+v, want %s with a label", index, facets.Types[index], category)
			}
		}
	})
}

func TestGroupsPDFWithItsNote(t *testing.T) {
	dossier := newFixture(t, sessiontest.WithSetting(session.SettingIgnorePatterns, append(visibility.DefaultPatterns(), "drafts")))
	const (
		scopePDF, scopeNote     = "reference/Scope.pdf", "reference/Scope.md"
		strayPDF                = "archive/Scope.pdf"
		failedPDF               = "reference/Broken scan.pdf"
		orphanPDF, hiddenNote   = "reference/Orphan.pdf", "reference/drafts/Orphan.md"
		humanPDF, humanNote     = "reference/Guide.pdf", "reference/Guide.md"
		deliverablesDescription = "Deliverables and milestones for the first phase."
	)
	pdfID := dossier.file(scopePDF, "")
	noteID := dossier.note(scopeNote, "Scope", deliverablesDescription)
	dossier.pair(pdfID, noteID, "generated")
	dossier.file(strayPDF, "")
	dossier.pair(dossier.file(failedPDF, ""), nil, "failed")
	dossier.pair(dossier.file(orphanPDF, ""), dossier.note(hiddenNote, "Orphan", "Text of a note the rules hide."), "generated")
	dossier.pair(dossier.file(humanPDF, ""), dossier.note(humanNote, "Guide", "Written by hand before the app."), "human")

	t.Run("both halves match", func(t *testing.T) {
		response := dossier.search(Request{Query: "scope"})
		if !reflect.DeepEqual(resultPaths(response), []string{scopeNote, strayPDF}) || response.Total != 2 {
			t.Fatalf("searching the shared name finds %q (%d), want the pair once and the unrelated PDF", resultPaths(response), response.Total)
		}
		grouped := response.Results[0]
		if grouped.Companion == nil || grouped.Companion.Path != scopePDF || grouped.Companion.Name != "Scope.pdf" || grouped.Companion.Type.Identifier != "pdf" {
			t.Errorf("the pair is shown as %+v with companion %+v", grouped, grouped.Companion)
		}
		if grouped.Type.Identifier != "markdown" || grouped.Title != "Scope" {
			t.Errorf("the note half is shown as %+v", grouped)
		}
		if response.Results[1].Companion != nil {
			t.Errorf("a PDF with the same name in another folder was grouped: %+v", response.Results[1].Companion)
		}
	})

	t.Run("only the note matches", func(t *testing.T) {
		response := dossier.search(Request{Query: "deliverables"})
		if !reflect.DeepEqual(resultPaths(response), []string{scopeNote}) || response.Total != 1 {
			t.Fatalf("searching the text of the note finds %q", resultPaths(response))
		}
		result := response.Results[0]
		if result.Companion == nil || result.Companion.Path != scopePDF {
			t.Errorf("the PDF is not offered beside its note: %+v", result.Companion)
		}
		if !strings.Contains(result.Excerpt, "<mark>Deliverables</mark>") {
			t.Errorf("the excerpt is %q", result.Excerpt)
		}
	})

	t.Run("only the PDF matches", func(t *testing.T) {
		response := dossier.search(Request{Query: "scope.pdf", Filters: Filters{Folder: "reference"}})
		if !reflect.DeepEqual(resultPaths(response), []string{scopePDF}) || response.Total != 1 {
			t.Fatalf("searching the PDF name finds %q", resultPaths(response))
		}
		if companion := response.Results[0].Companion; companion == nil || companion.Path != scopeNote || companion.Type.Identifier != "markdown" {
			t.Errorf("the note is not offered beside its PDF: %+v", companion)
		}
	})

	t.Run("a filter on one half keeps both open actions", func(t *testing.T) {
		response := dossier.search(Request{Query: "scope", Filters: Filters{Types: []string{"note"}}})
		if !reflect.DeepEqual(resultPaths(response), []string{scopeNote}) || response.Results[0].Companion == nil ||
			response.Results[0].Companion.Path != scopePDF {
			t.Errorf("filtering on notes finds %q with companion %+v", resultPaths(response), response.Results[0].Companion)
		}
	})

	t.Run("pairs without a usable note stay single", func(t *testing.T) {
		failed := dossier.search(Request{Query: "broken scan"})
		if !reflect.DeepEqual(resultPaths(failed), []string{failedPDF}) || failed.Results[0].Companion != nil {
			t.Errorf("a PDF whose conversion failed is shown as %q with companion %+v", resultPaths(failed), failed.Results[0].Companion)
		}
		orphan := dossier.search(Request{Query: "orphan"})
		if !reflect.DeepEqual(resultPaths(orphan), []string{orphanPDF}) || orphan.Results[0].Companion != nil || orphan.Results[0].Excerpt != "" {
			t.Errorf("a PDF whose note is hidden is shown as %+v", orphan.Results)
		}
		if hidden := dossier.search(Request{Query: "rules hide"}); len(hidden.Results) != 0 {
			t.Errorf("the text of a hidden note is found: %q", resultPaths(hidden))
		}
	})

	t.Run("an existing human note is grouped too", func(t *testing.T) {
		response := dossier.search(Request{Query: "guide"})
		if !reflect.DeepEqual(resultPaths(response), []string{humanNote}) || response.Results[0].Companion == nil ||
			response.Results[0].Companion.Path != humanPDF {
			t.Errorf("the human note and its PDF are shown as %q", resultPaths(response))
		}
	})

	t.Run("the recent list and the limit count a pair once", func(t *testing.T) {
		recent := dossier.search(Request{})
		wanted := []string{humanNote, orphanPDF, failedPDF, strayPDF, scopeNote}
		if !reflect.DeepEqual(resultPaths(recent), wanted) || recent.Total != len(wanted) {
			t.Errorf("the recent list is %q (%d), want %q", resultPaths(recent), recent.Total, wanted)
		}
		for _, result := range recent.Results {
			if result.Companion != nil && (result.Companion.Path == result.Path || pathkeys.Stem(result.Companion.Name) != pathkeys.Stem(result.Name)) {
				t.Errorf("%s is grouped with %s", result.Path, result.Companion.Path)
			}
		}
		limited := dossier.search(Request{Limit: 1})
		if len(limited.Results) != 1 || limited.Total != len(wanted) {
			t.Errorf("a limit of one gives %d results of %d", len(limited.Results), limited.Total)
		}
	})
}

func TestExcerptRequiresMatchingDigest(t *testing.T) {
	const (
		current, stale = "reference/current.md", "reference/stale.md"
		hostile        = "reference/hostile.md"
		hidden         = "reference/.private/forecast-secret.md"

		mixedPDF, mixed   = "reference/Mixed.pdf", "reference/Mixed.md"
		agedPDF, agedNote = "reference/Aged.pdf", "reference/Aged.md"
	)
	dossier := newFixture(t)
	outdatedDigest := atomicfile.MD5([]byte("updated bytes"))
	dossier.note(current, "Current", "The quarterly forecast is ready for review.")
	dossier.text(dossier.file(stale, "Stale"), "Stale", "The forecast in this text was replaced on disk.", outdatedDigest)
	dossier.note(hostile, "Hostile", `A forecast with <script>alert("x")</script> & an <img src=x onerror=y> inside.`)
	dossier.text(dossier.file(hidden, "Hidden"), "Hidden", "A forecast nobody should see.", digestOf(hidden))

	response := dossier.search(Request{Query: "forecast"})
	if !reflect.DeepEqual(sortedPaths(response), []string{current, hostile, stale}) {
		t.Fatalf("searching finds %q", sortedPaths(response))
	}
	if excerpt := resultAt(t, response, current).Excerpt; excerpt != "The quarterly <mark>forecast</mark> is ready for review." {
		t.Errorf("the excerpt of the current note is %q", excerpt)
	}
	if excerpt := resultAt(t, response, stale).Excerpt; excerpt != "" {
		t.Errorf("a note that changed since its text was extracted still shows the excerpt %q", excerpt)
	}
	hostileExcerpt := resultAt(t, response, hostile).Excerpt
	if !strings.Contains(hostileExcerpt, "<mark>forecast</mark>") || !strings.Contains(hostileExcerpt, "&lt;script&gt;") ||
		!strings.Contains(hostileExcerpt, "&amp;") {
		t.Errorf("the excerpt of the hostile note is %q", hostileExcerpt)
	}
	withoutMarks := strings.NewReplacer("<mark>", "", "</mark>", "").Replace(hostileExcerpt)
	if strings.ContainsAny(withoutMarks, "<>") || strings.Contains(hostileExcerpt, "\x01") || strings.Contains(hostileExcerpt, "\x02") {
		t.Errorf("the excerpt carries markup of its own: %q", hostileExcerpt)
	}

	t.Run("re-extracted text shows again", func(t *testing.T) {
		dossier.execute(`UPDATE files SET md5 = ? WHERE path = ?`, outdatedDigest, stale)
		dossier.Write(stale, "updated bytes")
		refreshed := dossier.search(Request{Query: "forecast"})
		if excerpt := resultAt(t, refreshed, stale).Excerpt; !strings.Contains(excerpt, "<mark>forecast</mark>") {
			t.Errorf("once the digests agree the excerpt is %q", excerpt)
		}
		dossier.execute(`UPDATE files SET md5 = ? WHERE path = ?`, digestOf(stale), stale)
	})

	t.Run("a pair borrows only a current excerpt", func(t *testing.T) {
		// The text of each PDF is outdated; one note is current, one is not.
		mixedPDFID := dossier.file(mixedPDF, "")
		dossier.text(mixedPDFID, "Mixed", "Outlook outlook outlook outlook from the old PDF.", outdatedDigest)
		dossier.pair(mixedPDFID, dossier.note(mixed, "Mixed", "The outlook written in the current note, among many other words of prose."), "generated")
		agedPDFID := dossier.file(agedPDF, "")
		dossier.text(agedPDFID, "Aged", "Horizon horizon horizon horizon from the old PDF.", outdatedDigest)
		agedNoteID := dossier.file(agedNote, "Aged")
		dossier.text(agedNoteID, "Aged", "The horizon written in a note that changed since, among many other words.", outdatedDigest)
		dossier.pair(agedPDFID, agedNoteID, "generated")

		borrowed := dossier.search(Request{Query: "outlook"})
		if len(borrowed.Results) != 1 || borrowed.Results[0].Path != mixedPDF || borrowed.Results[0].Companion == nil {
			t.Fatalf("the pair is shown as %+v, want the PDF with its note", borrowed.Results)
		}
		if excerpt := borrowed.Results[0].Excerpt; !strings.Contains(excerpt, "current note") || strings.Contains(excerpt, "old PDF") {
			t.Errorf("the pair shows the excerpt %q, want the one from the current note", excerpt)
		}
		aged := dossier.search(Request{Query: "horizon"})
		if len(aged.Results) != 1 || aged.Results[0].Companion == nil || aged.Results[0].Excerpt != "" {
			t.Errorf("a pair whose texts are both outdated shows %+v", aged.Results)
		}
	})
}

func TestFilenameSearchWorksWithoutText(t *testing.T) {
	dossier := newFixture(t)
	dossier.file("reference/Quarterly Report.md", "")
	dossier.file("reference/report-data.csv", "")
	dossier.file("archive/reports/2025.pdf", "")
	dossier.file("reference/unrelated.md", "")
	wanted := []string{"reference/report-data.csv", "archive/reports/2025.pdf", "reference/Quarterly Report.md"}

	t.Run("while the text is being rebuilt", func(t *testing.T) {
		dossier.progress.scanning = true
		response := dossier.search(Request{Query: "report"})
		if !reflect.DeepEqual(resultPaths(response), wanted) || response.Total != len(wanted) {
			t.Errorf("searching by name finds %q, want %q", resultPaths(response), wanted)
		}
		if !response.Partial {
			t.Errorf("the results are not marked as partial during a scan")
		}
		for _, result := range response.Results {
			if result.Excerpt != "" {
				t.Errorf("%s has an excerpt without any search text", result.Path)
			}
		}
		if recent := dossier.search(Request{}); !recent.Partial || recent.Total != 4 {
			t.Errorf("the recent list during a scan is %+v", recent)
		}
		dossier.progress.scanning = false
		if settled := dossier.search(Request{Query: "report"}); settled.Partial {
			t.Errorf("the results are still marked partial after the scan")
		}
	})

	t.Run("by exact name and by path", func(t *testing.T) {
		if found := resultPaths(dossier.search(Request{Query: "quarterly report"})); !reflect.DeepEqual(found, []string{"reference/Quarterly Report.md"}) {
			t.Errorf("the exact name finds %q", found)
		}
		if found := resultPaths(dossier.search(Request{Query: "archive/reports"})); !reflect.DeepEqual(found, []string{"archive/reports/2025.pdf"}) {
			t.Errorf("a path fragment finds %q", found)
		}
	})

	t.Run("without a progress reporter", func(t *testing.T) {
		response, err := NewService(dossier.Holder, nil).Search(Request{Query: "report"})
		if err != nil || response.Partial || len(response.Results) != len(wanted) {
			t.Errorf("searching without a progress reporter gave %+v (%v)", response, err)
		}
	})

	t.Run("when the search text is gone", func(t *testing.T) {
		if _, err := dossier.Session.Local.Exec(`DROP TABLE search_documents`); err != nil {
			t.Fatalf("dropping the search text: %v", err)
		}
		response, err := dossier.service.Search(Request{Query: "report"})
		if err != nil {
			t.Fatalf("searching without the search text failed: %v", err)
		}
		if !reflect.DeepEqual(resultPaths(response), wanted) {
			t.Errorf("searching by name finds %q, want %q", resultPaths(response), wanted)
		}
	})
}

func TestExternalSaveBeforeWatcherSuppressesExcerpt(t *testing.T) {
	dossier := newFixture(t)
	const name = "reference/Report.md"
	dossier.note(name, "Report", "Quarterly earnings")
	dossier.Write(name, "Changed before scan")
	result := resultAt(t, dossier.search(Request{Query: "earnings"}), name)
	if result.Excerpt != "" {
		t.Fatal("stale text was displayed")
	}
}

func TestSearchFiltersBeforeLimiting(t *testing.T) {
	dossier := newFixture(t)
	for index := 0; index < 405; index++ {
		dossier.note(fmt.Sprintf("other/Report%d.md", index), "Report draft", "Finance")
	}
	dossier.note("chosen/Report.md", "Report", "Finance")
	for _, query := range []string{"Report", "Finance"} {
		response := dossier.search(Request{Query: query, Filters: Filters{Folder: "chosen"}, Limit: 1})
		if response.Total != 1 || response.Results[0].Path != "chosen/Report.md" {
			t.Fatalf("missing filtered result for %q: %+v", query, response)
		}
	}
	response := dossier.search(Request{Query: "Report", Limit: 1})
	if response.Total != 406 || response.Results[0].Path != "chosen/Report.md" {
		t.Fatalf("missing exact match: %+v", response)
	}
}
