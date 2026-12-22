package indexing

import (
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

// States of an observed file.
const (
	// observedReady was read completely and did not change meanwhile.
	observedReady = "ready"
	// observedUnavailable is a cloud placeholder or an unreadable file.
	observedUnavailable = "unavailable"
	// observedUnstable changed while it was being read.
	observedUnstable = "unstable"
	// observedFailed could not be read for another reason.
	observedFailed = "failed"
)

// Limits of text extraction.
const (
	maximumExtractBytes = 4 * 1024 * 1024
	maximumPreviewBytes = 256 * 1024
)

// observation is what a worker learned about one file.
type observation struct {
	path    string
	size    int64
	mtime   int64
	diskID  string
	md5     string
	state   string
	code    string
	message string
	// changed tells the digest differs from the indexed one, or the file
	// is new; extracted holds its text then.
	changed   bool
	known     *fileRow
	extracted *extraction
}

// extraction is the derived text of a file.
type extraction struct {
	title    string
	headings string
	body     string
	links    []markdown.Link
	tags     []string
	indexed  bool
}

// observe stats a file, streams its MD5 and stats it again. A file that
// changed in between, a placeholder or an unreadable file is deferred: its
// previous row stays. With alwaysHash false an unchanged size and
// modification time are trusted.
func observe(current *session.Session, relativePath string, information fs.FileInfo, known *fileRow, alwaysHash bool) observation {
	observed := observation{path: relativePath, size: information.Size(), mtime: information.ModTime().UnixNano(),
		diskID: atomicfile.DiskID(information), known: known, state: observedReady}
	if atomicfile.Dataless(information) {
		observed.state, observed.code = observedUnavailable, "ONLINE_ONLY"
		return observed
	}
	if !alwaysHash && known != nil && !known.stale && known.size == observed.size && known.mtime == observed.mtime {
		observed.md5 = known.md5
		return observed
	}
	absolute, err := current.Absolute(relativePath)
	if err != nil {
		observed.state, observed.code = observedFailed, "OUTSIDE"
		return observed
	}
	digest, err := atomicfile.MD5File(absolute)
	if err != nil {
		observed.state, observed.code, observed.message = observedFailed, "READ_FAILED", "This file could not be read."
		if errors.Is(err, fs.ErrPermission) {
			observed.code, observed.message = "PERMISSION_DENIED", "Permission was denied for this file."
		}
		if errors.Is(err, fs.ErrNotExist) {
			observed.state, observed.code = observedUnstable, "VANISHED"
		}
		return observed
	}
	after, err := os.Lstat(absolute)
	if err != nil || after.Size() != observed.size || after.ModTime().UnixNano() != observed.mtime {
		// Still being written: not processed half-way.
		observed.state, observed.code = observedUnstable, "CHANGING"
		return observed
	}
	observed.md5 = digest
	observed.changed = known == nil || known.md5 != digest
	if observed.changed || known.stale {
		observed.extracted = extract(absolute, relativePath)
	}
	return observed
}

// extract reads the text the search index keeps for a file: title,
// headings, body and links of a note, a bounded preview of safe text. A
// parse failure never suppresses the file row.
func extract(absolute string, relativePath string) *extraction {
	name := pathkeys.Base(relativePath)
	fileType := filetypes.Detect(name, false)
	result := &extraction{}
	switch fileType.Preview {
	case filetypes.PreviewMarkdown:
		content, ok := readText(absolute, maximumExtractBytes)
		if !ok {
			return result
		}
		extracted := markdown.Extract(content)
		result.title = extracted.Title
		result.headings = strings.Join(extracted.Headings, "\n")
		result.body = extracted.Body
		result.links, result.tags, result.indexed = extracted.Links, extracted.Tags, true
		// "@atlas" in the frontmatter links the note like one in its text.
		for _, tag := range extracted.Tags {
			if strings.HasPrefix(tag, "@") {
				result.body += "\n" + tag
			}
		}
	case filetypes.PreviewText, filetypes.PreviewTable:
		content, ok := readText(absolute, maximumPreviewBytes)
		if !ok {
			return result
		}
		result.body, result.indexed = string(content), true
	}
	return result
}

func readText(absolute string, limit int64) ([]byte, bool) {
	file, err := os.Open(absolute)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, false
	}
	for cut := 0; cut < utf8.UTFMax && len(content) > 0 && !utf8.Valid(content); cut++ {
		content = content[:len(content)-1]
	}
	if !utf8.Valid(content) || strings.IndexByte(string(content), 0) >= 0 {
		return nil, false
	}
	return content, true
}

// applyBatch writes a batch of verified files in one catalog transaction:
// a new file is inserted, a changed digest updates the row and invalidates
// its derived text, changed stat fields are refreshed without reparsing.
func applyBatch(run *scanRun, batch []observation) (batchCounts, error) {
	counts, err := applyBatchRows(run, batch)
	return counts, err
}

