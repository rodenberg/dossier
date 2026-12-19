package markdown

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"dossier/src/shared/frontmatter"
)

// fakeResolver answers from fixed tables and records what it was asked, so
// a test can tell which targets reached the dossier.
type fakeResolver struct {
	links          map[string]Resolution
	images         map[string]string
	askedLinks     []string
	askedImages    []string
	resolveUnknown bool
}

func (resolver *fakeResolver) Link(target string) Resolution {
	resolver.askedLinks = append(resolver.askedLinks, target)
	if resolution, known := resolver.links[target]; known {
		return resolution
	}
	if resolver.resolveUnknown {
		return Resolution{State: StateResolved, Path: "notes/" + target}
	}
	return Resolution{State: StateBroken}
}

func (resolver *fakeResolver) Image(target string) (string, bool) {
	resolver.askedImages = append(resolver.askedImages, target)
	address, found := resolver.images[target]
	return address, found
}

func resolved(path string) Resolution {
	return Resolution{State: StateResolved, Path: path}
}

// expectContains fails for every fragment the HTML lacks.
func expectContains(t *testing.T, html string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(html, fragment) {
			t.Errorf("the page lacks %q:\n%s", fragment, html)
		}
	}
}

// expectAbsent fails for every fragment the HTML holds, whatever its case.
func expectAbsent(t *testing.T, html string, fragments ...string) {
	t.Helper()
	lowered := strings.ToLower(html)
	for _, fragment := range fragments {
		if strings.Contains(lowered, strings.ToLower(fragment)) {
			t.Errorf("the page holds %q:\n%s", fragment, html)
		}
	}
}

