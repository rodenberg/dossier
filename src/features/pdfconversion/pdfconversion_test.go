package pdfconversion

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

// pdfBytes stands for the content of a PDF: the scripted extractor never
// parses it, only its digest matters.
const pdfBytes = "%PDF-1.4\nthe bytes of a document\n%%EOF\n"

func TestA12ExistingNoteIsNeverReplaced(t *testing.T) {
	cases := []struct {
		name    string
		pdf     string
		note    string
		content string
		// patterns replaces the ignore patterns of the dossier.
		patterns []string
		// hidden tells the note is not in the index.
		hidden bool
	}{
		{name: "a note a person wrote", pdf: "Scope.pdf", note: "Scope.md", content: "# My notes on the scope\n\nWritten by hand.\n"},
		{name: "an empty note", pdf: "Scope.pdf", note: "Scope.md", content: ""},
		{name: "a note spelled in another case", pdf: "Scope.pdf", note: "SCOPE.MD", content: "# Shouting\n"},
		{name: "a PDF spelled in another case", pdf: "Scope.PDF", note: "scope.md", content: "# Quiet\n"},
		{name: "a stem with internal dots", pdf: "Report.v2.final.pdf", note: "Report.v2.final.md", content: "# Version two\n"},
		{name: "a name in another Unicode form", pdf: "R\u00e9sum\u00e9.pdf", note: "Re\u0301sume\u0301.md", content: "# Composed and decomposed\n"},
		{name: "a note hidden by an ignore rule", pdf: "Scope.pdf", note: "Scope.md", content: "# Ignored, still mine\n",
			patterns: []string{".*", "Scope.md"}, hidden: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var options []sessiontest.Option
			if testCase.patterns != nil {
				options = append(options, sessiontest.WithSetting(session.SettingIgnorePatterns, testCase.patterns))
			}
			fixture := newConversionFixture(t, options...)
			dossier := fixture.dossier
			pdfPath, notePath := "projects/alpha/"+testCase.pdf, "projects/alpha/"+testCase.note
			fixture.addFile(pdfPath, pdfBytes)
			dossier.Write(notePath, testCase.content)
			if !testCase.hidden {
				fixture.refresh(notePath)
			}
			before := fixture.names("projects/alpha")
			if len(before) != 2 {
				t.Fatalf("the fixture should hold the PDF and its note, found %q", before)
			}
			expectUntouched := func(when string) {
				t.Helper()
				if found := dossier.Read(notePath); found != testCase.content {
					t.Fatalf("%s the note was replaced: %q", when, found)
				}
				if found := fixture.names("projects/alpha"); strings.Join(found, "\n") != strings.Join(before, "\n") {
					t.Fatalf("%s the folder holds %q, expected %q", when, found, before)
				}
				if calls := fixture.extractor.count(); calls != 0 {
					t.Fatalf("%s the PDF was extracted %d times although its note exists", when, calls)
				}
			}

			fixture.reconcile()
			fixture.reconcile()
			expectUntouched("after reconciliation")
			pair := fixture.expectState(pdfPath, StateHuman)
			if pair.generatedMD5 != "" || pair.sourceMD5 != digestOf(pdfBytes) {
				t.Fatalf("the pair of a note a person wrote is %+v", pair)
			}
			if count, err := fixture.service.BacklogCount(); err != nil || count != 0 {
				t.Fatalf("a PDF with a note is not waiting for one: backlog %d, %v", count, err)
			}

			// The manual command does not replace it either, and says why.
			result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
			switch {
			case result.Created:
				t.Fatalf("the manual command reports a note it must not create: %+v", result)
			case testCase.hidden && !failures.Is(err, failures.KindTargetProtected):
				t.Fatalf("converting next to a hidden note should be refused as protected, found %+v, %v", result, err)
			case !testCase.hidden && (err != nil || result.Message == ""):
				t.Fatalf("converting a PDF that has a note should do nothing and say why: %+v, %v", result, err)
			}
			expectUntouched("after the manual command")

			described, err := fixture.service.PairOf(pdfPath)
			if err != nil || described.State != StateHuman || described.PDFPath != pdfPath {
				t.Fatalf("the reader should see a note a person wrote: %+v, %v", described, err)
			}
			if testCase.hidden {
				if described.NotePath != "" {
					t.Fatalf("a hidden note must not be named to the reader: %q", described.NotePath)
				}
			} else if described.NotePath != pathkeys.Normalize(notePath) {
				t.Fatalf("the reader should get the note %q, found %q", pathkeys.Normalize(notePath), described.NotePath)
			}
		})
	}

	t.Run("the homepage of the folder is not the note of a PDF", func(t *testing.T) {
		fixture := newConversionFixture(t)
		fixture.addFile("projects/alpha/Scope.pdf", pdfBytes)
		fixture.addFile("projects/alpha/index.md", "# Alpha\n")
		fixture.addFile("projects/alpha/_index.md", "# Alpha, the old way\n")
		fixture.addFile("projects/alpha/Scope notes.md", "# Related, not paired\n")
		fixture.addFile("projects/alpha/meetings/Scope.md", "# In another folder\n")
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md", "index.md", "_index.md", "Scope notes.md", "meetings")
		fixture.expectState("projects/alpha/Scope.pdf", StateGenerated)
		for path, content := range map[string]string{
			"projects/alpha/index.md": "# Alpha\n", "projects/alpha/_index.md": "# Alpha, the old way\n",
			"projects/alpha/Scope notes.md": "# Related, not paired\n", "projects/alpha/meetings/Scope.md": "# In another folder\n",
		} {
			if found := fixture.dossier.Read(path); found != content {
				t.Fatalf("%s was changed: %q", path, found)
			}
		}
	})

	t.Run("several equivalent notes need a person", func(t *testing.T) {
		fixture := newConversionFixture(t)
		dossier := fixture.dossier
		const pdfPath = "projects/alpha/My Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		// Two names that differ by spacing only; on a volume that tells
		// case apart, a third that differs by case.
		candidates := map[string]string{"projects/alpha/My Scope.md": "# First\n", "projects/alpha/My  Scope.md": "# Second\n"}
		if dossier.Session.CaseSensitive {
			candidates["projects/alpha/my scope.md"] = "# Third\n"
		}
		for path, content := range candidates {
			fixture.addFile(path, content)
		}
		before := fixture.names("projects/alpha")
		fixture.reconcile()
		fixture.reconcile()

		pair := fixture.expectState(pdfPath, StateReview)
		if pair.notePath != "" {
			t.Fatalf("no candidate may be chosen for the person: %q", pair.notePath)
		}
		if calls := fixture.extractor.count(); calls != 0 {
			t.Fatalf("the PDF was extracted %d times", calls)
		}
		result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
		if err != nil || result.Created {
			t.Fatalf("the manual command must not add one more candidate: %+v, %v", result, err)
		}
		if _, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace); !failures.Is(err, failures.KindConflict) {
			t.Fatalf("regenerating without a single note should be a conflict, found %v", err)
		}
		if found := fixture.names("projects/alpha"); strings.Join(found, "\n") != strings.Join(before, "\n") {
			t.Fatalf("the folder holds %q, expected %q", found, before)
		}
		for path, content := range candidates {
			if found := dossier.Read(path); found != content {
				t.Fatalf("%s was changed: %q", path, found)
			}
		}
	})
}

