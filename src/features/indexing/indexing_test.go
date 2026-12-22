package indexing

import (
	"dossier/src/shared/database"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

func TestA10ScanFindsChangesByPathAndDigest(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	const (
		budgetBefore = "# Budget\n\nThe total is 1000 dollars.\n"
		budgetAfter  = "# Budget\n\nThe total is 9999 dollars.\n"
		original     = "# Original\n\nThe same bytes twice.\n"
	)
	dossier.Write("projects/alpha/index.md", "# Alpha\n\nThe homepage.\n")
	budgetFile := dossier.Write("projects/alpha/budget.md", budgetBefore)
	dossier.Write("projects/alpha/retired.md", "# Retired\n\nGoing away soon.\n")
	dossier.Write("projects/alpha/original.md", original)
	dossier.Write("projects/alpha/untouched.txt", "plain text\n")

	first := fixture.fullScan()
	fixture.expectComplete(first)
	fixture.expectCounters(first, counters{scanned: 5, added: 5})
	budgetRow := fixture.indexed("projects/alpha/budget.md")
	retiredRow := fixture.indexed("projects/alpha/retired.md")
	originalRow := fixture.indexed("projects/alpha/original.md")
	untouchedRow := fixture.indexed("projects/alpha/untouched.txt")
	if budgetRow.md5 != digestOf(budgetBefore) {
		t.Fatalf("the digest of budget.md is %q, expected the MD5 of its bytes %q", budgetRow.md5, digestOf(budgetBefore))
	}

	// Add a file.
	dossier.Write("projects/alpha/added.md", "# Added\n")
	// Modify a file without changing its length, and restore its
	// modification time: only the bytes tell.
	stat, err := os.Stat(budgetFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(budgetAfter) != len(budgetBefore) {
		t.Fatal("the edit must keep the length of the file")
	}
	if err := os.WriteFile(budgetFile, []byte(budgetAfter), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(budgetFile, stat.ModTime(), stat.ModTime()); err != nil {
		t.Fatal(err)
	}
	restored, err := os.Stat(budgetFile)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Size() != budgetRow.size || restored.ModTime().UnixNano() != budgetRow.mtime {
		t.Fatalf("the edit should be invisible to stat: size %d and time %d, indexed %d and %d",
			restored.Size(), restored.ModTime().UnixNano(), budgetRow.size, budgetRow.mtime)
	}
	// Remove a file.
	fixture.remove("projects/alpha/retired.md")
	// Duplicate another, beside it and in another folder.
	dossier.Write("projects/alpha/original copy.md", original)
	dossier.Write("projects/beta/original.md", original)

	dossier.Events.Reset()
	second := fixture.fullScan()
	fixture.expectComplete(second)
	fixture.expectCounters(second, counters{scanned: 7, added: 3, changed: 1, unchanged: 3, removed: 1})
	fixture.expectIndexedPaths(
		"projects/alpha/added.md", "projects/alpha/budget.md", "projects/alpha/index.md", "projects/alpha/original copy.md",
		"projects/alpha/original.md", "projects/alpha/untouched.txt", "projects/beta/original.md",
	)

	// The same-length edit was found by its digest; the row kept its identity.
	changedRow := fixture.indexed("projects/alpha/budget.md")
	if changedRow.identifier != budgetRow.identifier {
		t.Fatalf("budget.md changed identifier from %d to %d", budgetRow.identifier, changedRow.identifier)
	}
	if changedRow.md5 != digestOf(budgetAfter) {
		t.Fatalf("the digest of budget.md is %q, expected %q", changedRow.md5, digestOf(budgetAfter))
	}
	document := fixture.documentOf("projects/alpha/budget.md")
	if !strings.Contains(document.body, "9999") || strings.Contains(document.body, "1000") {
		t.Fatalf("the derived text of budget.md was not rebuilt: %q", document.body)
	}
	if document.sourceMD5 != changedRow.md5 {
		t.Fatalf("the derived text of budget.md is of digest %q, the file is %q", document.sourceMD5, changedRow.md5)
	}
	if found := fixture.matches("9999"); len(found) != 1 || found[0] != "projects/alpha/budget.md" {
		t.Fatalf("searching the new text found %v", found)
	}
	if found := fixture.matches("1000"); len(found) != 0 {
		t.Fatalf("the old text is still searchable in %v", found)
	}

	// Only the missing row left, with its derived text.
	fixture.expectNotIndexed("projects/alpha/retired.md")
	if _, found := fixture.document(retiredRow.identifier); found {
		t.Fatal("the derived text of the removed file is still there")
	}

	// Identical bytes at distinct paths stay distinct rows.
	duplicates := map[int64]bool{originalRow.identifier: true}
	for _, path := range []string{"projects/alpha/original.md", "projects/alpha/original copy.md", "projects/beta/original.md"} {
		row := fixture.indexed(path)
		if row.md5 != digestOf(original) {
			t.Fatalf("the digest of %s is %q, expected %q", path, row.md5, digestOf(original))
		}
		duplicates[row.identifier] = true
	}
	if len(duplicates) != 3 {
		t.Fatalf("three paths with the same bytes must be three rows, found identifiers %v", duplicates)
	}
	if row := fixture.indexed("projects/alpha/original.md"); row != originalRow {
		t.Fatalf("the duplicated file changed its row:\n before %+v\n after  %+v", originalRow, row)
	}
	if row := fixture.indexed("projects/alpha/untouched.txt"); row != untouchedRow {
		t.Fatalf("an unchanged file changed its row:\n before %+v\n after  %+v", untouchedRow, row)
	}

	// The window is told what changed.
	events := fixture.treeEvents()
	if len(events) != 1 {
		t.Fatalf("expected one tree change for the run, found %+v", events)
	}
	if len(events[0].Files) != 1 || events[0].Files[0] != "projects/alpha/budget.md" {
		t.Fatalf("the changed files of the run are %v", events[0].Files)
	}
	for _, folder := range []string{"projects/alpha", "projects"} {
		if !contains(events[0].Folders, folder) {
			t.Fatalf("the changed folders %v should hold %q", events[0].Folders, folder)
		}
	}

	// The summary of the run is kept.
	summary := tableRows(t, dossier.Session.Catalog, `SELECT scope, state, scanned, added, changed, metadata_only, unchanged,
		removed, skipped, unavailable, failed FROM scan_runs WHERE id = ?`, second.RunID)
	if len(summary) != 1 || summary[0] != "full | complete | 7 | 3 | 1 | 0 | 3 | 1 | 0 | 0 | 0" {
		t.Fatalf("the recorded summary of the run is %v", summary)
	}
}

func TestQuickScanTrustsStatAndFullScanVerifiesBytes(t *testing.T) {
	fixture := newScanFixture(t)
	const (
		before = "The door is open.\n"
		after  = "The door is shut.\n"
	)
	file := fixture.dossier.Write("projects/alpha/door.txt", before)
	fixture.expectComplete(fixture.fullScan())
	stat, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, stat.ModTime(), stat.ModTime()); err != nil {
		t.Fatal(err)
	}

	quick := fixture.quickScan()
	fixture.expectCounters(quick, counters{scanned: 1, unchanged: 1})
	if row := fixture.indexed("projects/alpha/door.txt"); row.md5 != digestOf(before) {
		t.Fatalf("the quick scan read the bytes again: digest %q", row.md5)
	}

	full := fixture.fullScan()
	fixture.expectCounters(full, counters{scanned: 1, changed: 1})
	if row := fixture.indexed("projects/alpha/door.txt"); row.md5 != digestOf(after) {
		t.Fatalf("the explicit scan must compute the MD5 from bytes: digest %q, expected %q", row.md5, digestOf(after))
	}
}

func TestA11PartialScanNeverDeletes(t *testing.T) {
	skipWithoutPermissions(t)
	cases := []struct {
		name string
		mode os.FileMode
		// listed tells the folder itself can still be listed.
		listed bool
	}{
		{name: "a branch that cannot be listed", mode: 0},
		{name: "a branch whose entries cannot be read", mode: 0o444, listed: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newScanFixture(t)
			dossier := fixture.dossier
			dossier.Write("projects/alpha/index.md", "# Alpha\n")
			dossier.Write("projects/alpha/gone.md", "# Gone\n")
			dossier.Write("projects/beta/index.md", "# Beta\n")
			dossier.Write("projects/beta/notes.md", "# Notes\n\nKept behind the door.\n")
			dossier.Write("projects/beta/deep/more.md", "# More\n")
			first := fixture.fullScan()
			fixture.expectComplete(first)
			before := fixture.indexedPaths()

			// One file really is gone, one is new, and one branch is denied.
			fixture.remove("projects/alpha/gone.md")
			dossier.Write("projects/alpha/new.md", "# New\n")
			restore := fixture.restrict("projects/beta", testCase.mode, 0o755)

			partial := fixture.fullScan()
			fixture.expectPartial(partial, "partial")
			if partial.State != StateAttention {
				t.Fatalf("the index should need attention, state %q", partial.State)
			}
			if partial.Skipped == 0 {
				t.Fatalf("the run should report what it skipped: %+v", partial)
			}
			if !testCase.listed {
				if !hasFailure(partial, "projects/beta", string(failures.KindUnavailable)) {
					t.Fatalf("the denied folder should be listed with the failures: %+v", partial.Failures)
				}
			}
			if !partial.LastCompleteAt.Equal(first.LastCompleteAt) {
				t.Fatalf("a partial run moved the last complete time from %s to %s", first.LastCompleteAt, partial.LastCompleteAt)
			}
			// Nothing left the index: neither the denied branch nor the file
			// that is really gone. The new file is in.
			fixture.expectIndexedPaths(append(append([]string{}, before...), "projects/alpha/new.md")...)
			if found := fixture.matches("door"); len(found) != 1 {
				t.Fatalf("the text of the denied branch should stay searchable, found %v", found)
			}

			// Retry converges once the branch can be read again.
			restore()
			retry := fixture.fullScan()
			fixture.expectComplete(retry)
			if retry.Removed != 1 {
				t.Fatalf("the retry should remove the one missing row, removed %d", retry.Removed)
			}
			fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/new.md", "projects/beta/index.md",
				"projects/beta/notes.md", "projects/beta/deep/more.md")
			if !retry.LastCompleteAt.After(first.LastCompleteAt) {
				t.Fatalf("the complete retry should move the last complete time: %s then %s", first.LastCompleteAt, retry.LastCompleteAt)
			}
		})
	}
}