func TestRenderResolvesWikilinksAndBlocksHTML(t *testing.T) {
	t.Run("wikilinks", func(t *testing.T) {
		resolver := &fakeResolver{links: map[string]Resolution{
			"Scope":              resolved("projects/Annual planning/Scope.md"),
			"folder/Sub note.md": resolved("projects/Annual planning/folder/Sub note.md"),
			"reports":            {State: StateResolved, Path: "projects/Annual planning/reports", Folder: true},
			"Budget":             {State: StateAmbiguous, Candidates: []string{"projects/a/Budget.md", "projects/b/Budget.md"}},
			`Q&A "notes"`:        resolved(`projects/Q&A "notes".md`),
		}}
		source := "See [[Scope]], [[Scope#Budget|the budget]], [[Scope#Budget]], [[folder/Sub note.md]], [[reports]], " +
			"[[Budget]], [[Missing]], [[#Summary]] and [[Q&A \"notes\"]].\n"
		rendered := Render([]byte(source), resolver)
		expectContains(t, rendered.HTML,
			`<a class="internal-link" href="#" data-path="projects/Annual planning/Scope.md" data-folder="false" data-anchor="">Scope</a>`,
			`<a class="internal-link" href="#" data-path="projects/Annual planning/Scope.md" data-folder="false" data-anchor="Budget">the budget</a>`,
			`data-anchor="Budget">Scope &gt; Budget</a>`,
			`<a class="internal-link" href="#" data-path="projects/Annual planning/folder/Sub note.md" data-folder="false" data-anchor="">Sub note</a>`,
			`<a class="internal-link" href="#" data-path="projects/Annual planning/reports" data-folder="true" data-anchor="">reports</a>`,
			`<a class="internal-link ambiguous" href="#" data-candidates="[&#34;projects/a/Budget.md&#34;,&#34;projects/b/Budget.md&#34;]" data-anchor="" title="More than one file matches this link">Budget</a>`,
			`<span class="broken-link" title="This link target is unavailable">Missing</span>`,
			`data-path="projects/Q&amp;A &#34;notes&#34;.md"`,
		)
		// A link to a heading of the same note has no file to resolve.
		expectContains(t, rendered.HTML, `<span class="broken-link" title="This link target is unavailable">Summary</span>`)
		expectAbsent(t, rendered.HTML, "[[", "]]", "dossier-wiki")
		expectedAsked := []string{"Scope", "Scope", "Scope", "folder/Sub note.md", "reports", "Budget", "Missing", `Q&A "notes"`}
		if !reflect.DeepEqual(resolver.askedLinks, expectedAsked) {
			t.Errorf("the resolver was asked %q, want %q", resolver.askedLinks, expectedAsked)
		}
	})

	t.Run("a hidden target is a plain unavailable link", func(t *testing.T) {
		// The resolver applies the visibility rules and answers broken.
		resolver := &fakeResolver{}
		rendered := Render([]byte("[[_]] and [[.env]] and [secret](../../outside.md) and [[../outside]]\n"), resolver)
		if count := strings.Count(rendered.HTML, `<span class="broken-link" title="This link target is unavailable">`); count != 4 {
			t.Errorf("%d unavailable links, want 4:\n%s", count, rendered.HTML)
		}
		expectAbsent(t, rendered.HTML, "<a ", "data-path", "href")
		if expected := []string{"_", ".env", "../../outside.md", "../outside"}; !reflect.DeepEqual(resolver.askedLinks, expected) {
			t.Errorf("the resolver was asked %q, want %q", resolver.askedLinks, expected)
		}
	})

	t.Run("standard links", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "[label](Scope.md#Budget) [spaces](sub%20folder/My%20note.md) [angle](<sub folder/My note.md>) " +
			"[web](https://example.com/a?b=1&c=2) [plain](http://example.com) [mail](mailto:ron@example.com) " +
			"[section](#summary) [titled](Scope.md \"A title\")\n"
		rendered := Render([]byte(source), resolver)
		expectContains(t, rendered.HTML,
			`<a class="internal-link" href="#" data-path="notes/Scope.md" data-folder="false" data-anchor="Budget">label</a>`,
			`data-path="notes/sub folder/My note.md" data-folder="false" data-anchor="">spaces</a>`,
			`data-path="notes/sub folder/My note.md" data-folder="false" data-anchor="">angle</a>`,
			`<a class="external-link" href="https://example.com/a?b=1&amp;c=2" rel="noreferrer noopener">web</a>`,
			`<a class="external-link" href="http://example.com" rel="noreferrer noopener">plain</a>`,
			`<a class="external-link" href="mailto:ron@example.com" rel="noreferrer noopener">mail</a>`,
			`<a class="anchor-link" href="#summary">section</a>`,
			`data-anchor="">titled</a>`,
		)
		if expected := []string{"Scope.md", "sub folder/My note.md", "sub folder/My note.md", "Scope.md"}; !reflect.DeepEqual(resolver.askedLinks, expected) {
			t.Errorf("the resolver was asked %q, want %q", resolver.askedLinks, expected)
		}
	})

	t.Run("links that could run or leave are not links", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "[js](javascript:alert(1)) [JS](JaVaScRiPt:alert(1)) [data](data:text/html,<script>alert(1)</script>) " +
			"[file](file:///etc/passwd) [vb](vbscript:msgbox) [proto](//example.com/x) [app](obsidian://open?vault=x) " +
			"<javascript:alert(2)> <file:///etc/hosts>\n"
		rendered := Render([]byte(source), resolver)
		expectAbsent(t, rendered.HTML, `href="javascript`, `href="data`, `href="file`, `href="vbscript`, `href="//`, `href="obsidian`, "<script")
		if count := strings.Count(rendered.HTML, `<span class="broken-link" title="This kind of link is not opened">`); count != 7 {
			t.Errorf("%d refused links, want 7:\n%s", count, rendered.HTML)
		}
		if strings.Contains(rendered.HTML, "<a ") {
			t.Errorf("a refused address became a link:\n%s", rendered.HTML)
		}
		if len(resolver.askedLinks) != 0 {
			t.Errorf("an address with a scheme was resolved as a dossier path: %q", resolver.askedLinks)
		}
	})

	t.Run("automatic links", func(t *testing.T) {
		rendered := Render([]byte("<https://example.com/a?b=1&c=2> www.example.com ron@example.com\n"), &fakeResolver{})
		expectContains(t, rendered.HTML,
			`<a class="external-link" href="https://example.com/a?b=1&amp;c=2" rel="noreferrer noopener">https://example.com/a?b=1&amp;c=2</a>`,
			`<a class="external-link" href="http://www.example.com" rel="noreferrer noopener">www.example.com</a>`,
			`<a class="external-link" href="mailto:ron@example.com" rel="noreferrer noopener">ron@example.com</a>`,
		)
	})

	t.Run("raw HTML is shown as text", func(t *testing.T) {
		source := "<script>alert(1)</script>\n\n" +
			"Inline <img src=x onerror=alert(1)> and <b>bold</b> and <!-- comment --> and <a href=\"javascript:alert(1)\">x</a>.\n\n" +
			"<iframe src=\"https://example.com\"></iframe>\n\n" +
			"<style>body { display: none }</style>\n\n" +
			"<div onclick=\"alert(1)\">\n\n**inside**\n\n</div>\n\n" +
			"<details><summary>More</summary>hidden</details>\n\n" +
			"<svg onload=alert(1)></svg>\n"
		rendered := Render([]byte(source), &fakeResolver{})
		expectAbsent(t, rendered.HTML, "<script", "</script", "<img", "<iframe", "<style", "<b>", "<div", "<svg", "<details", "<a href", "<!--")
		expectContains(t, rendered.HTML,
			`<pre class="blocked-html" title="HTML is shown as text"><code>&lt;script&gt;alert(1)&lt;/script&gt;`,
			`Inline &lt;img src=x onerror=alert(1)&gt; and &lt;b&gt;bold&lt;/b&gt; and &lt;!-- comment --&gt;`,
			`&lt;iframe src=&#34;https://example.com&#34;&gt;&lt;/iframe&gt;`,
			`&lt;style&gt;`,
			`&lt;div onclick=&#34;alert(1)&#34;&gt;`,
			`<strong>inside</strong>`,
		)
	})

	t.Run("a label cannot smuggle markup", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		rendered := Render([]byte("[[Scope|<b>bold</b> & *stars* _under_ `tick`]] and [<img src=x onerror=alert(1)>](Scope.md)\n"), resolver)
		expectAbsent(t, rendered.HTML, "<b>", "<img", "<em>", "<code>")
		expectContains(t, rendered.HTML, "&lt;b&gt;bold&lt;/b&gt; &amp; *stars* _under_ `tick`</a>", `&lt;img src=x onerror=alert(1)&gt;</a>`)
	})

	t.Run("code keeps its brackets", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "`[[Scope]]` and\n\n```\n[[Scope]]\n[label](Scope.md)\n```\n\n~~~\n![[photo.png]]\n~~~\n"
		rendered := Render([]byte(source), resolver)
		expectContains(t, rendered.HTML, "<code>[[Scope]]</code>", "<pre><code>[[Scope]]\n[label](Scope.md)\n</code></pre>", "![[photo.png]]")
		if len(resolver.askedLinks)+len(resolver.askedImages) != 0 {
			t.Errorf("links inside code were resolved: %q %q", resolver.askedLinks, resolver.askedImages)
		}
	})

	t.Run("frontmatter is not part of the page", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "---\ntitle: From frontmatter\norg: \"[[ppfa]]\"\nsecret: hunter2\n---\nBody with [[Scope]].\n"
		rendered := Render([]byte(source), resolver)
		expectAbsent(t, rendered.HTML, "frontmatter", "ppfa", "hunter2", "<hr")
		if expected := []string{"Scope"}; !reflect.DeepEqual(resolver.askedLinks, expected) {
			t.Errorf("the resolver was asked %q, want %q", resolver.askedLinks, expected)
		}
		if rendered.Title != "" {
			t.Errorf("Title = %q: the frontmatter is not the heading", rendered.Title)
		}
	})

	t.Run("a rule right after the frontmatter does not hide links", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "---\nstatus: active\n---\n---\n[[First]]\n\n---\n\n[[Second]]\n"
		rendered := Render([]byte(source), resolver)
		if expected := []string{"First", "Second"}; !reflect.DeepEqual(resolver.askedLinks, expected) {
			t.Errorf("the resolver was asked %q, want %q:\n%s", resolver.askedLinks, expected, rendered.HTML)
		}
		expectAbsent(t, rendered.HTML, "[[")
	})

	t.Run("tables, tasks and footnotes render", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true}
		source := "| Name | Link |\n|---|---|\n| one | [[Scope|scope]] |\n| two | [[Scope\\|escaped]] |\n\n" +
			"- [x] done\n- [ ] todo\n\n~~gone~~ text[^1]\n\n[^1]: The note.\n"
		rendered := Render([]byte(source), resolver)
		expectContains(t, rendered.HTML,
			"<table>", "<th>Name</th>",
			`<td><a class="internal-link" href="#" data-path="notes/Scope" data-folder="false" data-anchor="">scope</a></td>`,
			`<td><a class="internal-link" href="#" data-path="notes/Scope" data-folder="false" data-anchor="">escaped</a></td>`,
			`<li><input type="checkbox" checked disabled aria-label="Done"> done</li>`,
			`<li><input type="checkbox" disabled aria-label="Not done"> todo</li>`,
			"<del>gone</del>", "The note.",
		)
		// Checkboxes reflect the file and cannot be toggled.
		if strings.Count(rendered.HTML, "<input") != strings.Count(rendered.HTML, " disabled ") {
			t.Errorf("a checkbox can be toggled:\n%s", rendered.HTML)
		}
		if expected := []string{"Scope", "Scope"}; !reflect.DeepEqual(resolver.askedLinks, expected) {
			t.Errorf("the resolver was asked %q, want %q", resolver.askedLinks, expected)
		}
	})

	t.Run("without a resolver every dossier link is unavailable", func(t *testing.T) {
		rendered := Render([]byte("# Title\n\n[[Scope]] [label](Scope.md) ![[photo.png]] ![alt](photo.png) [web](https://example.com)\n"), nil)
		expectAbsent(t, rendered.HTML, "internal-link", "<img", "data-path")
		expectContains(t, rendered.HTML, `<a class="external-link" href="https://example.com"`)
		if rendered.Title != "Title" {
			t.Errorf("Title = %q", rendered.Title)
		}
	})

	t.Run("an empty note renders nothing", func(t *testing.T) {
		for _, source := range []string{"", "\n\n", "---\nstatus: active\n---\n"} {
			rendered := Render([]byte(source), &fakeResolver{})
			if strings.TrimSpace(rendered.HTML) != "" || rendered.Title != "" || len(rendered.Headings) != 0 {
				t.Errorf("Render(%q) = %+v", source, rendered)
			}
		}
	})
}

