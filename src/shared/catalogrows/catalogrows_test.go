package catalogrows

import (
	"database/sql"
	"reflect"
	"sort"
	"testing"

	"dossier/src/shared/pathkeys"
	"dossier/src/shared/sessiontest"
)

const emptyMD5 = "d41d8cd98f00b204e9800998ecf8427e"

// Decomposed and composed spellings of the same visible text.
const (
	decomposedCafe = "cafe\u0301"
	composedCafe   = "caf\u00e9"
)

// newCatalog returns the catalog of a temporary dossier. Rows are written
// with explicit case rules, so both kinds of volume are tested everywhere.
func newCatalog(t *testing.T) *sql.DB {
	t.Helper()
	return sessiontest.New(t).Session.Catalog
}

type folderRow struct {
	identifier string
	parent     sql.NullString
	path       string
	pathKey    string
	nameKey    string
}

func folderAt(t *testing.T, catalog *sql.DB, path string) folderRow {
	t.Helper()
	row := folderRow{}
	err := catalog.QueryRow(`SELECT id, parent_id, path, path_key, name_key FROM folders WHERE path = ?`, path).
		Scan(&row.identifier, &row.parent, &row.path, &row.pathKey, &row.nameKey)
	if err != nil {
		t.Fatalf("reading the folder row %q: %v", path, err)
	}
	return row
}

type fileRow struct {
	identifier int64
	folderID   string
	path       string
	pathKey    string
	name       string
	nameKey    string
	extension  string
	size       int64
	md5        string
}

func fileByID(t *testing.T, catalog *sql.DB, identifier int64) fileRow {
	t.Helper()
	row := fileRow{}
	err := catalog.QueryRow(`SELECT id, folder_id, path, path_key, name, name_key, extension, size, md5 FROM files WHERE id = ?`, identifier).
		Scan(&row.identifier, &row.folderID, &row.path, &row.pathKey, &row.name, &row.nameKey, &row.extension, &row.size, &row.md5)
	if err != nil {
		t.Fatalf("reading the file row %d: %v", identifier, err)
	}
	return row
}

func ensureFolder(t *testing.T, catalog Executor, path string, caseSensitive bool) string {
	t.Helper()
	identifier, err := EnsureFolder(catalog, path, caseSensitive)
	if err != nil {
		t.Fatalf("EnsureFolder(%q): %v", path, err)
	}
	return identifier
}

