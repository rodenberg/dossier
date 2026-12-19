// Package pdfconversion gives a PDF without a note a Markdown companion:
// the text of its pages, extracted on this Mac. A note that already exists
// is never replaced, a note a person wrote wins every race, and a PDF that
// cannot be read gets a reason instead of an empty placeholder.
package pdfconversion

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// Index refreshes the file index after a note was generated.
type Index interface {
	Changed(current *session.Session, relativePaths []string)
}

// States of a PDF and note pair.
const (
	// StateHuman is a note a person wrote beside the PDF.
	StateHuman = "human"
	// StateGenerated is a note the app generated, unchanged since.
	StateGenerated = "generated"
	// StateEdited is a generated note that was edited afterwards.
	StateEdited = "edited"
	// StateStale is a note whose PDF changed after it was generated.
	StateStale = "stale"
	// StateFailed is a PDF that could not be converted.
	StateFailed = "failed"
	// StateReview is a PDF with several case-equivalent notes beside it.
	StateReview = "review"
)

const (
	jobKind = "pdf"
	// maximumAttempts bounds the automatic retries of a transient failure.
	maximumAttempts = 3
	retryDelay      = 2 * time.Minute
)

// Pair describes a PDF and its note for the reader.
type Pair struct {
	PDFPath  string `json:"pdfPath"`
	NotePath string `json:"notePath"`
	// State is human, generated, edited, stale, failed, review or empty
	// when the PDF has no note yet.
	State string `json:"state"`
	// ErrorCode and Message explain a failed conversion.
	ErrorCode string `json:"errorCode"`
	Message   string `json:"message"`
}

// Result reports one conversion.
type Result struct {
	PDFPath  string `json:"pdfPath"`
	NotePath string `json:"notePath"`
	// Created tells a note was written.
	Created bool `json:"created"`
	// Partial tells some pages could not be read; the note names them.
	Partial bool   `json:"partial"`
	Message string `json:"message"`
}

// Service is bound to the frontend as PDFConversion.
type Service struct {
	holder         *session.Holder
	publisher      eventbus.Publisher
	requestPublish func(catalogMutation bool)
	extractor      Extractor
	index          Index

	extraction sync.Mutex
	mutex      sync.Mutex
	queue      []string
	// converting is the key of the PDF the worker is on; it is counted
	// once, not queued again behind itself.
	converting string
	working    bool
	worker     sync.WaitGroup
	stopped    bool
}

// NewService returns the conversion service.
func NewService(holder *session.Holder, publisher eventbus.Publisher, requestPublish func(bool), extractor Extractor) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, publisher: publisher, requestPublish: requestPublish, extractor: extractor}
}

// SetIndex wires the index refresh, which is created after this service.
//
//wails:ignore
func (service *Service) SetIndex(index Index) {
	service.index = index
}

// Start resets the queue for a dossier that was just opened.
//
//wails:ignore
func (service *Service) Start(*session.Session) {
	service.mutex.Lock()
	service.queue, service.stopped = nil, false
	service.mutex.Unlock()
}

// Stop drops the queue and waits for the conversion in progress.
//
//wails:ignore
func (service *Service) Stop(*session.Session) {
	service.mutex.Lock()
	service.queue, service.stopped = nil, true
	service.mutex.Unlock()
	service.worker.Wait()
}

// Pending returns the number of PDFs waiting for a note.
//
//wails:ignore
func (service *Service) Pending(*session.Session) int {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	pending := len(service.queue)
	if service.working {
		pending++
	}
	return pending
}

type indexedPDF struct {
	identifier int64
	path       string
	md5        string
}

// Reconcile checks every indexed PDF after a scan or a change: an existing
// note is recorded and left untouched, a PDF without one is queued for
// conversion, and a changed PDF marks its pair stale. Inbox PDFs are not in
// the index, so they wait until they are filed.
//
//wails:ignore
func (service *Service) Reconcile(current *session.Session) {
	rows, err := current.Catalog.Query(`SELECT id, path, md5 FROM files WHERE extension = 'pdf'`)
	if err != nil {
		return
	}
	var documents []indexedPDF
	for rows.Next() {
		var document indexedPDF
		if err := rows.Scan(&document.identifier, &document.path, &document.md5); err == nil {
			documents = append(documents, document)
		}
	}
	rows.Close()
	for _, document := range documents {
		if service.holder.Peek() != current {
			return
		}
		if service.reconcileOne(current, document) {
			service.enqueue(current, document.path)
		}
	}
}

