package navigation

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// Limits of what a preview reads. Nothing larger is buffered.
const (
	maximumMarkdownBytes = 4 * 1024 * 1024
	maximumTextBytes     = 512 * 1024
	maximumTableBytes    = 1024 * 1024
	maximumTableRows     = 100
	maximumTableColumns  = 60
)

// Preview kinds beyond the ones of the file type registry.
const (
	kindEmpty       = "empty"
	kindError       = "error"
	kindUnavailable = "unavailable"
)

// Table is the head of a delimited file, read-only. Cells are text: no
// formula is ever evaluated.
type Table struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	// Truncated tells the file has more rows than shown.
	Truncated bool `json:"truncated"`
}

// Preview is what the reader shows for one file.
type Preview struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Kind is markdown, text, table, image, pdf, audio, video, external,
	// empty, error or unavailable.
	Kind     string         `json:"kind"`
	Type     filetypes.Type `json:"type"`
	Size     int64          `json:"size"`
	Modified time.Time      `json:"modified"`
	// Revision changes when the file changes on disk.
	Revision string `json:"revision"`
	// Title is the first heading of a note, or its file name.
	Title    string             `json:"title"`
	HTML     string             `json:"html"`
	Headings []markdown.Heading `json:"headings"`
	// Text is the escaped-on-display content of a text or source file.
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Table     *Table `json:"table"`
	// Address is where the reader loads an image, PDF, audio or video.
	Address    string  `json:"address"`
	Message    string  `json:"message"`
	Breadcrumb []Crumb `json:"breadcrumb"`
	// Project is the project the file belongs to; Properties acts on it.
	Project *domain.ProjectContext `json:"project"`
	// ProjectLanding tells the file is the landing page of a project
	// folder, which shows the project tile and chips under the title.
	ProjectLanding bool `json:"projectLanding"`
	// Sequence names the dossier the preview belongs to.
	Sequence uint64 `json:"sequence"`
}

// ReadPreview builds the preview of a file. Eligibility is checked again
// here, even for a path the window already knew.
func (service *Service) ReadPreview(relativePath string) (Preview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Preview{}, err
	}
	target := pathkeys.Normalize(relativePath)
	if pathkeys.Escapes(relativePath) || !current.Rules().Listed(target, false) {
		return Preview{}, failures.New(failures.KindTargetProtected, "This file is not shown in the dossier.")
	}
	absolute, information, err := current.Locate(target)
	if err != nil {
		return Preview{}, err
	}
	if information.IsDir() {
		return Preview{}, failures.New(failures.KindInvalidInput, "This is a folder.")
	}
	name := pathkeys.Base(target)
	preview := Preview{
		Path: target, Name: name, Type: filetypes.Detect(name, false), Size: information.Size(),
		Modified: information.ModTime(), Revision: revision(information), Title: pathkeys.Stem(name),
		Breadcrumb: breadcrumb(target), Sequence: current.Sequence, Headings: []markdown.Heading{},
	}
	preview.Kind = string(preview.Type.Preview)
	service.attachProject(current, &preview)
	if atomicfile.Dataless(information) {
		// Never downloaded implicitly.
		preview.Kind, preview.Message = kindUnavailable, "This file is online-only. Open it in Finder to download it."
		return preview, nil
	}
	switch preview.Type.Preview {
	case filetypes.PreviewMarkdown:
		service.fillMarkdown(current, absolute, &preview)
	case filetypes.PreviewText:
		fillText(absolute, &preview)
	case filetypes.PreviewTable:
		fillTable(absolute, &preview)
	case filetypes.PreviewImage, filetypes.PreviewPDF, filetypes.PreviewAudio, filetypes.PreviewVideo:
		preview.Address = FileAddress(current, target, information)
	}
	return preview, nil
}

func revision(information fs.FileInfo) string {
	return fmt.Sprintf("%d-%d", information.Size(), information.ModTime().UnixNano())
}

