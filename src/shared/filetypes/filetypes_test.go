package filetypes

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDetectUsesLongestSuffix(t *testing.T) {
	cases := []struct {
		name       string
		identifier string
		mark       string
	}{
		// The longest recognized suffix wins over its last part.
		{"site.tar.gz", "archive", "TGZ"},
		{"site.gz", "archive", "GZ"},
		{"site.tar", "archive", "TAR"},
		{"site.tgz", "archive", "TGZ"},
		{"backup.tar.bz2", "archive", "TBZ"},
		{"backup.tar.xz", "archive", "TXZ"},
		{"backup.tar.zst", "archive", "TZST"},
		{"SITE.TAR.GZ", "archive", "TGZ"},
		{"standup.meeting.json", "json", "{ }"},
		{"types.d.ts", "typescript", "TS"},
		{"service.ts", "typescript", "TS"},
		// Dots that are not a recognized suffix belong to the name.
		{"Report.v2.pdf", "pdf", "PDF"},
		{"2026.12.18 notes.md", "markdown", "MD"},
		{"archive.zip", "archive", "ZIP"},
		{"notes.pdf.md", "markdown", "MD"},
		{"notes.md.pdf", "pdf", "PDF"},
		// Then the exact basename, whatever its case.
		{"Makefile", "text", "MAKE"},
		{"makefile", "text", "MAKE"},
		{"Dockerfile", "text", "DOCK"},
		{"LICENSE", "text", "TXT"},
		{"README", "text", "TXT"},
		{"NOTICE", "text", "TXT"},
		{"CHANGELOG", "text", "TXT"},
		// An extension wins over a basename that only looks alike.
		{"README.md", "markdown", "MD"},
		{"LICENSE.pdf", "pdf", "PDF"},
		{"Makefile.json", "json", "{ }"},
		// The extension, whatever its case.
		{"notes.md", "markdown", "MD"},
		{"NOTES.MD", "markdown", "MD"},
		{"notes.markdown", "markdown", "MD"},
		{"notes.mdown", "markdown", "MD"},
		{"Scope.PDF", "pdf", "PDF"},
		{"photo.JPEG", "jpg", "JPG"},
		{"photo.jpg", "jpg", "JPG"},
	}
	for _, testCase := range cases {
		detected := Detect(testCase.name, false)
		if detected.Identifier != testCase.identifier || detected.Mark != testCase.mark {
			t.Errorf("Detect(%q) = %s with mark %q, want %s with mark %q",
				testCase.name, detected.Identifier, detected.Mark, testCase.identifier, testCase.mark)
		}
	}
}

func TestFolderNamedLikeFileIsFolder(t *testing.T) {
	for _, name := range []string{"notes.pdf", "Report.md", "site.tar.gz", "Makefile", "photos.png", "Annual planning", "", ".git", "archive.zip"} {
		detected := Detect(name, true)
		if detected.Identifier != "folder" || detected.Category != CategoryFolder || detected.Glyph != "folder" {
			t.Errorf("Detect(%q, directory) = %+v, want the folder type", name, detected)
		}
		if detected.Label != "Folder" {
			t.Errorf("the folder %q is announced as %q", name, detected.Label)
		}
		// A folder has no preview of its own and is never served as media.
		if detected.Preview != "" || detected.MIME != "" {
			t.Errorf("the folder %q has preview %q and MIME %q", name, detected.Preview, detected.MIME)
		}
	}
	if IsMarkdown("notes.md") && Detect("notes.md", true).Identifier == "markdown" {
		t.Error("a folder called notes.md is detected as a note")
	}
	if Detect("notes.pdf", false).Identifier != "pdf" {
		t.Error("the same name as a file is not a PDF")
	}
}