// batchCounts are the outcomes of one batch.
type batchCounts struct {
	added, changed, metadataOnly, unchanged int
}

func applyBatchRows(run *scanRun, batch []observation) (batchCounts, error) {
	current := run.current
	counts := batchCounts{}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return counts, err
	}
	defer transaction.Rollback()
	type derived struct {
		identifier int64
		observed   observation
	}
	var texts []derived
	added, changed, metadataOnly, unchanged := 0, 0, 0, 0
	now := database.FormatTime(time.Now())
	for _, observed := range batch {
		name := pathkeys.Base(observed.path)
		fileType := filetypes.Detect(name, false)
		title := ""
		if observed.extracted != nil {
			title = observed.extracted.title
		}
		if observed.known != nil && observed.known.path != observed.path {
			// The same file under another spelling of its key, as after a
			// rename that only changed case: the row keeps the spelling
			// of the disk.
			if _, err := transaction.Exec(`UPDATE files SET path = ?, name = ? WHERE id = ?`, observed.path, name,
				observed.known.identifier); err != nil {
				return counts, err
			}
			run.changedFolders[pathkeys.Parent(observed.path)] = true
		}
		switch {
		case observed.known == nil:
			folderID, err := catalogrows.EnsureFolder(transaction, pathkeys.Parent(observed.path), current.CaseSensitive)
			if err != nil {
				return counts, err
			}
			result, err := transaction.Exec(`INSERT INTO files (folder_id, path, path_key, name, name_key, extension, mime, size,
				mtime_ns, disk_id, md5, title, seen_run, indexed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (path_key) DO UPDATE SET size = excluded.size, mtime_ns = excluded.mtime_ns, disk_id = excluded.disk_id,
				md5 = excluded.md5, title = excluded.title, seen_run = excluded.seen_run, indexed_at = excluded.indexed_at`,
				folderID, observed.path, current.Key(observed.path), name, pathkeys.NameKey(name), pathkeys.Extension(name),
				fileType.MIME, observed.size, observed.mtime, observed.diskID, observed.md5, title, run.identifier, now)
			if err != nil {
				return counts, err
			}
			identifier, _ := result.LastInsertId()
			if identifier == 0 {
				_ = transaction.QueryRow(`SELECT id FROM files WHERE path_key = ?`, current.Key(observed.path)).Scan(&identifier)
			}
			run.inserted = append(run.inserted, insertedFile{identifier: identifier, path: observed.path, diskID: observed.diskID, md5: observed.md5})
			run.changedFolders[pathkeys.Parent(observed.path)] = true
			texts = append(texts, derived{identifier, observed})
			added++
		case observed.changed:
			if _, err := transaction.Exec(`UPDATE files SET size = ?, mtime_ns = ?, disk_id = ?, md5 = ?, title = ?, seen_run = ?,
				indexed_at = ? WHERE id = ?`, observed.size, observed.mtime, observed.diskID, observed.md5, title,
				run.identifier, now, observed.known.identifier); err != nil {
				return counts, err
			}
			run.changedFiles = append(run.changedFiles, observed.path)
			texts = append(texts, derived{observed.known.identifier, observed})
			changed++
		case observed.known.size != observed.size || observed.known.mtime != observed.mtime || observed.known.diskID != observed.diskID:
			if _, err := transaction.Exec(`UPDATE files SET size = ?, mtime_ns = ?, disk_id = ?, seen_run = ? WHERE id = ?`,
				observed.size, observed.mtime, observed.diskID, run.identifier, observed.known.identifier); err != nil {
				return counts, err
			}
			metadataOnly++
		default:
			unchanged++
		}
	}
	// Unchanged files the content index lacks are read again.
	for _, observed := range batch {
		if observed.known != nil && !observed.changed && observed.extracted != nil {
			texts = append(texts, derived{observed.known.identifier, observed})
		}
	}
	for _, text := range texts {
		if err := writeTags(transaction, text.identifier, text.observed.extracted); err != nil {
			return counts, err
		}
		if err := writeLinks(transaction, current, text.identifier, text.observed); err != nil {
			return counts, err
		}
	}
	if err := transaction.Commit(); err != nil {
		return counts, err
	}
	for _, text := range texts {
		writeDocument(current, text.identifier, text.observed)
	}
	for _, observed := range batch {
		// A file that was unavailable before is current again, whether it
		// had a row then or gets its first one now.
		_, _ = current.Local.Exec(`DELETE FROM coverage WHERE path_key = ?`, current.Key(observed.path))
	}
	counts = batchCounts{added: added, changed: changed, metadataOnly: metadataOnly, unchanged: unchanged}
	return counts, nil
}

