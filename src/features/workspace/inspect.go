package workspace

import (
	"database/sql"
	"dossier/src/shared/preferences"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// Names the content index may take in the dossier folder, in order of
// preference. Earlier versions kept the catalog there under dossier.db or
// index.db.
const (
	preferredIndexName = "index.db"
	fallbackIndexName  = "dossier-index.db"
	legacyCatalogName  = "dossier.db"
	// conflictedCopyMarker names the copies a sync tool makes.
	conflictedCopyMarker = "conflicted copy"
)

// Limits of the preview walk, so inspecting a huge or slow folder stays
// quick. A walk that stops early reports incomplete counts.
const (
	inspectEntryLimit    = 200000
	inspectTimeLimit     = 8 * time.Second
	inboxPreviewLimit    = 50
	smallMetadataBytes   = 256 * 1024
	groupingFolderPrefix = "#"
)

var numberedProjectsPattern = regexp.MustCompile(`(?i)^\d+\s*-\s*projects$`)

var inboxNames = []string{"inbox", "_inbox", "(inbox)"}

// OccupiedName is a database name that cannot be used, and why.
type OccupiedName struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// DatabaseProposal tells which file the content index would be, and whether
// this Mac already knows the folder as a dossier.
type DatabaseProposal struct {
	// Name is the proposed basename of the index, empty when an alternate is
	// needed.
	Name string `json:"name"`
	// ExistingIndex tells a Dossier index is already there under Name.
	ExistingIndex bool `json:"existingIndex"`
	// Owned tells the folder is a dossier this Mac can open.
	Owned bool `json:"owned"`
	// LegacyName is a catalog an earlier version left in the folder.
	LegacyName string `json:"legacyName"`
	// WorkspaceID and ForeignWriter describe an owned dossier.
	WorkspaceID   string `json:"workspaceId"`
	ForeignWriter bool   `json:"foreignWriter"`
	// NewerSchema tells the dossier was written by a newer version.
	NewerSchema bool `json:"newerSchema"`
	// Occupied lists the names taken by another tool or an unknown file.
	Occupied []OccupiedName `json:"occupied"`
	// NeedsAlternate tells neither standard name is free.
	NeedsAlternate bool `json:"needsAlternate"`
}

// PathChoice proposes one of the mapped folders.
type PathChoice struct {
	// Suggested is the proposed relative path.
	Suggested string `json:"suggested"`
	// Options are the existing folders that could play the role.
	Options []string `json:"options"`
	// Exists tells the suggested folder is already there.
	Exists bool `json:"exists"`
	// RequiresChoice tells several candidates exist: the user must pick,
	// nothing is merged implicitly.
	RequiresChoice bool `json:"requiresChoice"`
}

// ProjectCandidate is a folder that setup offers to enroll as a project.
type ProjectCandidate struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Group is the grouping folder the candidate sits under, such as
	// "#POTENTIAL"; candidates in a group are not selected by default.
	Group    string `json:"group"`
	Selected bool   `json:"selected"`
	// Sidecar is managed, unmanaged, invalid or missing.
	Sidecar string `json:"sidecar"`
	// Homepage is the note whose frontmatter was inspected, if any.
	Homepage    string               `json:"homepage"`
	OrgKey      string               `json:"orgKey"`
	Status      string               `json:"status"`
	Conversions []sidecar.Conversion `json:"conversions"`
	// MissingSidecars counts the folders of the branch without a "_.md".
	MissingSidecars int `json:"missingSidecars"`
	// Problem stops the adoption of this branch until it is fixed.
	Problem string `json:"problem"`
}

// OrgCandidate is an org note setup offers to import as an entity.
type OrgCandidate struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Counts summarises what setup would do.
type Counts struct {
	Projects        int `json:"projects"`
	MissingSidecars int `json:"missingSidecars"`
	PDFsToConvert   int `json:"pdfsToConvert"`
	InboxFiles      int `json:"inboxFiles"`
	Files           int `json:"files"`
	Folders         int `json:"folders"`
	// Incomplete tells a branch could not be listed or the walk stopped
	// early: the counts are a lower bound.
	Incomplete bool `json:"incomplete"`
	// OnlineOnly counts cloud placeholders, which preview never downloads.
	OnlineOnly int `json:"onlineOnly"`
}

