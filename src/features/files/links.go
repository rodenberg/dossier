package files

import (
	"os"
	"strings"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// How a link target was resolved, which decides how it is rewritten.
const (
	resolvedRelative = "relative"
	resolvedFromRoot = "root"
	resolvedByName   = "name"
)

const maximumNoteBytes = 4 * 1024 * 1024

// resolved is a link target found on disk.
type resolved struct {
	path string
	mode string
	// addedExtension tells the target was written without ".md".
	addedExtension bool
}

// planLinks finds the links a move would break and how to rewrite them:
// links of other notes to the moved items, and relative links of the moved
// notes to what stays behind. Only links that resolve without ambiguity,
// in notes whose content matches the index, are rewritten. The others are
// returned as unresolved.
func (service *Service) planLinks(current *session.Session, plan MovePlan, relocate func(string) string) ([]noteEdit, []string) {
	notes := service.affectedNotes(current, plan)
	var edits []noteEdit
	unresolved := []string{}
	for _, note := range notes {
		absolute, information, err := current.Locate(note.path)
		if err != nil || information == nil || information.IsDir() || information.Size() > maximumNoteBytes {
			continue
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			continue
		}
		replacements, ambiguous := planNote(current, note.path, content, relocate)
		if len(replacements) == 0 && !ambiguous {
			continue
		}
		if atomicfile.MD5(content) != note.md5 || ambiguous && len(replacements) == 0 {
			// Changed since it was indexed, or not safely resolvable.
			unresolved = append(unresolved, note.path)
			continue
		}
		if ambiguous {
			unresolved = append(unresolved, note.path)
		}
		edits = append(edits, noteEdit{notePath: note.path, expectedMD5: note.md5, replacements: replacements})
	}
	return edits, unresolved
}

type indexedNote struct {
	path string
	md5  string
}

// affectedNotes lists the notes to check: the ones the index says link to
// a moved item, and the moved notes themselves when they change folder.
func (service *Service) affectedNotes(current *session.Session, plan MovePlan) []indexedNote {
	seen := map[string]bool{}
	var notes []indexedNote
	add := func(query string, arguments ...any) {
		rows, err := current.Catalog.Query(query, arguments...)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var note indexedNote
			if err := rows.Scan(&note.path, &note.md5); err != nil {
				continue
			}
			key := current.Key(note.path)
			if seen[key] || !filetypes.IsMarkdown(pathkeys.Base(note.path)) || !current.Rules().Eligible(note.path, false) {
				continue
			}
			seen[key] = true
			notes = append(notes, note)
		}
	}
	movedKeys := []string{current.Key(plan.SourcePath)}
	if plan.Partner != nil && !plan.Partner.Collision {
		movedKeys = append(movedKeys, current.Key(plan.Partner.SourcePath))
	}
	for _, key := range movedKeys {
		exact, under := catalogrows.Under(key)
		add(`SELECT DISTINCT source.path, source.md5 FROM links l JOIN files source ON source.id = l.source_id
			JOIN files target ON target.id = l.target_id WHERE target.path_key = ? OR target.path_key LIKE ? ESCAPE '\'`, exact, under)
		add(`SELECT DISTINCT source.path, source.md5 FROM links l JOIN files source ON source.id = l.source_id
			JOIN folders target ON target.id = l.target_folder_id WHERE target.path_key = ? OR target.path_key LIKE ? ESCAPE '\'`, exact, under)
		if !plan.Rename {
			// The moved notes: their relative links to what stays behind.
			add(`SELECT path, md5 FROM files WHERE path_key = ? OR path_key LIKE ? ESCAPE '\'`, exact, under)
		}
	}
	return notes
}

// planNote computes the rewrites of one note. It reports whether a link
// that may concern the move could not be resolved without ambiguity.
func planNote(current *session.Session, notePath string, content []byte, relocate func(string) string) (map[int]string, bool) {
	replacements := map[int]string{}
	ambiguous := false
	noteAfter := relocate(notePath)
	for _, link := range markdown.ScanLinks(content) {
		if link.External() || link.Target == "" {
			continue
		}
		bareName := (link.Kind == markdown.LinkWiki || link.Kind == markdown.LinkEmbed) && !strings.Contains(link.Target, "/")
		target, state := resolveBefore(current, pathkeys.Parent(notePath), link.Target, bareName)
		if state == stateAmbiguous {
			ambiguous = true
			continue
		}
		if state != stateFound {
			continue
		}
		targetAfter := relocate(target.path)
		if targetAfter == target.path && noteAfter == notePath {
			continue
		}
		rewritten := rewriteTarget(link.Target, target, pathkeys.Parent(noteAfter), targetAfter)
		if rewritten != link.Target {
			replacements[link.Start] = rewritten
		}
	}
	return replacements, ambiguous
}

