package pdfconversion

import (
	"errors"
	"strconv"
	"strings"

	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
)

// ExtractionVersion changes when extraction would produce different text.
const ExtractionVersion = "1"

// Limits of what is converted.
const (
	maximumPDFBytes = 300 * 1024 * 1024
	maximumPages    = 2000
	// minimumPageCharacters is the text below which a page is treated as
	// scanned and sent to local OCR.
	minimumPageCharacters = 12
)

// Failure codes of a conversion. Each one is a retryable reason shown to
// the user; none leaves an empty placeholder note.
const (
	CodeEncrypted   = "ENCRYPTED"
	CodeDamaged     = "DAMAGED"
	CodeOversized   = "OVERSIZED"
	CodeUnreadable  = "UNREADABLE"
	CodeUnsupported = "UNSUPPORTED"
	CodeChanged     = "SOURCE_CHANGED"
	CodeWriteFailed = "WRITE_FAILED"
)

// ExtractionError is a conversion that could not produce text.
type ExtractionError struct {
	Code    string
	Message string
}

// Error returns the reason for people.
func (failure *ExtractionError) Error() string {
	return failure.Message
}

func extractionError(code string, message string) *ExtractionError {
	return &ExtractionError{Code: code, Message: message}
}

// codeOf returns the failure code of an error.
func codeOf(err error) string {
	var failure *ExtractionError
	if errors.As(err, &failure) {
		return failure.Code
	}
	return CodeUnreadable
}

// Page is the text of one page.
type Page struct {
	Number int
	Text   string
	// OCR tells the text was recognised from the page image.
	OCR bool
	// Failed tells the page could not be read at all.
	Failed bool
}

// Document is the extracted text of a PDF, page by page.
type Document struct {
	Pages []Page
	// Engine names what produced the text, such as "pdfkit+vision".
	Engine string
}

// Extractor reads the text of a PDF locally. Nothing is uploaded.
type Extractor interface {
	Extract(absolutePath string) (Document, error)
}

// Readable counts the pages that produced text.
func (document Document) Readable() int {
	count := 0
	for _, page := range document.Pages {
		if !page.Failed && strings.TrimSpace(page.Text) != "" {
			count++
		}
	}
	return count
}

// Partial reports whether some pages, but not all, failed.
func (document Document) Partial() bool {
	readable := document.Readable()
	return readable > 0 && readable < len(document.Pages)
}

// renderNote builds the Markdown companion of a PDF: a heading from the
// stem, a relative link to the original, provenance frontmatter and one
// heading per page. Page boundaries are preserved, OCR pages are marked
// and unreadable pages are named instead of being filled in.
func renderNote(pdfName string, sourceMD5 string, document Document) []byte {
	stem := pathkeys.Stem(pdfName)
	var builder strings.Builder
	builder.WriteString("---\n")
	builder.WriteString("dossier_source: " + strconv.Quote(pdfName) + "\n")
	builder.WriteString("dossier_source_md5: " + strconv.Quote(sourceMD5) + "\n")
	builder.WriteString("dossier_extraction: " + strconv.Quote(document.Engine+"-"+ExtractionVersion) + "\n")
	builder.WriteString("---\n")
	builder.WriteString("# " + escapeHeading(stem) + "\n\n")
	// A relative link only: no machine path ever reaches the note.
	builder.WriteString("Source: [" + escapeLabel(pdfName) + "](" + markdown.EscapeTarget(pdfName) + ")\n")
	var failed []string
	for _, page := range document.Pages {
		if page.Failed || strings.TrimSpace(page.Text) == "" {
			failed = append(failed, strconv.Itoa(page.Number))
		}
	}
	if len(failed) > 0 {
		builder.WriteString("\n> Partial extraction: page " + strings.Join(failed, ", ") + " could not be read.\n")
	}
	for _, page := range document.Pages {
		builder.WriteString("\n## Page " + strconv.Itoa(page.Number))
		if page.OCR {
			builder.WriteString(" (OCR)")
		}
		builder.WriteString("\n\n")
		text := strings.TrimSpace(page.Text)
		if page.Failed || text == "" {
			builder.WriteString("_This page could not be read._\n")
			continue
		}
		builder.WriteString(escapeBody(text) + "\n")
	}
	return []byte(builder.String())
}

// isUnderline reports whether a line is made of "=" only or of "-" only:
// under a line of text, Markdown reads it as the underline of a heading.
func isUnderline(line string) bool {
	line = strings.TrimRight(line, " \t\r")
	return line != "" && (strings.Trim(line, "=") == "" || strings.Trim(line, "-") == "")
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

func escapeLabel(text string) string {
	return labelEscaper.Replace(text)
}

func escapeHeading(text string) string {
	return strings.NewReplacer(`\`, `\\`, `#`, `\#`, `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`, "`", "\\`").Replace(text)
}

// escapeBody keeps extracted text from being read as Markdown structure:
// a line that starts like a heading or a code fence, a line that would
// underline the one before it into a heading, and raw HTML brackets.
func escapeBody(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for index, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "```") ||
			strings.HasPrefix(trimmed, "~~~") || isUnderline(trimmed) {
			line = strings.Replace(line, trimmed, `\`+trimmed, 1)
		}
		lines[index] = strings.NewReplacer("<", `\<`).Replace(strings.TrimRight(line, " \t"))
	}
	return strings.Join(lines, "\n")
}