// Preview is what inspecting a folder found, without writing anything.
type Preview struct {
	// Path is the resolved absolute path.
	Path string `json:"path"`
	Name string `json:"name"`
	// Available is false when the folder is missing, such as a Dropbox
	// mount that is not there: Retry or choose another folder.
	Available bool `json:"available"`
	Readable  bool `json:"readable"`
	Writable  bool `json:"writable"`
	Empty     bool `json:"empty"`
	// SetUp tells the folder already holds a Dossier catalog.
	SetUp      bool               `json:"setUp"`
	Database   DatabaseProposal   `json:"database"`
	Projects   PathChoice         `json:"projects"`
	Inbox      PathChoice         `json:"inbox"`
	Meetings   PathChoice         `json:"meetings"`
	Folders    []string           `json:"folders"`
	Candidates []ProjectCandidate `json:"candidates"`
	Orgs       []OrgCandidate     `json:"orgs"`
	// Patterns are the effective editable exclusions.
	Patterns []string `json:"patterns"`
	Counts   Counts   `json:"counts"`
	// Summary reads like "24 projects, 67 missing metadata files, 14 PDFs
	// to convert."
	Summary       string   `json:"summary"`
	InboxContents []string `json:"inboxContents"`
	Problems      []string `json:"problems"`
}

// resolveRoot expands and cleans a folder path typed or picked by the user.
func resolveRoot(path string, home string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", failures.New(failures.KindInvalidInput, "Choose a dossier folder.")
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		trimmed = filepath.Join(home, strings.TrimPrefix(trimmed, "~"))
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return "", failures.Wrap(failures.KindInvalidInput, "This folder path is not valid.", err)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	return filepath.Clean(absolute), nil
}

// Inspect looks at a folder and proposes how to set it up. It only lists
// names and reads small metadata headers: it creates nothing, downloads no
// online-only file and never opens a database that is not Dossier's.
func (service *Service) Inspect(path string) (Preview, error) {
	root, err := resolveRoot(path, service.home)
	if err != nil {
		return Preview{}, err
	}
	return service.inspect(root, nil)
}

// Review inspects a folder again with the paths, patterns and database
// name chosen in the setup review, so the checklist and the counts follow
// each choice. Like Inspect, it writes nothing.
func (service *Service) Review(request SetupRequest) (Preview, error) {
	root, err := resolveRoot(request.Path, service.home)
	if err != nil {
		return Preview{}, err
	}
	return service.inspect(root, &request)
}