func TestA11UnavailableRootNeverDeletes(t *testing.T) {
	cases := []struct {
		name string
		// replaced puts an empty folder where the dossier was.
		replaced bool
	}{
		{name: "the dossier folder goes away as the scan starts"},
		{name: "an empty folder takes the place of the dossier as the scan starts", replaced: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newScanFixture(t)
			dossier := fixture.dossier
			dossier.Write("projects/alpha/index.md", "# Alpha\n")
			dossier.Write("projects/alpha/notes.md", "# Notes\n")
			dossier.Write("projects/beta/index.md", "# Beta\n")
			fixture.expectComplete(fixture.fullScan())
			before := fixture.indexedPaths()
			folders := tableRows(t, dossier.Session.Catalog, `SELECT path FROM folders ORDER BY path`)

			away := dossier.Root + "-away"
			fixture.atScanStart(func() {
				if err := os.Rename(dossier.Root, away); err != nil {
					t.Errorf("moving the dossier away: %v", err)
				}
				if testCase.replaced {
					if err := os.Mkdir(dossier.Root, 0o755); err != nil {
						t.Errorf("creating the replacement folder: %v", err)
					}
				}
			})
			interrupted := fixture.fullScan()
			fixture.expectPartial(interrupted, "partial")
			if !testCase.replaced && interrupted.State != StatePaused {
				t.Fatalf("the index should be paused while the folder is away, state %q", interrupted.State)
			}
			fixture.expectIndexedPaths(before...)
			if found := tableRows(t, dossier.Session.Catalog, `SELECT path FROM folders ORDER BY path`); strings.Join(found, "\n") != strings.Join(folders, "\n") {
				t.Fatalf("folder rows left the index:\n found    %v\n expected %v", found, folders)
			}

			// The dossier comes back: the retry converges without a sweep.
			if testCase.replaced {
				if err := os.Remove(dossier.Root); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(away, dossier.Root); err != nil {
				t.Fatal(err)
			}
			retry := fixture.fullScan()
			fixture.expectComplete(retry)
			fixture.expectCounters(retry, counters{scanned: 3, unchanged: 3})
			fixture.expectIndexedPaths(before...)
		})
	}
}

