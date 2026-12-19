package indexing

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

func TestTextExtractionFillsTheSearchIndex(t *testing.T) {
	const note = "---\ntags: [finance, Unlisted]\n---\n# Annual planning\n\nThe opening paragraph about giraffes.\n\n" +
		"## Budget\n\nNumbers and a [link](budget.md).\n\n### Risks\n\n- one\n- two\n"
	cases := []struct {
		name    string
		path    string
		content string
		// indexed tells the file has derived text.
		indexed  bool
		title    string
		headings string
		// body lists fragments the derived body must hold.
		body []string
		// absent lists fragments the derived body must not hold.
		absent []string
	}{
		{name: "a note gives title, headings and body", path: "projects/alpha/planning.md", content: note, indexed: true,
			title: "Annual planning", headings: "Budget\nRisks", body: []string{"The opening paragraph about giraffes.", "Numbers and a link.", "one", "two"},
			absent: []string{"tags:", "finance", "budget.md", "##"}},
		{name: "a note without a heading has no title", path: "projects/alpha/loose.md", content: "Just a line about zebras.\n", indexed: true,
			body: []string{"Just a line about zebras."}},
		{name: "an empty note is indexed with nothing", path: "projects/alpha/empty.md", content: "", indexed: true},
		{name: "a note with broken frontmatter keeps its text", path: "projects/alpha/broken-frontmatter.md",
			content: "---\ntags: [unclosed\n---\n# Still here\n\nText about walruses.\n", indexed: true, title: "Still here",
			body: []string{"Text about walruses."}},
		{name: "plain text is indexed as written", path: "projects/alpha/readme.txt", content: "Plain words about pelicans.\n", indexed: true,
			body: []string{"Plain words about pelicans."}},
		{name: "a delimited file is indexed as text", path: "projects/alpha/table.csv", content: "animal,count\nlemur,3\n", indexed: true,
			body: []string{"lemur,3"}},
		{name: "data is indexed as text", path: "projects/alpha/data.json", content: `{"animal":"ocelot"}`, indexed: true,
			body: []string{"ocelot"}},
		{name: "source code is indexed and never run", path: "projects/alpha/script.sh", content: "#!/bin/sh\necho narwhal\n", indexed: true,
			body: []string{"echo narwhal"}},
		{name: "a note that is not valid text keeps its row", path: "projects/alpha/latin1.md", content: "# Caf\xe9 \xff\xfe\xfd broken bytes\n"},
		{name: "text holding a zero byte keeps its row", path: "projects/alpha/binary.txt", content: "almost\x00text\n"},
		{name: "a picture has a row and no text", path: "projects/alpha/picture.png", content: "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"},
		{name: "a PDF has a row and no text of its own", path: "projects/alpha/Scope.pdf", content: "%PDF-1.4\n1 0 obj\n"},
		{name: "an unknown format has a row and no text", path: "projects/alpha/archive.zip", content: "PK\x03\x04"},
	}
	fixture := newScanFixture(t)
	if _, err := fixture.dossier.Session.Catalog.Exec(`INSERT INTO tags (id, key, label, color) VALUES ('tag-finance', 'finance', 'Finance', '#087565')`); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range cases {
		fixture.dossier.Write(testCase.path, testCase.content)
	}
	status := fixture.fullScan()
	fixture.expectComplete(status)
	fixture.expectCounters(status, counters{scanned: len(cases), added: len(cases)})

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			// A parse failure never suppresses the file row.
			row := fixture.indexed(testCase.path)
			if row.md5 != digestOf(testCase.content) || row.size != int64(len(testCase.content)) {
				t.Fatalf("the row does not describe the bytes of the file: %+v", row)
			}
			if row.title != testCase.title {
				t.Fatalf("the title of the row is %q, expected %q", row.title, testCase.title)
			}
			document, found := fixture.document(row.identifier)
			if found != testCase.indexed {
				t.Fatalf("derived text present: %t, expected %t (%+v)", found, testCase.indexed, document)
			}
			if !found {
				return
			}
			if document.title != testCase.title || document.headings != testCase.headings {
				t.Fatalf("title %q and headings %q, expected %q and %q", document.title, document.headings, testCase.title, testCase.headings)
			}
			// A snippet is shown only for the bytes it was read from.
			if document.sourceMD5 != row.md5 {
				t.Fatalf("the derived text is of digest %q, the file is %q", document.sourceMD5, row.md5)
			}
			for _, fragment := range testCase.body {
				if !strings.Contains(document.body, fragment) {
					t.Fatalf("the body should hold %q: %q", fragment, document.body)
				}
			}
			for _, fragment := range testCase.absent {
				if strings.Contains(document.body, fragment) {
					t.Fatalf("the body should not hold %q: %q", fragment, document.body)
				}
			}
		})
	}

	t.Run("full-text search reaches title, headings and body", func(t *testing.T) {
		for query, expected := range map[string]string{
			"giraffes":        "projects/alpha/planning.md",
			"title:planning":  "projects/alpha/planning.md",
			"headings:risks":  "projects/alpha/planning.md",
			"pelicans":        "projects/alpha/readme.txt",
			"walruses":        "projects/alpha/broken-frontmatter.md",
			`"echo narwhal"`:  "projects/alpha/script.sh",
			"body:lemur":      "projects/alpha/table.csv",
			"headings:budget": "projects/alpha/planning.md",
		} {
			if found := fixture.matches(query); len(found) != 1 || found[0] != expected {
				t.Fatalf("searching %q found %v, expected %s", query, found, expected)
			}
		}
	})

	t.Run("a note only takes the tags the dossier knows", func(t *testing.T) {
		tags := tableRows(t, fixture.dossier.Session.Catalog, `SELECT f.path, t.key FROM file_tags ft JOIN files f ON f.id = ft.file_id
			JOIN tags t ON t.id = ft.tag_id`)
		if len(tags) != 1 || tags[0] != "projects/alpha/planning.md | finance" {
			t.Fatalf("the tags of the files are %v", tags)
		}
		if count := fixture.dossier.Count(`SELECT count(*) FROM tags`); count != 1 {
			t.Fatalf("a note must not add a tag to the list by itself, found %d tags", count)
		}
	})

	t.Run("a note that drops a tag loses it in the index", func(t *testing.T) {
		fixture.dossier.Write("projects/alpha/planning.md", "# Annual planning\n\nNo tags any more.\n")
		fixture.fullScan()
		if count := fixture.dossier.Count(`SELECT count(*) FROM file_tags`); count != 0 {
			t.Fatalf("%d tag rows are left for a note without tags", count)
		}
	})
}