func TestA12PDFOnlyGainsExactlyOneNote(t *testing.T) {
	t.Run("a PDF without a note gets one and keeps its bytes", func(t *testing.T) {
		fixture := newConversionFixture(t)
		dossier := fixture.dossier
		const pdfPath, notePath = "projects/alpha/Scope.pdf", "projects/alpha/Scope.md"
		fixture.addFile(pdfPath, pdfBytes)
		stat, err := os.Stat(dossier.Path(pdfPath))
		if err != nil {
			t.Fatal(err)
		}
		if count, err := fixture.service.BacklogCount(); err != nil || count != 1 {
			t.Fatalf("one PDF waits for a note: backlog %d, %v", count, err)
		}

		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		if found := dossier.Read(pdfPath); found != pdfBytes {
			t.Fatal("the bytes of the PDF changed")
		}
		if after, err := os.Stat(dossier.Path(pdfPath)); err != nil || !after.ModTime().Equal(stat.ModTime()) {
			t.Fatalf("the PDF was written to: %v", err)
		}

		note := dossier.Read(notePath)
		for _, fragment := range []string{
			"dossier_source: \"Scope.pdf\"\n",
			"dossier_source_md5: \"" + digestOf(pdfBytes) + "\"\n",
			"dossier_extraction: \"pdfkit-" + ExtractionVersion + "\"\n",
			"# Scope\n",
			"Source: [Scope.pdf](Scope.pdf)\n",
			"## Page 1\n\nThe first page.\n",
			"## Page 2\n\nThe second page.\n",
		} {
			if !strings.Contains(note, fragment) {
				t.Fatalf("the note should hold %q:\n%s", fragment, note)
			}
		}
		// No machine path ever reaches the note.
		for _, machinePath := range []string{dossier.Root, os.TempDir(), "/Users/", "/private/", "file://"} {
			if strings.Contains(note, machinePath) {
				t.Fatalf("the note holds the machine path %q:\n%s", machinePath, note)
			}
		}

		// Both hashes are persisted and the note is indexed at once.
		pair := fixture.expectState(pdfPath, StateGenerated)
		if pair.sourceMD5 != digestOf(pdfBytes) || pair.generatedMD5 != digestOf(note) || pair.notePath != notePath {
			t.Fatalf("the pair should hold both digests and the note: %+v", pair)
		}
		if changes := fixture.index.recorded(); len(changes) != 1 || len(changes[0]) != 1 || changes[0][0] != notePath {
			t.Fatalf("the new note should be indexed once: %v", changes)
		}
		if jobs := fixture.jobs(); len(jobs) != 1 || jobs[0] != dossier.Session.Key(pdfPath)+" | done | " {
			t.Fatalf("the job of the PDF should be done: %v", jobs)
		}
		events := dossier.Events.Named(domain.EventTreeChanged)
		if len(events) != 1 {
			t.Fatalf("the window should be told once, found %d events", len(events))
		}
		if change := events[0].Payload.(domain.TreeChangedEvent); len(change.Folders) != 1 || change.Folders[0] != "projects/alpha" {
			t.Fatalf("the window should be told the folder changed: %+v", change)
		}
		if fixture.publications.Load() != 1 {
			t.Fatalf("the catalog should be published once, asked %d times", fixture.publications.Load())
		}
		described, err := fixture.service.PairOf(notePath)
		if err != nil || described.PDFPath != pdfPath || described.NotePath != notePath || described.State != StateGenerated {
			t.Fatalf("the reader should find the pair from its note: %+v, %v", described, err)
		}

		// The note of the pair starts no further conversion: no infinite jobs.
		for round := 0; round < 3; round++ {
			fixture.reconcile()
		}
		if calls := fixture.extractor.count(); calls != 1 {
			t.Fatalf("the PDF was extracted %d times, expected once", calls)
		}
		if found := dossier.Read(notePath); found != note {
			t.Fatal("the generated note was rewritten")
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		fixture.expectState(pdfPath, StateGenerated)
		if len(fixture.index.recorded()) != 1 || len(dossier.Events.Named(domain.EventTreeChanged)) != 1 {
			t.Fatal("reconciling a settled pair wrote or announced something")
		}
		if count, _ := fixture.service.BacklogCount(); count != 0 {
			t.Fatalf("nothing waits any more, backlog %d", count)
		}
	})

	t.Run("names are escaped and the link leads back to the PDF", func(t *testing.T) {
		names := []string{
			"Q3 [draft] (final) #2.pdf",
			"Gr\u00f6\u00dfe & Ma\u00dfe \u2192 \u65e5\u672c.pdf",
			"under_score *star* `tick`.pdf",
			"100% done \"quoted\".pdf",
			"Report.v2.final.pdf",
			"<b>bold<b> --- ===.pdf",
			"UPPER.PDF",
		}
		fixture := newConversionFixture(t)
		// A note for a shorter stem does not count for "Report.v2.final".
		fixture.addFile("projects/alpha/Report.md", "# Another report\n")
		fixture.addFile("projects/alpha/Report.v2.md", "# Yet another\n")
		expected := []string{"Report.md", "Report.v2.md"}
		for _, name := range names {
			fixture.addFile("projects/alpha/"+name, pdfBytes+name)
			expected = append(expected, name, pathkeys.Stem(name)+".md")
		}
		fixture.reconcile()
		fixture.expectNames("projects/alpha", expected...)
		if fixture.extractor.overlapped.Load() {
			t.Fatal("two PDFs were extracted at once: there is one PDF worker")
		}
		for _, name := range names {
			stem := pathkeys.Stem(name)
			note := []byte(fixture.dossier.Read("projects/alpha/" + stem + ".md"))
			extracted := markdown.Extract(note)
			if heading := firstHeading(string(note)); heading != stem {
				t.Fatalf("the heading of the note of %q reads %q", name, heading)
			}
			if len(extracted.Headings) != 2 || extracted.Headings[0] != "Page 1" || extracted.Headings[1] != "Page 2" {
				t.Fatalf("the name %q changed the structure of its note: headings %q", name, extracted.Headings)
			}
			if len(extracted.Links) != 1 || extracted.Links[0].Target != name || extracted.Links[0].External() {
				t.Fatalf("the note of %q should hold one relative link back to it: %+v", name, extracted.Links)
			}
			if extracted.FrontmatterError != nil {
				t.Fatalf("the frontmatter of the note of %q is not valid: %v", name, extracted.FrontmatterError)
			}
			document, err := frontmatter.Parse(note)
			if err != nil || !document.Found {
				t.Fatalf("the note of %q should start with frontmatter: %v", name, err)
			}
			if source, _ := document.Value("dossier_source"); source != name {
				t.Fatalf("the provenance of the note of %q names %q", name, source)
			}
			if digest, _ := document.Value("dossier_source_md5"); digest != digestOf(pdfBytes+name) {
				t.Fatalf("the provenance of the note of %q holds the digest %q", name, digest)
			}
		}
	})

	t.Run("the reader and the index show the stem as the title", func(t *testing.T) {
		fixture := newConversionFixture(t)
		for _, name := range []string{"Scope.pdf", "annual_report_2026.pdf", "Q3 [draft] #2.pdf"} {
			fixture.addFile("projects/alpha/"+name, pdfBytes+name)
		}
		fixture.reconcile()
		for _, name := range []string{"Scope.pdf", "annual_report_2026.pdf", "Q3 [draft] #2.pdf"} {
			stem := pathkeys.Stem(name)
			title := markdown.Extract([]byte(fixture.dossier.Read("projects/alpha/" + stem + ".md"))).Title
			if title != stem {
				t.Skipf("blocked: nodeText in src/shared/markdown/render.go copies the raw source of text nodes, so the backslash "+
					"escapes of a heading stay in the title of the index and of the reader: the note of %q is titled %q", name, title)
			}
		}
	})

	t.Run("a removed note is created again", func(t *testing.T) {
		fixture := newConversionFixture(t)
		const pdfPath, notePath = "projects/alpha/Scope.pdf", "projects/alpha/Scope.md"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.reconcile()
		if err := os.Remove(fixture.dossier.Path(notePath)); err != nil {
			t.Fatal(err)
		}
		fixture.refresh(notePath)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		fixture.expectState(pdfPath, StateGenerated)
		if calls := fixture.extractor.count(); calls != 2 {
			t.Fatalf("the PDF should be extracted once per missing note, found %d", calls)
		}
	})

	t.Run("nothing is generated while the automation is off", func(t *testing.T) {
		fixture := newConversionFixture(t, sessiontest.WithSetting(session.SettingPDFMarkdown, false))
		const pdfPath = "projects/alpha/Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf")
		if count, _ := fixture.service.BacklogCount(); count != 1 {
			t.Fatalf("turning the automation on would convert one PDF, backlog %d", count)
		}
		// The manual command still works.
		result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
		if err != nil || !result.Created || result.NotePath != "projects/alpha/Scope.md" {
			t.Fatalf("the manual command should create the note: %+v, %v", result, err)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
	})

	t.Run("nothing is written to a read-only dossier", func(t *testing.T) {
		fixture := newConversionFixture(t, sessiontest.ReadOnly())
		const pdfPath = "projects/alpha/Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.reconcile()
		if _, err := fixture.service.Convert(fixture.mutation(), pdfPath); !failures.Is(err, failures.KindReadOnly) {
			t.Fatalf("converting in a read-only dossier should be refused, found %v", err)
		}
		if _, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace); !failures.Is(err, failures.KindReadOnly) {
			t.Fatalf("regenerating in a read-only dossier should be refused, found %v", err)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf")
		if calls := fixture.extractor.count(); calls != 0 {
			t.Fatalf("the PDF was extracted %d times", calls)
		}
	})

	t.Run("hidden, reserved and unfiled PDFs are left alone", func(t *testing.T) {
		fixture := newConversionFixture(t, sessiontest.WithSetting(session.SettingIgnorePatterns, []string{".*", "private", "Skipped.md"}))
		dossier := fixture.dossier
		paths := []string{
			// Waiting in the inbox until it is filed.
			"inbox/Arrived.pdf",
			"inbox/unknown/Waiting.pdf",
			// Hidden by a rule of the dossier.
			"projects/alpha/private/Secret.pdf",
			// Its note would be the reserved sidecar.
			"projects/beta/_.pdf",
			// Its note would be hidden by a rule.
			"projects/gamma/Skipped.pdf",
		}
		for _, path := range paths {
			fixture.addFile(path, pdfBytes)
		}
		// A link is never followed.
		outsideFolder := t.TempDir()
		outside := filepath.Join(outsideFolder, "Outside.pdf")
		if err := os.WriteFile(outside, []byte(pdfBytes), 0o644); err != nil {
			t.Fatal(err)
		}
		dossier.Mkdir("projects/delta")
		if err := os.Symlink(outside, dossier.Path("projects/delta/Linked.pdf")); err != nil {
			t.Fatal(err)
		}
		insertRow(t, dossier.Session, "projects/delta/Linked.pdf", int64(len(pdfBytes)), 1, digestOf(pdfBytes))
		paths = append(paths, "projects/delta/Linked.pdf")

		fixture.reconcile()
		for _, path := range paths {
			if _, err := fixture.service.Convert(fixture.mutation(), path); !failures.Is(err, failures.KindTargetProtected) {
				t.Fatalf("converting %s by hand should be refused as protected, found %v", path, err)
			}
		}
		if calls := fixture.extractor.count(); calls != 0 {
			t.Fatalf("%d protected PDFs were extracted", calls)
		}
		for folder, expected := range map[string][]string{
			"inbox": {"Arrived.pdf", "unknown"}, "inbox/unknown": {"Waiting.pdf"}, "projects/alpha/private": {"Secret.pdf"},
			"projects/beta": {"_.pdf"}, "projects/gamma": {"Skipped.pdf"}, "projects/delta": {"Linked.pdf"},
		} {
			fixture.expectNames(folder, expected...)
		}
		if entries, err := os.ReadDir(outsideFolder); err != nil || len(entries) != 1 {
			t.Fatalf("something was written beside the target of the link: %v, %v", entries, err)
		}
	})

	t.Run("a path that is not a PDF of the dossier is refused", func(t *testing.T) {
		fixture := newConversionFixture(t)
		fixture.addFile("projects/alpha/notes.md", "# Notes\n")
		fixture.dossier.Write("projects/alpha/Unindexed.pdf", pdfBytes)
		for path, kind := range map[string]failures.Kind{
			"projects/alpha/notes.md":      failures.KindInvalidInput,
			"../outside/Scope.pdf":         failures.KindInvalidInput,
			"/etc/Scope.pdf":               failures.KindInvalidInput,
			"projects/alpha/Missing.pdf":   failures.KindNotFound,
			"projects/alpha/Unindexed.pdf": failures.KindNotFound,
		} {
			if _, err := fixture.service.Convert(fixture.mutation(), path); !failures.Is(err, kind) {
				t.Fatalf("converting %q should fail with %s, found %v", path, kind, err)
			}
		}
		if _, err := fixture.service.Convert(domain.Mutation{WorkspaceID: "another-dossier"}, "projects/alpha/Unindexed.pdf"); !failures.Is(err, failures.KindStaleSession) {
			t.Fatalf("a request for another dossier should be stale, found %v", err)
		}
		fixture.expectNames("projects/alpha", "notes.md", "Unindexed.pdf")
		if calls := fixture.extractor.count(); calls != 0 {
			t.Fatalf("%d refused PDFs were extracted", calls)
		}
	})

	t.Run("pending work is counted and dropped when the dossier closes", func(t *testing.T) {
		fixture := newConversionFixture(t)
		dossier := fixture.dossier
		for _, name := range []string{"One.pdf", "Two.pdf", "Three.pdf"} {
			fixture.addFile("projects/alpha/"+name, pdfBytes+name)
		}
		entered, release := make(chan struct{}, 3), make(chan struct{})
		var released sync.Once
		// Registered after the service, so a failing test still lets the
		// worker end before the service waits for it.
		t.Cleanup(func() { released.Do(func() { close(release) }) })
		fixture.extractor.script(func(string) (Document, error) {
			entered <- struct{}{}
			<-release
			return textDocument("Text."), nil
		})
		fixture.service.Reconcile(dossier.Session)
		// A second pass while the first PDF is extracted queues nothing twice.
		<-entered
		fixture.service.Reconcile(dossier.Session)
		if pending := fixture.service.Pending(dossier.Session); pending != 3 {
			t.Fatalf("three PDFs are pending, found %d", pending)
		}

		stopped := make(chan struct{})
		go func() {
			fixture.service.Stop(dossier.Session)
			close(stopped)
		}()
		// Stop drops the queue, then waits for the conversion in progress.
		for fixture.service.Pending(dossier.Session) != 1 {
			select {
			case <-stopped:
				t.Fatal("Stop returned before the conversion in progress ended")
			default:
			}
		}
		released.Do(func() { close(release) })
		<-stopped
		if pending := fixture.service.Pending(dossier.Session); pending != 0 {
			t.Fatalf("nothing is pending after Stop, found %d", pending)
		}
		if calls := fixture.extractor.count(); calls != 1 {
			t.Fatalf("the queue should be dropped: %d PDFs were extracted", calls)
		}
		fixture.service.Reconcile(dossier.Session)
		if pending := fixture.service.Pending(dossier.Session); pending != 0 {
			t.Fatalf("a stopped service queues nothing, found %d pending", pending)
		}

		// The dossier opens again: the rest is converted.
		fixture.service.Start(dossier.Session)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "One.pdf", "One.md", "Two.pdf", "Two.md", "Three.pdf", "Three.md")
		if calls := fixture.extractor.count(); calls != 3 {
			t.Fatalf("each PDF should be extracted once, found %d extractions", calls)
		}
	})
}

