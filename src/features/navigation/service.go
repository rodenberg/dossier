// Package navigation lists folders, picks the landing page of a folder and
// builds the previews the reader shows. Every path goes through the
// visibility rules and is checked on disk again when it is opened.
package navigation

import (
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Projects is what navigation needs to know about projects.
type Projects interface {
	// ProjectRoots returns the projects whose folder is a direct child of
	// a folder, by the comparison key of the child path.
	ProjectRoots(current *session.Session, parentPath string) (map[string]domain.Project, error)
	// ContextFor tells which project a path belongs to.
	ContextFor(current *session.Session, relativePath string, isDirectory bool) (*domain.ProjectContext, error)
}

const (
	defaultPageSize  = 500
	maximumPageSize  = 2000
	recentsKey       = "navigation.recents"
	maximumRecents   = 30
	destinationLimit = 60
)

// Service is bound to the frontend as Navigation.
type Service struct {
	holder   *session.Holder
	device   *preferences.DeviceStore
	projects Projects
}

// NewService returns the navigation service.
func NewService(holder *session.Holder, device *preferences.DeviceStore, projects Projects) *Service {
	return &Service{holder: holder, device: device, projects: projects}
}

// ProjectTile is what the tree draws for a project folder.
type ProjectTile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Initial     string `json:"initial"`
	IconAddress string `json:"iconAddress"`
}

// Entry is one row of the tree.
type Entry struct {
	// Path is the dossier path; Name is the actual name on disk.
	Path string `json:"path"`
	Name string `json:"name"`
	// Label is what the row shows: the name, or the display name of a
	// project.
	Label  string         `json:"label"`
	Folder bool           `json:"folder"`
	Type   filetypes.Type `json:"type"`
	Size   int64          `json:"size"`
	// Modified is the modification time on disk.
	Modified time.Time `json:"modified"`
	// Expandable tells a folder has at least one listed child.
	Expandable bool `json:"expandable"`
	// Project is set on a project folder.
	Project *ProjectTile `json:"project"`
	// Inbox tells the entry sits in the intake folder.
	Inbox bool `json:"inbox"`
	// Sandbox marks the sandbox folder at the root.
	Sandbox bool `json:"sandbox"`
	// OnlineOnly tells the file is a cloud placeholder.
	OnlineOnly bool `json:"onlineOnly"`
}

// Listing is a page of the children of a folder.
type Listing struct {
	FolderPath string  `json:"folderPath"`
	Entries    []Entry `json:"entries"`
	// Total is the number of children, of which Entries is one page.
	Total  int `json:"total"`
	Offset int `json:"offset"`
	// Sequence names the dossier the listing belongs to.
	Sequence uint64 `json:"sequence"`
}

// ListChildren lists the children of a folder: all eligible folders first,
// then all eligible files, each group in natural order. Names are the ones
// on disk, except a project folder, which shows its display name.
func (service *Service) ListChildren(folderPath string, offset int, limit int) (Listing, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Listing{}, err
	}
	folder := pathkeys.Normalize(folderPath)
	if pathkeys.Escapes(folderPath) || !current.Rules().Listed(folder, true) {
		return Listing{}, failures.New(failures.KindTargetProtected, "This folder is not shown in the dossier.")
	}
	entries, err := service.children(current, folder, true)
	if err != nil {
		return Listing{}, err
	}
	if limit <= 0 {
		limit = defaultPageSize
	}
	limit = min(limit, maximumPageSize)
	offset = max(0, min(offset, len(entries)))
	end := min(len(entries), offset+limit)
	listing := Listing{FolderPath: folder, Total: len(entries), Offset: offset, Sequence: current.Sequence, Entries: entries[offset:end]}
	return listing, nil
}

// children reads a folder through the visibility rules, in tree order.
func (service *Service) children(current *session.Session, folder string, decorate bool) ([]Entry, error) {
	absolute, information, err := current.Locate(folder)
	if err != nil {
		return nil, err
	}
	if !information.IsDir() {
		return nil, failures.New(failures.KindNotFound, "This is not a folder.")
	}
	directoryEntries, err := os.ReadDir(absolute)
	if err != nil {
		return nil, failures.Wrap(failures.KindUnavailable, "This folder cannot be read right now.", err)
	}
	rules := current.Rules()
	entries := make([]Entry, 0, len(directoryEntries))
	for _, directoryEntry := range directoryEntries {
		entryInformation, err := directoryEntry.Info()
		if err != nil || !visibility.AllowedEntry(directoryEntry.Name(), entryInformation.Mode()) {
			continue
		}
		childPath := pathkeys.Join(folder, directoryEntry.Name())
		isDirectory := entryInformation.IsDir()
		if !rules.Listed(childPath, isDirectory) || rules.Instructions(childPath) {
			continue
		}
		entry := Entry{
			Path: childPath, Name: pathkeys.Base(childPath), Label: pathkeys.Base(childPath), Folder: isDirectory,
			Type: filetypes.Detect(directoryEntry.Name(), isDirectory), Modified: entryInformation.ModTime(),
			Inbox: rules.InInbox(childPath), Sandbox: folder == "" && isDirectory && rules.InSandbox(childPath),
		}
		if !isDirectory {
			entry.Size = entryInformation.Size()
			entry.OnlineOnly = atomicfile.Dataless(entryInformation)
		}
		entries = append(entries, entry)
	}
	sortEntries(entries)
	if folder == "" {
		pinRootFolders(current, entries)
	}
	if !decorate {
		return entries, nil
	}
	roots, _ := service.projects.ProjectRoots(current, folder)
	for index := range entries {
		entry := &entries[index]
		if !entry.Folder {
			continue
		}
		entry.Expandable = service.hasListedChild(current, entry.Path)
		if project, isProject := roots[current.Key(entry.Path)]; isProject {
			entry.Label = project.DisplayName
			entry.Project = &ProjectTile{ID: project.ID, Name: project.DisplayName, Color: project.Color,
				Initial: project.Initial, IconAddress: project.IconAddress}
		}
	}
	return entries, nil
}

