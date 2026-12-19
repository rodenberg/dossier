package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

const rulesExampleLimit = 8

// RulesPreview shows what a set of ignore patterns would do before it is
// saved.
type RulesPreview struct {
	// Problems are the invalid lines, with line numbers.
	Problems []visibility.PatternError `json:"problems"`
	// Blocked names a managed folder the patterns would hide; such a change
	// is refused.
	Blocked []string `json:"blocked"`
	// NewlyHidden counts indexed files the patterns would hide.
	NewlyHidden int `json:"newlyHidden"`
	// HiddenFolders counts indexed folders the patterns would hide.
	HiddenFolders int `json:"hiddenFolders"`
	// Examples are a few of the files that would be hidden.
	Examples []string `json:"examples"`
	// Removed counts the patterns dropped: their files come back after the
	// rescan that follows.
	Removed int `json:"removed"`
	// Valid tells the patterns can be saved.
	Valid bool `json:"valid"`
}

// PreviewRules validates ignore patterns against the open dossier and
// counts what they would hide. Nothing changes.
func (service *Service) PreviewRules(patternsText string) (RulesPreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return RulesPreview{}, err
	}
	lines := visibility.ParsePatterns(patternsText)
	preview, _, err := service.previewRules(current, lines)
	return preview, err
}

func (service *Service) previewRules(current *session.Session, lines []string) (RulesPreview, *visibility.Rules, error) {
	preview := RulesPreview{Problems: visibility.ValidatePatterns(lines, current.CaseSensitive), Examples: []string{}, Blocked: []string{}}
	if preview.Problems == nil {
		preview.Problems = []visibility.PatternError{}
	}
	paths := current.Paths()
	configuration := current.Rules().Configuration()
	previous := map[string]bool{}
	for _, pattern := range configuration.Patterns {
		previous[strings.TrimSpace(pattern)] = true
	}
	kept := map[string]bool{}
	for _, line := range lines {
		kept[strings.TrimSpace(line)] = true
	}
	for pattern := range previous {
		if pattern != "" && !kept[pattern] {
			preview.Removed++
		}
	}
	configuration.Patterns = lines
	rules, _ := visibility.Compile(configuration)

	// Managed roots must stay reachable: the projects folder, the inbox and
	// every enrolled project folder.
	for _, managed := range []string{paths.Projects, paths.Inbox, paths.Unknown(), paths.Meetings} {
		if managed == "" {
			continue
		}
		if class := rules.Classify(managed, true); class == visibility.ClassIgnored {
			preview.Blocked = append(preview.Blocked, managed)
		}
	}
	rows, err := current.Catalog.Query(`SELECT folders.path FROM projects JOIN folders ON folders.id = projects.root_folder_id`)
	if err != nil {
		return preview, rules, err
	}
	for rows.Next() {
		var projectPath string
		if err := rows.Scan(&projectPath); err == nil && !rules.Eligible(projectPath, true) {
			preview.Blocked = append(preview.Blocked, projectPath)
		}
	}
	rows.Close()

	fileRows, err := current.Catalog.Query(`SELECT path FROM files`)
	if err != nil {
		return preview, rules, err
	}
	for fileRows.Next() {
		var filePath string
		if err := fileRows.Scan(&filePath); err == nil && !rules.Eligible(filePath, false) {
			preview.NewlyHidden++
			if len(preview.Examples) < rulesExampleLimit {
				preview.Examples = append(preview.Examples, filePath)
			}
		}
	}
	fileRows.Close()
	folderRows, err := current.Catalog.Query(`SELECT path FROM folders WHERE path <> ''`)
	if err != nil {
		return preview, rules, err
	}
	for folderRows.Next() {
		var folderPath string
		if err := folderRows.Scan(&folderPath); err == nil && !rules.Eligible(folderPath, true) {
			preview.HiddenFolders++
		}
	}
	folderRows.Close()
	preview.Valid = len(preview.Problems) == 0 && len(preview.Blocked) == 0
	return preview, rules, nil
}

