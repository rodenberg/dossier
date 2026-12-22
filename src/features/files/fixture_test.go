package files

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/journal"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

// fakeProjects stands for the catalog feature: it tells which folders are
// project folders and records what the file commands ask of it.
type fakeProjects struct {
	// roots are the project folders, by dossier path.
	roots map[string]domain.Project
	// impact replaces the membership preview of a move when set.
	impact func(sourcePath string, isDirectory bool, destinationFolder string, newName string) (domain.MoveImpact, error)
	// afterMoveError is what AfterMove answers.
	afterMoveError error
	// afterMoves and ensured record the calls, in order.
	afterMoves []string
	ensured    []string
}

func (fake *fakeProjects) ContextFor(current *session.Session, relativePath string, isDirectory bool) (*domain.ProjectContext, error) {
	folder := pathkeys.Normalize(relativePath)
	if !isDirectory {
		folder = pathkeys.Parent(folder)
	}
	for root, project := range fake.roots {
		if pathkeys.Within(current.Key(folder), current.Key(root)) {
			owner := project
			owner.RootPath = root
			return &domain.ProjectContext{Project: owner, FolderPath: folder, IsRoot: current.Key(folder) == current.Key(root), State: "current"}, nil
		}
	}
	return nil, nil
}

func (fake *fakeProjects) MoveImpact(current *session.Session, sourcePath string, isDirectory bool, destinationFolder string, newName string) (domain.MoveImpact, error) {
	if fake.impact != nil {
		return fake.impact(sourcePath, isDirectory, destinationFolder, newName)
	}
	impact := domain.MoveImpact{}
	if source, _ := fake.ContextFor(current, sourcePath, isDirectory); source != nil {
		impact.SourceProject = &source.Project
	}
	if target, _ := fake.ContextFor(current, destinationFolder, true); target != nil {
		impact.TargetProject = &target.Project
	}
	return impact, nil
}

func (fake *fakeProjects) AfterMove(current *session.Session, newPath string) error {
	fake.afterMoves = append(fake.afterMoves, newPath)
	return fake.afterMoveError
}

func (fake *fakeProjects) AfterRename(*session.Session, string, string) error {
	return nil
}

func (fake *fakeProjects) EnsureFolderSidecar(current *session.Session, folderPath string) error {
	fake.ensured = append(fake.ensured, folderPath)
	return nil
}

// fakeIndex stands for the indexing feature: whenever the file commands
// report a change it reads the whole dossier again into the file and link
// rows the link planning relies on.
type fakeIndex struct {
	t       testing.TB
	dossier *sessiontest.Dossier
	// changed records the paths of every call, in order.
	changed [][]string
}

func (index *fakeIndex) Changed(current *session.Session, relativePaths []string) {
	index.changed = append(index.changed, append([]string{}, relativePaths...))
	reindex(index.t, index.dossier)
}

// last returns the paths of the most recent call.
func (index *fakeIndex) last() []string {
	if len(index.changed) == 0 {
		return nil
	}
	return index.changed[len(index.changed)-1]
}

const indexedAt = "2026-12-18T00:00:00.000000000Z"