func TestRenderBlocksRemoteImages(t *testing.T) {
	t.Run("remote and embedded addresses are never loaded", func(t *testing.T) {
		resolver := &fakeResolver{resolveUnknown: true, images: map[string]string{}}
		source := "![remote](https://example.com/pixel.png) ![plain](http://example.com/pixel.png) " +
			"![relative](//example.com/pixel.png) ![data](data:image/png;base64,AAAA) ![file](file:///etc/passwd) " +
			"![upper](HTTPS://EXAMPLE.COM/PIXEL.PNG) ![titled](https://example.com/pixel.png \"title\")\n\n" +
			"![reference][pixel]\n\n[pixel]: https://example.com/reference.png\n\n" +
			"[![inside a link](https://example.com/pixel.png)](https://example.com)\n"
		rendered := Render([]byte(source), resolver)
		expectAbsent(t, rendered.HTML, "<img", "src=", "pixel.png", "reference.png", "base64", "/etc/passwd")
		if count := strings.Count(rendered.HTML, `<span class="blocked-image" title="Remote images are not loaded">Remote image not loaded: `); count != 9 {
			t.Errorf("%d blocked images, want 9:\n%s", count, rendered.HTML)
		}
		expectContains(t, rendered.HTML, "Remote image not loaded: remote</span>", "Remote image not loaded: reference</span>")
		if len(resolver.askedImages) != 0 || len(resolver.askedLinks) != 0 {
			t.Errorf("a remote image was resolved as a dossier path: %q %q", resolver.askedImages, resolver.askedLinks)
		}
	})

	t.Run("raw image tags are text", func(t *testing.T) {
		rendered := Render([]byte("<img src=\"https://example.com/pixel.png\">\n\ntext <img src=\"https://example.com/pixel.png\"> text\n"), &fakeResolver{})
		expectAbsent(t, rendered.HTML, "<img")
		expectContains(t, rendered.HTML, "&lt;img src=&#34;https://example.com/pixel.png&#34;&gt;")
	})

	t.Run("local images are served through the resolver", func(t *testing.T) {
		resolver := &fakeResolver{
			images: map[string]string{
				"images/photo.png": "/dossier-file/images/photo.png?revision=1&size=2",
				"photo.png":        "/dossier-file/photo.png",
				"my photo.png":     "/dossier-file/my%20photo.png",
			},
			links: map[string]Resolution{"Scope": resolved("projects/a/Scope.md")},
		}
		source := "![A chart](images/photo.png) ![[photo.png]] ![[photo.png|Team photo]] ![spaces](my%20photo.png) " +
			"![\"quoted\" & <b>bold</b>](photo.png) ![[Scope]] ![hidden](secret.png) ![[secret.png]]\n"
		rendered := Render([]byte(source), resolver)
		expectContains(t, rendered.HTML,
			`<img src="/dossier-file/images/photo.png?revision=1&amp;size=2" alt="A chart" loading="lazy">`,
			`<img src="/dossier-file/photo.png" alt="photo.png" loading="lazy">`,
			`<img src="/dossier-file/photo.png" alt="Team photo" loading="lazy">`,
			`<img src="/dossier-file/my%20photo.png" alt="spaces" loading="lazy">`,
			// An embedded note is a link to it, not an image.
			`<a class="internal-link" href="#" data-path="projects/a/Scope.md" data-folder="false" data-anchor="">Scope</a>`,
		)
		// The alternative text cannot close the attribute or add a tag.
		expectContains(t, rendered.HTML, `alt="&#34;quoted&#34; &amp; bold"`)
		expectAbsent(t, rendered.HTML, "<b>")
		// An image the dossier hides is an unavailable link, not a request.
		if count := strings.Count(rendered.HTML, `<span class="broken-link" title="This link target is unavailable">`); count != 2 {
			t.Errorf("%d unavailable embeds, want 2:\n%s", count, rendered.HTML)
		}
		expectAbsent(t, rendered.HTML, `src="secret`, `src="/dossier-file/secret`)
		if count := strings.Count(rendered.HTML, "<img "); count != 5 {
			t.Errorf("%d images, want 5:\n%s", count, rendered.HTML)
		}
		expectedImages := []string{"images/photo.png", "photo.png", "photo.png", "my photo.png", "photo.png", "Scope", "secret.png", "secret.png"}
		if !reflect.DeepEqual(resolver.askedImages, expectedImages) {
			t.Errorf("the resolver was asked for the images %q, want %q", resolver.askedImages, expectedImages)
		}
	})
}