func TestTextPreviewIsBounded(t *testing.T) {
	fixture := newScanFixture(t)
	// A two-byte character sits across the limit: the cut must not leave
	// half of it.
	content := strings.Repeat("a", maximumPreviewBytes-1) + strings.Repeat("é", 2000)
	fixture.dossier.Write("projects/alpha/long.log", content)
	fixture.expectComplete(fixture.fullScan())

	row := fixture.indexed("projects/alpha/long.log")
	if row.size != int64(len(content)) || row.md5 != digestOf(content) {
		t.Fatalf("the row must describe the whole file, whatever is previewed: %+v", row)
	}
	document := fixture.documentOf("projects/alpha/long.log")
	if !utf8.ValidString(document.body) {
		t.Fatal("the bounded preview is not valid text")
	}
	if len(document.body) != maximumPreviewBytes-1 {
		t.Fatalf("the preview holds %d bytes, expected the %d before the character that was cut", len(document.body), maximumPreviewBytes-1)
	}
}

func TestLinkRowsRecordTargets(t *testing.T) {
	const source = "# Alpha\n\n" +
		"0 [[budget]]\n" +
		"1 [the plan](plans/plan.md#Scope)\n" +
		"2 [[projects/beta/notes|Beta notes]]\n" +
		"3 [[lonely#Heading]]\n" +
		"4 [[twin]]\n" +
		"5 [[missing note]]\n" +
		"[the web](https://example.com/page) and <mailto:someone@example.com> are not dossier paths\n" +
		"6 [the folder](plans)\n" +
		"7 [up and over](../beta/notes.md)\n" +
		"8 [credentials](.env)\n" +
		"9 [[_]]\n" +
		"10 ![[picture.png]]\n" +
		"11 [too far up](../../../outside.md)\n" +
		"`[[inside code]]` is not a link\n" +
		"```\n[[inside a fence]]\n```\n"
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", source)
	dossier.Write("projects/alpha/budget.md", "# Budget\n")
	dossier.Write("projects/alpha/plans/plan.md", "# Plan\n\n## Scope\n")
	dossier.Write("projects/alpha/picture.png", "\x89PNG")
	dossier.Write("projects/alpha/.env", "TOKEN=secret\n")
	dossier.Write("projects/alpha/_.md", "---\nproject: Alpha\n---\n")
	dossier.Write("projects/beta/notes.md", "# Notes\n")
	dossier.Write("projects/gamma/lonely.md", "# Lonely\n")
	dossier.Write("projects/gamma/twin.md", "# Twin\n")
	dossier.Write("projects/delta/twin.md", "# Twin\n")
	fixture.expectComplete(fixture.fullScan())

	type link struct {
		file, folder, anchor, text, resolution string
	}
	read := func(t *testing.T) []link {
		t.Helper()
		rows, err := dossier.Session.Catalog.Query(`SELECT l.ordinal, COALESCE(target.path, ''), COALESCE(folder.path, ''),
			COALESCE(l.anchor, ''), COALESCE(l.target_text, ''), l.resolution FROM links l
			LEFT JOIN files target ON target.id = l.target_id LEFT JOIN folders folder ON folder.id = l.target_folder_id
			WHERE l.source_id = ? ORDER BY l.ordinal`, fixture.indexed("projects/alpha/index.md").identifier)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var links []link
		for rows.Next() {
			var found link
			var ordinal int
			if err := rows.Scan(&ordinal, &found.file, &found.folder, &found.anchor, &found.text, &found.resolution); err != nil {
				t.Fatal(err)
			}
			if ordinal != len(links) {
				t.Fatalf("the ordinals of the links must be dense: found %d at position %d", ordinal, len(links))
			}
			links = append(links, found)
		}
		return links
	}
	expected := []link{
		{file: "projects/alpha/budget.md", resolution: "resolved"},
		{file: "projects/alpha/plans/plan.md", anchor: "Scope", resolution: "resolved"},
		{file: "projects/beta/notes.md", resolution: "resolved"},
		{file: "projects/gamma/lonely.md", anchor: "Heading", resolution: "resolved"},
		{text: "twin", resolution: "ambiguous"},
		{text: "missing note", resolution: "broken"},
		{folder: "projects/alpha/plans", resolution: "resolved"},
		{file: "projects/beta/notes.md", resolution: "resolved"},
		// A protected target keeps neither its path nor its text.
		{resolution: "broken"},
		{resolution: "broken"},
		{file: "projects/alpha/picture.png", resolution: "resolved"},
		{text: "../../../outside.md", resolution: "broken"},
	}
	expectLinks := func(t *testing.T, expected []link) {
		t.Helper()
		found := read(t)
		if len(found) != len(expected) {
			t.Fatalf("expected %d links, found %d: %+v", len(expected), len(found), found)
		}
		for index := range expected {
			if found[index] != expected[index] {
				t.Fatalf("link %d:\n found    %+v\n expected %+v", index, found[index], expected[index])
			}
		}
	}
	expectLinks(t, expected)
	// The hidden targets have no row to point at either.
	fixture.expectNotIndexed("projects/alpha/.env")
	fixture.expectNotIndexed("projects/alpha/_.md")
	if leaked := dossier.Count(`SELECT count(*) FROM links WHERE target_text LIKE '%env%' OR target_text = '_'`); leaked != 0 {
		t.Fatal("the text of a link to a protected target was stored")
	}

	t.Run("a link resolves once its target is indexed", func(t *testing.T) {
		dossier.Write("projects/alpha/missing note.md", "# Found\n")
		// The source did not change: only the pending link is tried again.
		before := fixture.indexed("projects/alpha/index.md")
		fixture.expectComplete(fixture.fullScan())
		if after := fixture.indexed("projects/alpha/index.md"); after != before {
			t.Fatalf("the source of the link was indexed again:\n before %+v\n after  %+v", before, after)
		}
		expected[5] = link{file: "projects/alpha/missing note.md", resolution: "resolved"}
		expectLinks(t, expected)
	})

	t.Run("an ambiguous link resolves once one candidate is left", func(t *testing.T) {
		fixture.remove("projects/delta/twin.md")
		fixture.expectComplete(fixture.fullScan())
		expected[4] = link{file: "projects/gamma/twin.md", resolution: "resolved"}
		expectLinks(t, expected)
	})

	t.Run("a link whose target leaves the index keeps a repair state", func(t *testing.T) {
		fixture.remove("projects/alpha/budget.md")
		fixture.remove("projects/alpha/plans")
		fixture.expectComplete(fixture.fullScan())
		expected[0] = link{text: "budget", resolution: "broken"}
		expected[1] = link{anchor: "Scope", text: "plans/plan.md", resolution: "broken"}
		expected[6] = link{text: "plans", resolution: "broken"}
		expectLinks(t, expected)

		// The targets come back as new files: the links find them again.
		dossier.Write("projects/alpha/budget.md", "# Budget, again\n")
		dossier.Write("projects/alpha/plans/plan.md", "# Plan, again\n")
		fixture.expectComplete(fixture.fullScan())
		expected[0] = link{file: "projects/alpha/budget.md", resolution: "resolved"}
		expected[1] = link{file: "projects/alpha/plans/plan.md", anchor: "Scope", resolution: "resolved"}
		expected[6] = link{folder: "projects/alpha/plans", resolution: "resolved"}
		expectLinks(t, expected)
	})

	t.Run("a watcher pass repairs the links to a file it removed", func(t *testing.T) {
		fixture.remove("projects/beta/notes.md")
		fixture.changed("projects/beta/notes.md")
		expected[2] = link{text: "projects/beta/notes", resolution: "broken"}
		expected[7] = link{text: "../beta/notes.md", resolution: "broken"}
		expectLinks(t, expected)

		dossier.Write("projects/beta/notes.md", "# Notes, again\n")
		fixture.changed("projects/beta/notes.md")
		expected[2] = link{file: "projects/beta/notes.md", resolution: "resolved"}
		expected[7] = link{file: "projects/beta/notes.md", resolution: "resolved"}
		expectLinks(t, expected)
	})

	t.Run("a note that changes replaces its links", func(t *testing.T) {
		dossier.Write("projects/alpha/index.md", "# Alpha\n\nOnly [[budget]] is left.\n")
		fixture.expectComplete(fixture.fullScan())
		expectLinks(t, []link{{file: "projects/alpha/budget.md", resolution: "resolved"}})
	})

	t.Run("the links of a removed note leave with it", func(t *testing.T) {
		fixture.remove("projects/alpha/index.md")
		fixture.expectComplete(fixture.fullScan())
		if count := dossier.Count(`SELECT count(*) FROM links`); count != 0 {
			t.Fatalf("%d links are left without a source", count)
		}
	})
}