func TestUnknownExtensionKeepsMark(t *testing.T) {
	cases := []struct {
		name  string
		mark  string
		label string
	}{
		{"model.blend", "BLEN", "BLEND file"},
		{"drawing.dwg", "DWG", "DWG file"},
		{"notes.md.bak", "BAK", "BAK file"},
		{"data.parquet", "PARQ", "PARQUET file"},
		{"firmware.X", "X", "X file"},
		{"photo.RAW", "RAW", "RAW file"},
		{"Dockerfile.dev", "DEV", "DEV file"},
		// Without an extension the generic mark is used.
		{"notes", "FILE", "File"},
		{"trailing.", "FILE", "File"},
		{".gitignore", "FILE", "File"},
		{"", "FILE", "File"},
		// Marks are cut by character, never in the middle of one.
		{"notes.\u65e5\u672c\u8a9e", "\u65e5\u672c\u8a9e", "\u65e5\u672c\u8a9e file"},
		{"notes.a\u00e9\u00e9\u00e9\u00e9", "A\u00c9\u00c9\u00c9", "A\u00c9\u00c9\u00c9\u00c9 file"},
	}
	for _, testCase := range cases {
		detected := Detect(testCase.name, false)
		if detected.Identifier != "other" || detected.Category != CategoryOther {
			t.Errorf("Detect(%q) = %s in %s, want the generic type", testCase.name, detected.Identifier, detected.Category)
		}
		if detected.Mark != testCase.mark {
			t.Errorf("Detect(%q) has the mark %q, want %q", testCase.name, detected.Mark, testCase.mark)
		}
		if !utf8.ValidString(detected.Mark) {
			t.Errorf("Detect(%q) has a mark that is not valid text: %q", testCase.name, detected.Mark)
		}
		if utf8.RuneCountInString(detected.Mark) > maximumMarkLength {
			t.Errorf("Detect(%q) has a mark longer than %d characters: %q", testCase.name, maximumMarkLength, detected.Mark)
		}
		if detected.Label != testCase.label {
			t.Errorf("Detect(%q) is announced as %q, want %q", testCase.name, detected.Label, testCase.label)
		}
		// An unknown file is never rendered or served: it opens externally.
		if detected.Preview != PreviewExternal || detected.MIME != "" {
			t.Errorf("Detect(%q) has preview %q and MIME %q", testCase.name, detected.Preview, detected.MIME)
		}
		if detected.Glyph == "" || detected.Tone == "" {
			t.Errorf("Detect(%q) has no glyph or tone: %+v", testCase.name, detected)
		}
	}
}

func TestPreviewKindsFollowRegistry(t *testing.T) {
	cases := []struct {
		names    []string
		preview  Preview
		category Category
	}{
		{[]string{"a.md", "a.markdown"}, PreviewMarkdown, CategoryNote},
		{[]string{"a.txt", "a.text", "a.log"}, PreviewText, CategoryNote},
		{[]string{"a.rtf"}, PreviewExternal, CategoryDocument},
		{[]string{"a.pdf"}, PreviewPDF, CategoryDocument},
		{[]string{"a.doc", "a.docx", "a.ppt", "a.pptx", "a.key"}, PreviewExternal, CategoryDocument},
		{[]string{"a.csv", "a.tsv"}, PreviewTable, CategoryData},
		// Spreadsheets open externally: formulas are never evaluated here.
		{[]string{"a.xls", "a.xlsx", "a.xlsm", "a.numbers"}, PreviewExternal, CategoryData},
		{[]string{"a.json", "a.jsonl", "a.meeting.json", "a.yaml", "a.yml", "a.xml", "a.toml"}, PreviewText, CategoryData},
		{[]string{"a.png", "a.jpg", "a.jpeg", "a.gif", "a.webp", "a.svg", "a.heic"}, PreviewImage, CategoryImage},
		{[]string{"a.mp3", "a.wav", "a.m4a"}, PreviewAudio, CategoryMedia},
		{[]string{"a.mp4", "a.mov"}, PreviewVideo, CategoryMedia},
		// Source is shown as text only, never run or embedded.
		{[]string{"a.sql", "a.py", "a.js", "a.mjs", "a.cjs", "a.jsx", "a.ts", "a.tsx", "a.d.ts", "a.sh", "a.bash", "a.zsh",
			"a.fish", "a.html", "a.htm", "a.css", "a.go"}, PreviewText, CategoryCode},
		// Archives are never extracted.
		{[]string{"a.zip", "a.tar", "a.gz", "a.tar.gz", "a.tgz", "a.tar.bz2", "a.tar.xz", "a.tar.zst", "a.7z", "a.rar"}, PreviewExternal, CategoryArchive},
	}
	listed := map[Category]bool{}
	for _, category := range Categories() {
		if listed[category] {
			t.Errorf("the category %s is listed twice", category)
		}
		listed[category] = true
	}
	if listed[CategoryFolder] {
		t.Error("folders are offered as a file type filter")
	}
	for _, testCase := range cases {
		for _, name := range testCase.names {
			for _, spelling := range []string{name, strings.ToUpper(name)} {
				detected := Detect(spelling, false)
				if detected.Preview != testCase.preview || detected.Category != testCase.category {
					t.Errorf("Detect(%q) previews as %q in %s, want %q in %s",
						spelling, detected.Preview, detected.Category, testCase.preview, testCase.category)
				}
			}
			if !listed[testCase.category] {
				t.Errorf("the category %s of %q cannot be filtered on", testCase.category, name)
			}
		}
	}
	if !listed[CategoryOther] {
		t.Error("unrecognized files cannot be filtered on")
	}
}

