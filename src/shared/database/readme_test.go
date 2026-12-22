package database

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	readmePath    = "../../../README.md"
	schemaHeading = "\n## Database schema\n"
)

var (
	databaseLine = regexp.MustCompile("^### .*\\(`([a-z]+)`\\)$")
	tableLine    = regexp.MustCompile("^#### `([a-z_]+)`$")
	columnLine   = regexp.MustCompile("^\\| `([a-z0-9_]+)` \\| ([A-Z]*) *\\|")
)

// The README outlines every table and column: a schema change that leaves it
// behind fails here.
func TestReadmeOutlinesTheSchema(t *testing.T) {
	content, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(content), schemaHeading)
	if !found {
		t.Fatalf("the README has no %q section", strings.TrimSpace(schemaHeading))
	}
	section, _, _ = strings.Cut(section, "\n## ")
	documented := documentedColumns(section)

	for _, schema := range []Schema{SchemaCatalog, SchemaLocal, SchemaDevice, SchemaIndex} {
		names, err := migrationNames(schema)
		if err != nil {
			t.Fatal(err)
		}
		latest := string(schema) + "/" + baseName(names[len(names)-1])
		if !strings.Contains(section, "`"+latest+"`") {
			t.Errorf("update the README schema outline: it does not name the latest migration %s", latest)
		}
		actual := actualColumns(t, schema)
		for column := range actual {
			if !slices.Contains(documented[schema], column) {
				t.Errorf("%s: %q is missing from the README", schema, column)
			}
		}
		for _, column := range documented[schema] {
			if !actual[column] {
				t.Errorf("%s: the README lists %q, which the schema does not have", schema, column)
			}
		}
	}
}

// documentedColumns reads "table.column TYPE" entries for each database.
func documentedColumns(section string) map[Schema][]string {
	columns := map[Schema][]string{}
	var schema Schema
	var table string
	for _, line := range strings.Split(section, "\n") {
		if match := databaseLine.FindStringSubmatch(line); match != nil {
			schema, table = Schema(match[1]), ""
		} else if match := tableLine.FindStringSubmatch(line); match != nil {
			table = match[1]
		} else if match := columnLine.FindStringSubmatch(line); match != nil && table != "" {
			columns[schema] = append(columns[schema], table+"."+match[1]+" "+match[2])
		}
	}
	return columns
}

// actualColumns reads the same entries from a freshly migrated database. The
// migrations table and the storage tables of full-text search are left out.
func actualColumns(t *testing.T, schema Schema) map[string]bool {
	t.Helper()
	connection, err := OpenInMemory(schema)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	rows, err := connection.Query(`SELECT tables.name, columns.name, columns.type
		FROM pragma_table_list AS tables, pragma_table_xinfo(tables.name) AS columns
		WHERE tables.schema = 'main' AND tables.type IN ('table', 'virtual', 'view')
		AND tables.name NOT LIKE 'sqlite_%' AND tables.name <> 'schema_migrations'
		AND columns.hidden <> 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var table, column, kind string
		if err := rows.Scan(&table, &column, &kind); err != nil {
			t.Fatal(err)
		}
		columns[table+"."+column+" "+strings.ToUpper(kind)] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}