func TestRenderUsesFirstHeadingOnce(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		title    string
		headings []Heading
		contains []string
		absent   []string
	}{
		{
			name:     "the first level-one heading is the title and leaves the body",
			source:   "# Annual planning\n\nIntro.\n\n## Budget\n\nText.\n\n# Annual planning\n\n### Detail\n",
			title:    "Annual planning",
			headings: []Heading{{2, "Budget", "budget"}, {1, "Annual planning", "annual-planning-1"}, {3, "Detail", "detail"}},
			contains: []string{"<p>Intro.</p>", `<h2 id="budget">Budget</h2>`, `<h1 id="annual-planning-1">Annual planning</h1>`, `<h3 id="detail">Detail</h3>`},
			absent:   []string{`<h1 id="annual-planning">`},
		},
		{
			name:     "a note without a level-one heading has no title",
			source:   "Intro.\n\n## Budget\n\n### Detail\n",
			title:    "",
			headings: []Heading{{2, "Budget", "budget"}, {3, "Detail", "detail"}},
			contains: []string{`<h2 id="budget">Budget</h2>`},
			absent:   []string{"<h1"},
		},
		{
			name:     "the title may come after other text",
			source:   "Intro.\n\n## Before\n\n# Late title\n\nAfter.\n",
			title:    "Late title",
			headings: []Heading{{2, "Before", "before"}},
			contains: []string{"<p>Intro.</p>", "<p>After.</p>"},
			absent:   []string{"<h1", "Late title"},
		},
		{
			name:     "inline formatting is dropped from the title",
			source:   "# *Annual* **planning** `2027` [[Scope|scope]] [site](https://example.com)\n",
			title:    "Annual planning 2027 scope site",
			headings: nil,
			absent:   []string{"<h1", "Annual"},
		},
		{
			name:     "an underlined heading is a title too",
			source:   "Annual planning\n===============\n\nText.\n",
			title:    "Annual planning",
			headings: nil,
			contains: []string{"<p>Text.</p>"},
			absent:   []string{"<h1"},
		},
		{
			name:     "a quoted heading is not the title",
			source:   "> # Quoted\n\n# Real title\n",
			title:    "Real title",
			headings: []Heading{{1, "Quoted", "quoted"}},
			contains: []string{`<h1 id="quoted">Quoted</h1>`},
			absent:   []string{"Real title"},
		},
		{
			name:     "a heading inside code is not the title",
			source:   "```\n# Not a heading\n```\n\n## Section\n",
			title:    "",
			headings: []Heading{{2, "Section", "section"}},
			contains: []string{"# Not a heading"},
		},
		{
			name:     "the frontmatter title is not the heading",
			source:   "---\ntitle: From frontmatter\n---\n# From the note\n\nText.\n",
			title:    "From the note",
			headings: nil,
			absent:   []string{"From frontmatter", "From the note"},
		},
		{
			name:     "repeated headings get distinct anchors",
			source:   "# Title\n\n## Notes\n\n## Notes\n\n## Notes\n",
			title:    "Title",
			headings: []Heading{{2, "Notes", "notes"}, {2, "Notes", "notes-1"}, {2, "Notes", "notes-2"}},
			contains: []string{`<h2 id="notes">`, `<h2 id="notes-1">`, `<h2 id="notes-2">`},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rendered := Render([]byte(testCase.source), &fakeResolver{resolveUnknown: true})
			if rendered.Title != testCase.title {
				t.Errorf("Title = %q, want %q", rendered.Title, testCase.title)
			}
			if !reflect.DeepEqual(rendered.Headings, testCase.headings) {
				t.Errorf("Headings = %+v, want %+v", rendered.Headings, testCase.headings)
			}
			expectContains(t, rendered.HTML, testCase.contains...)
			expectAbsent(t, rendered.HTML, testCase.absent...)
			// Every heading listed is an anchor of the page.
			for _, heading := range rendered.Headings {
				if !strings.Contains(rendered.HTML, `id="`+heading.Identifier+`"`) {
					t.Errorf("the heading %q has no anchor %q in the page", heading.Text, heading.Identifier)
				}
			}
		})
	}
}

// link describes an expected link by the text of the source it covers.
type expectedLink struct {
	kind    LinkKind
	whole   string
	written string
	target  string
	anchor  string
	label   string
}