func TestA11OfflineRootRefusesReindexAndKeepsTheIndex(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")
	dossier.Write("projects/alpha/notes.md", "# Notes\n")
	fixture.expectComplete(fixture.fullScan())
	before := fixture.indexedPaths()

	away := dossier.Root + "-away"
	if err := os.Rename(dossier.Root, away); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(away, dossier.Root) })

	status, err := fixture.service.StartScan()
	if !failures.Is(err, failures.KindRootOffline) {
		t.Fatalf("Re-index of an unreachable dossier should fail with %s, found %v", failures.KindRootOffline, err)
	}
	if status.State != StatePaused {
		t.Fatalf("the index should be paused, state %q", status.State)
	}
	// The scan that runs by itself, as after dropped watcher events, sees
	// nothing: that is not a mass deletion.
	quick := fixture.quickScan()
	fixture.expectPartial(quick, "partial")
	fixture.expectIndexedPaths(before...)

	if err := os.Rename(away, dossier.Root); err != nil {
		t.Fatal(err)
	}
	fixture.expectComplete(fixture.fullScan())
	fixture.expectIndexedPaths(before...)
}

func TestA11ChangedRulesDuringScanSkipDeletion(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")
	dossier.Write("projects/alpha/gone.md", "# Gone\n")
	fixture.expectComplete(fixture.fullScan())
	fixture.remove("projects/alpha/gone.md")

	// The settings are saved again while the scan runs: its view of what is
	// eligible is no longer the one in force.
	fixture.beforeDeletion(func() { dossier.Session.Reload() })
	partial := fixture.fullScan()
	fixture.expectPartial(partial, "partial")
	fixture.indexed("projects/alpha/gone.md")

	fixture.publisher.setHook(nil)
	retry := fixture.fullScan()
	fixture.expectComplete(retry)
	fixture.expectIndexedPaths("projects/alpha/index.md")
}

func TestCancelSkipsDeletion(t *testing.T) {
	cases := []struct {
		name string
		// afterWalk cancels once everything was walked and written, right
		// before the deletion phase; otherwise before the walk.
		afterWalk bool
	}{
		{name: "cancelled before the walk"},
		{name: "cancelled after the walk, before the deletion phase", afterWalk: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newScanFixture(t)
			dossier := fixture.dossier
			dossier.Write("projects/alpha/index.md", "# Alpha\n")
			dossier.Write("projects/alpha/gone.md", "# Gone\n")
			dossier.Write("projects/beta/index.md", "# Beta\n")
			first := fixture.fullScan()
			fixture.expectComplete(first)
			sidecarCalls := len(fixture.sidecars.recorded())
			conversions := fixture.converter.reconciled.Load()

			fixture.remove("projects/alpha/gone.md")
			fixture.remove("projects/beta")
			dossier.Write("projects/alpha/new.md", "# New\n")

			cancel := func() {
				if status := fixture.service.CancelScan(); status.State != StateScanning {
					t.Errorf("the scan should still be the one in progress when it is cancelled, state %q", status.State)
				}
			}
			if testCase.afterWalk {
				fixture.beforeDeletion(cancel)
			} else {
				fixture.atScanStart(cancel)
			}
			cancelled := fixture.fullScan()
			fixture.expectPartial(cancelled, "cancelled")
			if !strings.Contains(strings.ToLower(cancelled.Message), "cancel") {
				t.Fatalf("the summary should say the scan was cancelled: %q", cancelled.Message)
			}
			if cancelled.State != StateAttention {
				t.Fatalf("a cancelled scan must not look clean, state %q", cancelled.State)
			}
			if !testCase.afterWalk && cancelled.Scanned != 0 {
				t.Fatalf("a scan cancelled before the walk started new work: scanned %d", cancelled.Scanned)
			}
			// The rows of the missing file and of the missing folder stay.
			fixture.indexed("projects/alpha/gone.md")
			fixture.indexed("projects/beta/index.md")
			if count := dossier.Count(`SELECT count(*) FROM folders WHERE path = 'projects/beta'`); count != 1 {
				t.Fatalf("the row of the missing folder left the index during a cancelled scan")
			}
			if !cancelled.LastCompleteAt.Equal(first.LastCompleteAt) {
				t.Fatal("a cancelled scan moved the last complete time")
			}
			// A cancelled scan starts no follow-up work.
			if len(fixture.sidecars.recorded()) != sidecarCalls || fixture.converter.reconciled.Load() != conversions {
				t.Fatal("a cancelled scan handed work to the other features")
			}

			fixture.publisher.setHook(nil)
			retry := fixture.fullScan()
			fixture.expectComplete(retry)
			if retry.Removed != 2 {
				t.Fatalf("the retry should remove the two missing rows, removed %d", retry.Removed)
			}
			fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/new.md")
			if count := dossier.Count(`SELECT count(*) FROM folders WHERE path = 'projects/beta'`); count != 0 {
				t.Fatal("the row of the missing folder should leave the index with a complete scan")
			}
		})
	}
}