// reconcileOne records the state of one pair and reports whether the PDF
// needs a conversion.
func (service *Service) reconcileOne(current *session.Session, document indexedPDF) bool {
	if !current.Rules().Eligible(document.path, false) {
		return false
	}
	notes := siblingNotes(current, document.path)
	var state, sourceMD5, generatedMD5 string
	var known bool
	if err := current.Catalog.QueryRow(`SELECT state, source_md5, COALESCE(generated_md5, '') FROM pdf_pairs WHERE pdf_id = ?`,
		document.identifier).Scan(&state, &sourceMD5, &generatedMD5); err == nil {
		known = true
	}
	switch len(notes) {
	case 0:
		if !current.Writable() || !current.PDFMarkdown() {
			return false
		}
		if !current.Rules().Eligible(notePath(document.path), false) {
			// A reserved or ignored output is skipped.
			return false
		}
		if known && state == StateFailed && sourceMD5 == document.md5 {
			// The same bytes already failed: only an explicit retry tries again.
			return false
		}
		return true
	case 1:
		noteID, noteMD5 := fileRow(current, notes[0])
		next := StateHuman
		if known && generatedMD5 != "" {
			switch {
			case sourceMD5 != document.md5:
				next = StateStale
			case noteMD5 != "" && noteMD5 != generatedMD5:
				next = StateEdited
			default:
				next = StateGenerated
			}
		}
		source := document.md5
		if known && generatedMD5 != "" {
			// The digest the note was generated from is kept to detect staleness.
			source = sourceMD5
		}
		service.recordPair(current, document.identifier, noteID, source, generatedMD5, next, "")
	default:
		// Several case-equivalent candidates need a person.
		service.recordPair(current, document.identifier, 0, document.md5, generatedMD5, StateReview, "")
	}
	return false
}

// notePath is where the companion of a PDF goes: the full stem, internal
// dots included, with ".md".
func notePath(pdfPath string) string {
	return pathkeys.Join(pathkeys.Parent(pdfPath), pathkeys.Stem(pathkeys.Base(pdfPath))+".md")
}

// siblingNotes returns the notes beside a PDF whose name matches its stem
// after case and Unicode normalisation. Only siblings count: the homepage
// of the folder does not. Existence is read from disk, so a note the
// dossier hides still protects itself from being replaced.
func siblingNotes(current *session.Session, pdfPath string) []string {
	folder := pathkeys.Parent(pdfPath)
	absolute, err := current.Absolute(folder)
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return nil
	}
	wanted := pathkeys.NameKey(pathkeys.Stem(pathkeys.Base(pdfPath)) + ".md")
	var notes []string
	for _, entry := range entries {
		if pathkeys.NameKey(entry.Name()) == wanted {
			notes = append(notes, pathkeys.Join(folder, entry.Name()))
		}
	}
	return notes
}

func fileRow(current *session.Session, relativePath string) (int64, string) {
	var identifier int64
	var md5 string
	_ = current.Catalog.QueryRow(`SELECT id, md5 FROM files WHERE path_key = ?`, current.Key(relativePath)).Scan(&identifier, &md5)
	return identifier, md5
}

func (service *Service) recordPair(current *session.Session, pdfID int64, noteID int64, sourceMD5 string, generatedMD5 string, state string, errorCode string) {
	var note, generated, code any
	if noteID != 0 {
		note = noteID
	}
	if generatedMD5 != "" {
		generated = generatedMD5
	}
	if errorCode != "" {
		code = errorCode
	}
	// A note can belong to one pair only.
	if noteID != 0 {
		_, _ = current.Catalog.Exec(`UPDATE pdf_pairs SET markdown_id = NULL WHERE markdown_id = ? AND pdf_id <> ?`, noteID, pdfID)
	}
	_, _ = current.Catalog.Exec(`INSERT INTO pdf_pairs (pdf_id, markdown_id, source_md5, generated_md5, engine, state, last_error_code)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (pdf_id) DO UPDATE SET markdown_id = excluded.markdown_id,
		source_md5 = excluded.source_md5, generated_md5 = excluded.generated_md5, state = excluded.state,
		last_error_code = excluded.last_error_code`, pdfID, note, sourceMD5, generated, "pdfkit", state, code)
}

// enqueue adds a PDF to the single conversion worker. A PDF already in
// the queue is not added twice.
func (service *Service) enqueue(current *session.Session, pdfPath string) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.stopped {
		return
	}
	key := current.Key(pdfPath)
	if key == service.converting {
		return
	}
	for _, queued := range service.queue {
		if current.Key(queued) == key {
			return
		}
	}
	service.queue = append(service.queue, pdfPath)
	if service.working {
		return
	}
	service.working = true
	service.worker.Add(1)
	go service.drain(current)
}