// writeDocument replaces the derived text of a file. The digest is stored
// with it, so search shows a snippet only for the bytes it was read from.
func writeDocument(current *session.Session, identifier int64, observed observation) {
	_ = database.RemoveDocument(current.Index, identifier)
	extracted := observed.extracted
	if extracted == nil {
		return
	}
	// A file with nothing to search is recorded too, so it is not read again.
	_, _ = current.Index.Exec(`INSERT INTO documents (file_id, path, source_md5, parser_version) VALUES (?, ?, ?, ?)`,
		identifier, observed.path, observed.md5, markdown.ParserVersion)
	if !extracted.indexed {
		return
	}
	_, _ = current.Index.Exec(`INSERT INTO search_documents (rowid, title, headings, body, source_md5, parser_version)
		VALUES (?, ?, ?, ?, ?, ?)`, identifier, extracted.title, extracted.headings, extracted.body, observed.md5, markdown.ParserVersion)
}

// writeTags records the frontmatter tags of a note that the tag list
// knows. Notes never add tags to the list by themselves.
func writeTags(transaction *sql.Tx, identifier int64, extracted *extraction) error {
	if _, err := transaction.Exec(`DELETE FROM file_tags WHERE file_id = ?`, identifier); err != nil {
		return err
	}
	if extracted == nil {
		return nil
	}
	for _, tag := range extracted.tags {
		key := sidecar.TagKey(tag)
		if key == "" {
			continue
		}
		if _, err := transaction.Exec(`INSERT OR IGNORE INTO file_tags (file_id, tag_id) SELECT ?, id FROM tags WHERE key = ?`, identifier, key); err != nil {
			return err
		}
	}
	return nil
}

