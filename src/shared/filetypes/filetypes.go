// Package filetypes is the icon and preview registry: what a file is called,
// the mark its icon carries and how the reader opens it. Selection goes by
// longest recognized suffix, then exact basename, then extension, then a
// generic fallback that still shows the extension.
package filetypes

import (
	"strings"

	"dossier/src/shared/pathkeys"
)

// Preview tells how the reader opens a file.
type Preview string

// Preview kinds.
const (
	// PreviewMarkdown renders Markdown.
	PreviewMarkdown Preview = "markdown"
	// PreviewText shows escaped monospaced text: plain text, data and
	// source code. Nothing is run or embedded.
	PreviewText Preview = "text"
	// PreviewTable shows the first rows of a delimited file, read-only.
	PreviewTable Preview = "table"
	// PreviewImage fits an image to the pane.
	PreviewImage Preview = "image"
	// PreviewPDF opens the local PDF viewer.
	PreviewPDF Preview = "pdf"
	// PreviewAudio and PreviewVideo use native controls, no autoplay.
	PreviewAudio Preview = "audio"
	PreviewVideo Preview = "video"
	// PreviewExternal shows name, type and size with Open externally and
	// Reveal in Finder.
	PreviewExternal Preview = "external"
)

// Category groups types for the search filter.
type Category string

// Categories.
const (
	CategoryFolder   Category = "folder"
	CategoryNote     Category = "note"
	CategoryDocument Category = "document"
	CategoryData     Category = "data"
	CategoryImage    Category = "image"
	CategoryMedia    Category = "media"
	CategoryCode     Category = "code"
	CategoryArchive  Category = "archive"
	CategoryOther    Category = "other"
)

// Type describes one kind of file.
type Type struct {
	// Identifier is the stable name of the type, such as "markdown".
	Identifier string `json:"identifier"`
	// Label is the accessible name of the type, such as "Markdown".
	Label string `json:"label"`
	// Mark is the two to four characters shown on the icon.
	Mark string `json:"mark"`
	// Glyph names the silhouette of the icon.
	Glyph string `json:"glyph"`
	// Tone names the colour of the icon.
	Tone string `json:"tone"`
	// Preview tells how the reader opens the file.
	Preview Preview `json:"preview"`
	// Category groups the type for filters.
	Category Category `json:"category"`
	// MIME is the content type served for media previews.
	MIME string `json:"mime"`
}

const maximumMarkLength = 4

var folderType = Type{Identifier: "folder", Label: "Folder", Glyph: "folder", Tone: "neutral", Category: CategoryFolder}

func define(identifier string, label string, mark string, glyph string, tone string, preview Preview, category Category, mime string) Type {
	return Type{Identifier: identifier, Label: label, Mark: mark, Glyph: glyph, Tone: tone, Preview: preview, Category: category, MIME: mime}
}

var (
	markdown   = define("markdown", "Markdown", "MD", "page", "indigo", PreviewMarkdown, CategoryNote, "text/markdown")
	plainText  = define("text", "Plain text", "TXT", "lines", "neutral", PreviewText, CategoryNote, "text/plain")
	richText   = define("rtf", "Rich text", "RTF", "page", "neutral", PreviewExternal, CategoryDocument, "application/rtf")
	portable   = define("pdf", "PDF", "PDF", "page", "red", PreviewPDF, CategoryDocument, "application/pdf")
	word       = define("word", "Word document", "W", "page", "blue", PreviewExternal, CategoryDocument, "")
	slides     = define("slides", "Presentation", "PPT", "slide", "orange", PreviewExternal, CategoryDocument, "")
	delimited  = define("csv", "CSV", "CSV", "grid", "green", PreviewTable, CategoryData, "text/csv")
	tabbed     = define("tsv", "TSV", "TSV", "grid", "green", PreviewTable, CategoryData, "text/tab-separated-values")
	sheet      = define("spreadsheet", "Spreadsheet", "X", "grid", "green", PreviewExternal, CategoryData, "")
	jsonData   = define("json", "JSON", "{ }", "braces", "amber", PreviewText, CategoryData, "application/json")
	yamlData   = define("yaml", "YAML", "Y", "page", "amber", PreviewText, CategoryData, "text/yaml")
	xmlData    = define("xml", "XML", "< >", "brackets", "amber", PreviewText, CategoryData, "text/xml")
	tomlData   = define("toml", "TOML", "TOML", "sliders", "amber", PreviewText, CategoryData, "text/plain")
	sqlSource  = define("sql", "SQL", "SQL", "cylinder", "blue", PreviewText, CategoryCode, "text/plain")
	python     = define("python", "Python", "PY", "page", "blue", PreviewText, CategoryCode, "text/plain")
	javascript = define("javascript", "JavaScript", "JS", "page", "amber", PreviewText, CategoryCode, "text/plain")
	typescript = define("typescript", "TypeScript", "TS", "page", "blue", PreviewText, CategoryCode, "text/plain")
	shell      = define("shell", "Shell script", ">_", "terminal", "neutral", PreviewText, CategoryCode, "text/plain")
	htmlSource = define("html", "HTML", "< >", "brackets", "orange", PreviewText, CategoryCode, "text/plain")
	cssSource  = define("css", "CSS", "CSS", "style", "indigo", PreviewText, CategoryCode, "text/plain")
	goSource   = define("go", "Go", "GO", "page", "teal", PreviewText, CategoryCode, "text/plain")
	archive    = define("archive", "Archive", "ZIP", "zipper", "neutral", PreviewExternal, CategoryArchive, "")
	vector     = define("svg", "SVG image", "SVG", "vector", "purple", PreviewImage, CategoryImage, "image/svg+xml")
)

