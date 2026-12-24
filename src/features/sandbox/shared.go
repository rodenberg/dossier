package sandbox

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"dossier/src/shared/database"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// changesKey holds when a name was last allowed or removed by someone. A name
// found at the root by the first run has no change.
const changesKey = "sandbox.changes"

// change is the last decision about one root name.
type change struct {
	Allowed bool   `json:"allowed"`
	At      string `json:"at"`
}

// sharedName is a root name as the Macs of a dossier exchange it.
type sharedName struct {
	Name string `json:"name"`
	change
}

func changes(current *session.Session) map[string]change {
	found := map[string]change{}
	preferences.JSON(current.Settings, changesKey, &found)
	return found
}

// saveAllowed replaces the list and notes what was added and removed, for the
// other Macs.
func (service *Service) saveAllowed(current *session.Session, names []string) error {
	previous := []string{}
	preferences.JSON(current.Settings, allowedKey, &previous)
	decided, now := changes(current), database.FormatTime(service.now())
	for _, name := range names {
		if !slices.Contains(previous, name) {
			decided[name] = change{Allowed: true, At: now}
		}
	}
	for _, name := range previous {
		if !slices.Contains(names, name) {
			decided[name] = change{Allowed: false, At: now}
		}
	}
	if err := preferences.SetJSON(current.Settings, changesKey, decided); err != nil {
		return err
	}
	return preferences.SetJSON(current.Settings, allowedKey, names)
}

// ExportShared returns the names allowed at the root for the other Macs, with
// the mapped folders of this one: another Mac may map others.
//
//wails:ignore
func (service *Service) ExportShared(current *session.Session) (any, error) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	names := map[string]change{}
	for _, name := range builtIn(current) {
		if _, _, err := current.Locate(name); err == nil && !strings.EqualFold(name, visibility.SandboxFolder) {
			names[name] = change{Allowed: true}
		}
	}
	allowed := []string{}
	preferences.JSON(current.Settings, allowedKey, &allowed)
	for _, name := range allowed {
		names[name] = change{Allowed: true}
	}
	maps.Copy(names, changes(current))
	list := []sharedName{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		list = append(list, sharedName{name, names[name]})
	}
	return list, nil
}

// MergeShared takes in the names another Mac allows. The latest decision about
// a name wins, and a name nobody decided about is allowed everywhere.
//
//wails:ignore
func (service *Service) MergeShared(current *session.Session, records json.RawMessage) (int, error) {
	var list []sharedName
	if err := json.Unmarshal(records, &list); err != nil {
		return 0, fmt.Errorf("reading the shared root folders: %w", err)
	}
	service.mutex.Lock()
	defer service.mutex.Unlock()
	// Without a list yet, one made of these names alone would send everything
	// else at the root to the sandbox.
	if _, found, err := current.Settings.Get(allowedKey); err != nil || !found {
		return 1, err
	}
	allowed, decided, changed := []string{}, changes(current), false
	preferences.JSON(current.Settings, allowedKey, &allowed)
	for _, shared := range list {
		if pathkeys.ValidateName(shared.Name) != nil || strings.EqualFold(shared.Name, visibility.SandboxFolder) {
			continue
		}
		known := slices.Contains(allowed, shared.Name)
		previous := decided[shared.Name]
		if shared.At < previous.At || shared.At == previous.At && (known || !shared.Allowed) {
			continue
		}
		changed = true
		if shared.At != "" {
			decided[shared.Name] = shared.change
		}
		if shared.Allowed && !known {
			allowed = append(allowed, shared.Name)
		} else if !shared.Allowed {
			allowed = slices.DeleteFunc(allowed, func(name string) bool { return name == shared.Name })
		}
	}
	if !changed {
		return 0, nil
	}
	if err := preferences.SetJSON(current.Settings, changesKey, decided); err != nil {
		return 0, err
	}
	return 0, preferences.SetJSON(current.Settings, allowedKey, allowed)
}