func TestQuiescentRescanChangesNothing(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "---\ntags: [finance]\n---\n# Alpha\n\nSee [[budget]] and [the plan](plans/plan.md).\n")
	dossier.Write("projects/alpha/budget.md", "# Budget\n\n## Totals\n\nNumbers.\n")
	dossier.Write("projects/alpha/plans/plan.md", "# Plan\n\nSee [[missing note]].\n")
	dossier.Write("projects/alpha/plans/table.csv", "name,amount\nrent,1200\n")
	dossier.Write("projects/alpha/plans/scan.pdf", "%PDF-1.4 not really a document\n")
	dossier.Write("projects/alpha/picture.png", "\x89PNG\r\n\x1a\n\x00\x00binary")
	dossier.Write("reference/readme.txt", "plain text\n")
	if _, err := dossier.Session.Catalog.Exec(`INSERT INTO tags (id, key, label, color) VALUES ('tag-finance', 'finance', 'Finance', '#087565')`); err != nil {
		t.Fatal(err)
	}
	const files = 7

	first := fixture.fullScan()
	fixture.expectComplete(first)
	fixture.expectCounters(first, counters{scanned: files, added: files})

	snapshot := func() map[string][]string {
		catalog, local := dossier.Session.Catalog, dossier.Session.Local
		return map[string][]string{
			"files":            tableRows(t, catalog, `SELECT * FROM files ORDER BY id`),
			"folders":          tableRows(t, catalog, `SELECT * FROM folders ORDER BY path_key`),
			"links":            tableRows(t, catalog, `SELECT * FROM links ORDER BY source_id, ordinal`),
			"file_tags":        tableRows(t, catalog, `SELECT * FROM file_tags ORDER BY file_id, tag_id`),
			"search_documents": tableRows(t, fixture.dossier.Session.Index, `SELECT rowid, title, headings, body, source_md5, parser_version FROM search_documents ORDER BY rowid`),
			"coverage":         tableRows(t, local, `SELECT * FROM coverage ORDER BY path_key`),
			"jobs":             tableRows(t, local, `SELECT * FROM jobs ORDER BY id`),
		}
	}
	before := snapshot()
	if len(before["files"]) != files || len(before["links"]) != 3 || len(before["file_tags"]) != 1 || len(before["search_documents"]) != 5 {
		t.Fatalf("the first scan did not build what the test relies on: %d files, %d links, %d tags, %d documents",
			len(before["files"]), len(before["links"]), len(before["file_tags"]), len(before["search_documents"]))
	}

	scans := []struct {
		scope string
		run   func() Status
	}{
		{ScopeFull, fixture.fullScan},
		{ScopeQuick, fixture.quickScan},
		{ScopeFull, fixture.fullScan},
	}
	for _, scan := range scans {
		dossier.Events.Reset()
		publications := fixture.publications.Load()
		again := scan.run()
		if again.Scope != scan.scope {
			t.Fatalf("the run has scope %q, expected %q", again.Scope, scan.scope)
		}
		fixture.expectComplete(again)
		fixture.expectCounters(again, counters{scanned: files, unchanged: files})
		after := snapshot()
		for table, rows := range before {
			if strings.Join(after[table], "\n") != strings.Join(rows, "\n") {
				t.Fatalf("a %s scan of a quiescent tree changed %s:\n before %v\n after  %v", scan.scope, table, rows, after[table])
			}
		}
		if events := fixture.treeEvents(); len(events) != 0 {
			t.Fatalf("a %s scan of a quiescent tree announced changes: %+v", scan.scope, events)
		}
		if fixture.publications.Load() != publications {
			t.Fatalf("a %s scan of a quiescent tree asked for a publication of the catalog", scan.scope)
		}
	}
	// Scan accounting is the one thing that grows.
	if runs := dossier.Count(`SELECT count(*) FROM scan_runs WHERE state = 'complete'`); runs != 4 {
		t.Fatalf("expected the summaries of 4 complete runs, found %d", runs)
	}
}

func TestTouchedFileRefreshesStatFieldsWithoutReparsing(t *testing.T) {
	for _, scope := range []string{ScopeFull, ScopeQuick} {
		t.Run(scope, func(t *testing.T) {
			fixture := newScanFixture(t)
			file := fixture.dossier.Write("projects/alpha/notes.md", "# Notes\n\nSame bytes.\n")
			fixture.expectComplete(fixture.fullScan())
			before := fixture.indexed("projects/alpha/notes.md")
			document := fixture.documentOf("projects/alpha/notes.md")

			later := time.Unix(0, before.mtime).Add(90 * time.Minute)
			if err := os.Chtimes(file, later, later); err != nil {
				t.Fatal(err)
			}
			fixture.dossier.Events.Reset()
			var touched Status
			if scope == ScopeFull {
				touched = fixture.fullScan()
			} else {
				touched = fixture.quickScan()
			}
			fixture.expectComplete(touched)
			fixture.expectCounters(touched, counters{scanned: 1, metadataOnly: 1})
			after := fixture.indexed("projects/alpha/notes.md")
			if after.mtime != later.UnixNano() {
				t.Fatalf("the modification time of the row is %d, expected %d", after.mtime, later.UnixNano())
			}
			if after.identifier != before.identifier || after.md5 != before.md5 || after.indexedAt != before.indexedAt {
				t.Fatalf("a touched file was indexed again:\n before %+v\n after  %+v", before, after)
			}
			if found := fixture.documentOf("projects/alpha/notes.md"); found != document {
				t.Fatalf("the derived text of a touched file changed: %+v", found)
			}
			if events := fixture.treeEvents(); len(events) != 0 {
				t.Fatalf("a touched file is not a change of the tree: %+v", events)
			}
		})
	}
}