// pinRootFolders puts system, projects, operations, personal, resources and
// reference first at the root, in that order, and the sandbox last.
func pinRootFolders(current *session.Session, entries []Entry) {
	projects := current.Paths().Projects
	if projects == "" {
		projects = "projects"
	}
	ranks := map[string]int{}
	for rank, name := range []string{"system", projects, "operations", "personal", "resources", "reference"} {
		ranks[pathkeys.NameKey(name)] = rank
	}
	rank := func(entry Entry) int {
		if entry.Sandbox {
			return len(ranks) + 1
		}
		if found, pinned := ranks[pathkeys.NameKey(entry.Name)]; pinned && entry.Folder {
			return found
		}
		return len(ranks)
	}
	sort.SliceStable(entries, func(first, second int) bool { return rank(entries[first]) < rank(entries[second]) })
}

// sortEntries puts folders first, then files, each in natural order.
func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(first, second int) bool {
		if entries[first].Folder != entries[second].Folder {
			return entries[first].Folder
		}
		return pathkeys.Compare(entries[first].Name, entries[second].Name) < 0
	})
}

func (service *Service) hasListedChild(current *session.Session, folder string) bool {
	absolute, err := current.Absolute(folder)
	if err != nil {
		return false
	}
	directory, err := os.Open(absolute)
	if err != nil {
		return false
	}
	defer directory.Close()
	rules := current.Rules()
	for {
		batch, err := directory.ReadDir(64)
		for _, directoryEntry := range batch {
			information, infoError := directoryEntry.Info()
			if infoError != nil || !visibility.AllowedEntry(directoryEntry.Name(), information.Mode()) {
				continue
			}
			if child := pathkeys.Join(folder, directoryEntry.Name()); rules.Listed(child, information.IsDir()) && !rules.Instructions(child) {
				return true
			}
		}
		if err != nil || len(batch) == 0 {
			return false
		}
	}
}

// Landing states.
const (
	LandingPage  = "page"
	LandingEmpty = "empty"
	LandingError = "error"
)

// Landing is the page a folder opens on.
type Landing struct {
	FolderPath string `json:"folderPath"`
	// State is page, empty or error.
	State string `json:"state"`
	// FilePath is the note to show when State is page.
	FilePath string `json:"filePath"`
	Message  string `json:"message"`
}

// ResolveLanding picks the page a folder opens on among its immediate
// eligible Markdown files: "_index.md", then "index.md", then the first in
// tree order. Within each priority the exact spelling wins over a case
// variant. It never descends into subfolders.
func (service *Service) ResolveLanding(folderPath string) (Landing, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Landing{}, err
	}
	folder := pathkeys.Normalize(folderPath)
	landing := Landing{FolderPath: folder, State: LandingEmpty, Message: "No Markdown files in this folder yet"}
	if pathkeys.Escapes(folderPath) || !current.Rules().Listed(folder, true) {
		return Landing{}, failures.New(failures.KindTargetProtected, "This folder is not shown in the dossier.")
	}
	entries, err := service.children(current, folder, false)
	if err != nil {
		if failures.Is(err, failures.KindUnavailable) {
			landing.State, landing.Message = LandingError, failures.MessageOf(err)
			return landing, nil
		}
		return Landing{}, err
	}
	var notes []Entry
	for _, entry := range entries {
		if !entry.Folder && filetypes.IsMarkdown(entry.Name) {
			notes = append(notes, entry)
		}
	}
	if chosen := pickLanding(notes); chosen != "" {
		landing.State, landing.FilePath, landing.Message = LandingPage, chosen, ""
	}
	return landing, nil
}

// pickLanding applies the priority rule to the notes of one folder, which
// are already in tree order.
func pickLanding(notes []Entry) string {
	names := make([]string, len(notes))
	for index, note := range notes {
		names[index] = note.Name
	}
	if index := filetypes.LandingIndex(names); index >= 0 {
		return notes[index].Path
	}
	return ""
}