func checkLinks(t *testing.T, source string, expected []expectedLink) {
	t.Helper()
	links := ScanLinks([]byte(source))
	if len(links) != len(expected) {
		t.Fatalf("found %d links, want %d: %+v", len(links), len(expected), links)
	}
	for index, link := range links {
		want := expected[index]
		if link.Kind != want.kind || link.Target != want.target || link.Anchor != want.anchor || link.Label != want.label {
			t.Errorf("link %d = %s target %q anchor %q label %q, want %s target %q anchor %q label %q",
				index, link.Kind, link.Target, link.Anchor, link.Label, want.kind, want.target, want.anchor, want.label)
		}
		if whole := source[link.Start:link.End]; whole != want.whole {
			t.Errorf("link %d covers %q, want %q", index, whole, want.whole)
		}
		if written := source[link.TargetStart:link.TargetEnd]; written != want.written {
			t.Errorf("link %d has its target written as %q, want %q", index, written, want.written)
		}
	}
}

func TestScanLinksFindsEveryKind(t *testing.T) {
	source := "Start [[Scope]] then [[Scope#Budget]] then [[folder/Sub note|the label]] then [[ Spaced # Head | Label ]].\n" +
		"Embeds ![[photo.png]] and ![[Scope#Budget|shown]].\n" +
		"Inline [label](Scope.md) and [anchored](Scope.md#Budget) and [encoded](sub%20folder/My%20note.md#A%20b).\n" +
		"Titled [t](Scope.md \"A title\") and angled [a](<sub folder/My note.md>) and nested [n](a_(b).md).\n" +
		"Images ![alt](images/photo.png) and ![](empty-alt.png).\n" +
		"External [web](https://example.com/page#part) and [mail](mailto:ron@example.com).\n" +
		"Same note [[#Summary]] and [top](#summary).\n"
	checkLinks(t, source, []expectedLink{
		{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""},
		{LinkWiki, "[[Scope#Budget]]", "Scope", "Scope", "Budget", ""},
		{LinkWiki, "[[folder/Sub note|the label]]", "folder/Sub note", "folder/Sub note", "", "the label"},
		{LinkWiki, "[[ Spaced # Head | Label ]]", "Spaced", "Spaced", "Head", "Label"},
		{LinkEmbed, "![[photo.png]]", "photo.png", "photo.png", "", ""},
		{LinkEmbed, "![[Scope#Budget|shown]]", "Scope", "Scope", "Budget", "shown"},
		{LinkInline, "[label](Scope.md)", "Scope.md", "Scope.md", "", "label"},
		{LinkInline, "[anchored](Scope.md#Budget)", "Scope.md", "Scope.md", "Budget", "anchored"},
		{LinkInline, "[encoded](sub%20folder/My%20note.md#A%20b)", "sub%20folder/My%20note.md", "sub folder/My note.md", "A b", "encoded"},
		{LinkInline, "[t](Scope.md \"A title\")", "Scope.md", "Scope.md", "", "t"},
		{LinkInline, "[a](<sub folder/My note.md>)", "sub folder/My note.md", "sub folder/My note.md", "", "a"},
		{LinkInline, "[n](a_(b).md)", "a_(b).md", "a_(b).md", "", "n"},
		{LinkImage, "![alt](images/photo.png)", "images/photo.png", "images/photo.png", "", "alt"},
		{LinkImage, "![](empty-alt.png)", "empty-alt.png", "empty-alt.png", "", ""},
		{LinkInline, "[web](https://example.com/page#part)", "https://example.com/page#part", "https://example.com/page#part", "", "web"},
		{LinkInline, "[mail](mailto:ron@example.com)", "mailto:ron@example.com", "mailto:ron@example.com", "", "mail"},
		{LinkWiki, "[[#Summary]]", "", "", "Summary", ""},
		{LinkInline, "[top](#summary)", "", "", "summary", "top"},
	})

	external := map[string]bool{
		"https://example.com": true, "HTTP://EXAMPLE.COM": true, "mailto:ron@example.com": true, "obsidian://open": true,
		"x-custom+scheme.v1:thing": true,
		"Scope.md":                 false, "folder/Scope.md": false, "../Scope.md": false, "#summary": false, "": false,
		`C:\notes\Scope.md`: false, "9to5:notes.md": false, ":leading.md": false,
	}
	for target, expected := range external {
		if actual := (Link{Target: target}).External(); actual != expected {
			t.Errorf("External(%q) = %v, want %v", target, actual, expected)
		}
	}
}