func TestExternalRenameKeepsIdentifier(t *testing.T) {
	seed := func(t *testing.T) (*scanFixture, indexedFile) {
		fixture := newScanFixture(t)
		fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n\nRead the [[draft]] first.\n")
		fixture.dossier.Write("projects/alpha/draft.md", "# Draft\n\nA unique sentence about herons.\n")
		fixture.dossier.Write("projects/beta/index.md", "# Beta\n")
		fixture.expectComplete(fixture.fullScan())
		draft := fixture.indexed("projects/alpha/draft.md")
		if target := fixture.linkTarget("projects/alpha/index.md", 0); target != draft.identifier {
			t.Fatalf("the link of the homepage should target the draft %d, found %d", draft.identifier, target)
		}
		return fixture, draft
	}
	expectSameFile := func(t *testing.T, fixture *scanFixture, draft indexedFile, newPath string, name string) {
		t.Helper()
		moved := fixture.indexed(newPath)
		if moved.identifier != draft.identifier {
			t.Fatalf("the renamed file has identifier %d, expected to keep %d", moved.identifier, draft.identifier)
		}
		if moved.path != newPath || moved.name != name || moved.extension != "md" {
			t.Fatalf("the row was not rewritten to the new path: %+v", moved)
		}
		if moved.md5 != draft.md5 || moved.indexedAt != draft.indexedAt {
			t.Fatalf("a rename is not a change of content:\n before %+v\n after  %+v", draft, moved)
		}
		var folderPath string
		if err := fixture.dossier.Session.Catalog.QueryRow(`SELECT path FROM folders WHERE id = ?`, moved.folderID).Scan(&folderPath); err != nil {
			t.Fatal(err)
		}
		if folderPath != parentOf(newPath) {
			t.Fatalf("the row sits in folder %q, expected %q", folderPath, parentOf(newPath))
		}
		// What was proven about the file follows it: the inbound link and
		// the derived text.
		if target := fixture.linkTarget("projects/alpha/index.md", 0); target != draft.identifier {
			t.Fatalf("the inbound link lost its target, found %d", target)
		}
		if found := fixture.matches("herons"); len(found) != 1 || found[0] != newPath {
			t.Fatalf("searching the text of the renamed file found %v", found)
		}
		if count := fixture.dossier.Count(`SELECT count(*) FROM files`); count != 3 {
			t.Fatalf("a rename must leave one row per file, found %d rows: %v", count, fixture.indexedPaths())
		}
		if orphans := fixture.orphanDocuments(); len(orphans) != 0 {
			t.Fatalf("derived text without a file row: %v", orphans)
		}
	}

	t.Run("renamed beside itself", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.rename("projects/alpha/draft.md", "projects/alpha/final.md")
		renamed := fixture.fullScan()
		fixture.expectComplete(renamed)
		if renamed.Removed != 0 {
			t.Fatalf("a rename is not a removal, removed %d", renamed.Removed)
		}
		fixture.expectNotIndexed("projects/alpha/draft.md")
		expectSameFile(t, fixture, draft, "projects/alpha/final.md", "final.md")
	})

	t.Run("moved to another folder", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.rename("projects/alpha/draft.md", "projects/beta/archive/Draft of March.md")
		fixture.expectComplete(fixture.fullScan())
		fixture.expectNotIndexed("projects/alpha/draft.md")
		expectSameFile(t, fixture, draft, "projects/beta/archive/Draft of March.md", "Draft of March.md")
	})

	t.Run("renamed between two watcher passes", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.rename("projects/alpha/draft.md", "projects/alpha/final.md")
		fixture.changed("projects/alpha/draft.md", "projects/alpha/final.md")
		fixture.expectNotIndexed("projects/alpha/draft.md")
		expectSameFile(t, fixture, draft, "projects/alpha/final.md", "final.md")
	})

	t.Run("renamed by case only", func(t *testing.T) {
		fixture, draft := seed(t)
		// Through a third name, as the Finder does on a volume that does
		// not tell the two spellings apart.
		fixture.rename("projects/alpha/draft.md", "projects/alpha/draft.renaming")
		fixture.rename("projects/alpha/draft.renaming", "projects/alpha/DRAFT.md")
		fixture.expectComplete(fixture.fullScan())
		expectSameFile(t, fixture, draft, "projects/alpha/DRAFT.md", "DRAFT.md")
	})

	t.Run("renamed and edited is an add and a remove", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.rename("projects/alpha/draft.md", "projects/alpha/final.md")
		fixture.dossier.Write("projects/alpha/final.md", "# Final\n\nRewritten.\n")
		edited := fixture.fullScan()
		fixture.expectComplete(edited)
		if edited.Removed != 1 || edited.Added != 1 {
			t.Fatalf("expected one row added and one removed, found %d and %d", edited.Added, edited.Removed)
		}
		if final := fixture.indexed("projects/alpha/final.md"); final.identifier == draft.identifier {
			t.Fatal("different bytes under another name are not proven to be the same file")
		}
		fixture.expectNotIndexed("projects/alpha/draft.md")
	})

	t.Run("copied then deleted is an add and a remove", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.dossier.Write("projects/alpha/final.md", fixture.dossier.Read("projects/alpha/draft.md"))
		fixture.remove("projects/alpha/draft.md")
		fixture.expectComplete(fixture.fullScan())
		if final := fixture.indexed("projects/alpha/final.md"); final.identifier == draft.identifier {
			t.Fatal("the same bytes in another file are not proven to be the same file")
		}
		fixture.expectNotIndexed("projects/alpha/draft.md")
	})

	t.Run("two candidates for one missing file reconnect nothing", func(t *testing.T) {
		fixture, draft := seed(t)
		fixture.rename("projects/alpha/draft.md", "projects/alpha/first.md")
		if err := os.Link(fixture.dossier.Path("projects/alpha/first.md"), fixture.dossier.Path("projects/alpha/second.md")); err != nil {
			t.Skipf("hard links are not available here: %v", err)
		}
		ambiguous := fixture.fullScan()
		fixture.expectComplete(ambiguous)
		for _, path := range []string{"projects/alpha/first.md", "projects/alpha/second.md"} {
			if row := fixture.indexed(path); row.identifier == draft.identifier {
				t.Fatalf("%s took the identity of the missing file although another candidate exists", path)
			}
		}
		fixture.expectNotIndexed("projects/alpha/draft.md")
		if ambiguous.Removed != 1 {
			t.Fatalf("the missing row should be removed, removed %d", ambiguous.Removed)
		}
	})
}

func TestRenamedFolderByCaseTakesTheNewSpelling(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/notes.md", "# Notes\n")
	fixture.expectComplete(fixture.fullScan())
	before := fixture.indexed("projects/alpha/notes.md")
	if fixture.dossier.Session.CaseSensitive {
		t.Skip("on a volume that tells case apart this is a move to another folder")
	}
	fixture.rename("projects/alpha", "projects/alpha-renaming")
	fixture.rename("projects/alpha-renaming", "projects/Alpha")

	fixture.expectComplete(fixture.fullScan())
	after := fixture.indexed("projects/Alpha/notes.md")
	if after.identifier != before.identifier || after.path != "projects/Alpha/notes.md" {
		t.Fatalf("the file under the renamed folder should keep its row and take the new spelling: %+v", after)
	}
	if folders := tableRows(t, fixture.dossier.Session.Catalog, `SELECT path FROM folders WHERE path <> '' ORDER BY path`); strings.Join(folders, ",") != "projects,projects/Alpha" {
		t.Fatalf("the folder rows should hold the spelling of the disk, found %v", folders)
	}
}