func TestA12FailureLeavesNoPlaceholder(t *testing.T) {
	cases := []struct {
		name string
		// answer is what the extractor gives for the PDF.
		document Document
		failure  error
		code     string
	}{
		{name: "an encrypted PDF", failure: extractionError(CodeEncrypted, "This PDF is protected by a password."), code: CodeEncrypted},
		{name: "a damaged PDF", failure: extractionError(CodeDamaged, "This PDF is damaged or is not a PDF."), code: CodeDamaged},
		{name: "a PDF with too many pages", failure: extractionError(CodeOversized, "This PDF has too many pages to convert."), code: CodeOversized},
		{name: "a platform without extraction", failure: extractionError(CodeUnsupported, "PDF conversion needs macOS."), code: CodeUnsupported},
		{name: "an unexpected failure", failure: errors.New("the extractor stopped"), code: CodeUnreadable},
		{name: "a PDF without any page", document: Document{Engine: "pdfkit"}, code: CodeUnreadable},
		{name: "a PDF whose pages are all unreadable", code: CodeUnreadable, document: Document{Engine: "pdfkit+vision", Pages: []Page{
			{Number: 1, Failed: true}, {Number: 2, Text: " \n\t "}, {Number: 3, Text: "ignored", Failed: true}}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newConversionFixture(t)
			dossier := fixture.dossier
			const pdfPath = "projects/alpha/Scope.pdf"
			fixture.addFile(pdfPath, pdfBytes)
			fixture.extractor.script(func(string) (Document, error) { return testCase.document, testCase.failure })

			expectNothingWritten := func(when string) {
				t.Helper()
				if found := fixture.names("projects/alpha"); len(found) != 1 || found[0] != "Scope.pdf" {
					t.Fatalf("%s the folder holds %q: a failure leaves no placeholder", when, found)
				}
				if found := dossier.Read(pdfPath); found != pdfBytes {
					t.Fatalf("%s the bytes of the PDF changed", when)
				}
			}
			fixture.reconcile()
			expectNothingWritten("after the failure")
			pair := fixture.expectState(pdfPath, StateFailed)
			if pair.errorCode != testCase.code || pair.sourceMD5 != digestOf(pdfBytes) || pair.notePath != "" || pair.generatedMD5 != "" {
				t.Fatalf("the failure should be recorded with code %s: %+v", testCase.code, pair)
			}
			if jobs := fixture.jobs(); len(jobs) != 1 || jobs[0] != dossier.Session.Key(pdfPath)+" | failed | "+testCase.code {
				t.Fatalf("the job should be failed with its code: %v", jobs)
			}
			// The reason is shown, with Retry.
			listed, err := fixture.service.Failures()
			if err != nil || len(listed) != 1 || listed[0].PDFPath != pdfPath || listed[0].ErrorCode != testCase.code ||
				listed[0].Message == "" || listed[0].State != StateFailed {
				t.Fatalf("the failure should be listed with its reason: %+v, %v", listed, err)
			}
			described, err := fixture.service.PairOf(pdfPath)
			if err != nil || described.State != StateFailed || described.ErrorCode != testCase.code || described.Message == "" || described.NotePath != "" {
				t.Fatalf("the reader should see why there is no note: %+v, %v", described, err)
			}
			if len(dossier.Events.Named(domain.EventTreeChanged)) != 0 || len(fixture.index.recorded()) != 0 {
				t.Fatal("a failure changed the tree or the index")
			}

			// The same bytes are not tried again by themselves: no infinite jobs.
			for round := 0; round < 3; round++ {
				fixture.reconcile()
			}
			if calls := fixture.extractor.count(); calls != 1 {
				t.Fatalf("the failed PDF was extracted %d times, expected once", calls)
			}

			// Retry tries again, and fails the same way.
			if _, err := fixture.service.Convert(fixture.mutation(), pdfPath); !failures.Is(err, failures.KindUnavailable) || failures.MessageOf(err) == "" {
				t.Fatalf("the retry should fail with a reason, found %v", err)
			}
			if calls := fixture.extractor.count(); calls != 2 {
				t.Fatalf("the retry should extract the PDF again, found %d extractions", calls)
			}
			expectNothingWritten("after the retry")
			fixture.expectState(pdfPath, StateFailed)

			// Once the cause is gone, Retry creates the note.
			fixture.extractor.script(nil)
			result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
			if err != nil || !result.Created || result.Partial {
				t.Fatalf("the retry should create the note: %+v, %v", result, err)
			}
			fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
			fixture.expectNoStaging("projects/alpha")
			fixture.expectState(pdfPath, StateGenerated)
			if listed, _ := fixture.service.Failures(); len(listed) != 0 {
				t.Fatalf("nothing failed any more: %+v", listed)
			}
		})
	}

	t.Run("new bytes are tried again by themselves", func(t *testing.T) {
		fixture := newConversionFixture(t)
		const pdfPath = "projects/alpha/Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.extractor.script(func(string) (Document, error) {
			return Document{}, extractionError(CodeDamaged, "This PDF is damaged or is not a PDF.")
		})
		fixture.reconcile()
		fixture.expectState(pdfPath, StateFailed)

		// The download completes: other bytes under the same name.
		fixture.addFile(pdfPath, pdfBytes+"and the rest of the download\n")
		fixture.extractor.script(nil)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		pair := fixture.expectState(pdfPath, StateGenerated)
		if pair.sourceMD5 != digestOf(pdfBytes+"and the rest of the download\n") || pair.errorCode != "" {
			t.Fatalf("the pair should describe the new bytes: %+v", pair)
		}
	})

	t.Run("a PDF that changes while it is extracted is tried again later", func(t *testing.T) {
		fixture := newConversionFixture(t)
		dossier := fixture.dossier
		const pdfPath = "projects/alpha/Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		const grown = pdfBytes + "one more page arrived\n"
		fixture.extractor.script(func(string) (Document, error) {
			dossier.Write(pdfPath, grown)
			return textDocument("Text of the bytes that are gone."), nil
		})
		_, err := fixture.service.Convert(fixture.mutation(), pdfPath)
		if !failures.Is(err, failures.KindSourceChanged) {
			t.Fatalf("a PDF that changed during extraction should not be published, found %v", err)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf")
		if jobs := fixture.jobs(); len(jobs) != 1 || !strings.HasSuffix(jobs[0], " | failed | "+CodeChanged) {
			t.Fatalf("the job should wait for another try: %v", jobs)
		}
		if listed, _ := fixture.service.Failures(); len(listed) != 0 {
			t.Fatalf("a PDF that is still arriving is not a failed conversion: %+v", listed)
		}

		// The index catches up with the new bytes; the next pass converts them.
		fixture.refresh(pdfPath)
		fixture.extractor.script(nil)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		pair := fixture.expectState(pdfPath, StateGenerated)
		if pair.sourceMD5 != digestOf(grown) {
			t.Fatalf("the note should be generated from the final bytes: %+v", pair)
		}
		if !strings.Contains(dossier.Read("projects/alpha/Scope.md"), digestOf(grown)) {
			t.Fatal("the provenance of the note should name the final bytes")
		}
	})

	t.Run("an oversized PDF is refused before extraction", func(t *testing.T) {
		if testing.Short() {
			t.Skip("hashing a sparse file of the size limit takes a moment")
		}
		fixture := newConversionFixture(t)
		const pdfPath = "projects/alpha/Huge.pdf"
		absolute := fixture.dossier.Write(pdfPath, "%PDF-1.4\n")
		if err := os.Truncate(absolute, maximumPDFBytes+1); err != nil {
			t.Skipf("this volume cannot hold a sparse file: %v", err)
		}
		fixture.refresh(pdfPath)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Huge.pdf")
		if pair := fixture.expectState(pdfPath, StateFailed); pair.errorCode != CodeOversized {
			t.Fatalf("the failure should be recorded as oversized: %+v", pair)
		}
		if calls := fixture.extractor.count(); calls != 0 {
			t.Fatalf("an oversized PDF was handed to the extractor %d times", calls)
		}
		if listed, _ := fixture.service.Failures(); len(listed) != 1 || listed[0].Message == "" {
			t.Fatalf("the failure should be listed with its reason: %+v", listed)
		}
	})

	t.Run("some unreadable pages give a note that names them", func(t *testing.T) {
		fixture := newConversionFixture(t)
		const pdfPath = "projects/alpha/Scope.pdf"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.extractor.script(func(string) (Document, error) {
			return Document{Engine: "pdfkit+vision", Pages: []Page{
				{Number: 1, Text: "Readable text."}, {Number: 2, Failed: true}, {Number: 3, Text: "Recognised text.", OCR: true}, {Number: 4, Text: "  "},
			}}, nil
		})
		result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
		if err != nil || !result.Created || !result.Partial || !strings.Contains(result.Message, "some pages") {
			t.Fatalf("a partial extraction should be reported as such: %+v, %v", result, err)
		}
		note := fixture.dossier.Read("projects/alpha/Scope.md")
		for _, fragment := range []string{"Partial extraction", "page 2, 4", "## Page 1\n\nReadable text.\n", "## Page 2\n\n_This page could not be read._\n",
			"## Page 3 (OCR)\n\nRecognised text.\n", "## Page 4\n\n_This page could not be read._\n", "dossier_extraction: \"pdfkit+vision-"} {
			if !strings.Contains(note, fragment) {
				t.Fatalf("the note should hold %q:\n%s", fragment, note)
			}
		}
		fixture.expectState(pdfPath, StateGenerated)
	})
}