func TestScanLinksSkipsCodeAndFrontmatter(t *testing.T) {
	t.Run("frontmatter", func(t *testing.T) {
		source := "---\norg: \"[[ppfa]]\"\nrelated: \"[other](Other.md)\"\n---\nBody [[Scope]].\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""}})
	})

	t.Run("frontmatter closed by three dots", func(t *testing.T) {
		source := "---\norg: \"[[ppfa]]\"\n...\nBody [[Scope]].\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""}})
	})

	t.Run("frontmatter with carriage returns", func(t *testing.T) {
		source := "---\r\norg: \"[[ppfa]]\"\r\n---\r\nBody [[Scope]] and [label](Other.md).\r\nNext ![[photo.png]]\r\n"
		checkLinks(t, source, []expectedLink{
			{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""},
			{LinkInline, "[label](Other.md)", "Other.md", "Other.md", "", "label"},
			{LinkEmbed, "![[photo.png]]", "photo.png", "photo.png", "", ""},
		})
	})

	t.Run("frontmatter after a byte order mark", func(t *testing.T) {
		source := "\xEF\xBB\xBF---\norg: \"[[ppfa]]\"\n---\nBody [[Scope]].\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""}})
	})

	t.Run("frontmatter with spaces after its delimiters", func(t *testing.T) {
		source := "--- \norg: \"[[ppfa]]\"\n---  \nBody [[Scope]].\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""}})
	})

	t.Run("an unclosed block is not frontmatter", func(t *testing.T) {
		source := "---\n[[Scope]] under a rule.\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Scope]]", "Scope", "Scope", "", ""}})
	})

	t.Run("only the first block is frontmatter", func(t *testing.T) {
		source := "---\na: 1\n---\n[[One]]\n\n---\n[[Two]]\n---\n[[Three]]\n"
		checkLinks(t, source, []expectedLink{
			{LinkWiki, "[[One]]", "One", "One", "", ""},
			{LinkWiki, "[[Two]]", "Two", "Two", "", ""},
			{LinkWiki, "[[Three]]", "Three", "Three", "", ""},
		})
	})

	t.Run("fenced code", func(t *testing.T) {
		source := "Before [[One]].\n\n```markdown\n[[InBackticks]] [x](InBackticks.md)\n```\n\nBetween [[Two]].\n\n" +
			"~~~\n![[InTildes.png]]\n```\nstill code [[StillTildes]]\n~~~\n\n" +
			"  ```\n  [[Indented]]\n  ```\n\nAfter [[Three]].\n"
		checkLinks(t, source, []expectedLink{
			{LinkWiki, "[[One]]", "One", "One", "", ""},
			{LinkWiki, "[[Two]]", "Two", "Two", "", ""},
			{LinkWiki, "[[Three]]", "Three", "Three", "", ""},
		})
	})

	t.Run("an unclosed fence runs to the end", func(t *testing.T) {
		source := "[[Before]]\n\n```\n[[Inside]]\n\n[[AlsoInside]]\n"
		checkLinks(t, source, []expectedLink{{LinkWiki, "[[Before]]", "Before", "Before", "", ""}})
	})

	t.Run("inline code", func(t *testing.T) {
		source := "Use `[[Scope]]` or ``[x](`y`.md)`` but link [[Real]] and `open [[Unclosed]] code\n"
		checkLinks(t, source, []expectedLink{
			{LinkWiki, "[[Real]]", "Real", "Real", "", ""},
			{LinkWiki, "[[Unclosed]]", "Unclosed", "Unclosed", "", ""},
		})
	})

	t.Run("escapes and things that only look like links", func(t *testing.T) {
		source := `\[[Escaped]] and \[x](Escaped.md) and [[]] and [[a[b]]] and [no target] and [spaced] (Apart.md) and [open](Unclosed.md` + "\n" +
			"[[Unclosed and [x](<Unclosed.md) and a lone [ and ]] and ![not an image].\n"
		checkLinks(t, source, nil)
	})

	t.Run("no links", func(t *testing.T) {
		for _, source := range []string{"", "Plain text.\n", "---\na: 1\n---\n", "# Heading\n\n- item\n"} {
			if links := ScanLinks([]byte(source)); len(links) != 0 {
				t.Errorf("ScanLinks(%q) = %+v", source, links)
			}
		}
	})
}

func TestScanLinksReadsEscapedPipeInTables(t *testing.T) {
	// Inside a table Obsidian writes the label separator as "\|".
	source := "| Note | Link |\n|---|---|\n| one | [[Scope\\|the scope]] |\n| two | [[Scope#Budget\\|budget]] |\n"
	checkLinks(t, source, []expectedLink{
		{LinkWiki, `[[Scope\|the scope]]`, "Scope", "Scope", "", "the scope"},
		{LinkWiki, `[[Scope#Budget\|budget]]`, "Scope", "Scope", "Budget", "budget"},
	})
	rewritten, count := RewriteLinks([]byte(source), func(link Link) (string, bool) { return "Renamed", true })
	expected := "| Note | Link |\n|---|---|\n| one | [[Renamed\\|the scope]] |\n| two | [[Renamed#Budget\\|budget]] |\n"
	if string(rewritten) != expected || count != 2 {
		t.Errorf("rewritten %d links to\n%s\nwant\n%s", count, rewritten, expected)
	}
}

func TestRewriteLinksPreservesAnchorsAndLabels(t *testing.T) {
	const source = "---\norg: \"[[Scope]]\"\n---\n" +
		"# Notes\n\n" +
		"Wiki [[Scope]], anchored [[Scope#Budget]], labelled [[Scope|the scope]], both [[Scope#Budget|the budget]], spaced [[ Scope | padded ]].\n" +
		"Embed ![[Scope]] and ![[photo.png|Team]].\n" +
		"Inline [label](Scope.md), anchored [a](Scope.md#Budget), titled [t](Scope.md \"Keep me\"), angled [g](<Scope.md>), encoded [e](old%20folder/Scope.md).\n" +
		"Image ![alt text](photo.png \"Caption\").\n" +
		"External [web](https://example.com/Scope.md#Budget) and [mail](mailto:scope@example.com).\n" +
		"Other [[Untouched#Part|label]] and [other](Untouched.md#Part).\n" +
		"Code `[[Scope]]` and\n\n```\n[[Scope]] [label](Scope.md)\n```\n\nTail [[Scope]]"
	moves := map[string]string{
		"Scope":               "plans/New scope",
		"Scope.md":            "plans/New scope.md",
		"old folder/Scope.md": "plans/New scope.md",
		"photo.png":           "images/Team photo (2026).png",
	}
	var asked []Link
	rewritten, count := RewriteLinks([]byte(source), func(link Link) (string, bool) {
		asked = append(asked, link)
		replacement, moved := moves[link.Target]
		return replacement, moved
	})
	const expected = "---\norg: \"[[Scope]]\"\n---\n" +
		"# Notes\n\n" +
		"Wiki [[plans/New scope]], anchored [[plans/New scope#Budget]], labelled [[plans/New scope|the scope]], both [[plans/New scope#Budget|the budget]], spaced [[ plans/New scope | padded ]].\n" +
		"Embed ![[plans/New scope]] and ![[images/Team photo (2026).png|Team]].\n" +
		"Inline [label](plans/New%20scope.md), anchored [a](plans/New%20scope.md#Budget), titled [t](plans/New%20scope.md \"Keep me\"), angled [g](<plans/New%20scope.md>), encoded [e](plans/New%20scope.md).\n" +
		"Image ![alt text](images/Team%20photo%20%282026%29.png \"Caption\").\n" +
		"External [web](https://example.com/Scope.md#Budget) and [mail](mailto:scope@example.com).\n" +
		"Other [[Untouched#Part|label]] and [other](Untouched.md#Part).\n" +
		"Code `[[Scope]]` and\n\n```\n[[Scope]] [label](Scope.md)\n```\n\nTail [[plans/New scope]]"
	if string(rewritten) != expected {
		t.Errorf("rewritten\n%s\nwant\n%s", rewritten, expected)
	}
	if count != 14 {
		t.Errorf("%d links were rewritten, want 14", count)
	}
	// External addresses are never offered for rewriting.
	for _, link := range asked {
		if link.External() {
			t.Errorf("the external link %q was offered for rewriting", link.Target)
		}
	}
	if len(asked) != 16 {
		t.Errorf("%d links were offered for rewriting, want 16", len(asked))
	}

	// The rewritten links read back as the new targets, same anchors and labels.
	before, after := ScanLinks([]byte(source)), ScanLinks(rewritten)
	if len(before) != len(after) {
		t.Fatalf("the rewrite changed the number of links from %d to %d", len(before), len(after))
	}
	for index := range before {
		wanted := before[index].Target
		if replacement, moved := moves[wanted]; moved && !before[index].External() {
			wanted = replacement
		}
		if after[index].Target != wanted || after[index].Anchor != before[index].Anchor ||
			after[index].Label != before[index].Label || after[index].Kind != before[index].Kind {
			t.Errorf("link %d reads back as %+v, was %+v, wanted the target %q", index, after[index], before[index], wanted)
		}
	}
}

