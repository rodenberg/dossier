package files

import (
	"bytes"
	"errors"
	"io"
	"os"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// maximumEditableBytes bounds what the reader edits in place. Larger files
// open in the external editor.
const maximumEditableBytes = 4 * 1024 * 1024

// Source is the text of a Markdown, text or source file, read for editing.
type Source struct {
	Path string `json:"path"`
	Text string `json:"text"`
	// Digest is the SHA-256 of the bytes read. Saving requires the file to
	// still have it, so a change made elsewhere is never overwritten.
	Digest string `json:"digest"`
}

// Saved reports a saved file.
type Saved struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// ReadSource reads a file the reader may edit in place: a listed Markdown,
// text or source file that is downloaded, valid UTF-8 and at most 4 MiB.
func (service *Service) ReadSource(relativePath string) (Source, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Source{}, err
	}
	target, absolute, err := editableFile(current, relativePath)
	if err != nil {
		return Source{}, err
	}
	content, err := readEditable(absolute)
	if err != nil {
		return Source{}, err
	}
	return Source{Path: target, Text: string(content), Digest: atomicfile.SHA256(content)}, nil
}

// SaveSource replaces the text of a file edited in the reader. The file
// must still have the digest it had when it was read; otherwise nothing is
// written. Windows line endings are kept when the file used them.
func (service *Service) SaveSource(mutation domain.Mutation, relativePath string, text string, expectedDigest string) (Saved, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Saved{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (Saved, error) {
		target, absolute, err := editableFile(current, relativePath)
		if err != nil {
			return Saved{}, err
		}
		if expectedDigest == "" {
			return Saved{}, failures.New(failures.KindInvalidInput, "Open the file for editing before saving it.")
		}
		if !utf8.ValidString(text) || len(text) > maximumEditableBytes {
			return Saved{}, failures.New(failures.KindInvalidInput, "This text cannot be saved here. Edit the file externally.")
		}
		previous, err := readEditable(absolute)
		if err != nil {
			return Saved{}, err
		}
		if atomicfile.SHA256(previous) != expectedDigest {
			return Saved{}, changedOnDisk()
		}
		content := []byte(text)
		if bytes.Contains(previous, []byte("\r\n")) && !bytes.Contains(content, []byte("\r")) {
			content = bytes.ReplaceAll(content, []byte("\n"), []byte("\r\n"))
		}
		if err := atomicfile.Replace(absolute, content, expectedDigest); err != nil {
			if errors.Is(err, atomicfile.ErrChanged) {
				return Saved{}, changedOnDisk()
			}
			return Saved{}, failures.Wrap(failures.KindUnavailable, "The file could not be saved.", err)
		}
		service.afterWrite(current, []string{target}, "Edited "+pathkeys.Base(target))
		return Saved{Path: target, Digest: atomicfile.SHA256(content)}, nil
	})
}

func changedOnDisk() error {
	return failures.New(failures.KindSourceChanged, "This file changed on disk while you were editing. Copy your changes, then open it again.")
}

// editableFile resolves a listed regular file whose type the reader edits.
func editableFile(current *session.Session, relativePath string) (string, string, error) {
	absolute, err := locateListed(current, relativePath)
	if err != nil {
		return "", "", err
	}
	target := pathkeys.Normalize(relativePath)
	information, err := os.Lstat(absolute)
	if err != nil {
		return "", "", failures.Wrap(failures.KindNotFound, "This file is no longer there.", err)
	}
	if !information.Mode().IsRegular() {
		return "", "", failures.New(failures.KindNotSupported, "Only files can be edited.")
	}
	kind := filetypes.Detect(pathkeys.Base(target), false).Preview
	if kind != filetypes.PreviewMarkdown && kind != filetypes.PreviewText {
		return "", "", failures.New(failures.KindNotSupported, "This kind of file opens in another app.")
	}
	if atomicfile.Dataless(information) {
		return "", "", failures.New(failures.KindUnavailable, "This file is online-only. Open it in Finder to download it.")
	}
	return target, absolute, nil
}

// readEditable reads a whole file that is small enough and valid UTF-8.
func readEditable(absolute string) ([]byte, error) {
	file, err := os.Open(absolute)
	if err != nil {
		return nil, failures.Wrap(failures.KindUnavailable, "This file cannot be read right now.", err)
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximumEditableBytes+1))
	if err != nil {
		return nil, failures.Wrap(failures.KindUnavailable, "This file cannot be read right now.", err)
	}
	if len(content) > maximumEditableBytes {
		return nil, failures.New(failures.KindNotSupported, "This file is too large to edit here. Edit it externally.")
	}
	if !utf8.Valid(content) {
		return nil, failures.New(failures.KindNotSupported, "This file is not plain UTF-8 text. Edit it externally.")
	}
	return content, nil
}
