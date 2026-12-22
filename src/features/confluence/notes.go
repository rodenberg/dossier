package confluence

import (
	"io/fs"
	"os"
	"strconv"
	"strings"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// The keys a pulled page carries at the top of its note.
const (
	keyPage     = "confluence_page"
	keyVersion  = "confluence_version"
	keySynced   = "confluence_synced"
	keyEditable = "confluence_editable"
)

// note is a pulled page on disk.
type note struct {
	path     string
	page     string
	version  int
	synced   string
	editable bool
	body     string
	content  []byte
}

// edited tells the text changed since it was last the same as the page.
func (found note) edited() bool { return digest(found.body) != found.synced }

func digest(text string) string {
	return atomicfile.SHA256([]byte(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))))
}

// readNote reads a note; ok tells it is a pulled page. A link is not followed.
func readNote(current *session.Session, relative string) (note, bool) {
	absolute, err := current.Absolute(relative)
	if err != nil {
		return note{}, false
	}
	information, err := os.Lstat(absolute)
	if err != nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) || information.Size() > maximumResponse {
		return note{}, false
	}
	content, err := os.ReadFile(absolute)
	if err != nil {
		return note{}, false
	}
	document, err := frontmatter.Parse(content)
	if err != nil {
		return note{}, false
	}
	text := func(key string) string {
		value, found := document.Node(key)
		if !found {
			return ""
		}
		return value.Value
	}
	_, body, _, _ := frontmatter.Split(content)
	found := note{path: relative, page: text(keyPage), synced: text(keySynced), editable: text(keyEditable) == "true",
		body: string(body), content: content}
	found.version, _ = strconv.Atoi(text(keyVersion))
	return found, found.page != ""
}

// pulled maps page identifiers to the notes of a folder, so a renamed note is
// still recognised.
func pulled(current *session.Session, folder string) (map[string]note, error) {
	absolute, err := current.Absolute(folder)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(os.DirFS(absolute), ".")
	if err != nil {
		return nil, err
	}
	notes := map[string]note{}
	for _, entry := range entries {
		if !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		if found, ok := readNote(current, pathkeys.Join(folder, entry.Name())); ok {
			notes[found.page] = found
		}
	}
	return notes, nil
}

func render(identifier string, number int, markdown string, editable bool) []byte {
	return []byte("---\n" + keyPage + ": " + strconv.Quote(identifier) + "\n" +
		keyVersion + ": " + strconv.Itoa(number) + "\n" +
		keySynced + ": \"" + digest(markdown) + "\"\n" +
		keyEditable + ": " + strconv.FormatBool(editable) + "\n---\n" + strings.TrimSpace(markdown) + "\n")
}

// fileName turns a page title into a name any disk takes.
func fileName(title string) string {
	name := strings.Map(func(letter rune) rune {
		if letter < 32 || strings.ContainsRune(`/\:*?"<>|#^[]`, letter) {
			return '-'
		}
		return letter
	}, title)
	name = strings.Trim(name, " .-_")
	if runes := []rune(name); len(runes) > 120 {
		name = strings.TrimSpace(string(runes[:120]))
	}
	if name == "" {
		name = "Page"
	}
	return name
}
