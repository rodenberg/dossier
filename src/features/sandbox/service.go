// Package sandbox keeps the dossier root tidy. The sandbox folder is the
// place for files made while working on a request: it is never indexed, and
// what has been in it for more than 90 days goes to the Trash. Anything at the
// root that is not allowed there is moved into it.
package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/logbook"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

const (
	allowedKey = "sandbox.allowed"
	retention  = 90 * 24 * time.Hour
	// sharedDelay is how long an unknown root item is left alone while another
	// Mac shares the dossier: that Mac may be about to say it is allowed.
	sharedDelay = time.Hour
)

// Service is bound to the frontend as Sandbox.
type Service struct {
	holder *session.Holder
	// mutex serialises tidying and changes of the allowed list.
	mutex sync.Mutex
	// trash and now are replaced in tests.
	trash func(path string) error
	now   func() time.Time
	// shared tells whether another Mac shares the dossier, and whether all it
	// shared so far was taken in.
	shared func(current *session.Session) (shared bool, settled bool)
	// strays is when each unknown root item of straysOf was first seen.
	strays   map[string]time.Time
	straysOf *session.Session
}

// NewService returns the sandbox service.
func NewService(holder *session.Holder) *Service {
	return &Service{holder: holder, trash: moveToTrash, now: time.Now,
		shared: func(*session.Session) (bool, bool) { return false, true }}
}

// SetShared wires what tells about the other Macs of a dossier.
//
//wails:ignore
func (service *Service) SetShared(shared func(current *session.Session) (bool, bool)) {
	service.shared = shared
}

// Tidy moves what may not be at the root into the sandbox and trashes what
// has expired there. It runs before every index run.
//
//wails:ignore
func (service *Service) Tidy(current *session.Session) {
	if current.RequireWritable() != nil || current.Online() != nil {
		return
	}
	// Asked before the lock: sharing holds its own while it merges the list.
	shared, settled := service.shared(current)
	service.mutex.Lock()
	defer service.mutex.Unlock()
	folder, err := ensureFolder(current)
	if err != nil {
		logbook.Add(current.Local, logbook.Sandbox, "The sandbox folder cannot be used: "+err.Error())
		return
	}
	allowed, seeded, err := service.allowed(current)
	if err != nil {
		slog.Warn("reading the allowed root items", "error", err.Error())
		return
	}
	// The first run of a dossier only notes what is there: nothing moves until
	// the list exists.
	if !seeded {
		service.moveStrays(current, folder, allowed, shared, settled)
	}
	service.expire(current, folder)
}

// ensureFolder returns the sandbox folder, making it when missing.
func ensureFolder(current *session.Session) (string, error) {
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), visibility.SandboxFolder) {
			if !entry.IsDir() {
				return "", errors.New("\"" + entry.Name() + "\" is not a folder")
			}
			return filepath.Join(current.Root, entry.Name()), nil
		}
	}
	folder := filepath.Join(current.Root, visibility.SandboxFolder)
	return folder, os.Mkdir(folder, 0o755)
}

// allowed reads the list of the dossier, or makes it from what is at the root
// now and reports that it did.
func (service *Service) allowed(current *session.Session) ([]string, bool, error) {
	_, found, err := current.Settings.Get(allowedKey)
	if err != nil {
		return nil, false, err
	}
	names := []string{}
	if found {
		preferences.JSON(current.Settings, allowedKey, &names)
		return names, false, nil
	}
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return nil, false, err
	}
	for _, entry := range entries {
		if candidate(current, entry) {
			names = append(names, entry.Name())
		}
	}
	// A root that shows nothing may only not be there yet, as with a cloud
	// folder still arriving: a list made now would move everything later.
	if len(names) == 0 {
		return names, true, nil
	}
	if err := preferences.SetJSON(current.Settings, allowedKey, names); err != nil {
		return nil, false, err
	}
	logbook.Add(current.Local, logbook.Sandbox, "Allowed at the root, as found there: "+strings.Join(names, ", "))
	return names, true, nil
}