// attachProject sets the project of the file and whether the file is the
// landing page of the project folder.
func (service *Service) attachProject(current *session.Session, preview *Preview) {
	context, err := service.projects.ContextFor(current, preview.Path, false)
	if err != nil || context == nil {
		return
	}
	preview.Project = context
	if !context.IsRoot {
		return
	}
	if landing, err := service.ResolveLanding(context.FolderPath); err == nil && current.Key(landing.FilePath) == current.Key(preview.Path) {
		preview.ProjectLanding = true
	}
}

func readBounded(absolute string, limit int64) ([]byte, bool, error) {
	file, err := os.Open(absolute)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(content)) > limit {
		return content[:limit], true, nil
	}
	return content, false, nil
}

func (service *Service) fillMarkdown(current *session.Session, absolute string, preview *Preview) {
	content, truncated, err := readBounded(absolute, maximumMarkdownBytes)
	if err != nil {
		preview.Kind, preview.Message = kindError, readFailure(err, preview.Name)
		return
	}
	if len(content) == 0 {
		preview.Kind, preview.Message = kindEmpty, "This note is empty."
		return
	}
	if !utf8.Valid(content) {
		preview.Kind, preview.Message = kindError, preview.Name+" is not UTF-8 text."
		return
	}
	rendered := markdown.Render(content, &linkResolver{current: current, sourceFolder: pathkeys.Parent(preview.Path)})
	preview.HTML, preview.Headings, preview.Truncated = rendered.HTML, rendered.Headings, truncated
	if rendered.Title != "" {
		preview.Title = rendered.Title
	}
	if preview.Headings == nil {
		preview.Headings = []markdown.Heading{}
	}
}

func fillText(absolute string, preview *Preview) {
	content, truncated, err := readBounded(absolute, maximumTextBytes)
	if err != nil {
		preview.Kind, preview.Message = kindError, readFailure(err, preview.Name)
		return
	}
	if truncated {
		content = trimPartialRune(content)
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		preview.Kind = string(filetypes.PreviewExternal)
		preview.Message = "This file is not text, so it is not previewed."
		return
	}
	preview.Text, preview.Truncated = string(content), truncated
}

// trimPartialRune drops the bytes of a character cut by the read limit.
func trimPartialRune(content []byte) []byte {
	for cut := 0; cut < utf8.UTFMax && len(content) > 0; cut++ {
		if utf8.Valid(content) {
			break
		}
		content = content[:len(content)-1]
	}
	return content
}

func fillTable(absolute string, preview *Preview) {
	content, truncated, err := readBounded(absolute, maximumTableBytes)
	if err != nil {
		preview.Kind, preview.Message = kindError, readFailure(err, preview.Name)
		return
	}
	if truncated {
		content = trimPartialRune(content)
		if lastLine := bytes.LastIndexByte(content, '\n'); lastLine >= 0 {
			content = content[:lastLine+1]
		}
	}
	if !utf8.Valid(content) {
		preview.Kind = string(filetypes.PreviewExternal)
		preview.Message = "This file is not text, so it is not previewed."
		return
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	if preview.Type.Identifier == "tsv" {
		reader.Comma = '\t'
	}
	table := &Table{Columns: []string{}, Rows: [][]string{}, Truncated: truncated}
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A malformed line ends the preview; what was read is shown.
			table.Truncated = true
			break
		}
		if len(record) > maximumTableColumns {
			record = record[:maximumTableColumns]
		}
		if len(table.Columns) == 0 {
			table.Columns = record
			continue
		}
		if len(table.Rows) >= maximumTableRows {
			table.Truncated = true
			break
		}
		table.Rows = append(table.Rows, record)
	}
	preview.Table = table
}

func readFailure(err error, name string) string {
	if errors.Is(err, fs.ErrPermission) {
		return name + " cannot be read: permission denied."
	}
	return name + " cannot be read right now."
}

// linkResolver answers the links of one note. A target is looked up
// relative to the note, then from the dossier root, then by unique file
// name. Hidden targets resolve as broken.
type linkResolver struct {
	current      *session.Session
	sourceFolder string
}