// inspect builds the preview; chosen overrides the suggested paths with the
// ones the user picked in the review.
func (service *Service) inspect(root string, chosen *SetupRequest) (Preview, error) {
	preview := Preview{Path: root, Name: filepath.Base(root), Patterns: visibility.DefaultPatterns()}
	information, err := os.Stat(root)
	if err != nil || !information.IsDir() {
		// A missing mount is reported, never replaced by a new folder.
		return preview, nil
	}
	preview.Available = true
	entries, err := os.ReadDir(root)
	if err != nil {
		preview.Problems = append(preview.Problems, "This folder cannot be read.")
		return preview, nil
	}
	preview.Readable = true
	preview.Writable = atomicfile.MayWrite(root)
	caseSensitive := atomicfile.CaseSensitive(root)

	preview.Database = service.proposeDatabase(root, entries)
	preview.SetUp = preview.Database.Owned
	patterns := visibility.DefaultPatterns()
	if chosen != nil && chosen.Patterns != nil {
		patterns = chosen.Patterns
	}
	preview.Patterns = patterns

	// Top-level folders, with the rules as they would be after setup.
	baseRules, _ := visibility.Compile(visibility.Configuration{
		Patterns: patterns, DatabaseName: preview.Database.Name, CaseSensitive: caseSensitive})
	visibleEntries := 0
	for _, entry := range entries {
		entryInformation, err := entry.Info()
		if err != nil || !visibility.AllowedEntry(entry.Name(), entryInformation.Mode()) {
			continue
		}
		if !baseRules.Eligible(entry.Name(), entry.IsDir()) {
			continue
		}
		visibleEntries++
		if entry.IsDir() {
			preview.Folders = append(preview.Folders, pathkeys.Normalize(entry.Name()))
		}
	}
	sort.Slice(preview.Folders, func(first, second int) bool {
		return pathkeys.Compare(preview.Folders[first], preview.Folders[second]) < 0
	})
	preview.Empty = visibleEntries == 0 && !preview.Database.Owned

	preview.Projects = proposeProjects(preview.Folders)
	preview.Inbox = proposeInbox(preview.Folders)
	preview.Meetings = proposeMeetings(preview.Folders)
	if chosen != nil {
		override(&preview.Projects, chosen.ProjectsPath, root)
		override(&preview.Inbox, chosen.InboxPath, root)
		override(&preview.Meetings, chosen.MeetingsPath, root)
	}

	rules, _ := visibility.Compile(visibility.Configuration{
		Patterns: patterns, DatabaseName: preview.Database.Name, InboxPath: preview.Inbox.Suggested, CaseSensitive: caseSensitive})
	walk := newInspection(root, rules)
	if preview.Projects.Exists && !preview.Projects.RequiresChoice {
		preview.Candidates = walk.candidates(preview.Projects.Suggested)
	}
	preview.Orgs = walk.orgs()
	walk.count(&preview.Counts)
	preview.InboxContents, preview.Counts.InboxFiles = walk.inbox(preview.Inbox)
	for _, candidate := range preview.Candidates {
		if candidate.Selected {
			preview.Counts.Projects++
			preview.Counts.MissingSidecars += candidate.MissingSidecars
		}
	}
	preview.Counts.Incomplete = preview.Counts.Incomplete || walk.incomplete
	preview.Summary = summarise(preview.Counts)
	preview.Problems = append(preview.Problems, problems(preview)...)
	return preview, nil
}

func override(choice *PathChoice, chosen string, root string) {
	if chosen == "" {
		return
	}
	choice.Suggested = pathkeys.Normalize(chosen)
	choice.RequiresChoice = false
	information, err := os.Stat(filepath.Join(root, filepath.FromSlash(choice.Suggested)))
	choice.Exists = err == nil && information.IsDir()
}

func problems(preview Preview) []string {
	var found []string
	if !preview.Writable {
		found = append(found, "This folder is read-only. It can be opened read-only, not set up.")
	}
	if preview.Database.NeedsAlternate {
		found = append(found, "Both index.db and dossier-index.db belong to something else. Choose another name for the content index.")
	}
	if preview.Database.NewerSchema {
		found = append(found, "This dossier was written by a newer version of Dossier. It opens read-only until the app is updated.")
	}
	if preview.Projects.RequiresChoice {
		found = append(found, "Both a numbered and a restructured projects folder exist. Choose which one holds your projects.")
	}
	if preview.Inbox.RequiresChoice {
		found = append(found, "Several inbox folders exist. Choose one; they are never merged.")
	}
	return found
}

func summarise(counts Counts) string {
	parts := []string{
		plural(counts.Projects, "project", "projects"),
		plural(counts.MissingSidecars, "missing metadata file", "missing metadata files"),
		plural(counts.PDFsToConvert, "PDF to convert", "PDFs to convert"),
	}
	summary := strings.Join(parts, ", ") + "."
	if counts.Incomplete {
		summary += " Counts are incomplete: part of the folder could not be listed."
	}
	return summary
}

func plural(count int, singular string, many string) string {
	if count == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", count, many)
}