// rewriteTarget writes the new target in the style of the old one: a bare
// name stays a bare name, a relative path stays relative, a root path
// stays a root path, and a missing ".md" stays missing.
func rewriteTarget(original string, target resolved, noteFolderAfter string, targetAfter string) string {
	style := func(path string) string {
		if target.addedExtension {
			return strings.TrimSuffix(path, ".md")
		}
		return path
	}
	switch target.mode {
	case resolvedByName:
		if pathkeys.Base(targetAfter) == pathkeys.Base(target.path) {
			return original
		}
		return style(pathkeys.Base(targetAfter))
	case resolvedFromRoot:
		prefix := ""
		if strings.HasPrefix(original, "/") {
			prefix = "/"
		}
		return prefix + style(targetAfter)
	default:
		return style(relativePath(noteFolderAfter, targetAfter))
	}
}

// relativePath returns the path from a folder to a target, with ".." for
// each folder to climb.
func relativePath(fromFolder string, target string) string {
	from := []string{}
	if fromFolder != "" {
		from = strings.Split(fromFolder, "/")
	}
	to := strings.Split(target, "/")
	common := 0
	for common < len(from) && common < len(to)-1 && from[common] == to[common] {
		common++
	}
	elements := []string{}
	for range from[common:] {
		elements = append(elements, "..")
	}
	elements = append(elements, to[common:]...)
	return strings.Join(elements, "/")
}

// States of a target resolved before a move.
const (
	stateFound     = "found"
	stateMissing   = "missing"
	stateAmbiguous = "ambiguous"
)

// resolveBefore resolves a link target on disk the way the reader does:
// relative to the note, then from the root, then by unique file name.
func resolveBefore(current *session.Session, noteFolder string, target string, preferName bool) (resolved, string) {
	target = strings.TrimSpace(target)
	fromRoot := strings.HasPrefix(target, "/")
	trimmed := strings.TrimLeft(target, "/")
	if trimmed == "" {
		return resolved{}, stateMissing
	}
	if preferName {
		// A bare wikilink that is unique across the dossier keeps working
		// wherever its target goes: it is rewritten only on a rename.
		if found, state := resolveByName(current, trimmed); state == stateFound {
			return found, state
		}
	}
	type attempt struct {
		path string
		mode string
	}
	var attempts []attempt
	if !fromRoot {
		if joined, inside := joinInside(noteFolder, trimmed); inside {
			attempts = append(attempts, attempt{joined, resolvedRelative})
		}
	}
	if joined, inside := joinInside("", trimmed); inside {
		attempts = append(attempts, attempt{joined, resolvedFromRoot})
	}
	for _, candidate := range attempts {
		if exists(current, candidate.path) {
			return resolved{path: candidate.path, mode: candidate.mode}, stateFound
		}
		if exists(current, candidate.path+".md") {
			return resolved{path: candidate.path + ".md", mode: candidate.mode, addedExtension: true}, stateFound
		}
	}
	if strings.Contains(trimmed, "/") {
		return resolved{}, stateMissing
	}
	return resolveByName(current, trimmed)
}

// resolveByName looks a bare name up in the index: one eligible match on
// disk resolves, several are ambiguous.
func resolveByName(current *session.Session, trimmed string) (resolved, string) {
	rows, err := current.Catalog.Query(`SELECT path FROM files WHERE name_key IN (?, ?)`, pathkeys.NameKey(trimmed), pathkeys.NameKey(trimmed+".md"))
	if err != nil {
		return resolved{}, stateMissing
	}
	var matches []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err == nil && exists(current, path) {
			matches = append(matches, path)
		}
	}
	rows.Close()
	switch len(matches) {
	case 0:
		return resolved{}, stateMissing
	case 1:
		return resolved{path: matches[0], mode: resolvedByName,
			addedExtension: pathkeys.NameKey(pathkeys.Base(matches[0])) != pathkeys.NameKey(trimmed)}, stateFound
	}
	return resolved{}, stateAmbiguous
}

// joinInside joins a folder and a target, resolving "..", and reports
// whether the result stays inside the dossier.
func joinInside(folder string, target string) (string, bool) {
	elements := []string{}
	if folder != "" {
		elements = strings.Split(folder, "/")
	}
	for _, element := range strings.Split(strings.ReplaceAll(target, "\\", "/"), "/") {
		switch element {
		case "", ".":
		case "..":
			if len(elements) == 0 {
				return "", false
			}
			elements = elements[:len(elements)-1]
		default:
			elements = append(elements, element)
		}
	}
	joined := pathkeys.Normalize(strings.Join(elements, "/"))
	return joined, joined != ""
}

// exists reports an eligible path that is on disk now.
func exists(current *session.Session, relativePath string) bool {
	_, information, err := current.Locate(relativePath)
	if err != nil || information == nil {
		return false
	}
	return visibility.AllowedEntry(pathkeys.Base(relativePath), information.Mode()) &&
		current.Rules().Eligible(relativePath, information.IsDir())
}

// rewriteLinks applies planned replacements, keyed by the offset of each
// link, and returns the new content with the number of links rewritten.
func rewriteLinks(content []byte, replacements map[int]string) ([]byte, int) {
	return markdown.RewriteLinks(content, func(link markdown.Link) (string, bool) {
		replacement, planned := replacements[link.Start]
		return replacement, planned
	})
}