func TestRewriteLinksLeavesUnchangedSourceAlone(t *testing.T) {
	sources := []string{
		"",
		"No links here.\n",
		"Links [[Scope#Budget|label]] and [x](Scope.md \"t\") and ![[photo.png]].\r\nSecond line\r\n",
		"---\norg: \"[[ppfa]]\"\n---\n[[Scope]]",
	}
	for _, source := range sources {
		rewritten, count := RewriteLinks([]byte(source), func(Link) (string, bool) { return "elsewhere", false })
		if string(rewritten) != source || count != 0 {
			t.Errorf("an unchanged rewrite of %q gave %q with %d links", source, rewritten, count)
		}
	}

	// The source given is not modified in place.
	original := []byte("See [[Scope]] and [x](Scope.md).\n")
	kept := string(original)
	rewritten, count := RewriteLinks(original, func(Link) (string, bool) { return "A much longer target name", true })
	if string(original) != kept {
		t.Errorf("the source was modified in place: %q", original)
	}
	if count != 2 || string(rewritten) != "See [[A much longer target name]] and [x](A%20much%20longer%20target%20name).\n" {
		t.Errorf("rewritten %d links to %q", count, rewritten)
	}

	// Carriage returns survive around rewritten links.
	crlf, _ := RewriteLinks([]byte("One [[Scope]]\r\nTwo [x](Scope.md)\r\n"), func(Link) (string, bool) { return "New", true })
	if string(crlf) != "One [[New]]\r\nTwo [x](New)\r\n" {
		t.Errorf("rewritten CRLF source = %q", crlf)
	}
}

func TestEscapeTargetRoundTrips(t *testing.T) {
	cases := map[string]string{
		"Scope.md":                      "Scope.md",
		"sub folder/My note.md":         "sub%20folder/My%20note.md",
		"plans/Budget (2026).md":        "plans/Budget%20%282026%29.md",
		"a#b/c?d.md":                    "a%23b/c%3Fd.md",
		"100%/done.md":                  "100%25/done.md",
		"caf\u00e9/r\u00e9sum\u00e9.md": "caf%C3%A9/r%C3%A9sum%C3%A9.md",
		"":                              "",
	}
	for target, expected := range cases {
		escaped := EscapeTarget(target)
		if escaped != expected {
			t.Errorf("EscapeTarget(%q) = %q, want %q", target, escaped, expected)
		}
		// What is written reads back as the same path.
		links := ScanLinks([]byte("[x](" + escaped + ")"))
		if target != "" && (len(links) != 1 || links[0].Target != target || links[0].Anchor != "") {
			t.Errorf("the escaped target %q reads back as %+v, want %q", escaped, links, target)
		}
	}
}

func TestExtractReadsTitleHeadingsBodyAndTags(t *testing.T) {
	const source = "---\n" +
		"tags: [Finance, reporting]\n" +
		"tag: budget\n" +
		"secret: hunter2\n" +
		"---\n" +
		"# Annual *planning*\n\n" +
		"Intro with [[Scope|the scope]] and [a link](x.md) and `inline code`.\nSecond line.\n\n" +
		"## Budget\n\n" +
		"- item one\n- [x] item two\n\n" +
		"| Quarter | Total |\n|---|---|\n| Q1 | 100 |\n\n" +
		"```go\nfunc main() {}\n```\n\n" +
		"### Deep **heading**\n\n" +
		"> quoted ![[chart.png]] https://example.com/page\n\n" +
		"See [[Other note#Part]] and ![alt words](images/photo.png).\n"
	extracted := Extract([]byte(source))

	if extracted.Title != "Annual planning" {
		t.Errorf("Title = %q, want %q", extracted.Title, "Annual planning")
	}
	if expected := []string{"Budget", "Deep heading"}; !reflect.DeepEqual(extracted.Headings, expected) {
		t.Errorf("Headings = %q, want %q", extracted.Headings, expected)
	}
	if expected := []string{"Finance", "reporting", "budget"}; !reflect.DeepEqual(extracted.Tags, expected) {
		t.Errorf("Tags = %q, want %q", extracted.Tags, expected)
	}
	if extracted.FrontmatterError != nil {
		t.Errorf("FrontmatterError = %v", extracted.FrontmatterError)
	}

	const expectedBody = "Intro with the scope and a link and inline code. Second line.\n" +
		"item one\n" +
		"item two\n" +
		"Quarter\nTotal\nQ1\n100\n" +
		"func main() {}\n" +
		"quoted chart.png https://example.com/page\n" +
		"See Other note > Part and alt words."
	if extracted.Body != expectedBody {
		t.Errorf("Body =\n%s\nwant\n%s", extracted.Body, expectedBody)
	}
	// The body is text for the index: no syntax, no metadata, no headings.
	for _, leaked := range []string{"[[", "]]", "](", "dossier-wiki", "hunter2", "Finance", "Annual", "Budget", "Deep heading", "```", "**", "|"} {
		if strings.Contains(extracted.Body, leaked) {
			t.Errorf("the body holds %q:\n%s", leaked, extracted.Body)
		}
	}

	expectedLinks := []struct {
		kind   LinkKind
		target string
		anchor string
		label  string
	}{
		{LinkWiki, "Scope", "", "the scope"},
		{LinkInline, "x.md", "", "a link"},
		{LinkEmbed, "chart.png", "", ""},
		{LinkWiki, "Other note", "Part", ""},
		{LinkImage, "images/photo.png", "", "alt words"},
	}
	if len(extracted.Links) != len(expectedLinks) {
		t.Fatalf("found %d links, want %d: %+v", len(extracted.Links), len(expectedLinks), extracted.Links)
	}
	for index, link := range extracted.Links {
		want := expectedLinks[index]
		if link.Kind != want.kind || link.Target != want.target || link.Anchor != want.anchor || link.Label != want.label {
			t.Errorf("link %d = %+v, want %+v", index, link, want)
		}
		// Offsets are positions in the whole file, frontmatter included.
		if !strings.Contains(source[link.Start:link.End], source[link.TargetStart:link.TargetEnd]) || link.Start < strings.Index(source, "# Annual") {
			t.Errorf("link %d has offsets outside its own text: %+v", index, link)
		}
	}
}