// drain is the one PDF worker.
func (service *Service) drain(current *session.Session) {
	defer service.worker.Done()
	for {
		service.mutex.Lock()
		if len(service.queue) == 0 || service.stopped || service.holder.Peek() != current {
			service.working, service.converting = false, ""
			service.mutex.Unlock()
			service.publisher.Publish(domain.EventScanProgress, domain.ScanProgressEvent{State: "pdf"})
			return
		}
		next := service.queue[0]
		service.queue = service.queue[1:]
		service.converting = current.Key(next)
		service.mutex.Unlock()
		if _, err := service.convert(current, next); err != nil {
			journal.New(current.Local, current.Files.PreimagesDirectory()).Note("pdf", "Could not convert "+pathkeys.Base(next)+": "+failures.MessageOf(err))
		}
	}
}

// Manual previews and retries share the same extraction slot as queued PDFs.
func (service *Service) extract(absolute string) (Document, error) {
	service.extraction.Lock()
	defer service.extraction.Unlock()
	return service.extractor.Extract(absolute)
}

func (service *Service) verifySource(current *session.Session, path, digest, note string) error {
	if service.holder.Peek() != current || !current.Rules().Eligible(path, false) || !current.Rules().Eligible(note, false) {
		return failures.New(failures.KindTargetProtected, "The dossier or its visibility rules changed.")
	}
	absolute, information, err := current.Locate(path)
	if err != nil {
		return err
	}
	if !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		return failures.New(failures.KindUnavailable, "Download the PDF first.")
	}
	if recheck, err := atomicfile.MD5File(absolute); err != nil || recheck != digest {
		return failures.New(failures.KindSourceChanged, "The PDF changed during extraction. Try again.")
	}
	return nil
}

// convert generates the note of one PDF. The source digest is recorded
// before extraction and verified again before publication; the note is
// staged in a hidden file and published only if its place is still free.
func (service *Service) convert(current *session.Session, pdfPath string) (Result, error) {
	result := Result{PDFPath: pdfPath, NotePath: notePath(pdfPath)}
	if !current.Rules().Eligible(pdfPath, false) || !current.Rules().Eligible(result.NotePath, false) {
		return result, failures.New(failures.KindTargetProtected, "This PDF or its note is hidden by the dossier rules.")
	}
	absolute, information, err := current.Locate(pdfPath)
	if err != nil {
		return result, err
	}
	pdfID, _ := fileRow(current, pdfPath)
	if pdfID == 0 {
		return result, failures.New(failures.KindNotFound, "This PDF is not in the index yet.")
	}
	fail := func(code string, message string, digest string) (Result, error) {
		service.recordPair(current, pdfID, 0, digest, "", StateFailed, code)
		service.recordJob(current, pdfPath, digest, "failed", code)
		return result, failures.New(failures.KindUnavailable, message)
	}
	if atomicfile.Dataless(information) {
		return result, failures.New(failures.KindUnavailable, "This PDF is online-only. Download it first.")
	}
	if existing := siblingNotes(current, pdfPath); len(existing) > 0 {
		// A note is there, even an empty or hidden one: it is never replaced.
		result.Message = "A note already exists beside this PDF."
		return result, nil
	}
	digest, err := atomicfile.MD5File(absolute)
	if err != nil {
		return fail(CodeUnreadable, "This PDF could not be read.", "")
	}
	if information.Size() > maximumPDFBytes {
		return fail(CodeOversized, "This PDF is too large to convert.", digest)
	}
	service.recordJob(current, pdfPath, digest, "running", "")
	document, err := service.extract(absolute)
	if err != nil {
		return fail(codeOf(err), err.Error(), digest)
	}
	if document.Readable() == 0 {
		// Wholly unreadable: a reason, not an empty note.
		return fail(CodeUnreadable, "No text could be read from this PDF.", digest)
	}
	content := renderNote(pathkeys.Base(pdfPath), digest, document)
	// The PDF must still be the one that was extracted.
	if err := service.verifySource(current, pdfPath, digest, result.NotePath); err != nil {
		service.recordJob(current, pdfPath, digest, "failed", CodeChanged)
		return result, err
	}
	if len(siblingNotes(current, pdfPath)) > 0 {
		result.Message = "A note was created beside this PDF in the meantime."
		service.recordJob(current, pdfPath, digest, "done", "")
		return result, nil
	}
	noteAbsolute, err := current.Absolute(result.NotePath)
	if err != nil {
		return result, err
	}
	if err := atomicfile.WriteNew(noteAbsolute, content); err != nil {
		if errors.Is(err, atomicfile.ErrExists) {
			// A note created in the meantime wins the race.
			result.Message = "A note was created beside this PDF in the meantime."
			service.recordJob(current, pdfPath, digest, "done", "")
			return result, nil
		}
		return fail(CodeWriteFailed, "The note could not be written.", digest)
	}
	generated := atomicfile.MD5(content)
	// The new note is indexed at once; both hashes are persisted, so its
	// own change event cannot start another conversion of the same pair.
	if service.index != nil {
		service.index.Changed(current, []string{result.NotePath})
	}
	noteID, _ := fileRow(current, result.NotePath)
	service.recordPair(current, pdfID, noteID, digest, generated, StateGenerated, "")
	service.recordJob(current, pdfPath, digest, "done", "")
	result.Created, result.Partial = true, document.Partial()
	result.Message = "Created " + pathkeys.Base(result.NotePath)
	if result.Partial {
		result.Message += " (some pages could not be read)"
	}
	journal.New(current.Local, current.Files.PreimagesDirectory()).Note("pdf", result.Message)
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(pdfPath)}})
	service.requestPublish(false)
	return result, nil
}

