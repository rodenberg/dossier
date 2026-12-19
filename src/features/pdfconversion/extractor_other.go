//go:build !darwin || !cgo

package pdfconversion

type unsupportedExtractor struct{}

// NewExtractor returns an extractor that reports PDF conversion is not
// available on this platform.
func NewExtractor() Extractor {
	return unsupportedExtractor{}
}

// Extract always fails: local PDF text and OCR need macOS.
func (unsupportedExtractor) Extract(string) (Document, error) {
	return Document{}, extractionError(CodeUnsupported, "PDF conversion needs macOS.")
}
