// Package agents reads and saves agents.md, the instructions for agents at the
// root of the dossier.
package agents

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
)

const (
	fileName     = "agents.md"
	maximumBytes = 1 << 20
	starter      = "# Agents\n\nInstructions for agents working in this dossier.\n"
)

// Document is agents.md as it is on disk.
type Document struct {
	// Path is its name in the dossier, as spelled on disk.
	Path    string `json:"path"`
	Content string `json:"content"`
	// Hash is compared on save, so a change made elsewhere is not lost.
	Hash string `json:"hash"`
}

// Service is bound to the frontend as Agents.
type Service struct {
	holder *session.Holder
}

// NewService returns the agents service.
func NewService(holder *session.Holder) *Service {
	return &Service{holder: holder}
}

// Open reads agents.md, creating it when the dossier has none and may be
// written to.
func (service *Service) Open() (Document, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Document{}, err
	}
	name, absolute, err := find(current)
	if err != nil {
		return Document{}, err
	}
	content, err := read(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		if err := current.RequireWritable(); err != nil {
			return Document{Path: name}, nil
		}
		content = []byte(starter)
		if err := atomicfile.WriteNew(absolute, content); err != nil {
			return Document{}, failures.Wrap(failures.KindUnavailable, "agents.md could not be created.", err)
		}
	} else if err != nil {
		return Document{}, err
	}
	return Document{Path: name, Content: string(content), Hash: atomicfile.SHA256(content)}, nil
}

// Save writes agents.md, unless it changed since it was opened.
func (service *Service) Save(mutation domain.Mutation, content string, hash string) (Document, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Document{}, err
	}
	if len(content) > maximumBytes || !utf8.ValidString(content) {
		return Document{}, failures.New(failures.KindInvalidInput, "agents.md must be text of at most 1 MB.")
	}
	name, absolute, err := find(current)
	if err != nil {
		return Document{}, err
	}
	err = atomicfile.Replace(absolute, []byte(content), hash)
	if errors.Is(err, atomicfile.ErrChanged) || errors.Is(err, fs.ErrNotExist) {
		return Document{}, failures.New(failures.KindConflict, "agents.md changed on disk. Reload it before saving.")
	}
	if err != nil {
		return Document{}, failures.Wrap(failures.KindUnavailable, "agents.md could not be saved.", err)
	}
	return Document{Path: name, Content: content, Hash: atomicfile.SHA256([]byte(content))}, nil
}

// find names the file at the root, whatever its capitals. Only a regular
// file is used: a link could lead out of the dossier.
func find(current *session.Session) (string, string, error) {
	entries, err := os.ReadDir(current.Root)
	if err != nil {
		return "", "", failures.Wrap(failures.KindUnavailable, "The dossier folder cannot be read.", err)
	}
	name := fileName
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), fileName) {
			if !entry.Type().IsRegular() {
				return "", "", failures.New(failures.KindInvalidInput, "agents.md is not a plain file.")
			}
			name = entry.Name()
			break
		}
	}
	return name, filepath.Join(current.Root, name), nil
}

func read(absolute string) ([]byte, error) {
	file, err := os.Open(absolute)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximumBytes+1))
	if err == nil && (len(content) > maximumBytes || !utf8.Valid(content)) {
		err = failures.New(failures.KindInvalidInput, "agents.md is not text of at most 1 MB.")
	}
	return content, err
}
