package session

import (
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/visibility"
)

// Keys of the shared settings stored in the dossier catalog. Paths are
// relative to the dossier root; no machine path is ever stored there.
const (
	SettingProjectsPath   = "paths.projects"
	SettingInboxPath      = "paths.inbox"
	SettingMeetingsPath   = "paths.meetings"
	SettingIgnorePatterns = "rules.ignore"
	SettingPDFMarkdown    = "automation.pdfMarkdown"
	SettingAutoFile       = "automation.autoFile"
	SettingShowInbox      = "inbox.show"
	SettingProjection     = "compatibility.homepageProjection"
)

// Defaults of the automation switches.
const (
	DefaultPDFMarkdown = true
	DefaultAutoFile    = true
	DefaultShowInbox   = false
)

// LoadPaths reads the mapped folders from the settings.
func LoadPaths(store preferences.Store) Paths {
	return Paths{
		Projects: mappedPath(store, SettingProjectsPath),
		Inbox:    mappedPath(store, SettingInboxPath),
		Meetings: mappedPath(store, SettingMeetingsPath),
	}
}

// mappedPath reads one mapped folder. The catalog travels with the dossier
// folder, so its values are data: one that would leave the root is read as
// not set instead of being handed to the features as a path.
func mappedPath(store preferences.Store, key string) string {
	normalized := pathkeys.Normalize(preferences.String(store, key, ""))
	if pathkeys.Escapes(normalized) {
		return ""
	}
	return normalized
}

// LoadPatterns reads the ignore patterns; a dossier that never saved any
// gets the defaults.
func LoadPatterns(store preferences.Store) []string {
	if _, found, _ := store.Get(SettingIgnorePatterns); !found {
		return visibility.DefaultPatterns()
	}
	patterns := []string{}
	preferences.JSON(store, SettingIgnorePatterns, &patterns)
	return patterns
}

// Reload rebuilds the rules and the mapped folders of the session from its
// settings, after one of them changed.
func (session *Session) Reload() {
	paths := LoadPaths(session.Settings)
	rules, _ := visibility.Compile(visibility.Configuration{
		Patterns:      LoadPatterns(session.Settings),
		DatabaseName:  session.DatabaseName,
		InboxPath:     paths.Inbox,
		ShowInbox:     preferences.Bool(session.Settings, SettingShowInbox, DefaultShowInbox),
		CaseSensitive: session.CaseSensitive,
	})
	session.Configure(rules, paths)
}

// AutoFile reports whether exact matches are filed without review.
func (session *Session) AutoFile() bool {
	return preferences.Bool(session.Settings, SettingAutoFile, DefaultAutoFile)
}

// PDFMarkdown reports whether PDFs without a note get one generated.
func (session *Session) PDFMarkdown() bool {
	return preferences.Bool(session.Settings, SettingPDFMarkdown, DefaultPDFMarkdown)
}