// candidate reports whether a root entry is ordinary content, the only kind
// that is ever moved. Hidden files, credentials, databases, excluded names and
// links stay where they are.
func candidate(current *session.Session, entry fs.DirEntry) bool {
	name := entry.Name()
	if strings.HasPrefix(name, ".") || entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() && !entry.Type().IsRegular() {
		return false
	}
	class := current.Rules().Classify(name, entry.IsDir())
	return class == visibility.ClassVisible && !strings.EqualFold(name, visibility.SandboxFolder)
}

// builtIn are the root names every dossier needs.
func builtIn(current *session.Session) []string {
	paths := current.Paths()
	names := []string{visibility.SandboxFolder, visibility.CaptureFolder, "agents.md", "operations", "personal"}
	for _, path := range []string{paths.Projects, paths.Inbox, paths.Meetings} {
		if first, _, _ := strings.Cut(pathkeys.Normalize(path), "/"); first != "" {
			names = append(names, first)
		}
	}
	return names
}

// ripe reports whether an unknown root item may be moved now.
func (service *Service) ripe(key string, shared bool, settled bool) bool {
	if !shared {
		return true
	}
	seen, known := service.strays[key]
	if !known {
		service.strays[key] = service.now()
		return false
	}
	return settled && service.now().Sub(seen) >= sharedDelay
}

func (service *Service) moveStrays(current *session.Session, folder string, allowed []string, shared bool, settled bool) {
	if service.straysOf != current {
		service.strays, service.straysOf = map[string]time.Time{}, current
	}
	keep := map[string]bool{}
	for _, name := range append(builtIn(current), allowed...) {
		keep[current.Key(name)] = true
	}
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if keep[current.Key(name)] || !candidate(current, entry) || !service.ripe(current.Key(name), shared, settled) {
			continue
		}
		delete(service.strays, current.Key(name))
		moved, err := moveInto(folder, filepath.Join(current.Root, name), name)
		if err != nil {
			logbook.Add(current.Local, logbook.Sandbox, "Could not move "+name+" into the sandbox: "+err.Error())
			continue
		}
		// An earlier item of this name must not lend it its age.
		key := current.Key(moved)
		_, _ = current.Local.Exec(`DELETE FROM sandbox_entries WHERE path = ?1 OR substr(path, 1, length(?1) + 1) = ?1 || '/'`, key)
		logbook.Add(current.Local, logbook.Sandbox, "Moved "+name+" from the root to "+visibility.SandboxFolder+"/"+moved)
	}
}

// moveInto moves source into folder, numbering the name when it is taken.
func moveInto(folder string, source string, name string) (string, error) {
	extension := filepath.Ext(name)
	stem := strings.TrimSuffix(name, extension)
	target := name
	for number := 2; ; number++ {
		err := atomicfile.MoveNoReplace(source, filepath.Join(folder, target))
		if !errors.Is(err, atomicfile.ErrExists) || number > 100 {
			return target, err
		}
		target = fmt.Sprintf("%s (%d)%s", stem, number, extension)
	}
}

type record struct {
	identity  int64
	firstSeen time.Time
}