// proposeDatabase finds the dossier of a folder and a name for its content
// index, without opening any file that is not Dossier's.
func (service *Service) proposeDatabase(root string, entries []fs.DirEntry) DatabaseProposal {
	proposal := DatabaseProposal{}
	names := map[string]fs.DirEntry{}
	for _, entry := range entries {
		names[strings.ToLower(entry.Name())] = entry
	}

	proposal.LegacyName = legacyCatalog(root, entries)
	free := ""
	for _, name := range []string{preferredIndexName, fallbackIndexName} {
		state, reason := service.databaseState(root, name, names)
		switch {
		case state == databaseIndex:
			proposal.Name, proposal.ExistingIndex = name, true
		case state == databaseFree || strings.EqualFold(name, proposal.LegacyName):
			// A legacy catalog frees its name when it moves out.
			if free == "" {
				free = name
			}
			continue
		default:
			proposal.Occupied = append(proposal.Occupied, OccupiedName{Name: name, Reason: reason})
			continue
		}
		break
	}
	if proposal.Name == "" {
		proposal.Name = ownedAlternate(root, entries, database.Header.IsIndex)
		proposal.ExistingIndex = proposal.Name != ""
	}
	if proposal.Name == "" {
		proposal.Name = free
		proposal.NeedsAlternate = free == ""
	}

	if proposal.LegacyName != "" {
		proposal.Owned = true
		service.describeLegacy(root, &proposal)
		return proposal
	}
	// A dossier this Mac knows by its path, then one whose index was moved or
	// renamed along with the folder.
	if workspaceID := service.workspaceAt(root); workspaceID != "" {
		proposal.Owned, proposal.WorkspaceID = true, workspaceID
	} else if proposal.ExistingIndex {
		if workspaceID := service.indexedWorkspace(root, proposal.Name); service.hasCatalog(workspaceID) {
			proposal.Owned, proposal.WorkspaceID = true, workspaceID
		}
	}
	if proposal.Owned {
		catalog := filepath.Join(service.paths.WorkspacesDirectory(), proposal.WorkspaceID, "dossier.db")
		header, err := database.ProbeHeader(catalog)
		proposal.NewerSchema = err == nil && int(header.UserVersion) > database.SchemaVersion(database.SchemaCatalog)
	}
	return proposal
}

// legacyCatalog returns the catalog an earlier version left in the folder.
func legacyCatalog(root string, entries []fs.DirEntry) string {
	for _, name := range []string{legacyCatalogName, preferredIndexName} {
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), name) && ownedDatabase(root, entry, database.Header.Owned) {
				return entry.Name()
			}
		}
	}
	return ownedAlternate(root, entries, database.Header.Owned)
}

// ownedAlternate returns the first database of one kind that uses neither
// standard name. Conflicted copies and online-only files are not candidates.
func ownedAlternate(root string, entries []fs.DirEntry, kind func(database.Header) bool) string {
	for _, entry := range entries {
		lowered := strings.ToLower(entry.Name())
		if strings.HasSuffix(lowered, ".db") && !strings.Contains(lowered, conflictedCopyMarker) &&
			ownedDatabase(root, entry, kind) {
			return entry.Name()
		}
	}
	return ""
}

func ownedDatabase(root string, entry fs.DirEntry, kind func(database.Header) bool) bool {
	information, err := entry.Info()
	if err != nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		return false
	}
	header, err := database.ProbeHeader(filepath.Join(root, entry.Name()))
	return err == nil && kind(header)
}

// workspaceAt returns the dossier this Mac last opened at a path.
func (service *Service) workspaceAt(root string) string {
	entries, err := os.ReadDir(service.paths.WorkspacesDirectory())
	if err != nil {
		return ""
	}
	found, foundAt := "", time.Time{}
	for _, entry := range entries {
		if preferences.Text(service.device.For(entry.Name()), rootPathKey, "") != root || !service.hasCatalog(entry.Name()) {
			continue
		}
		information, err := entry.Info()
		if err == nil && information.ModTime().After(foundAt) {
			found, foundAt = entry.Name(), information.ModTime()
		}
	}
	return found
}

