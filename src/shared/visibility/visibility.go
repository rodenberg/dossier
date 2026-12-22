// Package visibility is the one predicate that decides what the dossier
// shows. Directory listings, landing pages, links, search, recents,
// suggestions, previews, watcher jobs, PDF output and drag targets all ask
// it, so a hidden path cannot leak through one of them.
package visibility

import (
	"io/fs"
	"strings"

	"dossier/src/shared/pathkeys"
)

// Class tells why a path is shown or hidden.
type Class string

// Classes of a path.
const (
	// ClassVisible is ordinary content.
	ClassVisible Class = "visible"
	// ClassInternal is app infrastructure: sidecars, databases with their
	// journals and conflict copies, transaction paths. No option exposes it.
	ClassInternal Class = "internal"
	// ClassProtected is a credential or key file. No option exposes it.
	ClassProtected Class = "protected"
	// ClassIgnored matches an editable exclusion pattern.
	ClassIgnored Class = "ignored"
	// ClassInbox sits in the intake folder: excluded from search, recents,
	// PDF generation and project discovery, listed only when asked.
	ClassInbox Class = "inbox"
)

// SidecarName is the file that carries the project properties of a folder.
const SidecarName = "_.md"

// TransactionPrefix starts the name of every staging path the app creates.
const TransactionPrefix = ".dossier-"

// reservedDatabases are always treated as databases, whatever name the
// dossier chose for its own.
var reservedDatabases = []string{"index.db", "content.db", "dossier.db", "dossier-index.db", "index-previous.db"}

var databaseCompanionSuffixes = []string{"-journal", "-wal", "-shm"}

// CaptureFolder holds the capture inbox and the journal. It is never shown
// or indexed.
const CaptureFolder = "∞"

// SandboxFolder holds the files made while working on requests. It is shown,
// and never indexed or searched.
const SandboxFolder = "sandbox"

// InSandbox reports whether a path is the sandbox folder or sits inside it.
func (rules *Rules) InSandbox(relativePath string) bool {
	first, _, _ := strings.Cut(pathkeys.Normalize(relativePath), "/")
	return strings.EqualFold(first, SandboxFolder)
}

// InstructionsFile is the file of instructions for agents at the root. It is
// edited in Settings and appears nowhere else.
const InstructionsFile = "agents.md"

// Instructions reports whether a path is that file.
func (rules *Rules) Instructions(relativePath string) bool {
	return strings.EqualFold(pathkeys.Normalize(relativePath), InstructionsFile)
}

// Indexed reports whether a path belongs in the index, search and recents.
func (rules *Rules) Indexed(relativePath string, isDirectory bool) bool {
	return rules.Eligible(relativePath, isDirectory) && !rules.InSandbox(relativePath) && !rules.Instructions(relativePath)
}

const conflictedCopyMarker = "conflicted copy"

// Configuration is what the rules are compiled from.
type Configuration struct {
	// Patterns are the editable exclusions, one per entry.
	Patterns []string
	// DatabaseName is the basename the dossier chose for its database.
	DatabaseName string
	// InboxPath is the relative intake folder, empty when there is none.
	InboxPath string
	// CaseSensitive follows the case rules of the dossier volume.
	CaseSensitive bool
}

// Rules is a compiled, immutable set of visibility rules.
type Rules struct {
	configuration Configuration
	patterns      []pattern
	databases     []string
	inboxKey      string
}

// DefaultPatterns are the initial editable exclusions: dot files and
// directories, dependency trees, temporary downloads and OS artifacts.
// Leading underscores are not hidden: that would suppress _index.md.
func DefaultPatterns() []string {
	return []string{
		".*",
		"node_modules",
		"__pycache__",
		"*.crdownload",
		"*.download",
		"*.part",
		"*.partial",
		"*.tmp",
		"~$*",
		"Thumbs.db",
		"desktop.ini",
	}
}