func TestWatcherPassIndexesChangedFolder(t *testing.T) {
	seed := func(t *testing.T, options ...sessiontest.Option) *scanFixture {
		fixture := newScanFixture(t, options...)
		fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
		fixture.dossier.Write("projects/alpha/notes.md", "# Notes\n\nAbout otters.\n")
		fixture.dossier.Write("projects/beta/index.md", "# Beta\n")
		fixture.expectComplete(fixture.fullScan())
		fixture.dossier.Events.Reset()
		return fixture
	}

	t.Run("a new note is indexed with its text", func(t *testing.T) {
		fixture := seed(t)
		publications := fixture.publications.Load()
		conversions := fixture.converter.reconciled.Load()
		fixture.dossier.Write("projects/alpha/meeting.md", "# Meeting\n\nAbout badgers.\n")
		fixture.changed("projects/alpha/meeting.md")

		row := fixture.indexed("projects/alpha/meeting.md")
		if row.title != "Meeting" || row.md5 != digestOf("# Meeting\n\nAbout badgers.\n") {
			t.Fatalf("the new note was not read: %+v", row)
		}
		if found := fixture.matches("badgers"); len(found) != 1 {
			t.Fatalf("the new note should be searchable, found %v", found)
		}
		events := fixture.treeEvents()
		if len(events) != 1 || len(events[0].Folders) != 1 || events[0].Folders[0] != "projects/alpha" {
			t.Fatalf("the window should be told the folder changed: %+v", events)
		}
		if fixture.publications.Load() != publications+1 {
			t.Fatal("the catalog should be published after a change")
		}
		// A note may be the companion a PDF was waiting for.
		if fixture.converter.reconciled.Load() != conversions+1 {
			t.Fatal("the PDF pairs should be checked after a note arrived")
		}
		calls := fixture.sidecars.recorded()
		if last := calls[len(calls)-1]; last.full || len(last.folders) != 1 || last.folders[0] != "projects/alpha" {
			t.Fatalf("the sidecars of the changed folder should be reconciled: %+v", last)
		}
		// Nothing but the pass wrote: no scan ran.
		if runs := fixture.dossier.Count(`SELECT count(*) FROM scan_runs`); runs != 1 {
			t.Fatalf("a watcher pass is not a scan, found %d runs", runs)
		}
	})

	t.Run("a saved note is read again", func(t *testing.T) {
		fixture := seed(t)
		before := fixture.indexed("projects/alpha/notes.md")
		fixture.dossier.Write("projects/alpha/notes.md", "# Notes\n\nAbout beavers and more.\n")
		fixture.changed("projects/alpha/notes.md")

		after := fixture.indexed("projects/alpha/notes.md")
		if after.identifier != before.identifier || after.md5 == before.md5 {
			t.Fatalf("the saved note should keep its row and take its new digest:\n before %+v\n after  %+v", before, after)
		}
		if found := fixture.matches("otters"); len(found) != 0 {
			t.Fatalf("the old text is still searchable in %v", found)
		}
		if found := fixture.matches("beavers"); len(found) != 1 {
			t.Fatalf("the new text should be searchable, found %v", found)
		}
		events := fixture.treeEvents()
		if len(events) != 1 || len(events[0].Files) != 1 || events[0].Files[0] != "projects/alpha/notes.md" {
			t.Fatalf("the window should be told the file changed: %+v", events)
		}
	})

	t.Run("a removed file leaves the index and its siblings stay", func(t *testing.T) {
		fixture := seed(t)
		removed := fixture.indexed("projects/alpha/notes.md")
		fixture.remove("projects/alpha/notes.md")
		fixture.changed("projects/alpha/notes.md")

		fixture.expectIndexedPaths("projects/alpha/index.md", "projects/beta/index.md")
		if _, found := fixture.document(removed.identifier); found {
			t.Fatal("the derived text of the removed file is still there")
		}
		if events := fixture.treeEvents(); len(events) != 1 || !contains(events[0].Folders, "projects/alpha") {
			t.Fatalf("the window should be told the folder changed: %+v", events)
		}
	})

	t.Run("a file that is still there is not removed on a stale event", func(t *testing.T) {
		fixture := seed(t)
		fixture.changed("projects/alpha/notes.md", "projects/alpha/never-existed.md")
		fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/notes.md", "projects/beta/index.md")
		if events := fixture.treeEvents(); len(events) != 0 {
			t.Fatalf("nothing changed, yet the window was told: %+v", events)
		}
	})

	t.Run("a new folder is indexed with everything under it", func(t *testing.T) {
		fixture := seed(t)
		fixture.dossier.Write("projects/alpha/meetings/2026/january.md", "# January\n")
		fixture.dossier.Write("projects/alpha/meetings/agenda.md", "# Agenda\n")
		fixture.changed("projects/alpha/meetings")

		fixture.indexed("projects/alpha/meetings/2026/january.md")
		fixture.indexed("projects/alpha/meetings/agenda.md")
		for _, folder := range []string{"projects/alpha/meetings", "projects/alpha/meetings/2026"} {
			if count := fixture.dossier.Count(`SELECT count(*) FROM folders WHERE path = ?`, folder); count != 1 {
				t.Fatalf("the folder %s should have a row", folder)
			}
		}
	})

	t.Run("a removed folder drops its rows", func(t *testing.T) {
		fixture := seed(t)
		fixture.dossier.Write("projects/beta/deep/inside.md", "# Inside\n")
		fixture.expectComplete(fixture.fullScan())
		fixture.remove("projects/beta")
		fixture.changed("projects/beta", "projects/beta/index.md", "projects/beta/deep/inside.md")

		fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/notes.md")
		if count := fixture.dossier.Count(`SELECT count(*) FROM folders WHERE path LIKE 'projects/beta%'`); count != 0 {
			t.Fatalf("%d rows of the removed folder are left", count)
		}
		if orphans := fixture.orphanDocuments(); len(orphans) != 0 {
			t.Fatalf("derived text without a file row: %v", orphans)
		}
	})

	t.Run("only the folders that changed are checked", func(t *testing.T) {
		fixture := seed(t)
		beta := fixture.indexed("projects/beta/index.md")
		fixture.dossier.Write("projects/beta/index.md", "# Beta\n\nChanged, but nobody said so.\n")
		fixture.dossier.Write("projects/alpha/notes.md", "# Notes\n\nChanged and reported.\n")
		fixture.changed("projects/alpha/notes.md")
		if row := fixture.indexed("projects/beta/index.md"); row != beta {
			t.Fatalf("a folder without an event was checked:\n before %+v\n after  %+v", beta, row)
		}
		// The next scan catches up.
		fixture.expectCounters(fixture.quickScan(), counters{scanned: 3, changed: 1, unchanged: 2})
	})

	t.Run("a project sidecar goes to its feature and stays out of the index", func(t *testing.T) {
		fixture := seed(t)
		calls := len(fixture.sidecars.recorded())
		fixture.dossier.Write("projects/alpha/_.md", "---\nproject: Alpha\n---\n")
		fixture.changed("projects/alpha/_.md")

		recorded := fixture.sidecars.recorded()
		if len(recorded) != calls+1 {
			t.Fatalf("expected one reconciliation of the sidecars, found %d", len(recorded)-calls)
		}
		if last := recorded[len(recorded)-1]; last.full || len(last.folders) != 1 || last.folders[0] != "projects/alpha" {
			t.Fatalf("the folder of the sidecar should be reconciled: %+v", last)
		}
		fixture.expectNotIndexed("projects/alpha/_.md")
		if events := fixture.treeEvents(); len(events) != 0 {
			t.Fatalf("a sidecar is not a document of the tree: %+v", events)
		}
	})

	t.Run("an arrival in the inbox goes to intake and stays out of the index", func(t *testing.T) {
		fixture := seed(t)
		notified := fixture.intake.notified.Load()
		fixture.dossier.Write("inbox/meeting.json", `{"type":"meeting"}`)
		fixture.changed("inbox/meeting.json")
		if fixture.intake.notified.Load() != notified+1 {
			t.Fatal("intake should be told the inbox may hold new files")
		}
		fixture.expectNotIndexed("inbox/meeting.json")
		if count := fixture.dossier.Count(`SELECT count(*) FROM folders WHERE path LIKE 'inbox%'`); count != 0 {
			t.Fatal("the inbox has no place in the index")
		}
	})

	t.Run("hidden paths are left alone", func(t *testing.T) {
		fixture := seed(t, sessiontest.WithSetting(session.SettingIgnorePatterns, []string{".*", "*.tmp", "private"}))
		fixture.dossier.Write("projects/alpha/.env", "TOKEN=1\n")
		fixture.dossier.Write("projects/alpha/saving.tmp", "half\n")
		fixture.dossier.Write("projects/alpha/private/diary.md", "# Diary\n")
		fixture.dossier.Write(".git/config", "[core]\n")
		calls := len(fixture.sidecars.recorded())
		fixture.changed("projects/alpha/.env", "projects/alpha/saving.tmp", "projects/alpha/private/diary.md", ".git/config")

		fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/notes.md", "projects/beta/index.md")
		if len(fixture.sidecars.recorded()) != calls || len(fixture.treeEvents()) != 0 {
			t.Fatal("hidden paths started work")
		}
	})

	t.Run("a PDF asks for its companion", func(t *testing.T) {
		fixture := seed(t)
		conversions := fixture.converter.reconciled.Load()
		fixture.dossier.Write("projects/alpha/picture.png", "\x89PNG binary")
		fixture.changed("projects/alpha/picture.png")
		if fixture.converter.reconciled.Load() != conversions {
			t.Fatal("a picture is neither a PDF nor a note: no pair to check")
		}
		fixture.dossier.Write("projects/alpha/Scope.pdf", "%PDF-1.4\n")
		fixture.changed("projects/alpha/Scope.pdf")
		if fixture.converter.reconciled.Load() != conversions+1 {
			t.Fatal("the PDF pairs should be checked after a PDF arrived")
		}
		if row := fixture.indexed("projects/alpha/Scope.pdf"); row.extension != "pdf" || row.mime != "application/pdf" {
			t.Fatalf("the PDF row is %+v", row)
		}
	})
}

