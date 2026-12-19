//go:build darwin && cgo

package pdfconversion

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework Quartz -framework Vision -framework CoreGraphics
#include <stdlib.h>

char *dossier_extract_pdf(const char *path, int minimumCharacters, int maximumPages);
*/
import "C"

import (
	"encoding/json"
	"unsafe"
)

// nativeExtractor reads PDFs with PDFKit and recognises scanned pages with
// Vision, both on this Mac.
type nativeExtractor struct{}

// NewExtractor returns the local extractor of this platform.
func NewExtractor() Extractor {
	return nativeExtractor{}
}

type nativePage struct {
	Text   string `json:"text"`
	OCR    bool   `json:"ocr"`
	Failed bool   `json:"failed"`
}

type nativeResult struct {
	Error string       `json:"error"`
	Pages []nativePage `json:"pages"`
}

// Extract runs the native extraction of one file.
func (nativeExtractor) Extract(absolutePath string) (Document, error) {
	path := C.CString(absolutePath)
	defer C.free(unsafe.Pointer(path))
	raw := C.dossier_extract_pdf(path, C.int(minimumPageCharacters), C.int(maximumPages))
	if raw == nil {
		return Document{}, extractionError(CodeUnreadable, "This PDF could not be read.")
	}
	defer C.free(unsafe.Pointer(raw))
	var result nativeResult
	if err := json.Unmarshal([]byte(C.GoString(raw)), &result); err != nil {
		return Document{}, extractionError(CodeUnreadable, "This PDF could not be read.")
	}
	switch result.Error {
	case "":
	case "encrypted":
		return Document{}, extractionError(CodeEncrypted, "This PDF is protected by a password.")
	case "oversized":
		return Document{}, extractionError(CodeOversized, "This PDF has too many pages to convert.")
	default:
		return Document{}, extractionError(CodeDamaged, "This PDF is damaged or is not a PDF.")
	}
	document := Document{Engine: "pdfkit"}
	for index, page := range result.Pages {
		if page.OCR {
			document.Engine = "pdfkit+vision"
		}
		document.Pages = append(document.Pages, Page{Number: index + 1, Text: page.Text, OCR: page.OCR, Failed: page.Failed})
	}
	return document, nil
}