func TestExtractHandlesNotesWithoutParts(t *testing.T) {
	t.Run("no heading, no frontmatter", func(t *testing.T) {
		extracted := Extract([]byte("Just a paragraph.\n\nAnd another.\n"))
		if extracted.Title != "" || len(extracted.Headings) != 0 || len(extracted.Tags) != 0 || len(extracted.Links) != 0 {
			t.Errorf("extracted = %+v", extracted)
		}
		if extracted.Body != "Just a paragraph.\nAnd another." {
			t.Errorf("Body = %q", extracted.Body)
		}
	})

	t.Run("an empty note", func(t *testing.T) {
		for _, source := range []string{"", "\n \n", "---\ntags: [a]\n---\n"} {
			extracted := Extract([]byte(source))
			if extracted.Title != "" || extracted.Body != "" || len(extracted.Headings) != 0 || extracted.FrontmatterError != nil {
				t.Errorf("Extract(%q) = %+v", source, extracted)
			}
		}
	})

	t.Run("only the first level-one heading is the title", func(t *testing.T) {
		extracted := Extract([]byte("## Before\n\n# First\n\n# Second\n\ntext\n"))
		if extracted.Title != "First" {
			t.Errorf("Title = %q, want First", extracted.Title)
		}
		if expected := []string{"Before", "Second"}; !reflect.DeepEqual(extracted.Headings, expected) {
			t.Errorf("Headings = %q, want %q", extracted.Headings, expected)
		}
		if extracted.Body != "text" {
			t.Errorf("Body = %q, want %q", extracted.Body, "text")
		}
	})

	t.Run("tags in every frontmatter shape", func(t *testing.T) {
		cases := map[string][]string{
			"tags: [a, b]":             {"a", "b"},
			"tags:\n  - a\n  - \"#b\"": {"a", "#b"},
			"tags: a, b c":             {"a", "b", "c"},
			"tags: a":                  {"a"},
			"tag: a":                   {"a"},
			"tags: [a]\ntag: b":        {"a", "b"},
			"tags: [2027, true, ~, x]": {"2027", "true", "x"},
			"tags: []":                 nil,
			"tags:":                    nil,
			"title: no tags":           nil,
		}
		for written, expected := range cases {
			extracted := Extract([]byte("---\n" + written + "\n---\nBody #inline-tag stays prose.\n"))
			if !reflect.DeepEqual(extracted.Tags, expected) {
				t.Errorf("%q gave the tags %q, want %q", written, extracted.Tags, expected)
			}
			// Inline hashtags in prose are left alone.
			if extracted.Body != "Body #inline-tag stays prose." {
				t.Errorf("%q: Body = %q", written, extracted.Body)
			}
		}
	})

	t.Run("broken frontmatter is recorded and the note is still read", func(t *testing.T) {
		extracted := Extract([]byte("---\ntags: [unclosed\n---\n# Title\n\nBody with [[Scope]].\n"))
		if !errors.Is(extracted.FrontmatterError, frontmatter.ErrInvalid) {
			t.Errorf("FrontmatterError = %v, want frontmatter.ErrInvalid", extracted.FrontmatterError)
		}
		if extracted.Title != "Title" || extracted.Body != "Body with Scope." || len(extracted.Links) != 1 || len(extracted.Tags) != 0 {
			t.Errorf("extracted = %+v", extracted)
		}

		duplicate := Extract([]byte("---\ntags: [a]\ntags: [b]\n---\n# Title\n"))
		if !errors.Is(duplicate.FrontmatterError, frontmatter.ErrDuplicateKey) || duplicate.Title != "Title" {
			t.Errorf("a repeated key gave %+v", duplicate)
		}
	})

	t.Run("carriage returns do not reach the text", func(t *testing.T) {
		extracted := Extract([]byte("---\r\ntags: [a]\r\n---\r\n# Title\r\n\r\nLine one\r\nLine two\r\n\r\n## Section\r\n"))
		if extracted.Title != "Title" || !reflect.DeepEqual(extracted.Headings, []string{"Section"}) || !reflect.DeepEqual(extracted.Tags, []string{"a"}) {
			t.Errorf("extracted = %+v", extracted)
		}
		if strings.Contains(extracted.Body, "\r") || extracted.Body != "Line one Line two" {
			t.Errorf("Body = %q", extracted.Body)
		}
	})

	if ParserVersion == "" {
		t.Error("the parser version is empty: the search cache could not tell which rows to rebuild")
	}
}