// indexedWorkspace reads which dossier an index was built for, from a private
// copy.
func (service *Service) indexedWorkspace(root string, name string) string {
	staging := filepath.Join(service.paths.Root, atomicfile.StagingName()+".db")
	defer os.Remove(staging)
	if err := copyFile(filepath.Join(root, name), staging); err != nil {
		return ""
	}
	connection, err := sql.Open("sqlite", staging)
	if err != nil {
		return ""
	}
	defer connection.Close()
	var workspaceID string
	_ = connection.QueryRow(`SELECT workspace_id FROM dossier`).Scan(&workspaceID)
	return workspaceID
}

type databaseState int

const (
	databaseFree databaseState = iota
	databaseIndex
	databaseOccupied
)

// databaseState classifies one candidate name. Unknown, locked, invalid or
// online-only files count as occupied; so does a stray journal.
func (service *Service) databaseState(root string, name string, names map[string]fs.DirEntry) (databaseState, string) {
	entry, exists := names[name]
	if !exists {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, stray := names[name+suffix]; stray {
				return databaseOccupied, "a journal of another database uses this name"
			}
		}
		return databaseFree, ""
	}
	information, err := entry.Info()
	if err != nil || !information.Mode().IsRegular() {
		return databaseOccupied, "it is not a regular file"
	}
	if atomicfile.Dataless(information) {
		return databaseOccupied, "it is online-only, so its owner cannot be verified"
	}
	header, err := database.ProbeHeader(filepath.Join(root, entry.Name()))
	if err != nil {
		return databaseOccupied, "it cannot be read"
	}
	if header.IsIndex() {
		return databaseIndex, ""
	}
	if header.SQLite {
		return databaseOccupied, "it is the database of another tool"
	}
	return databaseOccupied, "it is not a Dossier database"
}

// describeLegacy reads the identity of a catalog in the folder from a private
// copy, so the file is never opened as a database.
func (service *Service) describeLegacy(root string, proposal *DatabaseProposal) {
	path := filepath.Join(root, proposal.LegacyName)
	header, err := database.ProbeHeader(path)
	if err == nil && int(header.UserVersion) > database.SchemaVersion(database.SchemaCatalog) {
		proposal.NewerSchema = true
		return
	}
	identity, err := service.readIdentity(path)
	if err != nil {
		return
	}
	proposal.WorkspaceID = identity.WorkspaceID
	proposal.ForeignWriter = identity.WriterID != service.deviceID()
}

func proposeProjects(folders []string) PathChoice {
	choice := PathChoice{}
	var numbered, restructured string
	for _, folder := range folders {
		switch {
		case strings.EqualFold(folder, "projects"):
			restructured = folder
		case numberedProjectsPattern.MatchString(folder):
			numbered = folder
		}
	}
	for _, option := range []string{numbered, restructured} {
		if option != "" {
			choice.Options = append(choice.Options, option)
		}
	}
	switch {
	case numbered != "" && restructured != "":
		choice.RequiresChoice = true
		choice.Suggested = numbered
		choice.Exists = true
	case numbered != "":
		choice.Suggested, choice.Exists = numbered, true
	case restructured != "":
		choice.Suggested, choice.Exists = restructured, true
	default:
		choice.Suggested = "projects"
	}
	return choice
}

func proposeInbox(folders []string) PathChoice {
	choice := PathChoice{}
	for _, folder := range folders {
		for _, name := range inboxNames {
			if strings.EqualFold(folder, name) {
				choice.Options = append(choice.Options, folder)
			}
		}
	}
	switch len(choice.Options) {
	case 0:
		choice.Suggested = "inbox"
	case 1:
		choice.Suggested, choice.Exists = choice.Options[0], true
	default:
		choice.Suggested, choice.Exists, choice.RequiresChoice = choice.Options[0], true, true
	}
	return choice
}

// proposeMeetings offers an existing "meetings" folder; the central
// meetings path stays off unless the user turns it on.
func proposeMeetings(folders []string) PathChoice {
	choice := PathChoice{}
	for _, folder := range folders {
		if strings.EqualFold(folder, "meetings") {
			choice.Options = append(choice.Options, folder)
		}
	}
	return choice
}