// UpdateRules saves the ignore patterns after they were reviewed. Newly
// excluded rows and their derived text are purged from the index at once;
// files of a removed rule come back through the rescan that follows.
// Nothing is deleted on disk.
func (service *Service) UpdateRules(mutation domain.Mutation, patternsText string) (RulesPreview, error) {
	current, err := service.holder.For(mutation.WorkspaceID)
	if err != nil {
		return RulesPreview{}, err
	}
	if err := current.RequireWritable(); err != nil {
		return RulesPreview{}, err
	}
	lines := visibility.ParsePatterns(patternsText)
	preview, _, err := service.previewRules(current, lines)
	if err != nil {
		return preview, err
	}
	if len(preview.Problems) > 0 {
		return preview, failures.New(failures.KindInvalidInput, "Ignore pattern on "+preview.Problems[0].Error())
	}
	if len(preview.Blocked) > 0 {
		return preview, failures.New(failures.KindTargetProtected,
			"These patterns would hide \""+preview.Blocked[0]+"\", which the dossier needs. Nothing was changed.")
	}
	kept := []string{}
	for _, line := range lines {
		if line != "" {
			kept = append(kept, line)
		}
	}
	if err := preferences.SetJSON(current.Settings, session.SettingIgnorePatterns, kept); err != nil {
		return preview, err
	}
	current.Reload()
	if err := purgeExcluded(current); err != nil {
		return preview, err
	}
	service.afterRulesChange(current)
	return preview, nil
}

// purgeExcluded removes from the index every row the rules now hide, with
// its derived text. A pending change that touches an ignored path fails
// closed: the row is gone before anything repaints.
func purgeExcluded(current *session.Session) error {
	rules := current.Rules()
	type fileRow struct {
		identifier int64
		path       string
	}
	var hiddenFiles []fileRow
	rows, err := current.Catalog.Query(`SELECT id, path FROM files`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var row fileRow
		if err := rows.Scan(&row.identifier, &row.path); err == nil && !rules.Eligible(row.path, false) {
			hiddenFiles = append(hiddenFiles, row)
		}
	}
	rows.Close()
	var hiddenFolders []string
	folderRows, err := current.Catalog.Query(`SELECT id, path FROM folders WHERE path <> ''`)
	if err != nil {
		return err
	}
	for folderRows.Next() {
		var identifier, folderPath string
		if err := folderRows.Scan(&identifier, &folderPath); err == nil && !rules.Eligible(folderPath, true) {
			hiddenFolders = append(hiddenFolders, identifier)
		}
	}
	folderRows.Close()

	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, row := range hiddenFiles {
		if _, err := transaction.Exec(`DELETE FROM files WHERE id = ?`, row.identifier); err != nil {
			return err
		}
	}
	for _, identifier := range hiddenFolders {
		if _, err := transaction.Exec(`DELETE FROM folders WHERE id = ?`, identifier); err != nil {
			return err
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	for _, row := range hiddenFiles {
		_, _ = current.Local.Exec(`DELETE FROM search_documents WHERE rowid = ?`, row.identifier)
		_, _ = current.Local.Exec(`DELETE FROM coverage WHERE path_key = ?`, current.Key(row.path))
	}
	return nil
}

func (service *Service) afterRulesChange(current *session.Session) {
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{All: true})
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "files"})
	if service.hooks.RulesChanged != nil {
		service.hooks.RulesChanged(current)
	}
	service.RequestPublish(true)
}

// PathsPreview tells what a change of the mapped folders would mean.
type PathsPreview struct {
	Projects PathCheck `json:"projects"`
	Inbox    PathCheck `json:"inbox"`
	Meetings PathCheck `json:"meetings"`
	Valid    bool      `json:"valid"`
	// Note reminds that a mapping never moves existing folders.
	Note string `json:"note"`
}

// PathCheck is the state of one proposed folder.
type PathCheck struct {
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	Problem string `json:"problem"`
}

// PreviewPaths checks a change of the mapped folders.
func (service *Service) PreviewPaths(paths session.Paths) (PathsPreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return PathsPreview{}, err
	}
	return previewPaths(current, paths), nil
}