// Link resolves a path written in the note.
func (resolver *linkResolver) Link(target string) markdown.Resolution {
	paths := resolver.candidates(target)
	switch len(paths) {
	case 0:
		return markdown.Resolution{State: markdown.StateBroken}
	case 1:
		return markdown.Resolution{State: markdown.StateResolved, Path: paths[0].path, Folder: paths[0].folder}
	}
	candidates := make([]string, len(paths))
	for index, found := range paths {
		candidates[index] = found.path
	}
	return markdown.Resolution{State: markdown.StateAmbiguous, Candidates: candidates}
}

// Image returns the address of an eligible local image.
func (resolver *linkResolver) Image(target string) (string, bool) {
	paths := resolver.candidates(target)
	if len(paths) != 1 || paths[0].folder {
		return "", false
	}
	if filetypes.Detect(pathkeys.Base(paths[0].path), false).Preview != filetypes.PreviewImage {
		return "", false
	}
	_, information, err := resolver.current.Locate(paths[0].path)
	if err != nil || atomicfile.Dataless(information) {
		return "", false
	}
	return FileAddress(resolver.current, paths[0].path, information), true
}

type resolvedPath struct {
	path   string
	folder bool
}

// candidates returns the eligible paths a target may mean, at the first
// resolution step that finds any.
func (resolver *linkResolver) candidates(target string) []resolvedPath {
	target = strings.TrimSpace(target)
	if target == "" || strings.ContainsRune(target, 0) {
		return nil
	}
	fromRoot := strings.HasPrefix(target, "/")
	target = strings.TrimLeft(target, "/")
	var attempts []string
	if !fromRoot {
		attempts = append(attempts, joinWithin(resolver.sourceFolder, target))
	}
	attempts = append(attempts, joinWithin("", target))
	for _, attempt := range attempts {
		if attempt == "\x00" {
			continue
		}
		if found, exists := resolver.existing(attempt); exists {
			return []resolvedPath{found}
		}
		if found, exists := resolver.existing(attempt + ".md"); exists {
			return []resolvedPath{found}
		}
	}
	if strings.Contains(target, "/") {
		return nil
	}
	return resolver.byName(target)
}

// joinWithin joins a folder and a target and refuses a result that leaves
// the dossier.
func joinWithin(folder string, target string) string {
	depth := pathkeys.Depth(folder)
	for _, element := range strings.Split(strings.ReplaceAll(target, "\\", "/"), "/") {
		switch element {
		case "..":
			depth--
		case "", ".":
		default:
			depth++
		}
		if depth < 0 {
			return "\x00"
		}
	}
	return pathkeys.Join(folder, target)
}

// existing reports an eligible path that is on disk now.
func (resolver *linkResolver) existing(relativePath string) (resolvedPath, bool) {
	if relativePath == "" {
		return resolvedPath{}, false
	}
	_, information, err := resolver.current.Locate(relativePath)
	if err != nil || information == nil {
		return resolvedPath{}, false
	}
	if !visibility.AllowedEntry(pathkeys.Base(relativePath), information.Mode()) ||
		!resolver.current.Rules().Eligible(relativePath, information.IsDir()) {
		return resolvedPath{}, false
	}
	return resolvedPath{path: pathkeys.Normalize(relativePath), folder: information.IsDir()}, true
}

// byName looks a bare name up in the index: a unique match resolves,
// several are ambiguous.
func (resolver *linkResolver) byName(name string) []resolvedPath {
	keys := []any{pathkeys.NameKey(name), pathkeys.NameKey(name + ".md")}
	rows, err := resolver.current.Catalog.Query(`SELECT path FROM files WHERE name_key IN (?, ?) ORDER BY path_key`, keys...)
	if err != nil {
		return nil
	}
	var paths []string
	for rows.Next() {
		var found string
		if err := rows.Scan(&found); err == nil {
			paths = append(paths, found)
		}
	}
	rows.Close()
	var resolved []resolvedPath
	for _, candidate := range paths {
		if found, exists := resolver.existing(candidate); exists {
			resolved = append(resolved, found)
		}
	}
	return resolved
}
