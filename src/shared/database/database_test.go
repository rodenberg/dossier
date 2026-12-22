package database

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

var allSchemas = []Schema{SchemaCatalog, SchemaLocal, SchemaDevice, SchemaIndex}

// expectedTables are the tables of the logical schema each database holds.
var expectedTables = map[Schema][]string{
	SchemaCatalog: {
		"workspace", "settings", "assets", "entities", "tags", "projects", "project_aliases", "project_tags",
		"folders", "folder_context", "files", "file_tags", "file_projects", "links", "pdf_pairs", "inbox_items", "scan_runs",
	},
	SchemaLocal:  {"scan_seen", "coverage", "jobs", "operations", "operation_steps", "activity"},
	SchemaDevice: {"preferences"},
	SchemaIndex:  {"dossier", "documents", "search_documents"},
}

func openAt(t *testing.T, path string, schema Schema) *sql.DB {
	t.Helper()
	connection, err := Open(path, schema)
	if err != nil {
		t.Fatalf("opening the %s database: %v", schema, err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection
}

func mustExec(t *testing.T, connection *sql.DB, query string, arguments ...any) {
	t.Helper()
	if _, err := connection.Exec(query, arguments...); err != nil {
		t.Fatalf("running %q: %v", query, err)
	}
}

func queryInt(t *testing.T, connection *sql.DB, query string, arguments ...any) int {
	t.Helper()
	var value int
	if err := connection.QueryRow(query, arguments...).Scan(&value); err != nil {
		t.Fatalf("reading %q: %v", query, err)
	}
	return value
}

func queryText(t *testing.T, connection *sql.DB, query string, arguments ...any) string {
	t.Helper()
	var value string
	if err := connection.QueryRow(query, arguments...).Scan(&value); err != nil {
		t.Fatalf("reading %q: %v", query, err)
	}
	return value
}

// expectRefused fails when the statement is accepted.
func expectRefused(t *testing.T, connection *sql.DB, reason string, query string, arguments ...any) {
	t.Helper()
	if _, err := connection.Exec(query, arguments...); err == nil {
		t.Errorf("%s: the database accepted %q", reason, query)
	}
}

// directoryNames lists a directory, to prove no companion file was left.
func directoryNames(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestOpenMigratesEachSchema(t *testing.T) {
	for _, schema := range allSchemas {
		t.Run(string(schema), func(t *testing.T) {
			if SchemaVersion(schema) < 1 {
				t.Fatalf("the %s schema has no migration", schema)
			}
			path := filepath.Join(t.TempDir(), string(schema)+".db")
			connection := openAt(t, path, schema)

			for _, table := range expectedTables[schema] {
				if count := queryInt(t, connection, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, table); count != 1 {
					t.Errorf("the table %s is missing", table)
				}
				// Every table can be read.
				queryInt(t, connection, `SELECT COUNT(*) FROM `+table)
			}
			// No table of another schema leaks in.
			for _, other := range allSchemas {
				if other == schema {
					continue
				}
				for _, table := range expectedTables[other] {
					if count := queryInt(t, connection, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, table); count != 0 {
						t.Errorf("the %s database holds the table %s of the %s schema", schema, table, other)
					}
				}
			}

			if applied := queryInt(t, connection, `SELECT COUNT(*) FROM schema_migrations`); applied != SchemaVersion(schema) {
				t.Errorf("%d migrations are recorded, want %d", applied, SchemaVersion(schema))
			}
			if unrecorded := queryInt(t, connection, `SELECT COUNT(*) FROM schema_migrations WHERE length(checksum) <> 64 OR applied_at = ''`); unrecorded != 0 {
				t.Errorf("%d migrations lack a checksum or a time", unrecorded)
			}
			if version := queryInt(t, connection, `PRAGMA user_version`); version != SchemaVersion(schema) {
				t.Errorf("user_version = %d, want %d", version, SchemaVersion(schema))
			}
			if enabled := queryInt(t, connection, `PRAGMA foreign_keys`); enabled != 1 {
				t.Error("foreign keys are not enforced on the connection")
			}
			if mode := queryText(t, connection, `PRAGMA journal_mode`); mode != "wal" {
				t.Errorf("journal_mode = %s, want wal", mode)
			}
			applicationID := queryInt(t, connection, `PRAGMA application_id`)
			if schema == SchemaCatalog && applicationID != ApplicationID {
				t.Errorf("application_id = %#x, want %#x", applicationID, ApplicationID)
			}
			if schema != SchemaCatalog && applicationID == ApplicationID {
				t.Errorf("the %s database is marked as a catalog", schema)
			}
			if pending, err := PendingMigrations(connection, schema); err != nil || pending != 0 {
				t.Errorf("PendingMigrations = %d, %v; want 0", pending, err)
			}

			// Opening again applies nothing twice and keeps the data.
			mustExec(t, connection, `CREATE TABLE marker (value TEXT)`)
			mustExec(t, connection, `INSERT INTO marker (value) VALUES ('kept')`)
			if err := connection.Close(); err != nil {
				t.Fatal(err)
			}
			reopened := openAt(t, path, schema)
			if applied := queryInt(t, reopened, `SELECT COUNT(*) FROM schema_migrations`); applied != SchemaVersion(schema) {
				t.Errorf("after reopening %d migrations are recorded, want %d", applied, SchemaVersion(schema))
			}
			if value := queryText(t, reopened, `SELECT value FROM marker`); value != "kept" {
				t.Errorf("the data did not survive reopening: %q", value)
			}

			memory, err := OpenInMemory(schema)
			if err != nil {
				t.Fatalf("OpenInMemory: %v", err)
			}
			defer memory.Close()
			for _, table := range expectedTables[schema] {
				queryInt(t, memory, `SELECT COUNT(*) FROM `+table)
			}
			// The single connection keeps the in-memory database alive.
			mustExec(t, memory, `CREATE TABLE marker (value TEXT)`)
			mustExec(t, memory, `INSERT INTO marker (value) VALUES ('kept')`)
			if value := queryText(t, memory, `SELECT value FROM marker`); value != "kept" {
				t.Errorf("the in-memory database lost its data: %q", value)
			}
		})
	}

	if SchemaVersion(Schema("unknown")) != 0 {
		t.Error("an unknown schema reports migrations")
	}
}

func TestCatalogEnforcesIntegrity(t *testing.T) {
	connection, err := OpenInMemory(SchemaCatalog)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	const now = "2026-12-18T10:00:00.000000000Z"
	const md5 = "d41d8cd98f00b204e9800998ecf8427e"

	mustExec(t, connection, `INSERT INTO workspace (id, schema_version, created_at, writer_id) VALUES ('w1', 1, ?, 'device')`, now)
	expectRefused(t, connection, "exactly one workspace row",
		`INSERT INTO workspace (id, schema_version, created_at, writer_id) VALUES ('w2', 1, ?, 'device')`, now)

	mustExec(t, connection, `INSERT INTO settings (key, value, updated_at) VALUES ('inbox.show', 'false', ?)`, now)
	expectRefused(t, connection, "settings hold JSON", `INSERT INTO settings (key, value, updated_at) VALUES ('broken', '{not json', ?)`, now)

	mustExec(t, connection, `DELETE FROM entities`)
	mustExec(t, connection, `INSERT INTO entities (id, org_key, name, name_key, color, is_default) VALUES ('c1', 'ppfa', 'PPFA', 'ppfa', '#087565', 1)`)
	mustExec(t, connection, `INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('c2', 'acme', 'Acme', 'acme', '#112233')`)
	expectRefused(t, connection, "one default entity",
		`INSERT INTO entities (id, org_key, name, name_key, color, is_default) VALUES ('c3', 'other', 'Other', 'other', '#112233', 1)`)
	expectRefused(t, connection, "one default entity", `UPDATE entities SET is_default = 1 WHERE id = 'c2'`)
	expectRefused(t, connection, "an archived entity cannot be the default", `UPDATE entities SET archived_at = ? WHERE id = 'c1'`, now)
	expectRefused(t, connection, "unique entity key",
		`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('c4', 'ppfa', 'Again', 'again', '#112233')`)
	expectRefused(t, connection, "unique entity name after normalization",
		`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('c5', 'ppfa-2', 'ppfa', 'ppfa', '#112233')`)
	expectRefused(t, connection, "an entity needs a name",
		`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('c6', 'blank', '', 'blank', '#112233')`)
	for _, color := range []string{"087565", "#0875", "#08756G", "green", "#0875655"} {
		expectRefused(t, connection, "swatch shape "+color,
			`INSERT INTO entities (id, org_key, name, name_key, color) VALUES ('c7', 'swatch', 'Swatch', 'swatch', ?)`, color)
	}
	expectRefused(t, connection, "boolean flags", `UPDATE entities SET is_default = 2 WHERE id = 'c2'`)

	mustExec(t, connection, `INSERT INTO tags (id, key, label, color) VALUES ('t1', 'finance', 'Finance', '#087565')`)
	expectRefused(t, connection, "unique tag key", `INSERT INTO tags (id, key, label, color) VALUES ('t2', 'finance', 'finance', '#087565')`)

	mustExec(t, connection, `INSERT INTO folders (id, parent_id, path, path_key) VALUES ('root', NULL, '', '')`)
	mustExec(t, connection, `INSERT INTO folders (id, parent_id, path, path_key) VALUES ('f1', 'root', 'projects', 'projects')`)
	expectRefused(t, connection, "unique folder path key",
		`INSERT INTO folders (id, parent_id, path, path_key) VALUES ('f2', 'root', 'Projects', 'projects')`)
	expectRefused(t, connection, "only the root has no parent",
		`INSERT INTO folders (id, parent_id, path, path_key) VALUES ('f3', NULL, 'orphan', 'orphan')`)
	expectRefused(t, connection, "a folder is not its own parent", `UPDATE folders SET parent_id = 'f1' WHERE id = 'f1'`)
	expectRefused(t, connection, "a folder needs an existing parent",
		`INSERT INTO folders (id, parent_id, path, path_key) VALUES ('f4', 'missing', 'x', 'x')`)

	mustExec(t, connection, `INSERT INTO projects (id, root_folder_id, display_name, entity_id) VALUES ('p1', 'f1', 'Annual planning', 'c1')`)
	expectRefused(t, connection, "one project per root folder",
		`INSERT INTO projects (id, root_folder_id, display_name) VALUES ('p2', 'f1', 'Second')`)
	expectRefused(t, connection, "status values", `UPDATE projects SET status = 'someday' WHERE id = 'p1'`)
	expectRefused(t, connection, "priority values", `UPDATE projects SET priority = 'urgent' WHERE id = 'p1'`)
	expectRefused(t, connection, "project swatch shape", `UPDATE projects SET color = 'teal' WHERE id = 'p1'`)
	expectRefused(t, connection, "custom properties hold JSON", `UPDATE projects SET custom_json = 'nope' WHERE id = 'p1'`)
	expectRefused(t, connection, "a project needs a name", `UPDATE projects SET display_name = '' WHERE id = 'p1'`)
	expectRefused(t, connection, "a project needs an existing entity", `UPDATE projects SET entity_id = 'missing' WHERE id = 'p1'`)
	// A referenced entity cannot be deleted from under its projects.
	expectRefused(t, connection, "a referenced entity is kept", `DELETE FROM entities WHERE id = 'c1'`)

	mustExec(t, connection, `INSERT INTO files (id, folder_id, path, path_key, name, size, mtime_ns, md5, indexed_at)
		VALUES (1, 'f1', 'projects/a.md', 'projects/a.md', 'a.md', 0, 1, ?, ?)`, md5, now)
	insertFile := `INSERT INTO files (folder_id, path, path_key, name, size, mtime_ns, md5, indexed_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?)`
	expectRefused(t, connection, "unique file path key", insertFile, "f1", "projects/A.md", "projects/a.md", "A.md", 0, md5, now)
	expectRefused(t, connection, "a file needs an existing folder", insertFile, "missing", "x/b.md", "x/b.md", "b.md", 0, md5, now)
	expectRefused(t, connection, "nonnegative sizes", insertFile, "f1", "projects/c.md", "projects/c.md", "c.md", -1, md5, now)
	expectRefused(t, connection, "lowercase MD5", insertFile, "f1", "projects/d.md", "projects/d.md", "d.md", 0, strings.ToUpper(md5), now)
	expectRefused(t, connection, "32-character MD5", insertFile, "f1", "projects/e.md", "projects/e.md", "e.md", 0, md5[:31], now)
	// Distinct paths with identical bytes stay distinct rows.
	mustExec(t, connection, insertFile, "f1", "projects/copy.md", "projects/copy.md", "copy.md", 0, md5, now)

	// Dependent memberships follow their owner; a link keeps its row and
	// loses only its target.
	mustExec(t, connection, `INSERT INTO project_tags (project_id, tag_id) VALUES ('p1', 't1')`)
	mustExec(t, connection, `INSERT INTO project_aliases (project_id, alias, alias_key) VALUES ('p1', 'AP', 'ap')`)
	mustExec(t, connection, `INSERT INTO file_tags (file_id, tag_id) VALUES (1, 't1')`)
	mustExec(t, connection, `INSERT INTO links (source_id, ordinal, target_id, resolution) VALUES (2, 0, 1, 'resolved')`)
	expectRefused(t, connection, "link resolution values", `INSERT INTO links (source_id, ordinal, resolution) VALUES (2, 1, 'maybe')`)
	mustExec(t, connection, `DELETE FROM files WHERE id = 1`)
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM file_tags`); count != 0 {
		t.Errorf("%d file tags outlived their file", count)
	}
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM links WHERE source_id = 2 AND target_id IS NULL`); count != 1 {
		t.Error("a link to a deleted file was not kept with a null target")
	}
	mustExec(t, connection, `DELETE FROM tags WHERE id = 't1'`)
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM project_tags`); count != 0 {
		t.Errorf("%d project tags outlived their tag", count)
	}
	// A folder that goes away detaches its project instead of deleting it.
	mustExec(t, connection, `DELETE FROM folders WHERE id = 'f1'`)
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM projects WHERE id = 'p1' AND root_folder_id IS NULL`); count != 1 {
		t.Error("deleting a folder row deleted its project or kept a dangling root")
	}
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM project_aliases WHERE project_id = 'p1'`); count != 1 {
		t.Error("the project lost its aliases with its folder")
	}
}

func TestIndexSchemaSupportsSearch(t *testing.T) {
	connection, err := OpenInMemory(SchemaIndex)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	mustExec(t, connection, `INSERT INTO search_documents (rowid, title, headings, body, source_md5, parser_version)
		VALUES (7, 'Annual planning', 'Budget', 'The résumé of the fiscal year', 'd41d8cd98f00b204e9800998ecf8427e', '1')`)
	for _, query := range []string{"annual", "budget", "fiscal", "resume", "title:planning"} {
		if rowID := queryInt(t, connection, `SELECT rowid FROM search_documents WHERE search_documents MATCH ?`, query); rowID != 7 {
			t.Errorf("the search for %q found row %d, want 7", query, rowID)
		}
	}
	// The digest and the parser version are stored, not searched.
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM search_documents WHERE search_documents MATCH ?`, "d41d8cd98f00b204e9800998ecf8427e"); count != 0 {
		t.Error("the source digest is part of the search text")
	}
}

