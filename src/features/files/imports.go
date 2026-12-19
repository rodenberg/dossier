package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Choices for names that already exist in the destination.
const (
	CollisionSkip     = "skip"
	CollisionKeepBoth = "keepBoth"
	CollisionCancel   = "cancel"
)

const maximumNumberedSuffix = 999

// ImportItem is one top-level file or folder dropped from the Finder.
type ImportItem struct {
	SourcePath string `json:"sourcePath"`
	Name       string `json:"name"`
	Folder     bool   `json:"folder"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	// Collision tells an item with this name is already in the target.
	Collision bool `json:"collision"`
	// Refused explains why the item cannot be copied.
	Refused string `json:"refused"`
}

// ImportPlan previews a copy from the Finder: total and target, with the
// collisions and the items that cannot be copied.
type ImportPlan struct {
	ID           string       `json:"id"`
	TargetFolder string       `json:"targetFolder"`
	Items        []ImportItem `json:"items"`
	TotalFiles   int          `json:"totalFiles"`
	TotalBytes   int64        `json:"totalBytes"`
	Collisions   int          `json:"collisions"`
	// Valid is false when an item holds a link or an inaccessible child.
	Valid   bool   `json:"valid"`
	Message string `json:"message"`

	workspaceID string
	created     time.Time
}

// ImportResult reports the copies made.
type ImportResult struct {
	Copied  []string `json:"copied"`
	Skipped []string `json:"skipped"`
	Message string   `json:"message"`
}

// PlanImport previews copying files dropped from the Finder into a folder.
// Every descendant is validated first: an item that holds a symbolic link,
// a special file or an inaccessible child is refused as a whole.
func (service *Service) PlanImport(sourcePaths []string, targetFolder string) (ImportPlan, error) {
	current, err := service.holder.Current()
	if err != nil {
		return ImportPlan{}, err
	}
	if err := current.RequireWritable(); err != nil {
		return ImportPlan{}, err
	}
	folder, absoluteFolder, err := destinationFolder(current, targetFolder)
	if err != nil {
		return ImportPlan{}, err
	}
	plan := ImportPlan{ID: domain.NewIdentifier(), TargetFolder: folder, Items: []ImportItem{}, Valid: true,
		workspaceID: current.WorkspaceID, created: time.Now()}
	for _, source := range sourcePaths {
		item := inspectImport(current, filepath.Clean(source), folder)
		if item.Refused == "" && existingName(absoluteFolder, item.Name) != "" {
			item.Collision = true
			plan.Collisions++
		}
		if item.Refused != "" {
			plan.Valid = false
		}
		plan.TotalFiles += item.Files
		plan.TotalBytes += item.Bytes
		plan.Items = append(plan.Items, item)
	}
	if len(plan.Items) == 0 {
		plan.Valid, plan.Message = false, "Nothing to copy."
	}
	if !plan.Valid && plan.Message == "" {
		plan.Message = "Some items cannot be copied. Nothing was changed."
	}
	service.plansMutex.Lock()
	for identifier, previous := range service.imports {
		if time.Since(previous.created) > planLifetime {
			delete(service.imports, identifier)
		}
	}
	stored := plan
	service.imports[plan.ID] = &stored
	service.plansMutex.Unlock()
	return plan, nil
}

// inspectImport walks one dropped item and counts what a copy would bring.
func inspectImport(current *session.Session, source string, targetFolder string) ImportItem {
	item := ImportItem{SourcePath: source, Name: filepath.Base(source)}
	information, err := os.Lstat(source)
	if err != nil {
		item.Refused = "It cannot be read."
		return item
	}
	if !visibility.AllowedMode(information.Mode()) {
		item.Refused = "Links and special files are not copied."
		return item
	}
	item.Folder = information.IsDir()
	if _, inside := current.Relative(source); inside && item.Folder {
		if _, targetInside := current.Relative(filepath.Join(current.Root, filepath.FromSlash(targetFolder))); targetInside &&
			pathkeys.Within(current.Key(targetFolder), current.Key(mustRelative(current, source))) {
			item.Refused = "A folder cannot be copied into itself."
			return item
		}
	}
	if !current.Rules().Eligible(pathkeys.Join(targetFolder, item.Name), item.Folder) {
		item.Refused = "Its name is reserved or hidden by the dossier rules."
		return item
	}
	if !item.Folder {
		item.Files, item.Bytes = 1, information.Size()
		if file, err := os.Open(source); err != nil {
			item.Refused = "It cannot be read."
		} else {
			_ = file.Close()
		}
		return item
	}
	walkError := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("A file inside it cannot be read.")
		}
		entryInformation, err := entry.Info()
		if err != nil {
			return errors.New("A file inside it cannot be read.")
		}
		if entryInformation.Mode()&fs.ModeSymlink != 0 || !visibility.AllowedMode(entryInformation.Mode()) {
			return errors.New("It contains a link or a special file.")
		}
		if !entry.IsDir() {
			item.Files++
			item.Bytes += entryInformation.Size()
		}
		return nil
	})
	if walkError != nil {
		item.Refused = walkError.Error()
	}
	return item
}

func mustRelative(current *session.Session, absolute string) string {
	relative, _ := current.Relative(absolute)
	return relative
}

// CommitImport copies the previewed items. The originals are left
// untouched. A name that already exists is skipped or kept beside the
// existing one under the first free numbered name, as chosen; nothing is
// ever replaced.
func (service *Service) CommitImport(mutation domain.Mutation, planID string, collision string) (ImportResult, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return ImportResult{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (ImportResult, error) {
		service.plansMutex.Lock()
		plan, found := service.imports[planID]
		delete(service.imports, planID)
		service.plansMutex.Unlock()
		if !found || plan.workspaceID != current.WorkspaceID || time.Since(plan.created) > planLifetime {
			return ImportResult{}, failures.New(failures.KindPlanExpired, "This preview expired. Drop the files again.")
		}
		if !plan.Valid {
			return ImportResult{}, failures.New(failures.KindConflict, plan.Message)
		}
		if collision == CollisionCancel {
			return ImportResult{Copied: []string{}, Skipped: []string{}, Message: "Nothing was copied."}, nil
		}
		folder, absoluteFolder, err := destinationFolder(current, plan.TargetFolder)
		if err != nil {
			return ImportResult{}, err
		}
		result := ImportResult{Copied: []string{}, Skipped: []string{}}
		for _, item := range plan.Items {
			name := item.Name
			if existingName(absoluteFolder, name) != "" {
				if collision != CollisionKeepBoth {
					result.Skipped = append(result.Skipped, item.Name)
					continue
				}
				name = firstFreeName(absoluteFolder, item.Name)
				if name == "" {
					result.Skipped = append(result.Skipped, item.Name)
					continue
				}
			}
			if err := copyItem(current, item.SourcePath, absoluteFolder, pathkeys.Join(folder, name)); err != nil {
				result.Skipped = append(result.Skipped, item.Name)
				continue
			}
			result.Copied = append(result.Copied, pathkeys.Join(folder, name))
		}
		result.Message = importMessage(len(result.Copied), len(result.Skipped))
		if len(result.Copied) > 0 {
			service.afterWrite(current, result.Copied, result.Message)
		}
		return result, nil
	})
}

func importMessage(copied int, skipped int) string {
	message := "Copied " + countOf(copied, "item", "items")
	if skipped > 0 {
		message += ", skipped " + countOf(skipped, "item", "items")
	}
	return message
}

func countOf(count int, singular string, plural string) string {
	if count == 1 {
		return "1 " + singular
	}
	return itoa(count) + " " + plural
}

func itoa(number int) string {
	if number == 0 {
		return "0"
	}
	digits := ""
	for number > 0 {
		digits = string(rune('0'+number%10)) + digits
		number /= 10
	}
	return digits
}

// firstFreeName returns the name with the first free numbered suffix
// before its extension: "Scope 2.pdf", then "Scope 3.pdf".
func firstFreeName(absoluteFolder string, name string) string {
	for number := 2; number <= maximumNumberedSuffix; number++ {
		candidate := pathkeys.NumberedName(name, number)
		if existingName(absoluteFolder, candidate) == "" {
			return candidate
		}
	}
	return ""
}

// copyItem copies one file or folder to a destination that must not
// exist. A folder is copied into a staging folder beside the destination,
// then published by a rename, so a failed copy leaves nothing half-way.
// Entries the dossier hides are left out of the copy.
func copyItem(current *session.Session, source string, absoluteFolder string, relativeDestination string) error {
	destination := filepath.Join(absoluteFolder, pathkeys.Base(relativeDestination))
	information, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !information.IsDir() {
		return atomicfile.CopyFileNoReplace(source, destination)
	}
	staging := filepath.Join(absoluteFolder, atomicfile.StagingName())
	if err := atomicfile.MakeDirectory(staging); err != nil {
		return err
	}
	rules := current.Rules()
	walkError := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil || relative == "." {
			return err
		}
		entryInformation, err := entry.Info()
		if err != nil {
			return err
		}
		inDossier := pathkeys.Join(relativeDestination, filepath.ToSlash(relative))
		if !visibility.AllowedEntry(entry.Name(), entryInformation.Mode()) || !rules.Eligible(inDossier, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(staging, relative)
		if entry.IsDir() {
			return atomicfile.MakeDirectory(target)
		}
		return atomicfile.CopyFileNoReplace(path, target)
	})
	if walkError != nil {
		_ = os.RemoveAll(staging)
		return walkError
	}
	if err := atomicfile.MoveNoReplace(staging, destination); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	return nil
}