func TestRegistryEntriesAreComplete(t *testing.T) {
	registered := map[string]Type{}
	for extension, entry := range byExtension {
		registered["a."+extension] = entry
	}
	for name, entry := range byBasename {
		registered[name] = entry
	}
	for name, entry := range registered {
		if detected := Detect(name, false); detected != entry {
			t.Errorf("Detect(%q) = %+v, want the registered %+v", name, detected, entry)
		}
		if entry.Identifier == "" || entry.Identifier == "other" || entry.Identifier == "folder" {
			t.Errorf("%q has the identifier %q", name, entry.Identifier)
		}
		if entry.Label == "" || entry.Glyph == "" || entry.Tone == "" || entry.Preview == "" || entry.Category == "" {
			t.Errorf("%q has an incomplete entry: %+v", name, entry)
		}
		if length := utf8.RuneCountInString(entry.Mark); length < 1 || length > maximumMarkLength {
			t.Errorf("%q has the mark %q, want one to %d characters", name, entry.Mark, maximumMarkLength)
		}
		// Only what the reader plays or draws is served under its own type;
		// source and data are served as text, so nothing active can load.
		switch entry.Preview {
		case PreviewImage:
			if !strings.HasPrefix(entry.MIME, "image/") {
				t.Errorf("%q is an image served as %q", name, entry.MIME)
			}
		case PreviewAudio:
			if !strings.HasPrefix(entry.MIME, "audio/") {
				t.Errorf("%q is audio served as %q", name, entry.MIME)
			}
		case PreviewVideo:
			if !strings.HasPrefix(entry.MIME, "video/") {
				t.Errorf("%q is video served as %q", name, entry.MIME)
			}
		case PreviewPDF:
			if entry.MIME != "application/pdf" {
				t.Errorf("%q is a PDF served as %q", name, entry.MIME)
			}
		}
		for _, active := range []string{"text/html", "application/xhtml+xml", "javascript", "ecmascript"} {
			if strings.Contains(entry.MIME, active) {
				t.Errorf("%q would be served as %q, which a web view runs", name, entry.MIME)
			}
		}
	}
	for _, name := range []string{"page.html", "page.htm", "script.js", "module.mjs"} {
		if mime := Detect(name, false).MIME; mime != "text/plain" {
			t.Errorf("%q is served as %q, want text/plain", name, mime)
		}
	}
}

func TestMarkdownAndPDFHelpers(t *testing.T) {
	markdownNames := map[string]bool{
		"notes.md": true, "NOTES.MD": true, "notes.markdown": true, "notes.mdown": true, "_index.md": true, "a.b.md": true,
		"notes.txt": false, "notes.md.bak": false, "md": false, ".md": false, "notes.pdf": false, "": false, "README": false,
	}
	for name, expected := range markdownNames {
		if actual := IsMarkdown(name); actual != expected {
			t.Errorf("IsMarkdown(%q) = %v, want %v", name, actual, expected)
		}
	}
	pdfNames := map[string]bool{
		"Scope.pdf": true, "SCOPE.PDF": true, "Report.v2.pdf": true,
		"Scope.md": false, "Scope.pdf.md": false, "pdf": false, ".pdf": false, "": false, "Scope.pdf.crdownload": false,
	}
	for name, expected := range pdfNames {
		if actual := IsPDF(name); actual != expected {
			t.Errorf("IsPDF(%q) = %v, want %v", name, actual, expected)
		}
	}
}