func TestLocalSchemaSupportsJobs(t *testing.T) {
	connection, err := OpenInMemory(SchemaLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	insertJob := `INSERT INTO jobs (id, kind, path_key, input_hash, state) VALUES (?, 'pdf', 'projects/a.pdf', 'h1', ?)`
	mustExec(t, connection, insertJob, "j1", "queued")
	expectRefused(t, connection, "one live job per kind, path and input", insertJob, "j2", "queued")
	expectRefused(t, connection, "one live job per kind, path and input", insertJob, "j3", "running")
	expectRefused(t, connection, "job states", insertJob, "j4", "paused")
	// A finished job does not block the next one.
	mustExec(t, connection, `UPDATE jobs SET state = 'done' WHERE id = 'j1'`)
	mustExec(t, connection, insertJob, "j5", "queued")

	mustExec(t, connection, `INSERT INTO operations (operation_id, root_id, kind, state, created_at) VALUES ('o1', 'w1', 'move', 'pending', 'now')`)
	mustExec(t, connection, `INSERT INTO operation_steps (operation_id, sequence) VALUES ('o1', 1)`)
	expectRefused(t, connection, "a step needs its operation", `INSERT INTO operation_steps (operation_id, sequence) VALUES ('missing', 1)`)
	expectRefused(t, connection, "operation states", `UPDATE operations SET state = 'unknown' WHERE operation_id = 'o1'`)
	expectRefused(t, connection, "operation payloads hold JSON", `UPDATE operations SET payload = 'nope' WHERE operation_id = 'o1'`)
	mustExec(t, connection, `DELETE FROM operations WHERE operation_id = 'o1'`)
	if count := queryInt(t, connection, `SELECT COUNT(*) FROM operation_steps`); count != 0 {
		t.Errorf("%d steps outlived their operation", count)
	}
}

func TestRefusesNewerSchema(t *testing.T) {
	for _, schema := range allSchemas {
		t.Run(string(schema), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), string(schema)+".db")
			connection := openAt(t, path, schema)
			mustExec(t, connection, `CREATE TABLE marker (value TEXT)`)
			mustExec(t, connection, `INSERT INTO marker (value) VALUES ('kept')`)
			// A newer build applied a migration this one does not embed.
			mustExec(t, connection, `INSERT INTO schema_migrations (name, checksum, applied_at) VALUES ('9999_from_the_future.sql', 'abc', 'later')`)
			mustExec(t, connection, `PRAGMA user_version = 9999`)
			if pending, err := PendingMigrations(connection, schema); err != nil || pending != 0 {
				t.Errorf("PendingMigrations on a newer database = %d, %v; want 0", pending, err)
			}
			if err := connection.Close(); err != nil {
				t.Fatal(err)
			}

			reopened, err := Open(path, schema)
			if !errors.Is(err, ErrNewerSchema) {
				if reopened != nil {
					reopened.Close()
				}
				t.Fatalf("Open = %v, want ErrNewerSchema", err)
			}
			if reopened != nil {
				t.Error("a newer database was still opened for writing")
			}

			// Nothing was downgraded in place.
			raw, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if version := queryInt(t, raw, `PRAGMA user_version`); version != 9999 {
				t.Errorf("user_version was rewritten to %d", version)
			}
			if count := queryInt(t, raw, `SELECT COUNT(*) FROM schema_migrations WHERE name = '9999_from_the_future.sql'`); count != 1 {
				t.Error("the record of the newer migration was removed")
			}
			if value := queryText(t, raw, `SELECT value FROM marker`); value != "kept" {
				t.Errorf("the data changed: %q", value)
			}
		})
	}
}

func TestRefusesChangedMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.db")
	connection := openAt(t, path, SchemaCatalog)
	original := queryText(t, connection, `SELECT checksum FROM schema_migrations ORDER BY name LIMIT 1`)
	mustExec(t, connection, `UPDATE schema_migrations SET checksum = ? WHERE checksum = ?`, strings.Repeat("0", 64), original)
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, SchemaCatalog)
	if !errors.Is(err, ErrChangedMigration) {
		if reopened != nil {
			reopened.Close()
		}
		t.Fatalf("Open = %v, want ErrChangedMigration", err)
	}
	if errors.Is(err, ErrNewerSchema) {
		t.Error("an altered migration reads as a newer schema")
	}

	// A record from before checksums were kept is accepted.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, raw, `UPDATE schema_migrations SET checksum = ''`)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := Open(path, SchemaCatalog)
	if err != nil {
		t.Fatalf("a migration recorded without a checksum was refused: %v", err)
	}
	legacy.Close()
}

func TestPendingMigrationsCountsWithoutChanging(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	mustExec(t, raw, `CREATE TABLE marker (value TEXT)`)
	for _, schema := range allSchemas {
		pending, err := PendingMigrations(raw, schema)
		if err != nil || pending != SchemaVersion(schema) {
			t.Errorf("PendingMigrations(%s) on a database never migrated = %d, %v; want %d", schema, pending, err, SchemaVersion(schema))
		}
	}
	if count := queryInt(t, raw, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'schema_migrations'`); count != 0 {
		t.Error("counting the pending migrations created the migrations table")
	}
}

func TestSnapshotIsStandaloneAndVerified(t *testing.T) {
	workingDirectory := t.TempDir()
	source := openAt(t, filepath.Join(workingDirectory, "catalog.db"), SchemaCatalog)
	mustExec(t, source, `INSERT INTO workspace (id, schema_version, generation, created_at, writer_id) VALUES ('w1', 1, 7, 'now', 'device')`)
	mustExec(t, source, `INSERT INTO folders (id, parent_id, path, path_key) VALUES ('root', NULL, '', '')`)
	for index := 0; index < 200; index++ {
		mustExec(t, source, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, 'now')`,
			"key-"+strings.Repeat("x", index%7)+"-"+string(rune('a'+index%26))+string(rune('a'+index/26)), `"`+strings.Repeat("v", 200)+`"`)
	}
	// The rows are committed but may still sit in the WAL of the source.
	if _, err := os.Stat(filepath.Join(workingDirectory, "catalog.db-wal")); err != nil {
		t.Fatalf("the working copy is not in WAL mode: %v", err)
	}

	snapshotDirectory := t.TempDir()
	destination := filepath.Join(snapshotDirectory, "index.db")
	// A leftover staging file from an interrupted run is replaced.
	if err := os.WriteFile(destination, []byte("leftover from an interrupted publication"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest, err := Snapshot(context.Background(), source, destination)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	// One closed file: no journal, WAL or shared memory beside it.
	if names := directoryNames(t, snapshotDirectory); len(names) != 1 || names[0] != "index.db" {
		t.Errorf("the snapshot folder holds %q, want only index.db", names)
	}
	fileDigest, err := FileDigest(destination)
	if err != nil {
		t.Fatal(err)
	}
	if digest != fileDigest || len(digest) != 64 || digest != strings.ToLower(digest) {
		t.Errorf("Snapshot returned the digest %q, the file has %q", digest, fileDigest)
	}

	// The header is readable without opening the database and marks it ours.
	header, err := ProbeHeader(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !header.Owned() || int(header.UserVersion) != SchemaVersion(SchemaCatalog) {
		t.Errorf("the snapshot header is %+v", header)
	}

	if err := Verify(destination); err != nil {
		t.Errorf("Verify on a fresh snapshot: %v", err)
	}
	// Verifying is read-only: same bytes, no companion files.
	if after, _ := FileDigest(destination); after != digest {
		t.Error("verifying the snapshot changed it")
	}
	if names := directoryNames(t, snapshotDirectory); len(names) != 1 {
		t.Errorf("verifying the snapshot left %q", names)
	}

	// The single file is the whole database: copied alone to another
	// folder, it holds every row.
	content, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "copied.db")
	if err := os.WriteFile(elsewhere, content, 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := sql.Open("sqlite", elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	if count := queryInt(t, copied, `SELECT COUNT(*) FROM settings`); count != 200 {
		t.Errorf("the copied snapshot holds %d settings, want 200", count)
	}
	if generation := queryInt(t, copied, `SELECT generation FROM workspace WHERE id = 'w1'`); generation != 7 {
		t.Errorf("the copied snapshot holds generation %d, want 7", generation)
	}
	if mode := queryText(t, copied, `PRAGMA journal_mode`); mode != "delete" {
		t.Errorf("the snapshot is in journal mode %s, want delete", mode)
	}
	if applicationID := queryInt(t, copied, `PRAGMA application_id`); applicationID != ApplicationID {
		t.Errorf("the snapshot has application_id %#x, want %#x", applicationID, ApplicationID)
	}
	if applied := queryInt(t, copied, `SELECT COUNT(*) FROM schema_migrations`); applied != SchemaVersion(SchemaCatalog) {
		t.Errorf("the snapshot records %d migrations, want %d", applied, SchemaVersion(SchemaCatalog))
	}

	// The working copy keeps working, in WAL mode, and a later snapshot
	// sees later rows while the first file stays as it was.
	if mode := queryText(t, source, `PRAGMA journal_mode`); mode != "wal" {
		t.Errorf("the working copy left WAL mode: %s", mode)
	}
	mustExec(t, source, `INSERT INTO settings (key, value, updated_at) VALUES ('after', '1', 'now')`)
	if unchanged, _ := FileDigest(destination); unchanged != digest {
		t.Error("a write to the working copy changed the published snapshot")
	}
	second := filepath.Join(snapshotDirectory, "second.db")
	secondDigest, err := Snapshot(context.Background(), source, second)
	if err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}
	if secondDigest == digest {
		t.Error("two snapshots of different content share a digest")
	}
	if names := directoryNames(t, snapshotDirectory); len(names) != 2 {
		t.Errorf("the snapshot folder holds %q, want two files", names)
	}

	// A cancelled context stops before anything is published.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	third := filepath.Join(snapshotDirectory, "third.db")
	if _, err := Snapshot(cancelled, source, third); err == nil {
		t.Error("Snapshot ran with a cancelled context")
	}
	if _, err := os.Stat(third); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a cancelled snapshot left a file")
	}

	// The destination folder must exist: nothing is created around it.
	if _, err := Snapshot(context.Background(), source, filepath.Join(snapshotDirectory, "absent", "x.db")); err == nil {
		t.Error("Snapshot into a missing folder succeeded")
	}
}

func TestSnapshotOfInMemoryDatabase(t *testing.T) {
	source, err := OpenInMemory(SchemaCatalog)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	mustExec(t, source, `INSERT INTO settings (key, value, updated_at) VALUES ('k', '1', 'now')`)
	destination := filepath.Join(t.TempDir(), "index.db")
	if _, err := Snapshot(context.Background(), source, destination); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := Verify(destination); err != nil {
		t.Errorf("Verify: %v", err)
	}
	header, err := ProbeHeader(destination)
	if err != nil || !header.Owned() {
		t.Errorf("the snapshot header is %+v, %v", header, err)
	}
}

func TestVerifyDetectsDamage(t *testing.T) {
	directory := t.TempDir()
	source := openAt(t, filepath.Join(directory, "catalog.db"), SchemaCatalog)
	for index := 0; index < 300; index++ {
		mustExec(t, source, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, 'now')`,
			strings.Repeat("k", 20)+string(rune('a'+index%26))+string(rune('a'+index/26)), `"`+strings.Repeat("v", 300)+`"`)
	}

	t.Run("overwritten pages", func(t *testing.T) {
		damaged := filepath.Join(t.TempDir(), "damaged.db")
		if _, err := Snapshot(context.Background(), source, damaged); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(damaged)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the first page, so the file still opens, and wreck the rest.
		for index := 4096; index < len(content); index++ {
			content[index] = 0xA5
		}
		if err := os.WriteFile(damaged, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Verify(damaged); err == nil {
			t.Error("Verify accepted a database with overwritten pages")
		}
	})

	t.Run("an incomplete download", func(t *testing.T) {
		truncated := filepath.Join(t.TempDir(), "truncated.db")
		if _, err := Snapshot(context.Background(), source, truncated); err != nil {
			t.Fatal(err)
		}
		information, err := os.Stat(truncated)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(truncated, information.Size()/2); err != nil {
			t.Fatal(err)
		}
		if err := Verify(truncated); err == nil {
			t.Error("Verify accepted half a database")
		}
	})

	t.Run("a broken foreign key", func(t *testing.T) {
		orphaned := filepath.Join(t.TempDir(), "orphaned.db")
		if _, err := Snapshot(context.Background(), source, orphaned); err != nil {
			t.Fatal(err)
		}
		// Written without foreign keys, as another tool could.
		raw, err := sql.Open("sqlite", orphaned)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, raw, `INSERT INTO files (folder_id, path, path_key, name, size, mtime_ns, md5, indexed_at)
			VALUES ('missing-folder', 'a.md', 'a.md', 'a.md', 0, 1, 'd41d8cd98f00b204e9800998ecf8427e', 'now')`)
		if err := raw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := Verify(orphaned); err == nil {
			t.Error("Verify accepted a row that breaks a foreign key")
		}
		if err := Seal(orphaned); err == nil {
			t.Error("Seal accepted a row that breaks a foreign key")
		}
	})

	t.Run("not a database", func(t *testing.T) {
		text := filepath.Join(t.TempDir(), "notes.db")
		if err := os.WriteFile(text, []byte(strings.Repeat("This is a text file, not a database.\n", 200)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Verify(text); err == nil {
			t.Error("Verify accepted a text file")
		}
	})

	t.Run("a missing file is not created", func(t *testing.T) {
		missingDirectory := t.TempDir()
		missing := filepath.Join(missingDirectory, "missing.db")
		if err := Verify(missing); err == nil {
			t.Error("Verify accepted a missing file")
		}
		if names := directoryNames(t, missingDirectory); len(names) != 0 {
			t.Errorf("verifying a missing file created %q", names)
		}
	})

	t.Run("a path with characters that end a URI", func(t *testing.T) {
		odd := filepath.Join(t.TempDir(), "Ron's #1 dossier 100% & more")
		if err := os.Mkdir(odd, 0o755); err != nil {
			t.Fatal(err)
		}
		destination := filepath.Join(odd, "index #2 100%.db")
		if _, err := Snapshot(context.Background(), source, destination); err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if err := Verify(destination); err != nil {
			t.Errorf("Verify: %v", err)
		}
		if names := directoryNames(t, odd); len(names) != 1 || names[0] != "index #2 100%.db" {
			t.Errorf("the folder holds %q, want only the snapshot", names)
		}
	})
}

func TestProbeHeaderTellsOwnedFromForeign(t *testing.T) {
	directory := t.TempDir()
	closeDatabase := func(connection *sql.DB) {
		t.Helper()
		if err := connection.Close(); err != nil {
			t.Fatal(err)
		}
	}

	catalogPath := filepath.Join(directory, "index.db")
	working := openAt(t, filepath.Join(t.TempDir(), "catalog.db"), SchemaCatalog)
	if _, err := Snapshot(context.Background(), working, catalogPath); err != nil {
		t.Fatal(err)
	}

	localPath := filepath.Join(directory, "local.db")
	local, err := Open(localPath, SchemaLocal)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, local, `PRAGMA wal_checkpoint(TRUNCATE)`)
	closeDatabase(local)

	// A database of another tool, such as the index of a notes app.
	foreignPath := filepath.Join(directory, "content.db")
	foreign, err := sql.Open("sqlite", foreignPath)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, foreign, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`)
	mustExec(t, foreign, `PRAGMA user_version = 12`)
	closeDatabase(foreign)

	// A database that carries another application identifier.
	otherPath := filepath.Join(directory, "dossier.db")
	other, err := sql.Open("sqlite", otherPath)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, other, `CREATE TABLE workspace (id TEXT)`)
	mustExec(t, other, `PRAGMA application_id = 1196444487`)
	mustExec(t, other, `PRAGMA user_version = 1`)
	closeDatabase(other)

	writeBytes := func(name string, content []byte) string {
		t.Helper()
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The magic text alone, as a truncated download would leave it.
	magicOnly := writeBytes("magic-only.db", []byte(headerMagic))
	almostHeader := writeBytes("almost.db", append([]byte(headerMagic), make([]byte, headerLength-len(headerMagic)-1)...))
	// Our identifier at the right offset without the SQLite magic.
	forged := make([]byte, 4096)
	copy(forged, "Not an SQLite db")
	forged[headerApplicationIDStart], forged[headerApplicationIDStart+1] = 0x4E, 0x42
	forged[headerApplicationIDStart+2], forged[headerApplicationIDStart+3] = 0x4B, 0x31
	forgedPath := writeBytes("forged.db", forged)
	textPath := writeBytes("notes.db", []byte(strings.Repeat("Plain text that happens to be called .db\n", 10)))
	emptyPath := writeBytes("empty.db", nil)

	cases := []struct {
		name        string
		path        string
		sqlite      bool
		owned       bool
		userVersion int
	}{
		{"a published catalog", catalogPath, true, true, SchemaVersion(SchemaCatalog)},
		{"the local database of the app", localPath, true, false, SchemaVersion(SchemaLocal)},
		{"a database of another tool", foreignPath, true, false, 12},
		{"another application identifier", otherPath, true, false, 1},
		{"only the magic text", magicOnly, false, false, 0},
		{"one byte short of a header", almostHeader, false, false, 0},
		{"our identifier without the magic text", forgedPath, false, false, 0},
		{"a text file", textPath, false, false, 0},
		{"an empty file", emptyPath, false, false, 0},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			before, err := os.Stat(testCase.path)
			if err != nil {
				t.Fatal(err)
			}
			namesBefore := directoryNames(t, directory)
			header, err := ProbeHeader(testCase.path)
			if err != nil {
				t.Fatalf("ProbeHeader: %v", err)
			}
			if header.SQLite != testCase.sqlite || header.Owned() != testCase.owned || int(header.UserVersion) != testCase.userVersion {
				t.Errorf("header = %+v (owned %v), want SQLite %v, owned %v, version %d",
					header, header.Owned(), testCase.sqlite, testCase.owned, testCase.userVersion)
			}
			if testCase.owned && header.ApplicationID != ApplicationID {
				t.Errorf("ApplicationID = %#x, want %#x", header.ApplicationID, ApplicationID)
			}
			// Probing opens nothing as a database: no journal, no lock
			// file, no change of size or time.
			after, err := os.Stat(testCase.path)
			if err != nil {
				t.Fatal(err)
			}
			if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
				t.Error("probing changed the file")
			}
			if namesAfter := directoryNames(t, directory); strings.Join(namesAfter, "|") != strings.Join(namesBefore, "|") {
				t.Errorf("probing left files behind: %q", namesAfter)
			}
		})
	}

	if _, err := ProbeHeader(filepath.Join(directory, "absent.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("probing a missing file = %v, want a not-exist error", err)
	}
	if _, err := os.Stat(filepath.Join(directory, "absent.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("probing a missing file created it")
	}

	if (Header{SQLite: false, ApplicationID: ApplicationID}).Owned() {
		t.Error("a file that is not SQLite is owned")
	}
	if (Header{SQLite: true}).Owned() {
		t.Error("a database without an application identifier is owned")
	}
	// "NBK1" in ASCII.
	if ApplicationID != 0x4E424B31 {
		t.Errorf("the application identifier changed to %#x: existing dossiers would read as foreign", ApplicationID)
	}
}

func TestStoredTimesSortAndRoundTrip(t *testing.T) {
	base := time.Date(2026, 12, 18, 9, 30, 15, 0, time.UTC)
	moments := []time.Time{
		base,
		base.Add(100 * time.Millisecond),
		base.Add(150 * time.Millisecond),
		base.Add(150*time.Millisecond + time.Nanosecond),
		base.Add(time.Second),
		base.Add(24 * time.Hour),
		base.AddDate(1, 0, 0),
	}
	var formatted []string
	for _, moment := range moments {
		text := FormatTime(moment)
		if len(text) != len("2026-12-18T09:30:15.000000000Z") || !strings.HasSuffix(text, "Z") {
			t.Errorf("FormatTime = %q, want fixed-width UTC text", text)
		}
		if parsed := ParseTime(text); !parsed.Equal(moment) {
			t.Errorf("ParseTime(FormatTime(%v)) = %v", moment, parsed)
		}
		formatted = append(formatted, text)
	}
	if !sort.StringsAreSorted(formatted) {
		t.Errorf("the stored text does not sort like the times: %q", formatted)
	}

	// Another zone is stored as the same instant in UTC.
	eastern := time.FixedZone("EST", -5*60*60)
	local := time.Date(2026, 12, 18, 4, 30, 15, 0, eastern)
	if FormatTime(local) != FormatTime(base) {
		t.Errorf("FormatTime of the same instant in two zones differs: %q and %q", FormatTime(local), FormatTime(base))
	}

	// Text written before the fixed width still reads.
	if parsed := ParseTime("2026-12-18T09:30:15Z"); !parsed.Equal(base) {
		t.Errorf("ParseTime of text without a fraction = %v", parsed)
	}
	if parsed := ParseTime("2026-12-18T04:30:15.5-05:00"); !parsed.Equal(base.Add(500 * time.Millisecond)) {
		t.Errorf("ParseTime of text with an offset = %v", parsed)
	}
	for _, malformed := range []string{"", "yesterday", "2026-12-18", "1766050215"} {
		if parsed := ParseTime(malformed); !parsed.IsZero() {
			t.Errorf("ParseTime(%q) = %v, want the zero time", malformed, parsed)
		}
	}
}

func TestCompaniesBecomeEntitiesWithPersonalAsDefault(t *testing.T) {
	cases := map[string]string{
		"without a Personal record": "",
		"with an archived Personal record": `INSERT INTO companies (id, org_key, name, name_key, color, archived_at)
			VALUES ('mine', 'personal', 'Personal', 'personal', '#112233', '2026-12-01T00:00:00Z')`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.db")
			old, err := sql.Open("sqlite", path+connectionOptions)
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, old, `CREATE TABLE schema_migrations (name TEXT PRIMARY KEY, checksum TEXT NOT NULL DEFAULT '', applied_at TEXT NOT NULL DEFAULT '')`)
			for _, migration := range []string{"0001_catalog.sql", "0002_people_and_inbox.sql"} {
				if err := applyMigration(old, "migrations/catalog/"+migration); err != nil {
					t.Fatal(err)
				}
			}
			mustExec(t, old, `INSERT INTO companies (id, org_key, name, name_key, color, is_default) VALUES ('c1', 'ppfa', 'PPFA', 'ppfa', '#087565', 1)`)
			mustExec(t, old, `INSERT INTO projects (id, display_name, company_id) VALUES ('p1', 'Atlas', 'c1')`)
			if extra != "" {
				mustExec(t, old, extra)
			}
			old.Close()

			upgraded := openAt(t, path, SchemaCatalog)
			defer upgraded.Close()
			var entityID, defaultKey string
			var total int
			if err := upgraded.QueryRow(`SELECT entity_id FROM projects WHERE id = 'p1'`).Scan(&entityID); err != nil || entityID != "c1" {
				t.Errorf("the project has entity %q (%v)", entityID, err)
			}
			if err := upgraded.QueryRow(`SELECT org_key FROM entities WHERE is_default = 1 AND archived_at IS NULL`).Scan(&defaultKey); err != nil || defaultKey != "personal" {
				t.Errorf("the default is %q (%v)", defaultKey, err)
			}
			if err := upgraded.QueryRow(`SELECT COUNT(*) FROM entities`).Scan(&total); err != nil || total != 2 {
				t.Errorf("%d entities (%v), want 2", total, err)
			}
		})
	}
}
