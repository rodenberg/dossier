package ask

// The tools that look things up only read: the database is opened read
// only with no way to attach another file, and files are read only where the
// dossier shows them, plus its journal.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

const (
	journalFolder   = visibility.CaptureFolder + "/journal"
	maximumRows     = 50
	maximumHits     = 10
	maximumFile     = 20000
	maximumResult   = 30000
	maximumScanned  = 4 << 20
	excerptRadius   = 160
	maximumSQLBytes = 4000
)

func definition(name, description, argument string) map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description,
		"parameters": map[string]any{"type": "object", "required": []string{argument},
			"properties": map[string]any{argument: map[string]any{"type": "string"}}}}}
}

var definitions = []any{
	definition("search_notes", "Full-text search of note contents. All words must match, so use one to three.", "words"),
	definition("search_journal", "Search meeting documents and activity digests, newest first. All words must match.", "words"),
	definition("query_database", "Run one SQLite SELECT on files, projects, people, tags, meetings and activities.", "sql"),
	definition("read_file", "Read a note or journal file by its path.", "path"),
	definition("list_folder", "List the files and folders in a folder; an empty path is the root.", "path"),
	map[string]any{"type": "function", "function": map[string]any{"name": "create_file",
		"description": "Create a new .md, .txt, .csv or .json file. Existing files cannot be changed.",
		"parameters": map[string]any{"type": "object", "required": []string{"path", "content"}, "properties": map[string]any{
			"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}}}},
}

type toolbox struct {
	current *session.Session
	catalog *sql.DB
	pinned  *sql.Conn
	schema  string
	// seen are the paths the tools returned, made those they created.
	seen map[string]bool
	made map[string]bool
	// folder is where the person asked from.
	folder string
}

// openToolbox opens its own read-only connection to the catalog.
func openToolbox(ctx context.Context, current *session.Session) (*toolbox, error) {
	var sequence int
	var name, file string
	if err := current.Catalog.QueryRowContext(ctx, `PRAGMA database_list`).Scan(&sequence, &name, &file); err != nil {
		return nil, err
	}
	catalog, err := sql.Open("sqlite", "file:"+(&url.URL{Path: file}).EscapedPath()+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	tools := &toolbox{current: current, catalog: catalog, seen: map[string]bool{}, made: map[string]bool{}}
	if tools.pinned, err = catalog.Conn(ctx); err == nil {
		_, err = sqlite.Limit(tools.pinned, sqlitelib.SQLITE_LIMIT_ATTACHED, 0)
	}
	if err == nil {
		tools.schema, err = readSchema(ctx, tools.pinned)
	}
	if err != nil {
		tools.close()
		return nil, err
	}
	return tools, nil
}

func (tools *toolbox) close() {
	if tools.pinned != nil {
		_ = tools.pinned.Close()
	}
	_ = tools.catalog.Close()
}

func readSchema(ctx context.Context, connection *sql.Conn) (string, error) {
	rows, err := connection.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND sql IS NOT NULL
		AND name NOT IN ('schema_migrations', 'settings', 'workspace')`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return "", err
		}
		tables = append(tables, statement)
	}
	return strings.Join(tables, "\n"), rows.Err()
}

// call runs one tool and returns its result as JSON, and what it looked up.
func (tools *toolbox) call(ctx context.Context, name string, arguments map[string]any) (string, string) {
	text := func(key string) string { value, _ := arguments[key].(string); return value }
	var result any
	var search string
	var err error
	switch name {
	case "search_notes":
		search = "Searched notes for " + text("words")
		result, err = tools.searchNotes(ctx, text("words"))
	case "search_journal":
		search = "Searched the journal for " + text("words")
		result, err = tools.searchJournal(ctx, text("words"))
	case "query_database":
		search = "Queried the database"
		result, err = tools.query(ctx, text("sql"))
	case "read_file":
		search = "Read " + text("path")
		result, err = tools.read(text("path"))
	case "list_folder":
		search = "Listed " + cmp.Or(text("path"), "the root")
		result, err = tools.list(text("path"))
	case "create_file":
		search = "Created " + text("path")
		result, err = tools.create(text("path"), text("content"))
		if err != nil {
			search = "Could not create " + text("path")
		}
	default:
		search, err = "Unknown tool "+name, errors.New("there is no such tool")
	}
	if err != nil {
		result = map[string]string{"error": err.Error()}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return `{"error":"the result cannot be shown"}`, search
	}
	return cut(string(encoded), maximumResult), search
}

func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + " ...[cut]"
}

// named returns the paths the tools gave that the answer mentions.
func (tools *toolbox) named(answer string) []string {
	mentioned := map[string]bool{}
	for path := range tools.seen {
		if strings.Contains(answer, path) && !tools.made[path] {
			mentioned[path] = true
		}
	}
	return sorted(mentioned)
}

func sorted(paths map[string]bool) []string {
	files := []string{}
	for path := range paths {
		files = append(files, path)
	}
	sort.Strings(files)
	return files
}

type hit struct {
	Path    string `json:"path"`
	Excerpt string `json:"excerpt"`
}

func words(query string) []string {
	return strings.FieldsFunc(strings.ToLower(query), func(character rune) bool {
		return !unicode.IsLetter(character) && !unicode.IsDigit(character)
	})
}

func (tools *toolbox) searchNotes(ctx context.Context, query string) ([]hit, error) {
	terms := words(query)
	if len(terms) == 0 {
		return nil, errors.New("give some words")
	}
	expression := `"` + strings.Join(terms, `" "`) + `"*`
	rows, err := tools.current.Index.QueryContext(ctx, `SELECT d.path, snippet(search_documents, 2, '', '', '...', 40)
		FROM search_documents JOIN documents d ON d.file_id = search_documents.rowid
		WHERE search_documents MATCH ? ORDER BY bm25(search_documents, 10.0, 4.0, 1.0) LIMIT 40`, expression)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := []hit{}
	for rows.Next() && len(hits) < maximumHits {
		var found hit
		if err := rows.Scan(&found.Path, &found.Excerpt); err != nil {
			return nil, err
		}
		if tools.current.Rules().Indexed(found.Path, false) {
			tools.seen[found.Path] = true
			hits = append(hits, found)
		}
	}
	return hits, rows.Err()
}

func (tools *toolbox) searchJournal(ctx context.Context, query string) ([]hit, error) {
	terms := words(query)
	if len(terms) == 0 {
		return nil, errors.New("give some words")
	}
	hits := []hit{}
	root, information, err := tools.current.Locate(journalFolder)
	if err != nil || information == nil {
		return hits, nil
	}
	type entry struct {
		path     string
		modified int64
	}
	var entries []entry
	err = filepath.WalkDir(root, func(absolute string, found fs.DirEntry, walkError error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkError != nil || found.IsDir() {
			return nil
		}
		extension := strings.ToLower(filepath.Ext(found.Name()))
		information, err := found.Info()
		relative, inside := tools.current.Relative(absolute)
		if err == nil && inside && (extension == ".md" || extension == ".json") && information.Mode().IsRegular() &&
			!atomicfile.Dataless(information) && information.Size() <= maximumScanned {
			entries = append(entries, entry{relative, information.ModTime().UnixNano()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(left, right entry) int { return int(min(1, max(-1, right.modified-left.modified))) })
	for _, candidate := range entries {
		if len(hits) == maximumHits {
			break
		}
		absolute, _, err := tools.current.Locate(candidate.path)
		if err != nil {
			continue
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			continue
		}
		lower := strings.ToLower(string(content))
		if slices.ContainsFunc(terms, func(term string) bool {
			return !strings.Contains(lower, term) && !strings.Contains(strings.ToLower(candidate.path), term)
		}) {
			continue
		}
		at := max(0, strings.Index(lower, terms[0]))
		from, to := max(0, at-excerptRadius), min(len(lower), at+excerptRadius)
		tools.seen[candidate.path] = true
		// Lowering can change lengths, so the excerpt is cut from the lowered text.
		hits = append(hits, hit{Path: candidate.path, Excerpt: strings.ToValidUTF8(lower[from:to], "")})
	}
	return hits, nil
}

// query runs one SELECT. The connection cannot write or attach files.
func (tools *toolbox) query(ctx context.Context, statement string) ([]map[string]any, error) {
	statement = strings.TrimSuffix(strings.TrimSpace(statement), ";")
	lower := strings.ToLower(statement)
	if len(statement) > maximumSQLBytes || !strings.HasPrefix(lower, "select") && !strings.HasPrefix(lower, "with") {
		return nil, errors.New("only one SELECT statement is allowed")
	}
	rows, err := tools.pinned.QueryContext(ctx, statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]any{}
	for rows.Next() && len(result) < maximumRows {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for index, column := range columns {
			if content, ok := values[index].([]byte); ok {
				row[column] = fmt.Sprintf("%d bytes", len(content))
				continue
			}
			row[column] = values[index]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// read returns the text of a file the dossier shows, or of its journal.
func (tools *toolbox) read(path string) (map[string]string, error) {
	relative := pathkeys.Normalize(path)
	refused := errors.New("that file cannot be read")
	journal := strings.HasPrefix(relative, journalFolder+"/")
	if pathkeys.Escapes(path) || !journal && !tools.readable(relative, false) {
		return nil, refused
	}
	absolute, information, err := tools.current.Locate(relative)
	if err != nil || information == nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		return nil, refused
	}
	file, err := os.Open(absolute)
	if err != nil {
		return nil, refused
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximumFile+utf8.UTFMax))
	if err != nil || strings.ContainsRune(string(content), 0) {
		return nil, refused
	}
	tools.seen[relative] = true
	return map[string]string{"path": relative, "text": cut(strings.ToValidUTF8(string(content), ""), maximumFile)}, nil
}
