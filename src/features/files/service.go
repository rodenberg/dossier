// Package files holds the everyday file commands: new note, new folder,
// move and rename with their link and inheritance impact, undo, copies
// dropped from the Finder, and opening a file in its own application.
// Nothing here ever replaces or deletes a file the user did not move.
package files

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Projects is what file commands need from project membership.
type Projects interface {
	// ContextFor tells which project a path belongs to.
	ContextFor(current *session.Session, relativePath string, isDirectory bool) (*domain.ProjectContext, error)
	// MoveImpact previews the membership change of a move.
	MoveImpact(current *session.Session, sourcePath string, isDirectory bool, destinationFolder string, newName string) (domain.MoveImpact, error)
	// AfterMove applies the membership change of a moved folder.
	AfterMove(current *session.Session, newPath string) error
	// AfterRename renames the project whose folder got a new name.
	AfterRename(current *session.Session, from string, to string) error
	// EnsureFolderSidecar records a new folder created inside a project.
	EnsureFolderSidecar(current *session.Session, folderPath string) error
}

// Index refreshes the file index after the app wrote to the folder.
type Index interface {
	Changed(current *session.Session, relativePaths []string)
}

// Editor preference values.
const (
	EditorSystem   = "system"
	EditorObsidian = "obsidian"
	editorKey      = "editor"
)

// Service is bound to the frontend as Files.
type Service struct {
	root           Root
	holder         *session.Holder
	publisher      eventbus.Publisher
	requestPublish func(catalogMutation bool)
	projects       Projects
	index          Index
	device         *preferences.DeviceStore
	// open runs the system command that opens or reveals a path.
	open func(arguments ...string) error

	plansMutex sync.Mutex
	plans      map[string]*storedPlan
	imports    map[string]*ImportPlan
}

// NewService returns the files service.
func NewService(holder *session.Holder, publisher eventbus.Publisher, requestPublish func(bool), projects Projects, index Index, device *preferences.DeviceStore) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, publisher: publisher, requestPublish: requestPublish, projects: projects, index: index,
		device: device, open: systemOpen, plans: map[string]*storedPlan{}, imports: map[string]*ImportPlan{}}
}

// Root keeps what the app puts at the dossier root allowed there.
type Root interface {
	Allow(current *session.Session, paths []string)
}

// SetRoot wires it.
//
//wails:ignore
func (service *Service) SetRoot(root Root) {
	service.root = root
}

func (service *Service) allow(current *session.Session, paths []string) {
	if service.root != nil {
		service.root.Allow(current, paths)
	}
}

// SetOpener replaces the system open command, for tests.
//
//wails:ignore
func (service *Service) SetOpener(open func(arguments ...string) error) {
	service.open = open
}

func systemOpen(arguments ...string) error {
	if runtime.GOOS != "darwin" {
		return failures.New(failures.KindNotSupported, "Opening files in other applications needs macOS.")
	}
	return exec.Command("open", arguments...).Run()
}

// Created is a file or folder the app just made.
type Created struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// destinationFolder checks a folder files may be created in or moved to:
// an ordinary eligible folder that exists and is not a link.
func destinationFolder(current *session.Session, folderPath string) (string, string, error) {
	folder := pathkeys.Normalize(folderPath)
	if pathkeys.Escapes(folderPath) || !current.Rules().Eligible(folder, true) {
		return "", "", failures.New(failures.KindTargetProtected, "Files cannot be put in this folder.")
	}
	absolute, information, err := current.Locate(folder)
	if err != nil {
		return "", "", err
	}
	if !information.IsDir() {
		return "", "", failures.New(failures.KindInvalidInput, "The destination is not a folder.")
	}
	if !atomicfile.MayWrite(absolute) {
		return "", "", failures.New(failures.KindReadOnly, "This folder is read-only.")
	}
	return folder, absolute, nil
}