// recordJob keeps one row per PDF and input digest in the local jobs
// table.
func (service *Service) recordJob(current *session.Session, pdfPath string, digest string, state string, code string) {
	key := current.Key(pdfPath)
	input := digest + ":" + ExtractionVersion
	_, _ = current.Local.Exec(`DELETE FROM jobs WHERE kind = ? AND path_key = ?`, jobKind, key)
	var next any
	if state == "failed" {
		next = database.FormatTime(time.Now().Add(retryDelay))
	}
	_, _ = current.Local.Exec(`INSERT INTO jobs (id, kind, path_key, input_hash, state, attempts, next_attempt_at, error_code)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?)`, domain.NewIdentifier(), jobKind, key, input, state, next, code)
}

// Convert converts one PDF now: the manual command and the retry of a
// failed conversion.
func (service *Service) Convert(mutation domain.Mutation, pdfPath string) (Result, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Result{}, err
	}
	target := pathkeys.Normalize(pdfPath)
	if pathkeys.Escapes(pdfPath) || !filetypes.IsPDF(pathkeys.Base(target)) {
		return Result{}, failures.New(failures.KindInvalidInput, "This is not a PDF.")
	}
	return service.convert(current, target)
}

// PairOf describes the pair of a PDF or of a note, for the reader.
func (service *Service) PairOf(relativePath string) (Pair, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Pair{}, err
	}
	target := pathkeys.Normalize(relativePath)
	identifier, _ := fileRow(current, target)
	pair := Pair{}
	var pdfPath string
	var note sql.NullString
	var code sql.NullString
	err = current.Catalog.QueryRow(`SELECT pdf.path, note.path, pair.state, pair.last_error_code FROM pdf_pairs pair
		JOIN files pdf ON pdf.id = pair.pdf_id LEFT JOIN files note ON note.id = pair.markdown_id
		WHERE pair.pdf_id = ?1 OR pair.markdown_id = ?1`, identifier).Scan(&pdfPath, &note, &pair.State, &code)
	if err != nil {
		if filetypes.IsPDF(pathkeys.Base(target)) {
			pair.PDFPath = target
		}
		return pair, nil
	}
	pair.PDFPath, pair.NotePath, pair.ErrorCode = pdfPath, note.String, code.String
	if pair.NotePath != "" && !current.Rules().Eligible(pair.NotePath, false) {
		pair.NotePath = ""
	}
	pair.Message = failureMessage(pair.ErrorCode)
	return pair, nil
}

func failureMessage(code string) string {
	switch code {
	case CodeEncrypted:
		return "This PDF is protected by a password, so no note was created."
	case CodeDamaged:
		return "This PDF is damaged, so no note was created."
	case CodeOversized:
		return "This PDF is too large to convert."
	case CodeUnreadable:
		return "No text could be read from this PDF."
	case CodeUnsupported:
		return "PDF conversion needs macOS."
	case CodeWriteFailed:
		return "The note could not be written."
	case "":
		return ""
	}
	return "This PDF could not be converted."
}

