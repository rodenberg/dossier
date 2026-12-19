package pdfconversion

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// imageConverter is the system tool that turns a picture into a PDF whose
// only page is that picture, like a scan.
const imageConverter = "/usr/bin/sips"

// scanScale enlarges the bitmap font so text recognition can read it.
const scanScale = 6

func TestNativeExtractorReadsTextAndScannedPages(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local PDF text and text recognition need macOS")
	}
	extractor := NewExtractor()
	folder := t.TempDir()
	write := func(t *testing.T, name string, content []byte) string {
		t.Helper()
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	textPage := func(lines ...string) string {
		var content strings.Builder
		content.WriteString("BT /F1 18 Tf 72 720 Td ")
		for index, line := range lines {
			if index > 0 {
				content.WriteString("0 -28 Td ")
			}
			content.WriteString("(" + line + ") Tj ")
		}
		content.WriteString("ET")
		return content.String()
	}
	expectFailure := func(t *testing.T, path string, code string) {
		t.Helper()
		document, err := extractor.Extract(path)
		var failure *ExtractionError
		if !errors.As(err, &failure) || failure.Code != code || failure.Message == "" {
			t.Fatalf("expected the failure %s with a reason, found %+v, %v", code, document, err)
		}
		if len(document.Pages) != 0 {
			t.Fatalf("a failed extraction must not return pages: %+v", document)
		}
		if strings.Contains(failure.Message, folder) {
			t.Fatalf("the reason holds a machine path: %q", failure.Message)
		}
	}

	probe := write(t, "probe.pdf", buildPDF([]string{textPage("Hello from Dossier")}, nil))
	if _, err := extractor.Extract(probe); codeOf(err) == CodeUnsupported && err != nil {
		t.Skip("this build has no native extractor (cgo is off)")
	}

	t.Run("a page with a text layer", func(t *testing.T) {
		source := buildPDF([]string{textPage("Hello from Dossier", "A second line of text")}, nil)
		path := write(t, "text.pdf", source)
		document, err := extractor.Extract(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(document.Pages) != 1 || document.Engine != "pdfkit" {
			t.Fatalf("expected one page read by PDFKit: %+v", document)
		}
		page := document.Pages[0]
		if page.Number != 1 || page.OCR || page.Failed {
			t.Fatalf("a page with a text layer is neither recognised nor failed: %+v", page)
		}
		if !strings.Contains(page.Text, "Hello from Dossier") || !strings.Contains(page.Text, "A second line of text") {
			t.Fatalf("the text of the page is %q", page.Text)
		}
		if strings.Index(page.Text, "Hello") > strings.Index(page.Text, "second line") {
			t.Fatalf("the lines of the page are out of order: %q", page.Text)
		}
		if document.Readable() != 1 || document.Partial() {
			t.Fatalf("the page is readable: %+v", document)
		}
		// Reading never writes: the PDF keeps its bytes and gets no neighbour.
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, source) {
			t.Fatalf("the PDF changed while it was read: %v", err)
		}
	})

	t.Run("page boundaries are preserved", func(t *testing.T) {
		path := write(t, "pages.pdf", buildPDF([]string{
			textPage("The first page of the document"), "", textPage("The third page of the document"),
		}, nil))
		document, err := extractor.Extract(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(document.Pages) != 3 {
			t.Fatalf("expected three pages, found %+v", document.Pages)
		}
		for index, page := range document.Pages {
			if page.Number != index+1 {
				t.Fatalf("page %d is numbered %d", index+1, page.Number)
			}
		}
		if !strings.Contains(document.Pages[0].Text, "first page") || strings.Contains(document.Pages[0].Text, "third page") ||
			!strings.Contains(document.Pages[2].Text, "third page") {
			t.Fatalf("the text is not on its own page: %+v", document.Pages)
		}
		// The blank page has nothing to read, with or without recognition.
		if blank := document.Pages[1]; !blank.Failed || strings.TrimSpace(blank.Text) != "" {
			t.Fatalf("a blank page should be reported as unreadable, not filled in: %+v", blank)
		}
		if !document.Partial() || document.Readable() != 2 {
			t.Fatalf("two of three pages are readable: %+v", document)
		}
		note := string(renderNote("pages.pdf", "0123456789abcdef0123456789abcdef", document))
		if !strings.Contains(note, "page 2 could not be read") || !strings.Contains(note, "## Page 3\n\nThe third page of the document\n") {
			t.Fatalf("the note should name the unreadable page and keep the others:\n%s", note)
		}
	})

	t.Run("a scanned page is recognised and marked", func(t *testing.T) {
		if _, err := os.Stat(imageConverter); err != nil {
			t.Skipf("%s is missing, so no scanned PDF can be made here: %v", imageConverter, err)
		}
		picture := write(t, "scan.png", scannedPicture(t, "QUARTERLY BUDGET", "DOSSIER SCAN 2026"))
		path := filepath.Join(folder, "scan.pdf")
		if output, err := exec.Command(imageConverter, "-s", "format", "pdf", picture, "--out", path).CombinedOutput(); err != nil {
			t.Skipf("%s could not make a PDF from a picture: %v: %s", imageConverter, err, output)
		}
		document, err := extractor.Extract(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(document.Pages) != 1 {
			t.Fatalf("expected one page, found %+v", document.Pages)
		}
		page := document.Pages[0]
		if page.Failed || !page.OCR {
			t.Fatalf("the scanned page should be read by text recognition and marked: %+v", page)
		}
		recognised := strings.Join(strings.Fields(strings.ToUpper(page.Text)), " ")
		for _, word := range []string{"QUARTERLY", "BUDGET", "DOSSIER", "SCAN", "2026"} {
			if !strings.Contains(recognised, word) {
				t.Fatalf("the recognised text should hold %q: %q", word, recognised)
			}
		}
		if strings.Index(recognised, "QUARTERLY") > strings.Index(recognised, "DOSSIER") {
			t.Fatalf("the recognised lines are out of reading order: %q", recognised)
		}
		if document.Engine != "pdfkit+vision" {
			t.Fatalf("the engine should name text recognition: %q", document.Engine)
		}
		note := string(renderNote("scan.pdf", "0123456789abcdef0123456789abcdef", document))
		if !strings.Contains(note, "## Page 1 (OCR)\n") || !strings.Contains(note, "dossier_extraction: \"pdfkit+vision-") {
			t.Fatalf("the note should mark the recognised page:\n%s", note)
		}
	})

	t.Run("a page with very little text is still read", func(t *testing.T) {
		// Below the threshold the page is also sent to text recognition;
		// either way its word must come back.
		path := write(t, "short.pdf", buildPDF([]string{textPage("Appendix")}, nil))
		document, err := extractor.Extract(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(document.Pages) != 1 || document.Pages[0].Failed || !strings.Contains(strings.ToLower(document.Pages[0].Text), "appendix") {
			t.Fatalf("the short page should be read: %+v", document.Pages)
		}
	})

	t.Run("a PDF with too many pages gets a reason", func(t *testing.T) {
		expectFailure(t, write(t, "endless.pdf", buildPDF(make([]string, maximumPages+1), nil)), CodeOversized)
	})

	t.Run("a damaged file gets a reason", func(t *testing.T) {
		noise := make([]byte, 4096)
		state := uint32(2026)
		for index := range noise {
			state = state*1664525 + 1013904223
			noise[index] = byte(state >> 24)
		}
		whole := buildPDF([]string{textPage("Hello from Dossier")}, nil)
		cases := map[string][]byte{
			"noise.pdf":     noise,
			"empty.pdf":     {},
			"text.pdf":      []byte("This is a text file with the wrong extension.\n"),
			"header.pdf":    []byte("%PDF-1.4\n"),
			"truncated.pdf": whole[:len(whole)/3],
		}
		for name, content := range cases {
			expectFailure(t, write(t, "damaged-"+name, content), CodeDamaged)
		}
		expectFailure(t, filepath.Join(folder, "missing.pdf"), CodeDamaged)
	})

	t.Run("a PDF that needs a password gets a reason", func(t *testing.T) {
		path := write(t, "locked.pdf", buildPDF([]string{textPage("Hello from Dossier")},
			&pdfProtection{userPassword: "open sesame", ownerPassword: "owner"}))
		expectFailure(t, path, CodeEncrypted)
	})

	t.Run("a PDF that opens without a password is read", func(t *testing.T) {
		// Encrypted with an owner password only: every viewer opens it.
		path := write(t, "restricted.pdf", buildPDF([]string{textPage("Hello from Dossier")},
			&pdfProtection{userPassword: "", ownerPassword: "owner"}))
		document, err := extractor.Extract(path)
		if err != nil {
			t.Fatalf("a PDF without an opening password should be read: %v", err)
		}
		if len(document.Pages) != 1 || document.Pages[0].Failed || !strings.Contains(document.Pages[0].Text, "Hello from Dossier") {
			t.Fatalf("the text of the page should be read: %+v", document.Pages)
		}
	})
}

// pdfProtection encrypts a test PDF with the standard security handler
// (40-bit RC4, revision 2), the oldest and simplest one.
type pdfProtection struct {
	userPassword  string
	ownerPassword string
}

// passwordPadding is the padding string of the PDF standard security
// handler.
var passwordPadding = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// allPermissions is the permission word that allows everything.
const allPermissions int32 = -4

const (
	// encryptionKeyBytes is the length of a 40-bit key.
	encryptionKeyBytes = 5
	// firstPageObject is the number of the first page object: the catalog,
	// the page tree and the font come before.
	firstPageObject = 4
)

func paddedPassword(password string) []byte {
	return append([]byte(password), passwordPadding...)[:len(passwordPadding)]
}

func cipher(key []byte, content []byte) []byte {
	stream, err := rc4.NewCipher(key)
	if err != nil {
		panic(err)
	}
	output := make([]byte, len(content))
	stream.XORKeyStream(output, content)
	return output
}

// buildPDF writes a PDF 1.4 by hand: one page per content stream, in
// Helvetica, with a correct cross-reference table. An empty content stream
// gives a blank page.
func buildPDF(contents []string, protection *pdfProtection) []byte {
	identifier := md5.Sum([]byte(strings.Join(contents, "\x00")))
	var key, ownerEntry, userEntry []byte
	if protection != nil {
		ownerKey := md5.Sum(paddedPassword(protection.ownerPassword))
		ownerEntry = cipher(ownerKey[:encryptionKeyBytes], paddedPassword(protection.userPassword))
		allowed := allPermissions
		permissions := uint32(allowed)
		seed := append(paddedPassword(protection.userPassword), ownerEntry...)
		seed = append(seed, byte(permissions), byte(permissions>>8), byte(permissions>>16), byte(permissions>>24))
		seed = append(seed, identifier[:]...)
		digest := md5.Sum(seed)
		key = digest[:encryptionKeyBytes]
		userEntry = cipher(key, passwordPadding)
	}
	// objectKey is the key of one object: the file key, the object number
	// and the generation number, hashed.
	objectKey := func(number int) []byte {
		seed := append(append([]byte{}, key...), byte(number), byte(number>>8), byte(number>>16), 0, 0)
		digest := md5.Sum(seed)
		return digest[:encryptionKeyBytes+5]
	}

	var kids strings.Builder
	for index := range contents {
		fmt.Fprintf(&kids, "%d 0 R ", firstPageObject+2*index)
	}
	objects := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte(fmt.Sprintf("<< /Type /Pages /Kids [ %s] /Count %d >>", kids.String(), len(contents))),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"),
	}
	for index, content := range contents {
		pageNumber := firstPageObject + 2*index
		objects = append(objects, []byte(fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", pageNumber+1)))
		stream := []byte(content)
		if protection != nil {
			stream = cipher(objectKey(pageNumber+1), stream)
		}
		var object bytes.Buffer
		fmt.Fprintf(&object, "<< /Length %d >>\nstream\n", len(stream))
		object.Write(stream)
		object.WriteString("\nendstream")
		objects = append(objects, object.Bytes())
	}
	trailer := ""
	if protection != nil {
		objects = append(objects, []byte(fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /O <%s> /U <%s> /P %d >>",
			hex.EncodeToString(ownerEntry), hex.EncodeToString(userEntry), allPermissions)))
		trailer = fmt.Sprintf(" /Encrypt %d 0 R", len(objects))
	}

	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objects))
	for index, object := range objects {
		offsets[index] = document.Len()
		fmt.Fprintf(&document, "%d 0 obj\n", index+1)
		document.Write(object)
		document.WriteString("\nendobj\n")
	}
	crossReference := document.Len()
	fmt.Fprintf(&document, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&document, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&document, "trailer\n<< /Size %d /Root 1 0 R%s /ID [<%s> <%s>] >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, trailer, hex.EncodeToString(identifier[:]), hex.EncodeToString(identifier[:]), crossReference)
	return document.Bytes()
}

// scannedPicture draws lines of large black text on a white picture, the
// way a scanner would deliver a page: pixels and no text layer.
func scannedPicture(t *testing.T, lines ...string) []byte {
	t.Helper()
	const (
		margin     = 12
		lineHeight = 22
	)
	face := basicfont.Face7x13
	width := 2 * margin
	for _, line := range lines {
		if lineWidth := font.MeasureString(face, line).Ceil() + 2*margin; lineWidth > width {
			width = lineWidth
		}
	}
	small := image.NewRGBA(image.Rect(0, 0, width, 2*margin+lineHeight*len(lines)))
	draw.Draw(small, small.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	drawer := font.Drawer{Dst: small, Src: image.NewUniform(color.Black), Face: face}
	for index, line := range lines {
		drawer.Dot = fixed.P(margin, margin+lineHeight*index+face.Metrics().Ascent.Ceil())
		drawer.DrawString(line)
	}
	large := image.NewRGBA(image.Rect(0, 0, small.Bounds().Dx()*scanScale, small.Bounds().Dy()*scanScale))
	draw.CatmullRom.Scale(large, large.Bounds(), small, small.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, large); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}