// checkNewName validates a name for a new item in a folder and refuses a
// collision after case and Unicode comparison.
func checkNewName(current *session.Session, folder string, absoluteFolder string, name string, isDirectory bool) error {
	if err := pathkeys.ValidateName(name); err != nil {
		return err
	}
	relative := pathkeys.Join(folder, name)
	if !current.Rules().Eligible(relative, isDirectory) {
		return failures.New(failures.KindNameInvalid, "This name is reserved or hidden by the dossier rules.")
	}
	if err := pathkeys.ValidateDestination(filepath.Join(absoluteFolder, name)); err != nil {
		return err
	}
	if existing := existingName(absoluteFolder, name); existing != "" {
		return failures.New(failures.KindNameTaken, "\""+existing+"\" already exists in this folder.")
	}
	return nil
}

// existingName returns the entry of a folder that has the same name after
// case and Unicode comparison, or an empty string.
func existingName(absoluteFolder string, name string) string {
	entries, err := os.ReadDir(absoluteFolder)
	if err != nil {
		return ""
	}
	wanted := pathkeys.NameKey(name)
	for _, entry := range entries {
		if pathkeys.NameKey(entry.Name()) == wanted {
			return entry.Name()
		}
	}
	return ""
}

// CreateNote creates a Markdown note in a folder: ".md" is appended once
// and the note starts with a heading that matches its title. An existing
// note is never replaced.
func (service *Service) CreateNote(mutation domain.Mutation, folderPath string, title string) (Created, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Created{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (Created, error) {
		folder, absoluteFolder, err := destinationFolder(current, folderPath)
		if err != nil {
			return Created{}, err
		}
		heading := strings.TrimSpace(title)
		if filetypes.IsMarkdown(heading) {
			heading = pathkeys.Stem(heading)
		}
		name := heading + ".md"
		if heading == "" {
			return Created{}, failures.New(failures.KindNameInvalid, "Enter a title for the note.")
		}
		if err := checkNewName(current, folder, absoluteFolder, name, false); err != nil {
			return Created{}, err
		}
		if err := atomicfile.WriteNew(filepath.Join(absoluteFolder, name), []byte("# "+heading+"\n")); err != nil {
			if errors.Is(err, atomicfile.ErrExists) {
				return Created{}, failures.New(failures.KindNameTaken, "\""+name+"\" already exists. Nothing was replaced.")
			}
			return Created{}, failures.Wrap(failures.KindUnavailable, "The note could not be written.", err)
		}
		created := Created{Path: pathkeys.Join(folder, name), Name: name}
		service.afterWrite(current, []string{created.Path}, "Created "+name)
		return created, nil
	})
}

// CreateFolder creates a folder. Inside a project the folder is staged
// with a copy of its parent's "_.md" before it appears; outside a project
// only the directory is created.
func (service *Service) CreateFolder(mutation domain.Mutation, parentPath string, name string) (Created, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Created{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (Created, error) {
		parent, absoluteParent, err := destinationFolder(current, parentPath)
		if err != nil {
			return Created{}, err
		}
		name = strings.TrimSpace(name)
		if err := checkNewName(current, parent, absoluteParent, name, true); err != nil {
			return Created{}, err
		}
		context, err := service.projects.ContextFor(current, parent, true)
		if err != nil {
			return Created{}, err
		}
		final := filepath.Join(absoluteParent, name)
		created := Created{Path: pathkeys.Join(parent, name), Name: name}
		if context == nil {
			if err := atomicfile.MakeDirectory(final); err != nil {
				return Created{}, creationFailure(err, name)
			}
			service.afterWrite(current, []string{created.Path}, "Created folder "+name)
			return created, nil
		}
		staging := filepath.Join(absoluteParent, atomicfile.StagingName())
		if err := atomicfile.MakeDirectory(staging); err != nil {
			return Created{}, creationFailure(err, name)
		}
		if inherited, err := os.ReadFile(filepath.Join(absoluteParent, visibility.SidecarName)); err == nil {
			if err := atomicfile.WriteNew(filepath.Join(staging, visibility.SidecarName), inherited); err != nil {
				_ = os.RemoveAll(staging)
				return Created{}, failures.Wrap(failures.KindUnavailable, "The project properties of the new folder could not be written.", err)
			}
		}
		if err := atomicfile.MoveNoReplace(staging, final); err != nil {
			_ = os.RemoveAll(staging)
			return Created{}, creationFailure(err, name)
		}
		if err := service.projects.EnsureFolderSidecar(current, created.Path); err != nil {
			return Created{}, err
		}
		service.afterWrite(current, []string{created.Path}, "Created folder "+name)
		return created, nil
	})
}