// reindex brings the file and link rows of the catalog in line with the
// eligible files on disk. Identifiers of files that are still at their path
// are kept.
func reindex(t testing.TB, dossier *sessiontest.Dossier) {
	t.Helper()
	current := dossier.Session
	rules := current.Rules()
	contents := map[string][]byte{}
	var paths []string
	walkError := filepath.WalkDir(dossier.Root, func(absolute string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relative, inside := current.Relative(absolute)
		if !inside || relative == "" {
			return nil
		}
		if !rules.Eligible(relative, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			return nil
		}
		contents[relative] = content
		paths = append(paths, relative)
		return nil
	})
	if walkError != nil {
		t.Fatalf("reading the dossier: %v", walkError)
	}
	sort.Strings(paths)

	present := map[string]bool{}
	for _, relative := range paths {
		folderID, err := catalogrows.EnsureFolder(current.Catalog, pathkeys.Parent(relative), current.CaseSensitive)
		if err != nil {
			t.Fatalf("indexing the folder of %s: %v", relative, err)
		}
		name := pathkeys.Base(relative)
		if _, err := current.Catalog.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, size, mtime_ns, md5, indexed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
			ON CONFLICT (path_key) DO UPDATE SET folder_id = excluded.folder_id, path = excluded.path, name = excluded.name,
			name_key = excluded.name_key, extension = excluded.extension, size = excluded.size, md5 = excluded.md5`,
			folderID, relative, current.Key(relative), name, pathkeys.NameKey(name), pathkeys.Extension(name),
			len(contents[relative]), atomicfile.MD5(contents[relative]), indexedAt); err != nil {
			t.Fatalf("indexing %s: %v", relative, err)
		}
		present[current.Key(relative)] = true
	}
	for _, key := range textColumn(t, dossier, `SELECT path_key FROM files`) {
		if !present[key] {
			if _, err := current.Catalog.Exec(`DELETE FROM files WHERE path_key = ?`, key); err != nil {
				t.Fatalf("removing the row of %s: %v", key, err)
			}
		}
	}

	if _, err := current.Catalog.Exec(`DELETE FROM links`); err != nil {
		t.Fatalf("clearing the links: %v", err)
	}
	for _, relative := range paths {
		if !filetypes.IsMarkdown(pathkeys.Base(relative)) {
			continue
		}
		sourceID, _, err := catalogrows.FileID(current.Catalog, relative, current.CaseSensitive)
		if err != nil {
			t.Fatalf("reading the row of %s: %v", relative, err)
		}
		ordinal := 0
		for _, link := range markdown.ScanLinks(contents[relative]) {
			if link.External() || link.Target == "" {
				continue
			}
			targetFile, targetFolder, resolution := resolveForIndex(t, dossier, pathkeys.Parent(relative), link.Target)
			if _, err := current.Catalog.Exec(`INSERT INTO links (source_id, ordinal, target_id, target_folder_id, resolution) VALUES (?, ?, ?, ?, ?)`,
				sourceID, ordinal, targetFile, targetFolder, resolution); err != nil {
				t.Fatalf("indexing a link of %s: %v", relative, err)
			}
			ordinal++
		}
	}
}

// resolveForIndex resolves a link target the way the reader does: relative
// to the note, then from the root, then by unique file name.
func resolveForIndex(t testing.TB, dossier *sessiontest.Dossier, noteFolder string, target string) (any, any, string) {
	t.Helper()
	current := dossier.Session
	trimmed := strings.TrimLeft(strings.TrimSpace(target), "/")
	var candidates []string
	if !strings.HasPrefix(strings.TrimSpace(target), "/") {
		candidates = append(candidates, path.Join(noteFolder, trimmed))
	}
	candidates = append(candidates, path.Clean(trimmed))
	for _, candidate := range candidates {
		if candidate == ".." || strings.HasPrefix(candidate, "../") {
			continue
		}
		for _, spelled := range []string{candidate, candidate + ".md"} {
			information, err := os.Lstat(dossier.Path(spelled))
			if err != nil {
				continue
			}
			if information.IsDir() {
				folderID, err := catalogrows.EnsureFolder(current.Catalog, spelled, current.CaseSensitive)
				if err != nil {
					t.Fatalf("indexing folder %s: %v", spelled, err)
				}
				return nil, folderID, "resolved"
			}
			if fileID, found, _ := catalogrows.FileID(current.Catalog, spelled, current.CaseSensitive); found {
				return fileID, nil, "resolved"
			}
		}
	}
	if strings.Contains(trimmed, "/") {
		return nil, nil, "broken"
	}
	matches := textColumn(t, dossier, `SELECT id FROM files WHERE name_key IN (?, ?)`, pathkeys.NameKey(trimmed), pathkeys.NameKey(trimmed+".md"))
	switch len(matches) {
	case 0:
		return nil, nil, "broken"
	case 1:
		return matches[0], nil, "resolved"
	}
	return nil, nil, "ambiguous"
}

// textColumn reads one column of a catalog query as text.
func textColumn(t testing.TB, dossier *sessiontest.Dossier, query string, arguments ...any) []string {
	t.Helper()
	rows, err := dossier.Session.Catalog.Query(query, arguments...)
	if err != nil {
		t.Fatalf("querying with %q: %v", query, err)
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("reading a row of %q: %v", query, err)
		}
		values = append(values, value)
	}
	return values
}

// harness is a temporary dossier with the files service over it.
type harness struct {
	dossier  *sessiontest.Dossier
	service  *Service
	projects *fakeProjects
	index    *fakeIndex
	// opened records the arguments of every system open command.
	opened [][]string
}

func open(t *testing.T, configure ...sessiontest.Option) *harness {
	t.Helper()
	dossier := sessiontest.New(t, configure...)
	built := &harness{dossier: dossier, projects: &fakeProjects{roots: map[string]domain.Project{}},
		index: &fakeIndex{t: t, dossier: dossier}}
	built.service = NewService(dossier.Holder, dossier.Events, nil, built.projects, built.index, dossier.Device)
	built.service.SetOpener(func(arguments ...string) error {
		built.opened = append(built.opened, arguments)
		return nil
	})
	return built
}

// change is the mutation of a request made for the open dossier.
func (built *harness) change() domain.Mutation {
	return domain.Mutation{WorkspaceID: built.dossier.Session.WorkspaceID}
}

// plan previews a move that the service must accept to plan.
func (built *harness) plan(t *testing.T, request MoveRequest) MovePlan {
	t.Helper()
	plan, err := built.service.PlanMove(request)
	if err != nil {
		t.Fatalf("planning the move of %s: %v", request.SourcePath, err)
	}
	return plan
}

// move previews and commits a move that must succeed.
func (built *harness) move(t *testing.T, request MoveRequest, options MoveOptions) (MovePlan, MoveResult) {
	t.Helper()
	plan := built.plan(t, request)
	if plan.Blocked != "" {
		t.Fatalf("the move of %s is blocked: %s", request.SourcePath, plan.Blocked)
	}
	result, err := built.service.CommitMove(built.change(), plan.ID, options)
	if err != nil {
		t.Fatalf("moving %s: %v", request.SourcePath, err)
	}
	return plan, result
}

// undo reverts an operation that must be undoable.
func (built *harness) undo(t *testing.T, operationID string) UndoResult {
	t.Helper()
	result, err := built.service.Undo(built.change(), operationID)
	if err != nil {
		t.Fatalf("undoing %s: %v", operationID, err)
	}
	return result
}

// requireKind fails the test unless err is a failure of the wanted kind.
func requireKind(t *testing.T, err error, wanted failures.Kind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s failure, got no error", wanted)
	}
	if !failures.Is(err, wanted) {
		t.Fatalf("expected a %s failure, got %v", wanted, err)
	}
}

// Markers of what a tree entry is, when it is not a file with content.
const (
	folderEntry = "<folder>"
	linkEntry   = "<link>"
)

// treeOf reads every entry under a folder: files by content, folders and
// links by a marker.
func treeOf(t *testing.T, directory string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	walkError := filepath.WalkDir(directory, func(absolute string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		relative, err := filepath.Rel(directory, absolute)
		if err != nil || relative == "." {
			return err
		}
		switch {
		case entry.IsDir():
			entries[filepath.ToSlash(relative)] = folderEntry
		case entry.Type()&fs.ModeSymlink != 0:
			entries[filepath.ToSlash(relative)] = linkEntry
		default:
			content, _ := os.ReadFile(absolute)
			entries[filepath.ToSlash(relative)] = string(content)
		}
		return nil
	})
	if walkError != nil {
		t.Fatalf("reading %s: %v", directory, walkError)
	}
	return entries
}

// requireSameTree fails unless a folder holds exactly what it held before.
func requireSameTree(t *testing.T, directory string, before map[string]string) {
	t.Helper()
	after := treeOf(t, directory)
	if maps.Equal(before, after) {
		return
	}
	for name, content := range after {
		if previous, found := before[name]; !found {
			t.Errorf("%s appeared", name)
		} else if previous != content {
			t.Errorf("%s changed to %q", name, content)
		}
	}
	for name := range before {
		if _, found := after[name]; !found {
			t.Errorf("%s disappeared", name)
		}
	}
	t.FailNow()
}

// entryNames lists the names inside a dossier folder as the volume spells
// them, sorted.
func entryNames(t *testing.T, dossier *sessiontest.Dossier, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(dossier.Path(folder))
	if err != nil {
		t.Fatalf("listing %s: %v", folder, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func sameStrings(first []string, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

func requireStrings(t *testing.T, what string, got []string, wanted ...string) {
	t.Helper()
	if !sameStrings(got, wanted) {
		t.Fatalf("%s: got %q, wanted %q", what, got, wanted)
	}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// fileRow returns the identifier and the stored spelling of the row of a
// file, and whether the catalog has one at that path.
func fileRow(t *testing.T, dossier *sessiontest.Dossier, relativePath string) (int64, string, bool) {
	t.Helper()
	rows, err := dossier.Session.Catalog.Query(`SELECT id, path FROM files WHERE path_key = ?`, dossier.Session.Key(relativePath))
	if err != nil {
		t.Fatalf("reading the row of %s: %v", relativePath, err)
	}
	defer rows.Close()
	var identifier int64
	var stored string
	if !rows.Next() {
		return 0, "", false
	}
	if err := rows.Scan(&identifier, &stored); err != nil {
		t.Fatalf("reading the row of %s: %v", relativePath, err)
	}
	return identifier, stored, true
}

// mustFileID returns the identifier of an indexed file.
func mustFileID(t *testing.T, dossier *sessiontest.Dossier, relativePath string) int64 {
	t.Helper()
	identifier, _, found := fileRow(t, dossier, relativePath)
	if !found {
		t.Fatalf("%s has no row in the index", relativePath)
	}
	return identifier
}

func operationsOf(dossier *sessiontest.Dossier) *journal.Journal {
	return journal.New(dossier.Session.Local, dossier.Session.Files.PreimagesDirectory())
}

func operationState(t *testing.T, dossier *sessiontest.Dossier, operationID string) string {
	t.Helper()
	operation, err := operationsOf(dossier).Get(operationID)
	if err != nil {
		t.Fatalf("reading operation %s: %v", operationID, err)
	}
	return operation.State
}

// lockFolder makes a folder read-only for the test and skips it for the
// superuser, who writes anywhere.
func lockFolder(t *testing.T, absolute string) {
	t.Helper()
	const readOnly, writable = 0o555, 0o755
	if os.Geteuid() == 0 {
		t.Skip("the superuser writes to read-only folders")
	}
	if err := os.Chmod(absolute, readOnly); err != nil {
		t.Fatalf("locking %s: %v", absolute, err)
	}
	t.Cleanup(func() { _ = os.Chmod(absolute, writable) })
}

// linkUpdatesOf turns the link updates of a plan into counts by note.
func linkUpdatesOf(plan MovePlan) map[string]int {
	counts := map[string]int{}
	for _, update := range plan.LinkUpdates {
		counts[update.NotePath] = update.Count
	}
	return counts
}