// inspection walks the folder for the preview within its limits.
type inspection struct {
	root       string
	rules      *visibility.Rules
	started    time.Time
	visited    int
	incomplete bool
}

func newInspection(root string, rules *visibility.Rules) *inspection {
	return &inspection{root: root, rules: rules, started: time.Now()}
}

func (walk *inspection) exhausted() bool {
	if walk.visited > inspectEntryLimit || time.Since(walk.started) > inspectTimeLimit {
		walk.incomplete = true
		return true
	}
	return false
}

// list returns the eligible entries of a folder, folders first, in tree
// order. A folder that cannot be listed marks the preview incomplete.
func (walk *inspection) list(relativePath string) (folders []string, files []fs.FileInfo) {
	entries, err := os.ReadDir(filepath.Join(walk.root, filepath.FromSlash(relativePath)))
	if err != nil {
		walk.incomplete = true
		return nil, nil
	}
	for _, entry := range entries {
		walk.visited++
		information, err := entry.Info()
		if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) {
			continue
		}
		childPath := pathkeys.Join(relativePath, entry.Name())
		if !walk.rules.Eligible(childPath, entry.IsDir()) {
			continue
		}
		if entry.IsDir() {
			folders = append(folders, childPath)
		} else {
			files = append(files, information)
		}
	}
	sort.Slice(folders, func(first, second int) bool {
		return pathkeys.Compare(pathkeys.Base(folders[first]), pathkeys.Base(folders[second])) < 0
	})
	return folders, files
}

// candidates lists the direct children of the projects folder. Grouping
// folders such as "#ARCHIVE" are not candidates themselves; the folders
// inside them are offered unselected.
func (walk *inspection) candidates(projectsPath string) []ProjectCandidate {
	var found []ProjectCandidate
	folders, _ := walk.list(projectsPath)
	for _, folder := range folders {
		name := pathkeys.Base(folder)
		if strings.HasPrefix(name, groupingFolderPrefix) {
			grouped, _ := walk.list(folder)
			for _, inner := range grouped {
				candidate := walk.candidate(inner)
				candidate.Group, candidate.Selected = name, false
				found = append(found, candidate)
			}
			continue
		}
		found = append(found, walk.candidate(folder))
	}
	return found
}

func (walk *inspection) candidate(folder string) ProjectCandidate {
	candidate := ProjectCandidate{Path: folder, Name: pathkeys.Base(folder), Selected: true, Sidecar: "missing", Status: sidecar.DefaultStatus}
	absolute := filepath.Join(walk.root, filepath.FromSlash(folder))
	content, state := readSmall(filepath.Join(absolute, visibility.SidecarName))
	switch state {
	case readFound:
		properties, _, err := sidecar.Parse(content)
		switch {
		case err == nil:
			candidate.Sidecar, candidate.OrgKey, candidate.Status = "managed", properties.OrgKey, properties.Status
		case errors.Is(err, sidecar.ErrUnmanaged):
			candidate.Sidecar = "unmanaged"
		default:
			candidate.Sidecar, candidate.Selected = "invalid", false
			candidate.Problem = "Its _.md file is not valid: " + err.Error()
		}
	case readUnavailable:
		candidate.Sidecar, candidate.Selected = "invalid", false
		candidate.Problem = "Its _.md file cannot be read right now."
	}
	if candidate.Sidecar != "managed" {
		walk.legacy(absolute, &candidate)
	}
	candidate.MissingSidecars = walk.missingSidecars(folder)
	return candidate
}

// legacy reads the frontmatter of the homepage of a project that has no
// managed sidecar yet.
func (walk *inspection) legacy(absolute string, candidate *ProjectCandidate) {
	for _, name := range []string{"_index.md", "index.md"} {
		content, state := readSmall(filepath.Join(absolute, name))
		if state != readFound {
			continue
		}
		candidate.Homepage = name
		properties, conversions, err := sidecar.Legacy(content)
		if err != nil {
			candidate.Selected = false
			candidate.Problem = "The frontmatter of " + name + " is not valid: " + err.Error()
			return
		}
		candidate.Conversions = conversions
		candidate.OrgKey = properties.OrgKey
		if properties.Status != "" {
			candidate.Status = properties.Status
		}
		return
	}
}