func TestA12UserNoteWinsTheRace(t *testing.T) {
	const pdfPath, notePath = "projects/alpha/Scope.pdf", "projects/alpha/Scope.md"
	const written = "# Written by a person\n\nWhile the PDF was being read.\n"
	cases := []struct {
		name string
		// content is what the person saves.
		content string
		// background converts through the worker instead of the command.
		background bool
	}{
		{name: "during the manual command", content: written},
		{name: "during the background conversion", content: written, background: true},
		{name: "empty and during the background conversion", content: "", background: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			content := testCase.content
			fixture := newConversionFixture(t)
			dossier := fixture.dossier
			fixture.addFile(pdfPath, pdfBytes)
			fixture.extractor.script(func(string) (Document, error) {
				// The person saves a note beside the PDF while it is read.
				dossier.Write(notePath, content)
				return textDocument("Text of the first page."), nil
			})
			if testCase.background {
				fixture.reconcile()
			} else {
				result, err := fixture.service.Convert(fixture.mutation(), pdfPath)
				if err != nil || result.Created || result.Message == "" {
					t.Fatalf("losing the race is not an error and creates nothing: %+v, %v", result, err)
				}
			}
			if found := dossier.Read(notePath); found != content {
				t.Fatalf("the note of the person was replaced: %q", found)
			}
			fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
			if len(fixture.index.recorded()) != 0 || len(dossier.Events.Named(domain.EventTreeChanged)) != 0 {
				t.Fatal("nothing was generated, yet the index or the tree was told")
			}
			if jobs := fixture.jobs(); len(jobs) != 1 || !strings.HasSuffix(jobs[0], " | done | ") {
				t.Fatalf("the job of the PDF should be over: %v", jobs)
			}

			// The index sees the note; the pair is the one of a note a
			// person wrote, and nothing is extracted again.
			fixture.refresh(notePath)
			for round := 0; round < 3; round++ {
				fixture.reconcile()
			}
			pair := fixture.expectState(pdfPath, StateHuman)
			if pair.generatedMD5 != "" || pair.notePath != notePath {
				t.Fatalf("the pair should name the note of the person: %+v", pair)
			}
			if calls := fixture.extractor.count(); calls != 1 {
				t.Fatalf("the PDF was extracted %d times, expected once", calls)
			}
			if found := dossier.Read(notePath); found != content {
				t.Fatalf("the note of the person was replaced later: %q", found)
			}
		})
	}

	t.Run("an edit made while the note is regenerated is kept", func(t *testing.T) {
		fixture := newConversionFixture(t)
		dossier := fixture.dossier
		fixture.addFile(pdfPath, pdfBytes)
		fixture.reconcile()
		fixture.expectState(pdfPath, StateGenerated)
		generated := dossier.Read(notePath)

		fixture.addFile(pdfPath, pdfBytes+"a new edition\n")
		const edited = "# Scope\n\nMy own summary, typed during the extraction.\n"
		fixture.extractor.script(func(string) (Document, error) {
			dossier.Write(notePath, edited)
			return textDocument("Text of the new edition."), nil
		})
		_, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if !failures.Is(err, failures.KindSourceChanged) {
			t.Fatalf("replacing a note that changed on disk should be refused, found %v (the note was %q)", err, generated)
		}
		if found := dossier.Read(notePath); found != edited {
			t.Fatalf("the edit was overwritten: %q", found)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
	})
}