func creationFailure(err error, name string) error {
	if errors.Is(err, atomicfile.ErrExists) {
		return failures.New(failures.KindNameTaken, "\""+name+"\" already exists. Nothing was replaced.")
	}
	return failures.Wrap(failures.KindUnavailable, "The folder could not be created.", err)
}

// afterWrite refreshes the index for paths the app wrote, tells the window
// and schedules a snapshot.
func (service *Service) afterWrite(current *session.Session, paths []string, note string) {
	service.allow(current, paths)
	if service.index != nil {
		service.index.Changed(current, paths)
	}
	folders := map[string]bool{}
	for _, changed := range paths {
		folders[pathkeys.Parent(changed)] = true
	}
	list := make([]string, 0, len(folders))
	for folder := range folders {
		list = append(list, folder)
	}
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: list})
	if note != "" {
		journal.New(current.Local, current.Files.PreimagesDirectory()).Note("files", note)
	}
	service.requestPublish(false)
}

// locateListed resolves a path the user can see in the tree.
func locateListed(current *session.Session, relativePath string) (string, error) {
	target := pathkeys.Normalize(relativePath)
	if pathkeys.Escapes(relativePath) {
		return "", failures.New(failures.KindTargetProtected, "This path is outside the dossier.")
	}
	absolute, information, err := current.Locate(target)
	if err != nil {
		return "", err
	}
	if !current.Rules().Listed(target, information.IsDir()) {
		return "", failures.New(failures.KindTargetProtected, "This item is not shown in the dossier.")
	}
	return absolute, nil
}

// Reveal shows a file or folder in the Finder.
func (service *Service) Reveal(relativePath string) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	absolute, err := locateListed(current, relativePath)
	if err != nil {
		return err
	}
	return service.open("-R", absolute)
}

// OpenExternally opens a file in its default application.
func (service *Service) OpenExternally(relativePath string) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	absolute, err := locateListed(current, relativePath)
	if err != nil {
		return err
	}
	return service.open(absolute)
}

// Editor returns the editor used by Edit externally on this device.
func (service *Service) Editor() string {
	current := service.holder.Peek()
	if current == nil {
		return EditorSystem
	}
	return preferences.Text(service.device.For(current.WorkspaceID), editorKey, EditorSystem, EditorSystem, EditorObsidian)
}

// SetEditor selects the editor of this device, effective immediately.
func (service *Service) SetEditor(editor string) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	if editor != EditorSystem && editor != EditorObsidian {
		return failures.New(failures.KindInvalidInput, "Choose System or Obsidian.")
	}
	if err := service.device.For(current.WorkspaceID).Set(editorKey, editor); err != nil {
		return err
	}
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "general"})
	return nil
}

// EditExternally opens a note in the default Markdown editor, or in
// Obsidian when it is the configured editor. The reader reloads the note
// when it is saved.
func (service *Service) EditExternally(relativePath string) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	absolute, err := locateListed(current, relativePath)
	if err != nil {
		return err
	}
	if service.Editor() == EditorObsidian {
		return service.open("obsidian://open?path=" + url.QueryEscape(absolute))
	}
	return service.open(absolute)
}