// Crumb is one segment of a breadcrumb.
type Crumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// breadcrumb names every segment of a path; the last one is the actual
// file or folder.
func breadcrumb(relativePath string) []Crumb {
	crumbs := []Crumb{}
	if relativePath == "" {
		return crumbs
	}
	accumulated := ""
	for _, element := range strings.Split(relativePath, "/") {
		accumulated = pathkeys.Join(accumulated, element)
		crumbs = append(crumbs, Crumb{Name: element, Path: accumulated})
	}
	return crumbs
}

// Opened records that a file was shown, for the recent files of the search
// field.
func (service *Service) Opened(relativePath string) {
	current := service.holder.Peek()
	if current == nil {
		return
	}
	opened := pathkeys.Normalize(relativePath)
	if !current.Rules().Indexed(opened, false) {
		return
	}
	device := service.device.For(current.WorkspaceID)
	recents := []string{opened}
	previous := []string{}
	preferences.JSON(device, recentsKey, &previous)
	for _, recent := range previous {
		if current.Key(recent) != current.Key(opened) && len(recents) < maximumRecents {
			recents = append(recents, recent)
		}
	}
	_ = preferences.SetJSON(device, recentsKey, recents)
}

// Recents returns the recently opened files that are still eligible and
// still there. A file hidden by a new rule drops out at once.
func (service *Service) Recents() ([]Entry, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	stored := []string{}
	preferences.JSON(service.device.For(current.WorkspaceID), recentsKey, &stored)
	entries := []Entry{}
	for _, recent := range stored {
		if !current.Rules().Indexed(recent, false) {
			continue
		}
		_, information, err := current.Locate(recent)
		if err != nil || information == nil || information.IsDir() {
			continue
		}
		entries = append(entries, Entry{Path: recent, Name: pathkeys.Base(recent), Label: pathkeys.Base(recent),
			Type: filetypes.Detect(pathkeys.Base(recent), false), Size: information.Size(), Modified: information.ModTime()})
	}
	return entries, nil
}

// Destination is a folder a file can be moved or filed into.
type Destination struct {
	Path string `json:"path"`
	// Label is the path with " / " between segments.
	Label   string       `json:"label"`
	Project *ProjectTile `json:"project"`
	Entity  string       `json:"entity"`
	// Personal tells the owning project is flagged personal.
	Personal bool `json:"personal"`
}

// Destinations searches the eligible folders of the dossier for the
// destination pickers. Project folders come first.
func (service *Service) Destinations(query string) ([]Destination, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	needle := pathkeys.NameKey(query)
	// One pass over the index: each folder with the project that owns it.
	rows, err := current.Catalog.Query(`SELECT fo.path, COALESCE(p.id, ''), COALESCE(p.display_name, ''), COALESCE(p.color, ''),
		COALESCE(p.icon_id, ''), COALESCE(p.personal, 0), COALESCE(c.name, ''), COALESCE(c.color, '')
		FROM folders fo LEFT JOIN folder_context fc ON fc.folder_id = fo.id LEFT JOIN projects p ON p.id = fc.project_id
		LEFT JOIN entities c ON c.id = p.entity_id WHERE fo.path <> '' ORDER BY fo.path_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := current.Rules()
	destinations := []Destination{}
	for rows.Next() {
		var folderPath, projectID, projectName, projectColor, iconID, entity, entityColor string
		var personal bool
		if err := rows.Scan(&folderPath, &projectID, &projectName, &projectColor, &iconID, &personal, &entity, &entityColor); err != nil {
			return nil, err
		}
		if !rules.Eligible(folderPath, true) {
			continue
		}
		if needle != "" && !strings.Contains(pathkeys.NameKey(folderPath), needle) && !strings.Contains(pathkeys.NameKey(projectName), needle) {
			continue
		}
		destination := Destination{Path: folderPath, Label: strings.ReplaceAll(folderPath, "/", " / "), Entity: entity, Personal: personal}
		if projectID != "" {
			color := domain.DefaultProjectColor
			if entityColor != "" {
				color = entityColor
			}
			if projectColor != "" {
				color = projectColor
			}
			tile := &ProjectTile{ID: projectID, Name: projectName, Color: color, Initial: firstLetter(projectName)}
			if iconID != "" {
				tile.IconAddress = "/dossier-asset/" + iconID
			}
			destination.Project = tile
		}
		destinations = append(destinations, destination)
	}
	sort.SliceStable(destinations, func(first, second int) bool {
		firstProject, secondProject := destinations[first].Project != nil, destinations[second].Project != nil
		if firstProject != secondProject {
			return firstProject
		}
		return pathkeys.Compare(destinations[first].Path, destinations[second].Path) < 0
	})
	if len(destinations) > destinationLimit {
		destinations = destinations[:destinationLimit]
	}
	return destinations, rows.Err()
}

func firstLetter(name string) string {
	trimmed := strings.TrimSpace(name)
	// A leading "[ES-785]" is a ticket, not the name.
	if strings.HasPrefix(trimmed, "[") {
		if closing := strings.Index(trimmed, "]"); closing > 0 && closing < len(trimmed)-1 {
			trimmed = strings.TrimSpace(trimmed[closing+1:])
		}
	}
	for _, character := range trimmed {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			return strings.ToUpper(string(character))
		}
	}
	return "?"
}