// finderIconName is the file the Finder keeps a custom folder icon in:
// "Icon" followed by a carriage return. No pattern line can spell it, and
// "Icon?" would also hide every folder called "Icons", so it is built in.
const finderIconName = "Icon\r"

// Compile builds the rules. Invalid patterns are returned with their line
// numbers and left out; the built-in protections always apply.
func Compile(configuration Configuration) (*Rules, []PatternError) {
	rules := &Rules{configuration: configuration}
	var problems []PatternError
	for index, line := range configuration.Patterns {
		compiled, problem := compilePattern(line, configuration.CaseSensitive)
		if problem != "" {
			problems = append(problems, PatternError{Line: index + 1, Pattern: line, Message: problem})
			continue
		}
		if compiled != nil {
			rules.patterns = append(rules.patterns, *compiled)
		}
	}
	rules.databases = append(rules.databases, reservedDatabases...)
	if name := strings.ToLower(strings.TrimSpace(configuration.DatabaseName)); name != "" {
		rules.databases = append(rules.databases, name)
	}
	rules.inboxKey = pathkeys.Key(configuration.InboxPath, configuration.CaseSensitive)
	return rules, problems
}

// Permissive returns rules with only the built-in protections and the
// default patterns, used before a dossier has settings.
func Permissive(caseSensitive bool) *Rules {
	rules, _ := Compile(Configuration{Patterns: DefaultPatterns(), CaseSensitive: caseSensitive})
	return rules
}

// Configuration returns what the rules were compiled from.
func (rules *Rules) Configuration() Configuration {
	return rules.configuration
}

// Classify tells how a relative path is treated. Every ancestor is checked,
// so a match on a directory prunes its descendants.
func (rules *Rules) Classify(relativePath string, isDirectory bool) Class {
	normalized := pathkeys.Normalize(relativePath)
	if normalized == "" {
		return ClassVisible
	}
	elements := strings.Split(normalized, "/")
	keys := strings.Split(pathkeys.Key(normalized, rules.configuration.CaseSensitive), "/")
	last := len(elements) - 1

	// Internal and protected names win over everything, at every depth.
	for index, element := range elements {
		if rules.internalName(element) {
			return ClassInternal
		}
		if protectedName(element, index < last || isDirectory) {
			return ClassProtected
		}
	}
	for index := range keys {
		if elements[index] == finderIconName {
			return ClassIgnored
		}
		directory := index < last || isDirectory
		for _, candidate := range rules.patterns {
			if candidate.matches(keys[:index+1], directory) {
				return ClassIgnored
			}
		}
	}
	if rules.inboxKey != "" && pathkeys.Within(strings.Join(keys, "/"), rules.inboxKey) {
		return ClassInbox
	}
	return ClassVisible
}

// Eligible reports whether a path is ordinary dossier content: shown in
// search, recents, links, previews and usable as a destination.
func (rules *Rules) Eligible(relativePath string, isDirectory bool) bool {
	return rules.Classify(relativePath, isDirectory) == ClassVisible
}

// Listed reports whether a path appears in the tree. The inbox never does:
// it has its own screen.
func (rules *Rules) Listed(relativePath string, isDirectory bool) bool {
	return rules.Classify(relativePath, isDirectory) == ClassVisible
}

// Intake reports whether a path inside the inbox may be handled by intake:
// a user rule or a protection still takes precedence there.
func (rules *Rules) Intake(relativePath string) bool {
	return rules.Classify(relativePath, false) == ClassInbox
}

// Internal reports whether a path is app infrastructure.
func (rules *Rules) Internal(relativePath string, isDirectory bool) bool {
	return rules.Classify(relativePath, isDirectory) == ClassInternal
}

// InInbox reports whether a path is the intake folder or sits inside it.
func (rules *Rules) InInbox(relativePath string) bool {
	if rules.inboxKey == "" {
		return false
	}
	return pathkeys.Within(pathkeys.Key(relativePath, rules.configuration.CaseSensitive), rules.inboxKey)
}