// expire notes when each item of the sandbox was first seen and trashes those
// that have been there longer than the retention. A folder goes as a whole
// only when it and everything in it has expired.
func (service *Service) expire(current *session.Session, folder string) {
	known := map[string]record{}
	rows, err := current.Local.Query(`SELECT path, identity, first_seen FROM sandbox_entries`)
	if err != nil {
		return
	}
	for rows.Next() {
		var path, seen string
		var found record
		if rows.Scan(&path, &found.identity, &seen) == nil {
			found.firstSeen = database.ParseTime(seen)
			known[path] = found
		}
	}
	rows.Close()

	now := service.now()
	present, added, complete := map[string]bool{}, map[string]record{}, true
	type item struct{ absolute, relative string }
	// visit returns whether everything in a directory expired, and the items
	// to trash when the directory itself stays.
	var visit func(directory string, relative string) (bool, []item)
	visit = func(directory string, relative string) (bool, []item) {
		entries, err := os.ReadDir(directory)
		if err != nil {
			complete = false
			return false, nil
		}
		all, expired := true, []item{}
		for _, entry := range entries {
			if entry.Name() == ".DS_Store" {
				continue
			}
			information, err := entry.Info()
			if err != nil {
				all, complete = false, false
				continue
			}
			found := item{filepath.Join(directory, entry.Name()), pathkeys.Join(relative, entry.Name())}
			key := current.Key(found.relative)
			present[key] = true
			seen, ok := known[key]
			if !ok || seen.identity != identity(information) && !information.IsDir() {
				seen = record{identity(information), now}
				added[key] = seen
			}
			old := now.Sub(seen.firstSeen) > retention
			if information.IsDir() {
				within, items := visit(found.absolute, found.relative)
				if within && old {
					expired = append(expired, found)
				} else {
					all = false
					expired = append(expired, items...)
				}
			} else if old {
				expired = append(expired, found)
			} else {
				all = false
			}
		}
		return all, expired
	}
	_, expired := visit(folder, "")

	for _, found := range expired {
		// The folder may have been unmounted or replaced meanwhile.
		if current.Online() != nil {
			return
		}
		if err := service.trash(found.absolute); err != nil {
			logbook.Add(current.Local, logbook.Delete, "Could not remove "+visibility.SandboxFolder+"/"+found.relative+": "+err.Error())
			continue
		}
		delete(present, current.Key(found.relative))
		logbook.Add(current.Local, logbook.Delete, "Moved "+visibility.SandboxFolder+"/"+found.relative+
			" to the Trash after 90 days in the sandbox")
	}

	transaction, err := current.Local.Begin()
	if err != nil {
		return
	}
	defer transaction.Rollback()
	for key, seen := range added {
		if _, err := transaction.Exec(`INSERT OR REPLACE INTO sandbox_entries (path, identity, first_seen) VALUES (?, ?, ?)`,
			key, seen.identity, database.FormatTime(seen.firstSeen)); err != nil {
			return
		}
	}
	// A folder that could not be read keeps the ages of what is in it.
	if complete {
		for key := range known {
			if !present[key] {
				if _, err := transaction.Exec(`DELETE FROM sandbox_entries WHERE path = ?`, key); err != nil {
					return
				}
			}
		}
	}
	_ = transaction.Commit()
}

// Allow adds what the app itself put at the root, so tidying leaves it there.
//
//wails:ignore
func (service *Service) Allow(current *session.Session, paths []string) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	_, found, err := current.Settings.Get(allowedKey)
	if err != nil || !found {
		return
	}
	names := []string{}
	preferences.JSON(current.Settings, allowedKey, &names)
	changed := false
	for _, path := range paths {
		name := pathkeys.Normalize(path)
		if name != "" && !strings.Contains(name, "/") && !slices.Contains(names, name) &&
			!strings.EqualFold(name, visibility.SandboxFolder) {
			names, changed = append(names, name), true
		}
	}
	if changed {
		_ = service.saveAllowed(current, names)
	}
}

// Allowed lists the names allowed at the root besides the built-in ones.
func (service *Service) Allowed() ([]string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	service.mutex.Lock()
	defer service.mutex.Unlock()
	_, found, err := current.Settings.Get(allowedKey)
	if err != nil || !found && current.RequireWritable() != nil {
		return []string{}, err
	}
	names, _, err := service.allowed(current)
	return names, err
}

// SetAllowed replaces that list.
func (service *Service) SetAllowed(workspaceID string, names []string) error {
	current, err := service.holder.Writable(workspaceID)
	if err != nil {
		return err
	}
	cleaned := []string{}
	for _, name := range names {
		name = strings.TrimSuffix(strings.TrimSpace(name), "/")
		if strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
			return failures.New(failures.KindInvalidInput, "Enter names of files or folders at the root, without paths.")
		}
		if name != "" && !slices.Contains(cleaned, name) {
			cleaned = append(cleaned, name)
		}
	}
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if err := service.saveAllowed(current, cleaned); err != nil {
		return err
	}
	logbook.Add(current.Local, logbook.Sandbox, "Allowed at the root changed to: "+strings.Join(cleaned, ", "))
	return nil
}