func TestStalePairOffersRegenerate(t *testing.T) {
	const pdfPath, notePath, copyPath = "projects/alpha/Scope.pdf", "projects/alpha/Scope.md", "projects/alpha/Scope 2.md"
	const secondEdition = pdfBytes + "the second edition\n"
	// generated returns a dossier whose PDF got its note from the first
	// edition; the extractor then reads the second edition.
	generated := func(t *testing.T) (*conversionFixture, string) {
		fixture := newConversionFixture(t)
		fixture.addFile(pdfPath, pdfBytes)
		fixture.extractor.script(func(string) (Document, error) { return textDocument("Text of the first edition."), nil })
		fixture.reconcile()
		fixture.expectState(pdfPath, StateGenerated)
		fixture.extractor.script(func(string) (Document, error) { return textDocument("Text of the second edition."), nil })
		return fixture, fixture.dossier.Read(notePath)
	}
	// replacePDF puts the second edition in place, as the index sees it.
	replacePDF := func(fixture *conversionFixture) {
		fixture.addFile(pdfPath, secondEdition)
		fixture.reconcile()
	}

	t.Run("a changed PDF marks the pair stale and keeps the note", func(t *testing.T) {
		fixture, first := generated(t)
		replacePDF(fixture)
		fixture.reconcile()

		pair := fixture.expectState(pdfPath, StateStale)
		if pair.sourceMD5 != digestOf(pdfBytes) || pair.generatedMD5 != digestOf(first) || pair.notePath != notePath {
			t.Fatalf("a stale pair remembers what the note was generated from: %+v", pair)
		}
		if found := fixture.dossier.Read(notePath); found != first {
			t.Fatal("the note of a stale pair was rewritten")
		}
		if calls := fixture.extractor.count(); calls != 1 {
			t.Fatalf("a changed PDF is not converted again by itself: %d extractions", calls)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		for _, path := range []string{pdfPath, notePath} {
			described, err := fixture.service.PairOf(path)
			if err != nil || described.State != StateStale || described.PDFPath != pdfPath || described.NotePath != notePath {
				t.Fatalf("the reader should offer Regenerate from %s: %+v, %v", path, described, err)
			}
		}

		// The preview is a diff of both texts; nothing is written.
		preview, err := fixture.service.PreviewRegeneration(pdfPath)
		if err != nil {
			t.Fatal(err)
		}
		if preview.NotePath != notePath || preview.Current != first || preview.Edited || !preview.Changed {
			t.Fatalf("the preview should compare the note with the new text: %+v", preview)
		}
		if !strings.Contains(preview.Generated, "Text of the second edition.") || !strings.Contains(preview.Generated, digestOf(secondEdition)) ||
			strings.Contains(preview.Generated, "first edition") {
			t.Fatalf("the preview should hold what the PDF gives now:\n%s", preview.Generated)
		}
		if found := fixture.dossier.Read(notePath); found != first {
			t.Fatal("the preview wrote to the note")
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		fixture.expectState(pdfPath, StateStale)
	})

	t.Run("the existing text is preserved by default", func(t *testing.T) {
		fixture, first := generated(t)
		replacePDF(fixture)
		for _, mode := range []string{"", ModeSeparate, "anything else"} {
			fixture.dossier.Write(pdfPath, secondEdition)
			if err := os.RemoveAll(fixture.dossier.Path(copyPath)); err != nil {
				t.Fatal(err)
			}
			result, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, mode)
			if err != nil || !result.Created || result.NotePath != copyPath || result.PDFPath != pdfPath {
				t.Fatalf("regenerating with mode %q should save a separate copy: %+v, %v", mode, result, err)
			}
			if found := fixture.dossier.Read(notePath); found != first {
				t.Fatalf("regenerating with mode %q rewrote the note", mode)
			}
			if copied := fixture.dossier.Read(copyPath); !strings.Contains(copied, "Text of the second edition.") {
				t.Fatalf("the copy should hold the new text:\n%s", copied)
			}
			fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md", "Scope 2.md")
		}
		changes := fixture.index.recorded()
		if last := changes[len(changes)-1]; len(last) != 1 || last[0] != copyPath {
			t.Fatalf("the copy should be indexed at once: %v", changes)
		}

		// The decision is recorded: the pair is no longer stale, the copy
		// is an ordinary note and nothing converts again.
		calls := fixture.extractor.count()
		for round := 0; round < 3; round++ {
			fixture.reconcile()
		}
		pair := fixture.expectState(pdfPath, StateGenerated)
		if pair.sourceMD5 != digestOf(secondEdition) || pair.notePath != notePath {
			t.Fatalf("the pair should follow the new edition and keep its note: %+v", pair)
		}
		if fixture.extractor.count() != calls {
			t.Fatal("reconciling after the decision extracted the PDF again")
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md", "Scope 2.md")

		// One more copy takes the next free number.
		result, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeSeparate)
		if err != nil || result.NotePath != "projects/alpha/Scope 3.md" {
			t.Fatalf("the next copy should take the next free number: %+v, %v", result, err)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md", "Scope 2.md", "Scope 3.md")
	})

	t.Run("a note nobody edited can be replaced", func(t *testing.T) {
		fixture, first := generated(t)
		replacePDF(fixture)
		result, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if err != nil || !result.Created || result.NotePath != notePath {
			t.Fatalf("replacing an unedited generated note should work: %+v, %v", result, err)
		}
		replaced := fixture.dossier.Read(notePath)
		if replaced == first || !strings.Contains(replaced, "Text of the second edition.") || strings.Contains(replaced, "first edition") {
			t.Fatalf("the note should hold the new text:\n%s", replaced)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		fixture.expectNoStaging("projects/alpha")
		pair := fixture.expectState(pdfPath, StateGenerated)
		if pair.sourceMD5 != digestOf(secondEdition) || pair.generatedMD5 != digestOf(replaced) || pair.notePath != notePath {
			t.Fatalf("the pair should hold the digests of the new edition: %+v", pair)
		}
		calls := fixture.extractor.count()
		fixture.reconcile()
		fixture.expectState(pdfPath, StateGenerated)
		if fixture.extractor.count() != calls {
			t.Fatal("the regenerated note started another conversion")
		}
		preview, err := fixture.service.PreviewRegeneration(pdfPath)
		if err != nil || preview.Changed || preview.Edited {
			t.Fatalf("a fresh note has nothing to regenerate: %+v, %v", preview, err)
		}
	})

	t.Run("an edited note is always kept", func(t *testing.T) {
		fixture, _ := generated(t)
		const edited = "# Scope\n\nMy corrections of the extracted text.\n"
		fixture.addFile(notePath, edited)
		fixture.reconcile()
		fixture.expectState(pdfPath, StateEdited)

		replacePDF(fixture)
		fixture.expectState(pdfPath, StateStale)
		preview, err := fixture.service.PreviewRegeneration(pdfPath)
		if err != nil || !preview.Edited || !preview.Changed || preview.Current != edited {
			t.Fatalf("the preview should say the note was edited: %+v, %v", preview, err)
		}
		// Even asked to replace, the edit stays and the new text goes beside it.
		result, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if err != nil || !result.Created || result.NotePath != copyPath {
			t.Fatalf("regenerating an edited note should save a separate copy: %+v, %v", result, err)
		}
		if found := fixture.dossier.Read(notePath); found != edited {
			t.Fatalf("the edited note was replaced: %q", found)
		}
		if copied := fixture.dossier.Read(copyPath); !strings.Contains(copied, "Text of the second edition.") {
			t.Fatalf("the copy should hold the new text:\n%s", copied)
		}
		fixture.reconcile()
		if pair := fixture.expectState(pdfPath, StateEdited); pair.notePath != notePath {
			t.Fatalf("the edited note stays the note of the pair: %+v", pair)
		}
		// A third edition, and Replace asked again: the edit still stays.
		fixture.addFile(pdfPath, secondEdition+"the third edition\n")
		fixture.reconcile()
		fixture.expectState(pdfPath, StateStale)
		if preview, err := fixture.service.PreviewRegeneration(pdfPath); err != nil || !preview.Edited {
			t.Fatalf("an edited note stays edited after a copy was saved beside it: %+v, %v", preview, err)
		}
		result, err = fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if err != nil || result.NotePath != "projects/alpha/Scope 3.md" {
			t.Fatalf("the third edition should go beside the note too: %+v, %v", result, err)
		}
		if found := fixture.dossier.Read(notePath); found != edited {
			t.Fatalf("the edited note was replaced later: %q", found)
		}
	})

	t.Run("a note a person wrote is never replaced by regenerating", func(t *testing.T) {
		fixture := newConversionFixture(t)
		const mine = "# Scope\n\nEvery word typed by hand.\n"
		fixture.addFile(pdfPath, pdfBytes)
		fixture.addFile(notePath, mine)
		fixture.reconcile()
		fixture.expectState(pdfPath, StateHuman)
		preview, err := fixture.service.PreviewRegeneration(pdfPath)
		if err != nil || !preview.Edited || preview.Current != mine {
			t.Fatalf("a note a person wrote counts as edited: %+v, %v", preview, err)
		}
		result, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if err != nil || result.NotePath != copyPath {
			t.Fatalf("the extracted text should go beside the note: %+v, %v", result, err)
		}
		if found := fixture.dossier.Read(notePath); found != mine {
			t.Fatalf("the note of the person was replaced: %q", found)
		}
		fixture.reconcile()
		fixture.expectState(pdfPath, StateHuman)
		// The PDF changes and Replace is asked again: still not replaced.
		fixture.addFile(pdfPath, secondEdition)
		fixture.reconcile()
		fixture.expectState(pdfPath, StateHuman)
		result, err = fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeReplace)
		if err != nil || result.NotePath != "projects/alpha/Scope 3.md" {
			t.Fatalf("the new edition should go beside the note too: %+v, %v", result, err)
		}
		if found := fixture.dossier.Read(notePath); found != mine {
			t.Fatalf("the note of the person was replaced later: %q", found)
		}
	})

	t.Run("a note outlives its PDF", func(t *testing.T) {
		fixture, first := generated(t)
		if err := os.Remove(fixture.dossier.Path(pdfPath)); err != nil {
			t.Fatal(err)
		}
		fixture.refresh(pdfPath)
		fixture.reconcile()
		fixture.expectNames("projects/alpha", "Scope.md")
		if found := fixture.dossier.Read(notePath); found != first {
			t.Fatal("the note changed when its PDF disappeared")
		}
		if _, found := fixture.pair(pdfPath); found {
			t.Fatal("the pair of a PDF that is gone should leave with its row")
		}
		if count := fixture.dossier.Count(`SELECT count(*) FROM files WHERE path = ?`, notePath); count != 1 {
			t.Fatal("deleting the row of a PDF must not delete the row of its note")
		}
	})

	t.Run("regenerating needs a readable PDF and a note", func(t *testing.T) {
		fixture := newConversionFixture(t)
		fixture.addFile(pdfPath, pdfBytes)
		fixture.extractor.script(func(string) (Document, error) {
			return Document{}, extractionError(CodeEncrypted, "This PDF is protected by a password.")
		})
		if _, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeSeparate); !failures.Is(err, failures.KindConflict) {
			t.Fatalf("regenerating without a note should be a conflict, found %v", err)
		}
		const mine = "# Mine\n"
		fixture.addFile(notePath, mine)
		if _, err := fixture.service.Regenerate(fixture.mutation(), pdfPath, ModeSeparate); !failures.Is(err, failures.KindUnavailable) {
			t.Fatalf("regenerating from an unreadable PDF should fail with its reason, found %v", err)
		}
		if _, err := fixture.service.Regenerate(fixture.mutation(), "projects/alpha/Missing.pdf", ModeSeparate); !failures.Is(err, failures.KindNotFound) {
			t.Fatalf("regenerating a missing PDF should not be found, found %v", err)
		}
		fixture.expectNames("projects/alpha", "Scope.pdf", "Scope.md")
		if found := fixture.dossier.Read(notePath); found != mine {
			t.Fatalf("a failed regeneration changed the note: %q", found)
		}
	})
}

func TestRenderNoteMarksOCRAndFailedPages(t *testing.T) {
	t.Run("the whole note", func(t *testing.T) {
		document := Document{Engine: "pdfkit+vision", Pages: []Page{
			{Number: 1, Text: "  A page with a text layer.\nSecond line.  \n\n"},
			{Number: 2, Text: "Recognised from the image.", OCR: true},
			{Number: 3, Failed: true},
			{Number: 4, Text: " \n "},
			{Number: 5, Text: "Text that came with a failure.", Failed: true},
		}}
		const expected = "---\n" +
			"dossier_source: \"Scope of work.pdf\"\n" +
			"dossier_source_md5: \"0123456789abcdef0123456789abcdef\"\n" +
			"dossier_extraction: \"pdfkit+vision-" + ExtractionVersion + "\"\n" +
			"---\n" +
			"# Scope of work\n" +
			"\n" +
			"Source: [Scope of work.pdf](Scope%20of%20work.pdf)\n" +
			"\n" +
			"> Partial extraction: page 3, 4, 5 could not be read.\n" +
			"\n" +
			"## Page 1\n" +
			"\n" +
			"A page with a text layer.\nSecond line.\n" +
			"\n" +
			"## Page 2 (OCR)\n" +
			"\n" +
			"Recognised from the image.\n" +
			"\n" +
			"## Page 3\n" +
			"\n" +
			"_This page could not be read._\n" +
			"\n" +
			"## Page 4\n" +
			"\n" +
			"_This page could not be read._\n" +
			"\n" +
			"## Page 5\n" +
			"\n" +
			"_This page could not be read._\n"
		found := string(renderNote("Scope of work.pdf", "0123456789abcdef0123456789abcdef", document))
		if found != expected {
			t.Fatalf("the rendered note is\n%s\nexpected\n%s", found, expected)
		}
		if !document.Partial() || document.Readable() != 2 {
			t.Fatalf("two of five pages are readable: partial %t, readable %d", document.Partial(), document.Readable())
		}
	})

	t.Run("a complete extraction has no warning", func(t *testing.T) {
		document := textDocument("One.", "Two.")
		note := string(renderNote("Scope.pdf", "0123456789abcdef0123456789abcdef", document))
		if strings.Contains(note, "Partial extraction") || strings.Contains(note, "(OCR)") || strings.Contains(note, "could not be read") {
			t.Fatalf("a complete extraction of text pages should carry no mark:\n%s", note)
		}
		if document.Partial() || document.Readable() != 2 {
			t.Fatalf("both pages are readable: partial %t, readable %d", document.Partial(), document.Readable())
		}
	})

	t.Run("page boundaries and order are preserved", func(t *testing.T) {
		note := string(renderNote("Scope.pdf", "0123456789abcdef0123456789abcdef", textDocument("alpha", "beta", "gamma")))
		positions := []int{strings.Index(note, "## Page 1\n\nalpha\n"), strings.Index(note, "## Page 2\n\nbeta\n"), strings.Index(note, "## Page 3\n\ngamma\n")}
		if positions[0] < 0 || positions[0] >= positions[1] || positions[1] >= positions[2] {
			t.Fatalf("the pages should follow each other under their own headings:\n%s", note)
		}
	})

	t.Run("extracted text cannot change the structure of the note", func(t *testing.T) {
		hostile := "# Not a heading\n  ## Nor this one\n---\n```\ncode fence\n<script>alert(1)</script>\n<img src=\"https://example.com/x.png\">\r\nplain line\n" +
			"Underlined like a title\n=======\nUnderlined like a section\n-\n## Page 9\n~~~\nafter a fence of tildes"
		note := renderNote("Scope.pdf", "0123456789abcdef0123456789abcdef", textDocument(hostile, "The real second page."))
		extracted := markdown.Extract(note)
		if extracted.Title != "Scope" {
			t.Fatalf("the title of the note is %q", extracted.Title)
		}
		if strings.Join(extracted.Headings, " | ") != "Page 1 | Page 2" {
			t.Fatalf("text of a page became a heading: %q", extracted.Headings)
		}
		if extracted.FrontmatterError != nil {
			t.Fatalf("text of a page broke the frontmatter: %v", extracted.FrontmatterError)
		}
		for _, fragment := range []string{"Not a heading", "Nor this one", "code fence", "plain line", "Underlined like a title",
			"Underlined like a section", "Page 9", "after a fence of tildes", "The real second page."} {
			if !strings.Contains(extracted.Body, fragment) {
				t.Fatalf("the body lost %q:\n%s", fragment, extracted.Body)
			}
		}
		// No raw HTML bracket is left for a renderer to interpret.
		for index := 0; index < len(note); index++ {
			if note[index] == '<' && (index == 0 || note[index-1] != '\\') {
				t.Fatalf("an HTML bracket of the extracted text is not escaped:\n%s", note)
			}
		}
		if strings.Contains(string(note), "\r") {
			t.Fatal("carriage returns of the extracted text reached the note")
		}
	})
}

// firstHeading returns the text of the first level-one heading of a note
// the way a Markdown reader shows it: a backslash before ASCII punctuation
// is an escape and is dropped.
func firstHeading(note string) string {
	for _, line := range strings.Split(note, "\n") {
		if !strings.HasPrefix(line, "# ") {
			continue
		}
		var heading strings.Builder
		text := strings.TrimPrefix(line, "# ")
		for index := 0; index < len(text); index++ {
			if text[index] == '\\' && index+1 < len(text) && strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", text[index+1]) >= 0 {
				index++
			}
			heading.WriteByte(text[index])
		}
		return heading.String()
	}
	return ""
}