// internalName reports whether a basename is app infrastructure.
func (rules *Rules) internalName(name string) bool {
	lowered := strings.ToLower(name)
	if lowered == SidecarName || name == CaptureFolder || strings.HasPrefix(lowered, TransactionPrefix) {
		return true
	}
	// A conflict copy of the sidecar: "_ (Ron's conflicted copy).md".
	if strings.HasPrefix(lowered, "_ (") && strings.Contains(lowered, conflictedCopyMarker) {
		return true
	}
	for _, database := range rules.databases {
		if lowered == database {
			return true
		}
		for _, suffix := range databaseCompanionSuffixes {
			if lowered == database+suffix {
				return true
			}
		}
		if conflictedCopyOf(lowered, database) {
			return true
		}
	}
	return false
}

// conflictedCopyOf reports whether a lowercase name is a conflicted copy of
// a database or of one of its companions. The marker sits before the
// extension: "index (Ron's conflicted copy 2026-12-18).db". A note that only
// shares the stem, such as a conflicted copy of "index.md", is content.
func conflictedCopyOf(lowered string, database string) bool {
	stem := pathkeys.Stem(database)
	if !strings.HasPrefix(lowered, stem+" (") || !strings.Contains(lowered, conflictedCopyMarker) {
		return false
	}
	extension := database[len(stem):]
	if strings.HasSuffix(lowered, extension) {
		return true
	}
	for _, suffix := range databaseCompanionSuffixes {
		if strings.HasSuffix(lowered, extension+suffix) {
			return true
		}
	}
	return false
}

var protectedExactNames = map[string]bool{
	".netrc": true, ".npmrc": true, ".pypirc": true, ".htpasswd": true, ".pgpass": true,
	"credentials": true, "credentials.json": true, "secrets.json": true, "secrets.yaml": true,
	"secrets.yml": true, "id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true,
}

var protectedExtensions = map[string]bool{
	"pem": true, "p12": true, "pfx": true, "keystore": true, "jks": true, "kdbx": true, "ppk": true,
}

// protectedName reports whether a basename is a credential or a private key.
func protectedName(name string, isDirectory bool) bool {
	lowered := strings.ToLower(name)
	if strings.HasPrefix(lowered, ".env") {
		return true
	}
	if isDirectory {
		return lowered == ".ssh" || lowered == ".gnupg" || lowered == ".aws"
	}
	if protectedExactNames[lowered] || strings.HasSuffix(lowered, "service-account.json") {
		return true
	}
	return protectedExtensions[pathkeys.Extension(lowered)]
}

// packageExtensions are directories macOS presents as one document.
var packageExtensions = map[string]bool{
	"app": true, "bundle": true, "framework": true, "plugin": true, "kext": true,
	"photoslibrary": true, "xcodeproj": true, "xcworkspace": true, "playground": true,
	"rtfd": true, "pages": true, "numbers": true, "key": true, "logicx": true, "band": true,
	"fcpbundle": true, "imovielibrary": true, "musiclibrary": true, "tvlibrary": true,
	"sparsebundle": true, "lproj": true, "xcassets": true, "download": true,
}

// IsPackage reports whether a directory name is a package, which the
// dossier skips by default instead of walking into it.
func IsPackage(name string) bool {
	return packageExtensions[pathkeys.Extension(name)]
}

// AllowedMode reports whether a directory entry may be shown at all: only
// regular files and directories, never links, devices, sockets or pipes.
func AllowedMode(mode fs.FileMode) bool {
	return mode.IsRegular() || (mode.IsDir() && mode&fs.ModeSymlink == 0)
}

// AllowedEntry combines the mode and package checks of one directory entry.
func AllowedEntry(name string, mode fs.FileMode) bool {
	if !AllowedMode(mode) {
		return false
	}
	return !(mode.IsDir() && IsPackage(name))
}