// Regeneration is the preview of generating the note of a PDF again.
type Regeneration struct {
	NotePath string `json:"notePath"`
	// Current is the note on disk; Generated is what the PDF gives now.
	Current   string `json:"current"`
	Generated string `json:"generated"`
	// Edited tells the note was changed since it was generated: it can
	// only be kept, with the new text saved as a separate copy.
	Edited bool `json:"edited"`
	// Changed tells the new text differs from the note.
	Changed bool `json:"changed"`
}

// Regeneration modes.
const (
	// ModeSeparate keeps the note and saves the new text beside it.
	ModeSeparate = "separate"
	// ModeReplace replaces a generated note nobody edited.
	ModeReplace = "replace"
)

// PreviewRegeneration extracts the PDF again and returns both texts for a
// diff. Nothing is written; the existing text is preserved by default.
func (service *Service) PreviewRegeneration(pdfPath string) (Regeneration, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Regeneration{}, err
	}
	preview, _, _, err := service.regenerate(current, pdfPath)
	return preview, err
}

func (service *Service) regenerate(current *session.Session, pdfPath string) (Regeneration, []byte, string, error) {
	preview := Regeneration{}
	if pathkeys.Escapes(pdfPath) || !filetypes.IsPDF(pathkeys.Base(pdfPath)) || !current.Rules().Eligible(pdfPath, false) {
		return preview, nil, "", failures.New(failures.KindTargetProtected, "This PDF is not shown in the dossier.")
	}
	absolute, information, err := current.Locate(pdfPath)
	if err != nil {
		return preview, nil, "", err
	}
	if !information.Mode().IsRegular() || atomicfile.Dataless(information) || information.Size() > maximumPDFBytes {
		return preview, nil, "", failures.New(failures.KindUnavailable, "This PDF is unavailable or too large to convert.")
	}
	notes := siblingNotes(current, pdfPath)
	if len(notes) != 1 {
		return preview, nil, "", failures.New(failures.KindConflict, "This PDF has no single note to regenerate.")
	}
	if !current.Rules().Eligible(notes[0], false) {
		return preview, nil, "", failures.New(failures.KindTargetProtected, "The companion note is hidden by the dossier rules.")
	}
	noteAbsolute, noteInformation, err := current.Locate(notes[0])
	if err != nil {
		return preview, nil, "", err
	}
	if !noteInformation.Mode().IsRegular() || atomicfile.Dataless(noteInformation) {
		return preview, nil, "", failures.New(failures.KindUnavailable, "The companion note is not available.")
	}
	preview.NotePath = notes[0]
	existing, err := os.ReadFile(noteAbsolute)
	if err != nil {
		return preview, nil, "", failures.Wrap(failures.KindUnavailable, "The note cannot be read.", err)
	}
	digest, err := atomicfile.MD5File(absolute)
	if err != nil {
		return preview, nil, "", failures.Wrap(failures.KindUnavailable, "The PDF cannot be read.", err)
	}
	document, err := service.extract(absolute)
	if err != nil {
		return preview, nil, "", failures.New(failures.KindUnavailable, err.Error())
	}
	if document.Readable() == 0 {
		return preview, nil, "", failures.New(failures.KindUnavailable, "No text could be read from this PDF.")
	}
	if err := service.verifySource(current, pdfPath, digest, preview.NotePath); err != nil {
		return preview, nil, "", err
	}
	if _, _, err := current.Locate(preview.NotePath); err != nil {
		return preview, nil, "", err
	}
	generated := renderNote(pathkeys.Base(pdfPath), digest, document)
	pdfID, _ := fileRow(current, pdfPath)
	var recorded string
	_ = current.Catalog.QueryRow(`SELECT COALESCE(generated_md5, '') FROM pdf_pairs WHERE pdf_id = ?`, pdfID).Scan(&recorded)
	preview.Current, preview.Generated = string(existing), string(generated)
	preview.Edited = recorded == "" || atomicfile.MD5(existing) != recorded
	preview.Changed = preview.Current != preview.Generated
	return preview, generated, digest, nil
}