func previewPaths(current *session.Session, paths session.Paths) PathsPreview {
	check := func(relative string, required bool, label string) PathCheck {
		result := PathCheck{Path: pathkeys.Normalize(relative)}
		switch {
		case pathkeys.Escapes(relative):
			result.Problem = "The " + label + " folder must be inside the dossier."
		case result.Path == "" && required:
			result.Problem = "Choose the " + label + " folder."
		case result.Path == "":
		default:
			information, err := os.Stat(filepath.Join(current.Root, filepath.FromSlash(result.Path)))
			result.Exists = err == nil && information.IsDir()
			if err == nil && !information.IsDir() {
				result.Problem = "A file with this name is in the way."
			}
			if class := current.Rules().Classify(result.Path, true); class == visibility.ClassIgnored || class == visibility.ClassInternal || class == visibility.ClassProtected {
				result.Problem = "This folder is hidden by the dossier rules."
			}
		}
		return result
	}
	preview := PathsPreview{
		Projects: check(paths.Projects, true, "projects"),
		Inbox:    check(paths.Inbox, true, "inbox"),
		Meetings: check(paths.Meetings, false, "meetings"),
		Note:     "Changing a mapping never moves existing folders or files.",
	}
	if preview.Projects.Problem == "" && !preview.Projects.Exists {
		preview.Projects.Problem = "This folder does not exist. Create it first."
	}
	if preview.Projects.Problem == "" && preview.Inbox.Problem == "" &&
		(pathkeys.Within(preview.Projects.Path, preview.Inbox.Path) || pathkeys.Within(preview.Inbox.Path, preview.Projects.Path)) {
		preview.Inbox.Problem = "The inbox and the projects folder cannot contain each other."
	}
	preview.Valid = preview.Projects.Problem == "" && preview.Inbox.Problem == "" && preview.Meetings.Problem == ""
	return preview
}

// UpdatePaths saves the mapped folders. Existing folders stay where they
// are; a missing inbox gets its "unknown" folder.
func (service *Service) UpdatePaths(mutation domain.Mutation, paths session.Paths) (State, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return State{}, err
	}
	preview := previewPaths(current, paths)
	if !preview.Valid {
		for _, check := range []PathCheck{preview.Projects, preview.Inbox, preview.Meetings} {
			if check.Problem != "" {
				return State{}, failures.New(failures.KindInvalidInput, check.Problem)
			}
		}
	}
	values := map[string]string{
		session.SettingProjectsPath: preview.Projects.Path,
		session.SettingInboxPath:    preview.Inbox.Path,
		session.SettingMeetingsPath: preview.Meetings.Path,
	}
	for key, value := range values {
		if err := preferences.SetString(current.Settings, key, value); err != nil {
			return State{}, err
		}
	}
	current.Reload()
	if unknown := current.Paths().Unknown(); unknown != "" {
		if err := os.MkdirAll(filepath.Join(current.Root, filepath.FromSlash(unknown)), 0o755); err != nil {
			return State{}, failures.Wrap(failures.KindUnavailable, "The inbox folder could not be created.", err)
		}
	}
	if err := purgeExcluded(current); err != nil {
		return State{}, err
	}
	service.afterRulesChange(current)
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "general"})
	return service.State(), nil
}

// SetShowInbox lists or hides the inbox in the tree.
func (service *Service) SetShowInbox(mutation domain.Mutation, show bool) error {
	current, err := service.holder.For(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	if err := current.RequireWritable(); err != nil {
		return err
	}
	if err := preferences.SetBool(current.Settings, session.SettingShowInbox, show); err != nil {
		return err
	}
	current.Reload()
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{All: true})
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "files"})
	service.RequestPublish(true)
	return nil
}

// shelveConflictedCopies moves the Dropbox conflicted copies of the
// dossier database into the local backups, so they stay recoverable and
// stop pausing publication.
func shelveConflictedCopies(current *session.Session) {
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return
	}
	stem := strings.TrimSuffix(strings.ToLower(current.DatabaseName), ".db")
	for index, entry := range entries {
		lowered := strings.ToLower(entry.Name())
		if !strings.HasPrefix(lowered, stem+" (") || !strings.Contains(lowered, conflictedCopyMarker) {
			continue
		}
		source := filepath.Join(current.Root, entry.Name())
		header, err := database.ProbeHeader(source)
		if err != nil || !header.Owned() {
			continue
		}
		name := "conflicted-copy-" + time.Now().UTC().Format("20060102-150405") + "-" + string(rune('a'+index%26)) + ".db"
		if copyFile(source, filepath.Join(current.Files.BackupsDirectory(), name)) == nil {
			_ = os.Remove(source)
		}
	}
}