// missingSidecars counts the folders of a branch without a "_.md".
func (walk *inspection) missingSidecars(folder string) int {
	if walk.exhausted() {
		return 0
	}
	missing := 0
	if _, err := os.Lstat(filepath.Join(walk.root, filepath.FromSlash(folder), visibility.SidecarName)); err != nil {
		missing++
	}
	folders, _ := walk.list(folder)
	for _, child := range folders {
		missing += walk.missingSidecars(child)
	}
	return missing
}

// orgs finds the org notes of a restructured dossier.
func (walk *inspection) orgs() []OrgCandidate {
	var found []OrgCandidate
	directory := filepath.Join(walk.root, "orgs")
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !filetypes.IsMarkdown(entry.Name()) || !walk.rules.Eligible(pathkeys.Join("orgs", entry.Name()), false) {
			continue
		}
		content, state := readSmall(filepath.Join(directory, entry.Name()))
		if state != readFound || !sidecar.IsOrgNote(content) {
			continue
		}
		stem := pathkeys.Stem(entry.Name())
		found = append(found, OrgCandidate{Key: sidecar.OrgKey(stem), Name: stem, Path: pathkeys.Join("orgs", entry.Name())})
	}
	return found
}

// count walks the eligible tree for totals and PDFs without a sibling note.
func (walk *inspection) count(counts *Counts) {
	var visit func(folder string)
	visit = func(folder string) {
		if walk.exhausted() {
			return
		}
		folders, files := walk.list(folder)
		notes := map[string]bool{}
		for _, file := range files {
			if filetypes.IsMarkdown(file.Name()) {
				notes[pathkeys.NameKey(pathkeys.Stem(file.Name()))] = true
			}
		}
		for _, file := range files {
			counts.Files++
			if atomicfile.Dataless(file) {
				counts.OnlineOnly++
			}
			if filetypes.IsPDF(file.Name()) && !notes[pathkeys.NameKey(pathkeys.Stem(file.Name()))] {
				counts.PDFsToConvert++
			}
		}
		for _, child := range folders {
			counts.Folders++
			visit(child)
		}
	}
	visit("")
}

// inbox lists the files already waiting in the inbox, so they are seen
// before automation starts.
func (walk *inspection) inbox(choice PathChoice) ([]string, int) {
	if !choice.Exists {
		return nil, 0
	}
	var names []string
	total := 0
	var visit func(folder string)
	visit = func(folder string) {
		entries, err := os.ReadDir(filepath.Join(walk.root, filepath.FromSlash(folder)))
		if err != nil {
			walk.incomplete = true
			return
		}
		for _, entry := range entries {
			childPath := pathkeys.Join(folder, entry.Name())
			information, err := entry.Info()
			if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) {
				continue
			}
			if walk.rules.Classify(childPath, entry.IsDir()) != visibility.ClassInbox {
				continue
			}
			if entry.IsDir() {
				visit(childPath)
				continue
			}
			total++
			if len(names) < inboxPreviewLimit {
				names = append(names, strings.TrimPrefix(childPath, choice.Suggested+"/"))
			}
		}
	}
	visit(choice.Suggested)
	return names, total
}

type readState int

const (
	readMissing readState = iota
	readFound
	readUnavailable
)

// readSmall reads a small metadata file. Online-only placeholders and
// oversized files are not read.
func readSmall(path string) ([]byte, readState) {
	information, err := os.Lstat(path)
	if err != nil {
		return nil, readMissing
	}
	if !information.Mode().IsRegular() || atomicfile.Dataless(information) || information.Size() > smallMetadataBytes {
		return nil, readUnavailable
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, readUnavailable
	}
	return content, readFound
}