func TestChangesReportedDuringScanWaitForIt(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.dossier.Write("projects/alpha/_.md", "---\nproject: Alpha\n---\n")
	// The watcher reports a sidecar while the scan runs: one writer at a
	// time, so the pass is handed back once the scan is over.
	fixture.atScanStart(func() {
		fixture.changed("projects/alpha/_.md")
		if calls := fixture.sidecars.recorded(); len(calls) != 0 {
			t.Errorf("a pass ran beside the scan: %+v", calls)
		}
	})
	fixture.expectComplete(fixture.fullScan())
	fixture.eventually("the pass that waited has run", func() bool {
		for _, call := range fixture.sidecars.recorded() {
			if !call.full && len(call.folders) == 1 && call.folders[0] == "projects/alpha" {
				return true
			}
		}
		return false
	})
}

func TestStartScanDuringScanReturnsItsProgress(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.converter.pending.Store(4)

	var again Status
	var againError error
	fixture.atScanStart(func() { again, againError = fixture.service.StartScan() })
	started, err := fixture.service.StartScan()
	if err != nil {
		t.Fatal(err)
	}
	if againError != nil {
		t.Fatalf("pressing Re-index during a scan failed: %v", againError)
	}
	if again.RunID != started.RunID || again.State != StateScanning {
		t.Fatalf("pressing Re-index during a scan should open the existing progress: run %q state %q, started %q",
			again.RunID, again.State, started.RunID)
	}
	finished := fixture.waitForScan(started.RunID)
	fixture.expectComplete(finished)
	if finished.PDFsPending != 4 {
		t.Fatalf("the summary should show the PDFs pending, found %d", finished.PDFsPending)
	}
	if runs := fixture.dossier.Count(`SELECT count(*) FROM scan_runs`); runs != 1 {
		t.Fatalf("one scan per dossier: found %d runs", runs)
	}
}

func TestFullScanAskedDuringQuickScanFollowsIt(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.atScanStart(func() {
		if _, err := fixture.service.StartScan(); err != nil {
			t.Errorf("asking for a full scan during a quick one: %v", err)
		}
	})
	fixture.service.Rescan(fixture.dossier.Session)
	fixture.eventually("the full scan that was asked for has run", func() bool {
		return fixture.dossier.Count(`SELECT count(*) FROM scan_runs WHERE scope = 'full' AND state = 'complete'`) == 1
	})
	runs := tableRows(t, fixture.dossier.Session.Catalog, `SELECT scope, state FROM scan_runs ORDER BY started_at`)
	if strings.Join(runs, ", ") != "quick | complete, full | complete" {
		t.Fatalf("expected the quick scan then the full one, found %v", runs)
	}
}