// Regenerate writes the note of a changed PDF again. A note that was
// edited is always kept: the new text is saved as a separate copy beside
// it. A note is never deleted.
func (service *Service) Regenerate(mutation domain.Mutation, pdfPath string, mode string) (Result, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Result{}, err
	}
	target := pdfPath
	preview, generated, digest, err := service.regenerate(current, target)
	if err != nil {
		return Result{}, err
	}
	result := Result{PDFPath: target, NotePath: preview.NotePath}
	noteAbsolute, _ := current.Absolute(preview.NotePath)
	pdfID, _ := fileRow(current, target)
	if mode == ModeReplace && !preview.Edited {
		if err := atomicfile.Replace(noteAbsolute, generated, atomicfile.SHA256([]byte(preview.Current))); err != nil {
			return result, failures.Wrap(failures.KindSourceChanged, "The note changed on disk. Nothing was overwritten.", err)
		}
		if service.index != nil {
			service.index.Changed(current, []string{preview.NotePath})
		}
		noteID, _ := fileRow(current, preview.NotePath)
		service.recordPair(current, pdfID, noteID, digest, atomicfile.MD5(generated), StateGenerated, "")
		result.Created, result.Message = true, "Regenerated "+pathkeys.Base(preview.NotePath)
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Files: []string{preview.NotePath}})
		return result, nil
	}
	// Save separate copy: the first free numbered name beside the note.
	folderAbsolute := filepath.Dir(noteAbsolute)
	name := ""
	for number := 2; number < 1000; number++ {
		candidate := pathkeys.NumberedName(pathkeys.Base(preview.NotePath), number)
		if !nameExists(folderAbsolute, candidate) {
			name = candidate
			break
		}
	}
	if name == "" {
		return result, failures.New(failures.KindNameTaken, "No free name was found for the copy.")
	}
	copyPath := pathkeys.Join(pathkeys.Parent(preview.NotePath), name)
	if !current.Rules().Eligible(copyPath, false) {
		return result, failures.New(failures.KindTargetProtected, "The copy would be hidden by the dossier rules.")
	}
	if err := atomicfile.WriteNew(filepath.Join(folderAbsolute, name), generated); err != nil {
		return result, failures.Wrap(failures.KindUnavailable, "The copy could not be written.", err)
	}
	if service.index != nil {
		service.index.Changed(current, []string{copyPath})
	}
	// The pair now reflects the new digest of the PDF; the kept note stays
	// the note of the pair. What the note was generated as is kept too: a
	// note a person wrote or edited must never pass for an untouched
	// generated one, which a later Regenerate could replace.
	noteID, _ := fileRow(current, preview.NotePath)
	var recorded string
	_ = current.Catalog.QueryRow(`SELECT COALESCE(generated_md5, '') FROM pdf_pairs WHERE pdf_id = ?`, pdfID).Scan(&recorded)
	state := StateGenerated
	switch {
	case recorded == "":
		state = StateHuman
	case preview.Edited:
		state = StateEdited
	}
	service.recordPair(current, pdfID, noteID, digest, recorded, state, "")
	result.NotePath, result.Created = copyPath, true
	result.Message = "Saved the new text as " + name
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(copyPath)}})
	return result, nil
}

func nameExists(absoluteFolder string, name string) bool {
	entries, err := os.ReadDir(absoluteFolder)
	if err != nil {
		return true
	}
	wanted := pathkeys.NameKey(name)
	for _, entry := range entries {
		if pathkeys.NameKey(entry.Name()) == wanted {
			return true
		}
	}
	return false
}

// Failures lists the PDFs whose conversion failed, for Retry.
func (service *Service) Failures() ([]Pair, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`SELECT pdf.path, COALESCE(pair.last_error_code, '') FROM pdf_pairs pair
		JOIN files pdf ON pdf.id = pair.pdf_id WHERE pair.state = ?`, StateFailed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pairs := []Pair{}
	for rows.Next() {
		pair := Pair{State: StateFailed}
		if err := rows.Scan(&pair.PDFPath, &pair.ErrorCode); err != nil {
			return nil, err
		}
		if !current.Rules().Eligible(pair.PDFPath, false) {
			continue
		}
		pair.Message = failureMessage(pair.ErrorCode)
		pairs = append(pairs, pair)
	}
	return pairs, rows.Err()
}

// BacklogCount returns how many indexed PDFs have no note beside them:
// what turning the automation on would convert.
func (service *Service) BacklogCount() (int, error) {
	current, err := service.holder.Current()
	if err != nil {
		return 0, err
	}
	rows, err := current.Catalog.Query(`SELECT path FROM files WHERE extension = 'pdf'`)
	if err != nil {
		return 0, err
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err == nil {
			paths = append(paths, path)
		}
	}
	rows.Close()
	count := 0
	for _, path := range paths {
		if current.Rules().Eligible(path, false) && len(siblingNotes(current, path)) == 0 {
			count++
		}
	}
	return count, nil
}