// addFile inserts the row of a file, with the rows of its folders.
func addFile(t *testing.T, catalog *sql.DB, path string, caseSensitive bool) int64 {
	t.Helper()
	folderID := ensureFolder(t, catalog, pathkeys.Parent(path), caseSensitive)
	name := pathkeys.Base(path)
	result, err := catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, size, mtime_ns, md5, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, 'now')`, folderID, path, pathkeys.Key(path, caseSensitive), name, pathkeys.NameKey(name),
		pathkeys.Extension(name), len(path), emptyMD5)
	if err != nil {
		t.Fatalf("inserting the file row %q: %v", path, err)
	}
	identifier, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return identifier
}

func count(t *testing.T, catalog *sql.DB, query string, arguments ...any) int {
	t.Helper()
	total := 0
	if err := catalog.QueryRow(query, arguments...).Scan(&total); err != nil {
		t.Fatalf("counting with %q: %v", query, err)
	}
	return total
}

// allPaths returns every path of a table, sorted.
func allPaths(t *testing.T, catalog *sql.DB, table string) []string {
	t.Helper()
	rows, err := catalog.Query(`SELECT path FROM ` + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// checkConsistency verifies what must hold for every row after any change:
// keys derive from paths, parents are the rows of the parent paths and
// files sit in the row of their folder.
func checkConsistency(t *testing.T, catalog *sql.DB, caseSensitive bool) {
	t.Helper()
	for _, path := range allPaths(t, catalog, "folders") {
		row := folderAt(t, catalog, path)
		if row.pathKey != pathkeys.Key(path, caseSensitive) {
			t.Errorf("the folder %q has the key %q, want %q", path, row.pathKey, pathkeys.Key(path, caseSensitive))
		}
		if row.nameKey != pathkeys.NameKey(pathkeys.Base(path)) {
			t.Errorf("the folder %q has the name key %q", path, row.nameKey)
		}
		if path == "" {
			if row.parent.Valid {
				t.Error("the root folder has a parent")
			}
			continue
		}
		parent := folderAt(t, catalog, pathkeys.Parent(path))
		if !row.parent.Valid || row.parent.String != parent.identifier {
			t.Errorf("the folder %q has the parent %v, want the row of %q", path, row.parent, parent.path)
		}
	}
	rows, err := catalog.Query(`SELECT id FROM files`)
	if err != nil {
		t.Fatal(err)
	}
	var identifiers []int64
	for rows.Next() {
		var identifier int64
		if err := rows.Scan(&identifier); err != nil {
			t.Fatal(err)
		}
		identifiers = append(identifiers, identifier)
	}
	rows.Close()
	for _, identifier := range identifiers {
		file := fileByID(t, catalog, identifier)
		if file.pathKey != pathkeys.Key(file.path, caseSensitive) {
			t.Errorf("the file %q has the key %q", file.path, file.pathKey)
		}
		if file.name != pathkeys.Base(file.path) || file.nameKey != pathkeys.NameKey(file.name) || file.extension != pathkeys.Extension(file.name) {
			t.Errorf("the file %q has the name %q, name key %q and extension %q", file.path, file.name, file.nameKey, file.extension)
		}
		if folder := folderAt(t, catalog, pathkeys.Parent(file.path)); file.folderID != folder.identifier {
			t.Errorf("the file %q sits in the folder row %s, want the row of %q", file.path, file.folderID, folder.path)
		}
	}
	if broken := count(t, catalog, `SELECT COUNT(*) FROM pragma_foreign_key_check`); broken != 0 {
		t.Errorf("%d rows break a foreign key", broken)
	}
}

func TestEnsureFolderCreatesAncestors(t *testing.T) {
	t.Run("a deep folder gets every ancestor", func(t *testing.T) {
		catalog := newCatalog(t)
		identifier := ensureFolder(t, catalog, "projects/Annual planning/reports/2026", false)

		expected := []string{"", "projects", "projects/Annual planning", "projects/Annual planning/reports", "projects/Annual planning/reports/2026"}
		if paths := allPaths(t, catalog, "folders"); !reflect.DeepEqual(paths, expected) {
			t.Fatalf("folders = %q, want %q", paths, expected)
		}
		deepest := folderAt(t, catalog, "projects/Annual planning/reports/2026")
		if deepest.identifier != identifier {
			t.Errorf("EnsureFolder returned %s, the row has %s", identifier, deepest.identifier)
		}
		if deepest.pathKey != "projects/annual planning/reports/2026" || deepest.nameKey != "2026" {
			t.Errorf("the deepest row has the keys %q and %q", deepest.pathKey, deepest.nameKey)
		}
		// The original spelling is kept beside the folded key.
		if middle := folderAt(t, catalog, "projects/Annual planning"); middle.pathKey != "projects/annual planning" || middle.nameKey != "annual planning" {
			t.Errorf("the row of Annual planning has the keys %q and %q", middle.pathKey, middle.nameKey)
		}
		checkConsistency(t, catalog, false)

		// Asking again creates nothing and gives the same identifiers.
		if again := ensureFolder(t, catalog, "projects/Annual planning/reports/2026", false); again != identifier {
			t.Errorf("a second EnsureFolder gave %s, want %s", again, identifier)
		}
		middle := folderAt(t, catalog, "projects/Annual planning")
		if again := ensureFolder(t, catalog, "projects/Annual planning", false); again != middle.identifier {
			t.Errorf("EnsureFolder of an ancestor gave %s, want %s", again, middle.identifier)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != len(expected) {
			t.Errorf("%d folder rows after asking again, want %d", total, len(expected))
		}

		// A sibling shares the existing ancestors.
		sibling := ensureFolder(t, catalog, "projects/Annual planning/notes", false)
		if row := folderAt(t, catalog, "projects/Annual planning/notes"); row.identifier != sibling || row.parent.String != middle.identifier {
			t.Errorf("the sibling row is %+v, want the parent %s", row, middle.identifier)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != len(expected)+1 {
			t.Errorf("%d folder rows after adding a sibling, want %d", total, len(expected)+1)
		}
	})

	t.Run("the root is the empty path", func(t *testing.T) {
		catalog := newCatalog(t)
		root := ensureFolder(t, catalog, "", false)
		for _, spelling := range []string{"", "/", ".", "./"} {
			if again := ensureFolder(t, catalog, spelling, false); again != root {
				t.Errorf("EnsureFolder(%q) gave %s, want the root %s", spelling, again, root)
			}
		}
		if row := folderAt(t, catalog, ""); row.identifier != root || row.parent.Valid || row.pathKey != "" {
			t.Errorf("the root row is %+v", row)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != 1 {
			t.Errorf("%d folder rows, want only the root", total)
		}
	})

	t.Run("every spelling of a path is one row", func(t *testing.T) {
		catalog := newCatalog(t)
		identifier := ensureFolder(t, catalog, "projects/"+composedCafe+"/Notes", false)
		for _, spelling := range []string{
			"/projects/" + composedCafe + "/Notes/",
			"projects//" + composedCafe + "/./Notes",
			`projects\` + composedCafe + `\Notes`,
			"projects/" + decomposedCafe + "/Notes",
			"PROJECTS/" + composedCafe + "/notes",
		} {
			if again := ensureFolder(t, catalog, spelling, false); again != identifier {
				t.Errorf("EnsureFolder(%q) gave another row", spelling)
			}
			found, exists, err := FolderID(catalog, spelling, false)
			if err != nil || !exists || found != identifier {
				t.Errorf("FolderID(%q) = %s, %v, %v; want %s", spelling, found, exists, err, identifier)
			}
		}
		// Stored in NFC with the spelling of the first request.
		if paths := allPaths(t, catalog, "folders"); !reflect.DeepEqual(paths, []string{"", "projects", "projects/" + composedCafe, "projects/" + composedCafe + "/Notes"}) {
			t.Errorf("folders = %q", paths)
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("a case-sensitive volume tells spellings apart", func(t *testing.T) {
		catalog := newCatalog(t)
		lower := ensureFolder(t, catalog, "projects/notes", true)
		upper := ensureFolder(t, catalog, "Projects/Notes", true)
		if lower == upper {
			t.Error("two folders that differ by case share a row on a case-sensitive volume")
		}
		expected := []string{"", "Projects", "Projects/Notes", "projects", "projects/notes"}
		if paths := allPaths(t, catalog, "folders"); !reflect.DeepEqual(paths, expected) {
			t.Errorf("folders = %q, want %q", paths, expected)
		}
		if _, exists, _ := FolderID(catalog, "PROJECTS/NOTES", true); exists {
			t.Error("a third spelling was found on a case-sensitive volume")
		}
		// Unicode forms are still one folder there.
		composed := ensureFolder(t, catalog, "projects/"+composedCafe, true)
		if decomposed := ensureFolder(t, catalog, "projects/"+decomposedCafe, true); decomposed != composed {
			t.Error("two Unicode forms of one name got two rows")
		}
		checkConsistency(t, catalog, true)
	})

	t.Run("a missing folder is reported, not created", func(t *testing.T) {
		catalog := newCatalog(t)
		identifier, exists, err := FolderID(catalog, "projects/missing", false)
		if err != nil || exists || identifier != "" {
			t.Errorf("FolderID = %q, %v, %v", identifier, exists, err)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != 0 {
			t.Errorf("looking a folder up created %d rows", total)
		}
	})

	t.Run("rows created in a transaction follow it", func(t *testing.T) {
		catalog := newCatalog(t)
		transaction, err := catalog.Begin()
		if err != nil {
			t.Fatal(err)
		}
		identifier := ensureFolder(t, transaction, "projects/a/b", false)
		if found, exists, err := FolderID(transaction, "projects/a/b", false); err != nil || !exists || found != identifier {
			t.Errorf("inside the transaction FolderID = %s, %v, %v", found, exists, err)
		}
		if err := transaction.Rollback(); err != nil {
			t.Fatal(err)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != 0 {
			t.Errorf("%d folder rows survived the rollback", total)
		}
	})
}

func TestMoveFolderKeepsIdentifiers(t *testing.T) {
	t.Run("a subtree moves with its files", func(t *testing.T) {
		catalog := newCatalog(t)
		files := map[string]int64{}
		for _, path := range []string{
			"projects/Annual planning/Scope.md",
			"projects/Annual planning/Scope.pdf",
			"projects/Annual planning/reports/Q1.md",
			"projects/Annual planning/reports/2026/data.tar.gz",
			// Neighbours that only share the beginning of the name.
			"projects/Annual planning 2/Scope.md",
			"projects/Annual planningX.md",
			"projects/Other/Scope.md",
		} {
			files[path] = addFile(t, catalog, path, false)
		}
		ensureFolder(t, catalog, "projects/Annual planning/empty", false)
		folders := map[string]string{}
		for _, path := range allPaths(t, catalog, "folders") {
			folders[path] = folderAt(t, catalog, path).identifier
		}
		// A project is enrolled on the folder and a link points into it.
		if _, err := catalog.Exec(`INSERT INTO projects (id, root_folder_id, display_name) VALUES ('p1', ?, 'Annual planning')`,
			folders["projects/Annual planning"]); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(`INSERT INTO folder_context (folder_id, project_id) VALUES (?, 'p1')`, folders["projects/Annual planning/reports"]); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(`INSERT INTO links (source_id, ordinal, target_id, resolution) VALUES (?, 0, ?, 'resolved')`,
			files["projects/Other/Scope.md"], files["projects/Annual planning/reports/Q1.md"]); err != nil {
			t.Fatal(err)
		}

		if err := MoveFolder(catalog, "projects/Annual planning", "archive/2026/Planning (done)", false); err != nil {
			t.Fatalf("MoveFolder: %v", err)
		}

		movedFolders := map[string]string{
			"projects/Annual planning":              "archive/2026/Planning (done)",
			"projects/Annual planning/reports":      "archive/2026/Planning (done)/reports",
			"projects/Annual planning/reports/2026": "archive/2026/Planning (done)/reports/2026",
			"projects/Annual planning/empty":        "archive/2026/Planning (done)/empty",
		}
		for before, after := range movedFolders {
			if row := folderAt(t, catalog, after); row.identifier != folders[before] {
				t.Errorf("the folder %q moved to %q with another identifier", before, after)
			}
		}
		movedFiles := map[string]string{
			"projects/Annual planning/Scope.md":                 "archive/2026/Planning (done)/Scope.md",
			"projects/Annual planning/Scope.pdf":                "archive/2026/Planning (done)/Scope.pdf",
			"projects/Annual planning/reports/Q1.md":            "archive/2026/Planning (done)/reports/Q1.md",
			"projects/Annual planning/reports/2026/data.tar.gz": "archive/2026/Planning (done)/reports/2026/data.tar.gz",
		}
		for before, after := range movedFiles {
			row := fileByID(t, catalog, files[before])
			if row.path != after {
				t.Errorf("the file %q is now at %q, want %q", before, row.path, after)
			}
			if row.md5 != emptyMD5 || row.size != int64(len(before)) {
				t.Errorf("the move changed the content columns of %q", before)
			}
		}
		for _, untouched := range []string{"projects/Annual planning 2/Scope.md", "projects/Annual planningX.md", "projects/Other/Scope.md"} {
			if row := fileByID(t, catalog, files[untouched]); row.path != untouched {
				t.Errorf("the neighbour %q was moved to %q", untouched, row.path)
			}
		}
		for _, untouched := range []string{"", "projects", "projects/Annual planning 2", "projects/Other"} {
			if row := folderAt(t, catalog, untouched); row.identifier != folders[untouched] {
				t.Errorf("the folder %q changed its identifier", untouched)
			}
		}
		expectedFolders := []string{
			"", "archive", "archive/2026", "archive/2026/Planning (done)", "archive/2026/Planning (done)/empty",
			"archive/2026/Planning (done)/reports", "archive/2026/Planning (done)/reports/2026",
			"projects", "projects/Annual planning 2", "projects/Other",
		}
		if paths := allPaths(t, catalog, "folders"); !reflect.DeepEqual(paths, expectedFolders) {
			t.Errorf("folders = %q, want %q", paths, expectedFolders)
		}
		// The moved folder hangs under its new parent, with its new name.
		moved := folderAt(t, catalog, "archive/2026/Planning (done)")
		if moved.parent.String != folderAt(t, catalog, "archive/2026").identifier || moved.nameKey != "planning (done)" {
			t.Errorf("the moved folder row is %+v", moved)
		}
		checkConsistency(t, catalog, false)

		// What referred to the rows by identifier followed the move.
		if root := count(t, catalog, `SELECT COUNT(*) FROM projects JOIN folders ON folders.id = projects.root_folder_id
			WHERE projects.id = 'p1' AND folders.path = 'archive/2026/Planning (done)'`); root != 1 {
			t.Error("the project lost its root folder in the move")
		}
		if context := count(t, catalog, `SELECT COUNT(*) FROM folder_context JOIN folders ON folders.id = folder_context.folder_id
			WHERE folders.path = 'archive/2026/Planning (done)/reports'`); context != 1 {
			t.Error("the folder context did not follow the move")
		}
		if link := count(t, catalog, `SELECT COUNT(*) FROM links JOIN files ON files.id = links.target_id
			WHERE files.path = 'archive/2026/Planning (done)/reports/Q1.md'`); link != 1 {
			t.Error("the link lost its target in the move")
		}
	})

	t.Run("a rename in place, by case only", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "projects/annual planning/notes/a.md", false)
		folder := folderAt(t, catalog, "projects/annual planning").identifier
		if err := MoveFolder(catalog, "projects/annual planning", "projects/Annual Planning", false); err != nil {
			t.Fatalf("MoveFolder: %v", err)
		}
		if row := folderAt(t, catalog, "projects/Annual Planning"); row.identifier != folder {
			t.Error("the renamed folder got another identifier")
		}
		if row := fileByID(t, catalog, file); row.path != "projects/Annual Planning/notes/a.md" {
			t.Errorf("the file is now at %q", row.path)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM folders`); total != 4 {
			t.Errorf("%d folder rows after a rename, want 4", total)
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("to the top level and back down", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "projects/a/b/note.md", false)
		folder := folderAt(t, catalog, "projects/a/b").identifier
		if err := MoveFolder(catalog, "projects/a/b", "b", false); err != nil {
			t.Fatal(err)
		}
		if row := folderAt(t, catalog, "b"); row.identifier != folder || row.parent.String != folderAt(t, catalog, "").identifier {
			t.Errorf("the folder moved to the top level is %+v", row)
		}
		checkConsistency(t, catalog, false)
		// A folder can move below a former sibling of its parent.
		if err := MoveFolder(catalog, "b", "projects/a/deeper/b", false); err != nil {
			t.Fatal(err)
		}
		if row := fileByID(t, catalog, file); row.path != "projects/a/deeper/b/note.md" {
			t.Errorf("the file is now at %q", row.path)
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("names with pattern characters match only themselves", func(t *testing.T) {
		catalog := newCatalog(t)
		moved := addFile(t, catalog, "projects/100%_done/a.md", false)
		neighbours := map[string]int64{}
		for _, path := range []string{"projects/100abc_done/a.md", "projects/100%Xdone/a.md", "projects/100%_doneZ/a.md", "projects/100_done/a.md"} {
			neighbours[path] = addFile(t, catalog, path, false)
		}
		if err := MoveFolder(catalog, "projects/100%_done", "archive/done", false); err != nil {
			t.Fatal(err)
		}
		if row := fileByID(t, catalog, moved); row.path != "archive/done/a.md" {
			t.Errorf("the file is now at %q", row.path)
		}
		for path, identifier := range neighbours {
			if row := fileByID(t, catalog, identifier); row.path != path {
				t.Errorf("the neighbour %q was moved to %q", path, row.path)
			}
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("a case-sensitive volume moves only the folder named", func(t *testing.T) {
		catalog := newCatalog(t)
		lower := addFile(t, catalog, "projects/notes/sub/a.md", true)
		upper := addFile(t, catalog, "projects/NOTES/sub/a.md", true)
		mixed := addFile(t, catalog, "Projects/notes/sub/a.md", true)
		upperFolder := folderAt(t, catalog, "projects/NOTES/sub").identifier
		if err := MoveFolder(catalog, "projects/notes", "archive/notes", true); err != nil {
			t.Fatalf("MoveFolder: %v", err)
		}
		if row := fileByID(t, catalog, lower); row.path != "archive/notes/sub/a.md" {
			t.Errorf("the file is now at %q", row.path)
		}
		if row := fileByID(t, catalog, upper); row.path != "projects/NOTES/sub/a.md" {
			t.Errorf("the file of the folder spelled NOTES was moved to %q", row.path)
		}
		if row := fileByID(t, catalog, mixed); row.path != "Projects/notes/sub/a.md" {
			t.Errorf("the file under Projects was moved to %q", row.path)
		}
		if row := folderAt(t, catalog, "projects/NOTES/sub"); row.identifier != upperFolder {
			t.Error("the folder spelled NOTES changed")
		}
		checkConsistency(t, catalog, true)
	})

	t.Run("a folder without a row changes nothing", func(t *testing.T) {
		catalog := newCatalog(t)
		addFile(t, catalog, "projects/a/note.md", false)
		before := allPaths(t, catalog, "folders")
		if err := MoveFolder(catalog, "projects/missing", "archive/elsewhere", false); err != nil {
			t.Errorf("MoveFolder of a folder that was never indexed: %v", err)
		}
		if after := allPaths(t, catalog, "folders"); !reflect.DeepEqual(after, before) {
			t.Errorf("folders = %q, want %q", after, before)
		}
	})

	t.Run("an occupied destination fails and the transaction restores the rows", func(t *testing.T) {
		catalog := newCatalog(t)
		addFile(t, catalog, "projects/a/note.md", false)
		addFile(t, catalog, "projects/b/note.md", false)
		foldersBefore, filesBefore := allPaths(t, catalog, "folders"), allPaths(t, catalog, "files")
		transaction, err := catalog.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := MoveFolder(transaction, "projects/a", "projects/b", false); err == nil {
			t.Error("MoveFolder onto an indexed folder succeeded")
		}
		if err := transaction.Rollback(); err != nil {
			t.Fatal(err)
		}
		if after := allPaths(t, catalog, "folders"); !reflect.DeepEqual(after, foldersBefore) {
			t.Errorf("folders = %q, want %q", after, foldersBefore)
		}
		if after := allPaths(t, catalog, "files"); !reflect.DeepEqual(after, filesBefore) {
			t.Errorf("files = %q, want %q", after, filesBefore)
		}
		checkConsistency(t, catalog, false)
	})
}

func TestMoveFileKeepsIdentifier(t *testing.T) {
	t.Run("to another folder with another name", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "projects/a/Scope.md", false)
		other := addFile(t, catalog, "projects/a/Other.md", false)
		if _, err := catalog.Exec(`INSERT INTO links (source_id, ordinal, target_id, resolution) VALUES (?, 0, ?, 'resolved')`, other, file); err != nil {
			t.Fatal(err)
		}
		before := fileByID(t, catalog, file)

		if err := MoveFile(catalog, "projects/a/Scope.md", "archive/2026/Final Scope.TAR.GZ", false); err != nil {
			t.Fatalf("MoveFile: %v", err)
		}

		after := fileByID(t, catalog, file)
		expected := fileRow{
			identifier: file, folderID: folderAt(t, catalog, "archive/2026").identifier,
			path: "archive/2026/Final Scope.TAR.GZ", pathKey: "archive/2026/final scope.tar.gz",
			name: "Final Scope.TAR.GZ", nameKey: "final scope.tar.gz", extension: "tar.gz",
			size: before.size, md5: before.md5,
		}
		if after != expected {
			t.Errorf("the moved row is\n%+v\nwant\n%+v", after, expected)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM files`); total != 2 {
			t.Errorf("%d file rows after a move, want 2", total)
		}
		if _, exists, _ := FileID(catalog, "projects/a/Scope.md", false); exists {
			t.Error("the old path still has a row")
		}
		if found, exists, err := FileID(catalog, "ARCHIVE/2026/final scope.tar.gz", false); err != nil || !exists || found != file {
			t.Errorf("FileID at the new path = %d, %v, %v; want %d", found, exists, err, file)
		}
		// The link still points at the same file.
		if target := count(t, catalog, `SELECT target_id FROM links WHERE source_id = ?`, other); int64(target) != file {
			t.Errorf("the link points at %d, want %d", target, file)
		}
		// The other file of the folder is where it was.
		if row := fileByID(t, catalog, other); row.path != "projects/a/Other.md" {
			t.Errorf("the other file moved to %q", row.path)
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("renames in place", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "projects/a/scope.md", false)
		folder := fileByID(t, catalog, file).folderID
		steps := []struct {
			from, to, extension string
		}{
			{"projects/a/scope.md", "projects/a/Scope.md", "md"},
			{"projects/a/Scope.md", "projects/a/Scope.markdown", "markdown"},
			{"projects/a/Scope.markdown", "projects/a/Makefile", ""},
			{"projects/a/Makefile", "projects/a/" + decomposedCafe + ".md", "md"},
		}
		for _, step := range steps {
			if err := MoveFile(catalog, step.from, step.to, false); err != nil {
				t.Fatalf("MoveFile(%q, %q): %v", step.from, step.to, err)
			}
			row := fileByID(t, catalog, file)
			if row.path != pathkeys.Normalize(step.to) || row.extension != step.extension || row.folderID != folder {
				t.Errorf("after the rename to %q the row is %+v", step.to, row)
			}
			checkConsistency(t, catalog, false)
		}
		// The name is stored in NFC.
		if row := fileByID(t, catalog, file); row.name != composedCafe+".md" {
			t.Errorf("the name is stored as %q", row.name)
		}
		if total := count(t, catalog, `SELECT COUNT(*) FROM files`); total != 1 {
			t.Errorf("%d file rows after renames, want 1", total)
		}
	})

	t.Run("to the top level", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "projects/a/note.md", false)
		if err := MoveFile(catalog, "projects/a/note.md", "note.md", false); err != nil {
			t.Fatal(err)
		}
		if row := fileByID(t, catalog, file); row.path != "note.md" || row.folderID != folderAt(t, catalog, "").identifier {
			t.Errorf("the row is %+v, want it in the root folder", row)
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("a stale row at the destination gives way", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "inbox/unknown/scan.pdf", false)
		// The index still holds a file that is no longer at the destination.
		stale := addFile(t, catalog, "projects/a/Scan.pdf", false)
		if _, err := catalog.Exec(`INSERT INTO tags (id, key, label, color) VALUES ('t1', 'finance', 'Finance', '#087565')`); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.Exec(`INSERT INTO file_tags (file_id, tag_id) VALUES (?, 't1')`, stale); err != nil {
			t.Fatal(err)
		}
		if err := MoveFile(catalog, "inbox/unknown/scan.pdf", "projects/a/scan.pdf", false); err != nil {
			t.Fatalf("MoveFile: %v", err)
		}
		if row := fileByID(t, catalog, file); row.path != "projects/a/scan.pdf" {
			t.Errorf("the row is at %q", row.path)
		}
		if remaining := count(t, catalog, `SELECT COUNT(*) FROM files WHERE id = ?`, stale); remaining != 0 {
			t.Error("the stale row is still there")
		}
		if remaining := count(t, catalog, `SELECT COUNT(*) FROM file_tags`); remaining != 0 {
			t.Error("the tags of the stale row outlived it")
		}
		checkConsistency(t, catalog, false)
	})

	t.Run("a case-sensitive volume keeps both spellings", func(t *testing.T) {
		catalog := newCatalog(t)
		file := addFile(t, catalog, "inbox/scan.pdf", true)
		other := addFile(t, catalog, "projects/a/SCAN.pdf", true)
		if err := MoveFile(catalog, "inbox/scan.pdf", "projects/a/scan.pdf", true); err != nil {
			t.Fatal(err)
		}
		if row := fileByID(t, catalog, other); row.path != "projects/a/SCAN.pdf" {
			t.Errorf("the file spelled SCAN.pdf is now %+v", row)
		}
		if row := fileByID(t, catalog, file); row.path != "projects/a/scan.pdf" || row.pathKey != "projects/a/scan.pdf" {
			t.Errorf("the moved row is %+v", row)
		}
		checkConsistency(t, catalog, true)
	})

	t.Run("a file without a row changes nothing", func(t *testing.T) {
		catalog := newCatalog(t)
		existing := addFile(t, catalog, "projects/a/note.md", false)
		foldersBefore := allPaths(t, catalog, "folders")
		if err := MoveFile(catalog, "projects/a/missing.md", "projects/a/note.md", false); err != nil {
			t.Errorf("MoveFile of a file that was never indexed: %v", err)
		}
		if err := MoveFile(catalog, "projects/a/missing.md", "archive/new/missing.md", false); err != nil {
			t.Errorf("MoveFile of a file that was never indexed: %v", err)
		}
		// The row at the destination is not cleared for a move that did not happen.
		if row := fileByID(t, catalog, existing); row.path != "projects/a/note.md" {
			t.Errorf("the existing row is %+v", row)
		}
		if after := allPaths(t, catalog, "folders"); !reflect.DeepEqual(after, foldersBefore) {
			t.Errorf("folders = %q, want %q", after, foldersBefore)
		}
		identifier, exists, err := FileID(catalog, "projects/a/missing.md", false)
		if err != nil || exists || identifier != 0 {
			t.Errorf("FileID of a missing file = %d, %v, %v", identifier, exists, err)
		}
	})
}

func TestUnderSelectsAPathAndEverythingBelow(t *testing.T) {
	escapes := map[string]string{
		"projects/a":          "projects/a",
		"100%":                `100\%`,
		"a_b":                 `a\_b`,
		`back\slash`:          `back\\slash`,
		`100%_done\x`:         `100\%\_done\\x`,
		"":                    "",
		composedCafe + "/50%": composedCafe + `/50\%`,
	}
	for text, expected := range escapes {
		if actual := EscapeLike(text); actual != expected {
			t.Errorf("EscapeLike(%q) = %q, want %q", text, actual, expected)
		}
	}
	if exact, below := Under("projects/a_b"); exact != "projects/a_b" || below != `projects/a\_b/%` {
		t.Errorf("Under = %q and %q", exact, below)
	}

	catalog := newCatalog(t)
	for _, path := range []string{
		"projects/a_b/one.md", "projects/a_b/sub/two.md", "projects/axb/three.md", "projects/a_bc/four.md",
		"projects/50%/five.md", "projects/50x/six.md", "projects/a_b.md",
	} {
		addFile(t, catalog, path, false)
	}
	cases := map[string]int{
		"projects/a_b":         2,
		"projects/a_b/one.md":  1,
		"projects/50%":         1,
		"projects":             7,
		"projects/a":           0,
		"projects/a_b/sub":     1,
		"projects/a_b/missing": 0,
	}
	for key, expected := range cases {
		exact, below := Under(key)
		if found := count(t, catalog, `SELECT COUNT(*) FROM files WHERE path_key = ? OR path_key LIKE ? ESCAPE '\'`, exact, below); found != expected {
			t.Errorf("%d files under %q, want %d", found, key, expected)
		}
	}
}