func TestScanSummarySurvivesRestart(t *testing.T) {
	skipWithoutPermissions(t)
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.dossier.Write("projects/beta/index.md", "# Beta\n")
	complete := fixture.fullScan()
	fixture.expectComplete(complete)
	fixture.restrict("projects/beta", 0, 0o755)
	partial := fixture.fullScan()
	fixture.expectPartial(partial, "partial")

	// A run a crash left open was not complete either.
	if _, err := fixture.dossier.Session.Catalog.Exec(`INSERT INTO scan_runs (id, started_at, scope, state)
		VALUES ('crashed', '9999-01-01T00:00:00Z', 'full', 'running')`); err != nil {
		t.Fatal(err)
	}
	restarted := NewService(fixture.dossier.Holder, fixture.publisher, nil, nil, nil, nil)
	restarted.mutex.Lock()
	restarted.loadLastRun(fixture.dossier.Session)
	restarted.mutex.Unlock()
	status := restarted.Status()
	if !status.Partial || status.State != StateAttention {
		t.Fatalf("after a restart the last partial run must not look clean: %+v", status)
	}
	if countersOf(status) != countersOf(partial) || status.Scope != ScopeFull {
		t.Fatalf("the summary of the last run was not restored:\n found    %+v\n expected %+v", countersOf(status), countersOf(partial))
	}
	if status.LastCompleteAt.IsZero() || status.LastCompleteAt.Sub(complete.LastCompleteAt).Abs() > time.Second {
		t.Fatalf("the last complete time is %s, expected about %s", status.LastCompleteAt, complete.LastCompleteAt)
	}
	if state := fixture.runState("crashed"); state != "failed" {
		t.Fatalf("the run left open by a crash is %q, expected failed", state)
	}
}

func TestScanWritesInBatches(t *testing.T) {
	fixture := newScanFixture(t)
	const files = 2*batchSize + 37
	// The first note links to the last one, which is written to the index
	// in a later transaction.
	fixture.dossier.Write("projects/alpha/a-first.md", "# First\n\nSee [[z-last]].\n")
	for index := 1; index < files-1; index++ {
		fixture.dossier.Write("projects/alpha/note-"+padded(index)+".md", "# Note "+padded(index)+"\n")
	}
	fixture.dossier.Write("projects/alpha/z-last.md", "# Last\n")

	first := fixture.fullScan()
	fixture.expectComplete(first)
	fixture.expectCounters(first, counters{scanned: files, added: files})
	if count := fixture.dossier.Count(`SELECT count(*) FROM files`); count != files {
		t.Fatalf("expected %d rows, found %d", files, count)
	}
	var documents int
	if err := fixture.dossier.Session.Index.QueryRow(`SELECT count(*) FROM search_documents`).Scan(&documents); err != nil {
		t.Fatal(err)
	}
	if documents != files {
		t.Fatalf("expected %d search documents, found %d", files, documents)
	}
	if target := fixture.linkTarget("projects/alpha/a-first.md", 0); target != fixture.indexed("projects/alpha/z-last.md").identifier {
		t.Fatalf("a link to a note indexed later in the run should be resolved, target %d", target)
	}
	fixture.expectCounters(fixture.fullScan(), counters{scanned: files, unchanged: files})
}

func TestTreeChangeNamesWhatAScanFound(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.fullScan()
	events := fixture.treeEvents()
	if len(events) != 1 {
		t.Fatalf("expected one tree change for the first scan, found %+v", events)
	}
	for _, folder := range []string{"", "projects", "projects/alpha"} {
		if !contains(events[0].Folders, folder) {
			t.Fatalf("the changed folders %v should hold %q", events[0].Folders, folder)
		}
	}
	if fixture.publications.Load() != 1 {
		t.Fatalf("the catalog should be published once after the first scan, asked %d times", fixture.publications.Load())
	}
	calls := fixture.sidecars.recorded()
	if len(calls) != 1 || !calls[0].full {
		t.Fatalf("the sidecars should be reconciled in full after a scan: %+v", calls)
	}
	if fixture.converter.reconciled.Load() != 1 || fixture.intake.notified.Load() != 1 {
		t.Fatal("the PDF pairs and the inbox should be checked after a scan")
	}
	if progress := fixture.dossier.Events.Named(domain.EventScanProgress); len(progress) < 2 {
		t.Fatalf("the scan should report its progress, found %d events", len(progress))
	}
}

// linkTarget returns the file a link of a note resolved to, or zero.
func (fixture *scanFixture) linkTarget(sourcePath string, ordinal int) int64 {
	fixture.t.Helper()
	var target *int64
	err := fixture.dossier.Session.Catalog.QueryRow(`SELECT target_id FROM links WHERE source_id = ? AND ordinal = ?`,
		fixture.indexed(sourcePath).identifier, ordinal).Scan(&target)
	if err != nil {
		fixture.t.Fatalf("reading link %d of %s: %v", ordinal, sourcePath, err)
	}
	if target == nil {
		return 0
	}
	return *target
}

// orphanDocuments lists the derived texts whose file row is gone.
func (fixture *scanFixture) orphanDocuments() []string {
	fixture.t.Helper()
	var orphans []string
	for _, identifier := range tableRows(fixture.t, fixture.dossier.Session.Index, `SELECT rowid FROM search_documents ORDER BY rowid`) {
		if fixture.dossier.Count(`SELECT count(*) FROM files WHERE id = ?`, identifier) == 0 {
			orphans = append(orphans, identifier)
		}
	}
	return orphans
}

func hasFailure(status Status, path string, code string) bool {
	for _, failure := range status.Failures {
		if failure.Path == path && failure.Code == code && failure.Message != "" {
			return true
		}
	}
	return false
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// padded formats a number so names sort in numeric order.
func padded(number int) string {
	return fmt.Sprintf("%04d", number)
}

func TestContentIndexRebuildsFromTheFiles(t *testing.T) {
	fixture := newScanFixture(t)
	fixture.dossier.Write("notes/otter.md", "# Otters\n\nThey hold hands.\n")
	fixture.expectComplete(fixture.fullScan())
	before := fixture.matches("otters")
	if len(before) != 1 {
		t.Fatalf("the note is not searchable: %v", before)
	}

	// An emptied index is refilled by an ordinary scan, files unchanged.
	if err := database.ClearIndex(fixture.dossier.Session.Index); err != nil {
		t.Fatal(err)
	}
	fixture.service.Rescan(fixture.dossier.Session)
	fixture.service.finished.Wait()
	if after := fixture.matches("otters"); len(after) != 1 {
		t.Errorf("a scan did not rebuild the entry: %v", after)
	}

	if _, err := fixture.service.Regenerate(); err != nil {
		t.Fatal(err)
	}
	fixture.service.finished.Wait()
	if after := fixture.matches("otters"); len(after) != 1 {
		t.Errorf("regenerating lost the entry: %v", after)
	}
}