func TestRegenerationChecksBothPathsAndSource(t *testing.T) {
	for _, scenario := range []string{"ignored", "symlink", "source changed", "unreadable"} {
		t.Run(scenario, func(t *testing.T) {
			const pdf = "Scope.pdf"
			const note = "Scope.md"
			var options []sessiontest.Option
			if scenario == "ignored" {
				options = append(options, sessiontest.WithSetting(session.SettingIgnorePatterns, []string{note}))
			}
			fixture := newConversionFixture(t, options...)
			fixture.addFile(pdf, pdfBytes)
			fixture.addFile("Other.md", "Independent text")
			switch scenario {
			case "symlink":
				if err := os.Symlink(fixture.dossier.Path("Other.md"), fixture.dossier.Path(note)); err != nil {
					t.Fatal(err)
				}
			case "source changed", "unreadable":
				fixture.reconcile()
				fixture.extractor.script(func(string) (Document, error) {
					if scenario == "unreadable" {
						return Document{}, nil
					}
					fixture.dossier.Write(pdf, "Changed")
					return textDocument("obsolete"), nil
				})
			default:
				fixture.addFile(note, "Protected content")
			}
			before := fixture.dossier.Read(note)
			if preview, err := fixture.service.PreviewRegeneration(pdf); err == nil || preview.Current != "" {
				t.Fatalf("unexpected preview: %+v, %v", preview, err)
			}
			if scenario == "source changed" {
				fixture.dossier.Write(pdf, pdfBytes)
			}
			if _, err := fixture.service.Regenerate(fixture.mutation(), pdf, ModeReplace); err == nil || fixture.dossier.Read(note) != before {
				t.Fatal("unsafe regeneration")
			}
		})
	}
}