func image(identifier string, mark string, mime string) Type {
	return define(identifier, strings.ToUpper(identifier)+" image", mark, "image", "purple", PreviewImage, CategoryImage, mime)
}

func audio(mark string, mime string) Type {
	return define(strings.ToLower(mark), mark+" audio", mark, "wave", "teal", PreviewAudio, CategoryMedia, mime)
}

func video(mark string, mime string) Type {
	return define(strings.ToLower(mark), mark+" video", mark, "film", "teal", PreviewVideo, CategoryMedia, mime)
}

// byExtension maps a lowercase extension, without its dot, to its type.
var byExtension = map[string]Type{
	"md": markdown, "markdown": markdown, "mdown": markdown,
	"txt": plainText, "text": plainText, "log": plainText,
	"rtf": richText,
	"pdf": portable,
	"doc": word, "docx": word,
	"ppt": slides, "pptx": slides, "key": slides,
	"csv": delimited, "tsv": tabbed,
	"xls": sheet, "xlsx": sheet, "xlsm": sheet, "numbers": sheet,
	"json": jsonData, "jsonl": jsonData, "meeting.json": jsonData,
	"yaml": yamlData, "yml": yamlData,
	"xml": xmlData, "toml": tomlData,
	"png": image("png", "PNG", "image/png"), "jpg": image("jpg", "JPG", "image/jpeg"),
	"jpeg": image("jpg", "JPG", "image/jpeg"), "gif": image("gif", "GIF", "image/gif"),
	"webp": image("webp", "WEBP", "image/webp"), "heic": image("heic", "HEIC", "image/heic"),
	"svg": vector,
	"mp3": audio("MP3", "audio/mpeg"), "wav": audio("WAV", "audio/wav"), "m4a": audio("M4A", "audio/mp4"),
	"mp4": video("MP4", "video/mp4"), "mov": video("MOV", "video/quicktime"),
	"sql": sqlSource, "py": python,
	"js": javascript, "mjs": javascript, "cjs": javascript, "jsx": javascript,
	"ts": typescript, "tsx": typescript, "d.ts": typescript,
	"sh": shell, "bash": shell, "zsh": shell, "fish": shell,
	"html": htmlSource, "htm": htmlSource, "css": cssSource, "go": goSource,
	"zip": archive, "tar": withMark(archive, "TAR"), "gz": withMark(archive, "GZ"),
	"tar.gz": withMark(archive, "TGZ"), "tgz": withMark(archive, "TGZ"),
	"tar.bz2": withMark(archive, "TBZ"), "tar.xz": withMark(archive, "TXZ"), "tar.zst": withMark(archive, "TZST"),
	"7z": withMark(archive, "7Z"), "rar": withMark(archive, "RAR"),
}

// byBasename maps exact lowercase names without a useful extension.
var byBasename = map[string]Type{
	"makefile":   withMark(plainText, "MAKE"),
	"dockerfile": withMark(plainText, "DOCK"),
	"license":    plainText,
	"readme":     plainText,
	"notice":     plainText,
	"changelog":  plainText,
}

func withMark(base Type, mark string) Type {
	base.Mark = mark
	return base
}

// Detect returns the type of an entry. A folder called "notes.pdf" is still
// a folder. An unrecognized extension keeps a visible mark of its own.
func Detect(name string, isDirectory bool) Type {
	if isDirectory {
		return folderType
	}
	extension := pathkeys.Extension(name)
	if found, known := byExtension[extension]; known {
		return found
	}
	if found, known := byBasename[strings.ToLower(name)]; known {
		return found
	}
	// A multi-part suffix that is not registered falls back on its last part.
	if index := strings.LastIndex(extension, "."); index >= 0 {
		if found, known := byExtension[extension[index+1:]]; known {
			return found
		}
		extension = extension[index+1:]
	}
	// The mark is cut by character: a byte count would split an accent.
	mark := strings.ToUpper(extension)
	if characters := []rune(mark); len(characters) > maximumMarkLength {
		mark = string(characters[:maximumMarkLength])
	}
	if mark == "" {
		mark = "FILE"
	}
	return Type{Identifier: "other", Label: fallbackLabel(extension), Mark: mark, Glyph: "page", Tone: "neutral",
		Preview: PreviewExternal, Category: CategoryOther}
}

func fallbackLabel(extension string) string {
	if extension == "" {
		return "File"
	}
	return strings.ToUpper(extension) + " file"
}

// IsMarkdown reports whether a name is a Markdown note.
func IsMarkdown(name string) bool {
	return Detect(name, false).Identifier == markdown.Identifier
}

// IsPDF reports whether a name is a PDF.
func IsPDF(name string) bool {
	return pathkeys.Extension(name) == "pdf"
}

// Categories lists the file categories a search can filter on, in display
// order.
func Categories() []Category {
	return []Category{CategoryNote, CategoryDocument, CategoryData, CategoryImage, CategoryMedia, CategoryCode, CategoryArchive, CategoryOther}
}

// LandingIndex picks the homepage among immediate eligible Markdown names
// in tree order. A negative index means there are no notes.
func LandingIndex(names []string) int {
	for _, wanted := range []string{"_index.md", "index.md"} {
		for index, name := range names {
			if name == wanted {
				return index
			}
		}
		for index, name := range names {
			if strings.EqualFold(name, wanted) {
				return index
			}
		}
	}
	if len(names) > 0 {
		return 0
	}
	return -1
}