// writeLinks records the links of a note for the impact of a move. A link
// whose target is hidden keeps neither its path nor its text.
func writeLinks(transaction *sql.Tx, current *session.Session, identifier int64, observed observation) error {
	if _, err := transaction.Exec(`DELETE FROM links WHERE source_id = ?`, identifier); err != nil {
		return err
	}
	if observed.extracted == nil {
		return nil
	}
	ordinal := 0
	for _, link := range observed.extracted.links {
		if link.External() || link.Target == "" {
			continue
		}
		resolution := resolveLink(transaction, current, pathkeys.Parent(observed.path), link.Target)
		var targetFile, targetFolder, targetText any
		switch resolution.state {
		case "resolved":
			if resolution.folder != "" {
				targetFolder = resolution.folder
			} else {
				targetFile = resolution.file
			}
		default:
			if !resolution.protected {
				targetText = link.Target
			}
		}
		if _, err := transaction.Exec(`INSERT INTO links (source_id, ordinal, target_id, target_folder_id, anchor, target_text, resolution)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, identifier, ordinal, targetFile, targetFolder, nullableText(link.Anchor), targetText, resolution.state); err != nil {
			return err
		}
		ordinal++
	}
	return nil
}

func nullableText(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// linkResolution is how a link target resolved against the index.
type linkResolution struct {
	state     string
	file      int64
	folder    string
	protected bool
}

// resolveLink resolves a target the way the reader does: relative to the
// note, then from the root, then by unique file name.
func resolveLink(executor catalogrows.Executor, current *session.Session, sourceFolder string, target string) linkResolution {
	target = strings.TrimSpace(target)
	fromRoot := strings.HasPrefix(target, "/")
	target = strings.TrimLeft(target, "/")
	if target == "" {
		return linkResolution{state: "broken"}
	}
	rules := current.Rules()
	var attempts []string
	if !fromRoot && !pathkeys.Escapes(target) {
		attempts = append(attempts, pathkeys.Join(sourceFolder, target))
	} else if !fromRoot {
		// "../x" is resolved against the folder of the note.
		if joined := joinUp(sourceFolder, target); joined != "" {
			attempts = append(attempts, joined)
		}
	}
	if !pathkeys.Escapes(target) {
		attempts = append(attempts, pathkeys.Normalize(target))
	}
	protected := false
	for _, attempt := range attempts {
		for _, candidate := range []string{attempt, attempt + ".md"} {
			if !rules.Eligible(candidate, false) {
				protected = true
				continue
			}
			if identifier, found, _ := catalogrows.FileID(executor, candidate, current.CaseSensitive); found {
				return linkResolution{state: "resolved", file: identifier}
			}
		}
		if rules.Eligible(attempt, true) {
			if identifier, found, _ := catalogrows.FolderID(executor, attempt, current.CaseSensitive); found && attempt != "" {
				return linkResolution{state: "resolved", folder: identifier}
			}
		}
	}
	if !strings.Contains(target, "/") {
		rows, err := executor.Query(`SELECT id FROM files WHERE name_key IN (?, ?) LIMIT 3`, pathkeys.NameKey(target), pathkeys.NameKey(target+".md"))
		if err == nil {
			var matches []int64
			for rows.Next() {
				var identifier int64
				if err := rows.Scan(&identifier); err == nil {
					matches = append(matches, identifier)
				}
			}
			rows.Close()
			switch len(matches) {
			case 1:
				return linkResolution{state: "resolved", file: matches[0]}
			case 0:
			default:
				return linkResolution{state: "ambiguous"}
			}
		}
	}
	return linkResolution{state: "broken", protected: protected}
}

// joinUp joins a folder with a target that climbs with "..", and returns
// an empty string when it would leave the dossier.
func joinUp(folder string, target string) string {
	elements := []string{}
	if folder != "" {
		elements = strings.Split(folder, "/")
	}
	for _, element := range strings.Split(strings.ReplaceAll(target, "\\", "/"), "/") {
		switch element {
		case "", ".":
		case "..":
			if len(elements) == 0 {
				return ""
			}
			elements = elements[:len(elements)-1]
		default:
			elements = append(elements, element)
		}
	}
	return pathkeys.Normalize(strings.Join(elements, "/"))
}

// resolvePendingLinks tries the unresolved links again once every file of
// the run is in the index: a note may link to one that was indexed later.
func (service *Service) resolvePendingLinks(run *scanRun) {
	current := run.current
	repairOrphanedLinks(current)
	rows, err := current.Catalog.Query(`SELECT l.source_id, l.ordinal, l.target_text, f.path FROM links l
		JOIN files f ON f.id = l.source_id WHERE l.resolution <> 'resolved' AND l.target_text IS NOT NULL`)
	if err != nil {
		return
	}
	type pending struct {
		source  int64
		ordinal int
		target  string
		path    string
	}
	var unresolved []pending
	for rows.Next() {
		var link pending
		if err := rows.Scan(&link.source, &link.ordinal, &link.target, &link.path); err == nil {
			unresolved = append(unresolved, link)
		}
	}
	rows.Close()
	if len(unresolved) == 0 {
		return
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return
	}
	defer transaction.Rollback()
	for _, link := range unresolved {
		resolution := resolveLink(transaction, current, pathkeys.Parent(link.path), link.target)
		if resolution.state != "resolved" {
			if _, err := transaction.Exec(`UPDATE links SET resolution = ? WHERE source_id = ? AND ordinal = ? AND resolution <> ?`,
				resolution.state, link.source, link.ordinal, resolution.state); err != nil {
				return
			}
			continue
		}
		var targetFile, targetFolder any
		if resolution.folder != "" {
			targetFolder = resolution.folder
		} else {
			targetFile = resolution.file
		}
		if _, err := transaction.Exec(`UPDATE links SET target_id = ?, target_folder_id = ?, target_text = NULL, resolution = 'resolved'
			WHERE source_id = ? AND ordinal = ?`, targetFile, targetFolder, link.source, link.ordinal); err != nil {
			return
		}
	}
	_ = transaction.Commit()
}

// repairOrphanedLinks gives a repair state back to the links whose target
// left the index. Deleting the row of a file or of a folder nulls the
// target of the links to it, which would leave them resolved to nothing,
// without the text to resolve them again when the target comes back. The
// notes holding such links are read again and their links rewritten: they
// become broken links that keep their target as written.
func repairOrphanedLinks(current *session.Session) {
	rows, err := current.Catalog.Query(`SELECT DISTINCT f.id, f.path FROM links l JOIN files f ON f.id = l.source_id
		WHERE l.resolution = 'resolved' AND l.target_id IS NULL AND l.target_folder_id IS NULL`)
	if err != nil {
		return
	}
	type source struct {
		identifier int64
		path       string
	}
	var sources []source
	for rows.Next() {
		var note source
		if err := rows.Scan(&note.identifier, &note.path); err == nil {
			sources = append(sources, note)
		}
	}
	rows.Close()
	if len(sources) == 0 {
		return
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return
	}
	defer transaction.Rollback()
	for _, note := range sources {
		var extracted *extraction
		if current.Rules().Eligible(note.path, false) {
			absolute, information, err := current.Locate(note.path)
			if err == nil && information != nil && information.Mode().IsRegular() && !atomicfile.Dataless(information) {
				extracted = extract(absolute, note.path)
			}
		}
		if extracted == nil || !extracted.indexed {
			// The note cannot be read now. Its links stop claiming a
			// target; the scan that reads the note again rewrites them.
			if _, err := transaction.Exec(`UPDATE links SET resolution = 'broken' WHERE source_id = ? AND resolution = 'resolved'
				AND target_id IS NULL AND target_folder_id IS NULL`, note.identifier); err != nil {
				return
			}
			continue
		}
		if err := writeLinks(transaction, current, note.identifier, observation{path: note.path, extracted: extracted}); err != nil {
			return
		}
	}
	_ = transaction.Commit()
}