func TestJoinUpStaysInsideTheDossier(t *testing.T) {
	cases := []struct {
		folder, target, expected string
	}{
		{"projects/alpha", "../beta/notes.md", "projects/beta/notes.md"},
		{"projects/alpha", "../../readme.md", "readme.md"},
		{"projects/alpha", "./../alpha/./index.md", "projects/alpha/index.md"},
		{"projects/alpha", `..\beta\notes.md`, "projects/beta/notes.md"},
		{"projects/alpha", "../../../outside.md", ""},
		{"", "../outside.md", ""},
		{"", "..", ""},
	}
	for _, testCase := range cases {
		if found := joinUp(testCase.folder, testCase.target); found != testCase.expected {
			t.Errorf("joinUp(%q, %q) = %q, expected %q", testCase.folder, testCase.target, found, testCase.expected)
		}
	}
}

func TestHiddenFilesNeverGetRows(t *testing.T) {
	fixture := newScanFixture(t, sessiontest.WithSetting(session.SettingIgnorePatterns,
		[]string{".*", "node_modules", "*.tmp", "/reference/private", "projects/*/drafts/**/secret-*.md"}))
	dossier := fixture.dossier
	visible := []string{
		"projects/alpha/index.md",
		"projects/alpha/_index.md",
		"projects/alpha/drafts/open.md",
		"reference/public/readme.md",
		"projects/alpha/private/kept.md",
	}
	hidden := []string{
		// Internal: sidecars, databases and their companions, transactions.
		"projects/alpha/_.md",
		"index.db",
		"index.db-wal",
		"content.db",
		"dossier.db",
		"projects/alpha/.dossier-staging-1234",
		// Protected: credentials and keys, whatever the patterns say.
		"projects/alpha/.env.local",
		"projects/alpha/server.pem",
		"projects/alpha/credentials.json",
		// Ignored by the patterns of the dossier.
		".git/config",
		"projects/alpha/.hidden.md",
		"projects/alpha/node_modules/package/readme.md",
		"projects/alpha/saving.tmp",
		"reference/private/diary.md",
		"projects/alpha/drafts/2026/q1/secret-plan.md",
		// The inbox is intake, not content.
		"inbox/arrival.md",
		"inbox/unknown/waiting.md",
		// Packages are one document for macOS, not a folder to walk.
		"projects/alpha/Slides.key/index.xml",
	}
	for _, path := range append(append([]string{}, visible...), hidden...) {
		dossier.Write(path, "# "+path+"\n\nhiddenmarker\n")
	}
	// Links are never followed, to a file or to a folder.
	outside := t.TempDir()
	if err := os.WriteFile(outside+"/outside.md", []byte("# Outside\n\nhiddenmarker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside+"/outside.md", dossier.Path("projects/alpha/linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dossier.Path("projects/alpha/linked-folder")); err != nil {
		t.Fatal(err)
	}

	expect := func() {
		t.Helper()
		fixture.expectIndexedPaths(visible...)
		if found := fixture.matches("hiddenmarker"); len(found) != len(visible) {
			t.Fatalf("the text of hidden files is searchable: %v", found)
		}
		folders := strings.Join(tableRows(t, dossier.Session.Catalog, `SELECT path FROM folders ORDER BY path`), "\n")
		for _, folder := range []string{".git", "node_modules", "inbox", "reference/private", "Slides.key", "linked-folder"} {
			if strings.Contains(folders, folder) {
				t.Fatalf("the hidden folder %q has a row:\n%s", folder, folders)
			}
		}
	}
	status := fixture.fullScan()
	fixture.expectComplete(status)
	expect()
	fixture.expectCounters(status, counters{scanned: len(visible), added: len(visible)})

	// The watcher pass applies the same predicate.
	fixture.changed(append(append([]string{}, hidden...), "projects/alpha/linked.md", "projects/alpha/linked-folder",
		"projects/alpha/Slides.key", "projects/alpha/node_modules", "reference/private")...)
	expect()
}

func TestUnreadableFileKeepsItsRow(t *testing.T) {
	skipWithoutPermissions(t)
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")
	dossier.Write("projects/alpha/locked.md", "# Locked\n\nAbout meerkats.\n")
	fixture.expectComplete(fixture.fullScan())
	before := fixture.indexed("projects/alpha/locked.md")

	coverage := func() []string {
		return tableRows(t, dossier.Session.Local, `SELECT path_key, state, error_code FROM coverage ORDER BY path_key`)
	}
	// One indexed file and one new file cannot be read.
	dossier.Write("projects/alpha/locked.md", "# Locked\n\nChanged behind the lock.\n")
	dossier.Write("projects/alpha/arriving.md", "# Arriving\n")
	restoreLocked := fixture.restrict("projects/alpha/locked.md", 0, 0o644)
	restoreArriving := fixture.restrict("projects/alpha/arriving.md", 0, 0o644)

	denied := fixture.fullScan()
	fixture.expectCounters(denied, counters{scanned: 3, unchanged: 1, failed: 2})
	if denied.State != StateAttention {
		t.Fatalf("a file that could not be read needs attention, state %q", denied.State)
	}
	for _, path := range []string{"projects/alpha/locked.md", "projects/alpha/arriving.md"} {
		if !hasFailure(denied, path, "UNAVAILABLE") {
			t.Fatalf("%s should be listed with the failures: %+v", path, denied.Failures)
		}
	}
	// The previous row is protected, and marked so its stale content is
	// not presented as current.
	if row := fixture.indexed("projects/alpha/locked.md"); row != before {
		t.Fatalf("the row of the unreadable file changed:\n before %+v\n after  %+v", before, row)
	}
	fixture.expectNotIndexed("projects/alpha/arriving.md")
	expected := []string{
		dossier.Session.Key("projects/alpha/arriving.md") + " | failed | PERMISSION_DENIED",
		dossier.Session.Key("projects/alpha/locked.md") + " | failed | PERMISSION_DENIED",
	}
	if found := coverage(); strings.Join(found, "\n") != strings.Join(expected, "\n") {
		t.Fatalf("the coverage markers are %v, expected %v", found, expected)
	}

	// The watcher pass leaves a file it cannot read alone too.
	fixture.changed("projects/alpha/locked.md", "projects/alpha/arriving.md")
	if row := fixture.indexed("projects/alpha/locked.md"); row != before {
		t.Fatalf("the watcher pass changed the row of an unreadable file: %+v", row)
	}
	fixture.expectNotIndexed("projects/alpha/arriving.md")

	restoreLocked()
	restoreArriving()
	readable := fixture.fullScan()
	fixture.expectComplete(readable)
	fixture.expectCounters(readable, counters{scanned: 3, added: 1, changed: 1, unchanged: 1})
	if found := coverage(); len(found) != 0 {
		t.Fatalf("files that are current again are still marked unavailable: %v", found)
	}
	if found := fixture.matches("meerkats"); len(found) != 0 {
		t.Fatalf("the stale text is still searchable in %v", found)
	}
}

func TestObserveDefersWhatItCannotVerify(t *testing.T) {
	skipWithoutPermissions(t)
	dossier := sessiontest.New(t)
	current := dossier.Session
	const content = "stable bytes\n"
	write := func(name string) (string, os.FileInfo) {
		t.Helper()
		relativePath := "projects/alpha/" + name
		information, err := os.Lstat(dossier.Write(relativePath, content))
		if err != nil {
			t.Fatal(err)
		}
		return relativePath, information
	}

	t.Run("a stable file is read", func(t *testing.T) {
		relativePath, information := write("stable.md")
		observed := observe(current, relativePath, information, nil, true)
		if observed.state != observedReady || observed.md5 != digestOf(content) || !observed.changed || observed.extracted == nil {
			t.Fatalf("a new stable file should be ready with its digest and text: %+v", observed)
		}
		if observed.size != int64(len(content)) || observed.mtime != information.ModTime().UnixNano() || observed.diskID == "" {
			t.Fatalf("the stat fields of the observation are wrong: %+v", observed)
		}
	})

	t.Run("a known file with the same bytes is not parsed again", func(t *testing.T) {
		relativePath, information := write("known.md")
		known := &fileRow{identifier: 7, path: relativePath, size: information.Size(), mtime: information.ModTime().UnixNano(), md5: digestOf(content)}
		observed := observe(current, relativePath, information, known, true)
		if observed.state != observedReady || observed.changed || observed.extracted != nil {
			t.Fatalf("an unchanged digest must not be parsed again: %+v", observed)
		}
	})

	t.Run("the quick scan trusts an unchanged size and time", func(t *testing.T) {
		relativePath, information := write("trusted.md")
		known := &fileRow{identifier: 7, path: relativePath, size: information.Size(), mtime: information.ModTime().UnixNano(), md5: "0123456789abcdef0123456789abcdef"}
		if observed := observe(current, relativePath, information, known, false); observed.state != observedReady || observed.md5 != known.md5 || observed.changed {
			t.Fatalf("the quick scan should keep the indexed digest: %+v", observed)
		}
		if observed := observe(current, relativePath, information, known, true); observed.md5 != digestOf(content) || !observed.changed {
			t.Fatalf("the explicit scan should compute the digest from bytes: %+v", observed)
		}
	})

	t.Run("a file that changes while it is read is deferred", func(t *testing.T) {
		relativePath, information := write("growing.md")
		// The listing saw the file before it grew: the second stat differs.
		dossier.Write(relativePath, content+"and more arriving\n")
		observed := observe(current, relativePath, information, nil, true)
		if observed.state != observedUnstable || observed.code != "CHANGING" || observed.md5 != "" || observed.extracted != nil {
			t.Fatalf("a half-written file must not be processed: %+v", observed)
		}
	})

	t.Run("a file that vanishes is deferred to the presence check", func(t *testing.T) {
		relativePath, information := write("vanishing.md")
		if err := os.Remove(dossier.Path(relativePath)); err != nil {
			t.Fatal(err)
		}
		observed := observe(current, relativePath, information, nil, true)
		if observed.state != observedUnstable || observed.code != "VANISHED" {
			t.Fatalf("a vanished file is not a read failure: %+v", observed)
		}
	})

	t.Run("a file that cannot be opened is a failure with a reason", func(t *testing.T) {
		relativePath, information := write("locked.md")
		if err := os.Chmod(dossier.Path(relativePath), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dossier.Path(relativePath), 0o644) })
		observed := observe(current, relativePath, information, nil, true)
		if observed.state != observedFailed || observed.code != "PERMISSION_DENIED" || observed.message == "" {
			t.Fatalf("a denied file should fail with a reason: %+v", observed)
		}
	})
}
