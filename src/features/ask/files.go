package ask

// What the agent may do with files: list a folder, and create new text files
// in the sandbox or in the folder the person is in. It never changes or
// removes one.

import (
	"errors"
	"os"
	"strings"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/visibility"
)

const (
	maximumCreated = 200 << 10
	maximumEntries = 200
	maximumFiles   = 10
)

var creatable = map[string]bool{"md": true, "txt": true, "csv": true, "json": true}

// within reports whether path is folder or sits inside it.
func (tools *toolbox) within(path string, folder string) bool {
	return folder != "" && pathkeys.Within(tools.current.Key(path), tools.current.Key(folder))
}

// readable is what the agent may look at: what is indexed, the sandbox when it
// is asked from there, and what it just made.
func (tools *toolbox) readable(path string, isDirectory bool) bool {
	rules := tools.current.Rules()
	if rules.Indexed(path, isDirectory) {
		return true
	}
	return rules.Eligible(path, isDirectory) && rules.InSandbox(path) &&
		(rules.InSandbox(tools.folder) && tools.within(path, tools.folder) || tools.made[path])
}

func (tools *toolbox) list(folder string) ([]map[string]any, error) {
	relative := pathkeys.Normalize(folder)
	if pathkeys.Escapes(folder) || relative != "" && !tools.readable(relative, true) {
		return nil, errors.New("that folder cannot be listed")
	}
	absolute, information, err := tools.current.Locate(relative)
	if err != nil || information == nil || !information.IsDir() {
		return nil, errors.New("there is no such folder")
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return nil, errors.New("that folder cannot be read")
	}
	listed := []map[string]any{}
	for _, entry := range entries {
		information, err := entry.Info()
		if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) || len(listed) == maximumEntries {
			continue
		}
		child := pathkeys.Join(relative, entry.Name())
		if !tools.readable(child, entry.IsDir()) {
			continue
		}
		if !entry.IsDir() {
			tools.seen[child] = true
		}
		listed = append(listed, map[string]any{"path": child, "folder": entry.IsDir(), "modified": information.ModTime().Format("2006-01-02")})
	}
	return listed, nil
}

func (tools *toolbox) create(path string, content string) (map[string]string, error) {
	current := tools.current
	relative := pathkeys.Normalize(path)
	rules := current.Rules()
	switch {
	case current.RequireWritable() != nil || current.Online() != nil:
		return nil, errors.New("the dossier cannot be written to right now")
	case pathkeys.Escapes(path) || !rules.Eligible(relative, false) || rules.Instructions(relative):
		return nil, errors.New("a file cannot be created there")
	case !rules.InSandbox(relative) && !tools.within(relative, tools.folder):
		return nil, errors.New("create it under " + visibility.SandboxFolder + "/ or in the folder the user is in")
	case !creatable[pathkeys.Extension(strings.ToLower(pathkeys.Base(relative)))]:
		return nil, errors.New("only .md, .txt, .csv and .json files can be created")
	case len(content) > maximumCreated:
		return nil, errors.New("the file is too large")
	case len(tools.made) >= maximumFiles:
		return nil, errors.New("no more files can be created for one request")
	}
	// Folders are made one at a time, each checked: none may be a link.
	elements := strings.Split(relative, "/")
	for index := 1; index < len(elements); index++ {
		folder := strings.Join(elements[:index], "/")
		absolute, information, err := current.Locate(folder)
		if information == nil && failures.KindOf(err) == failures.KindNotFound {
			err = os.Mkdir(absolute, 0o755)
		} else if err == nil && !information.IsDir() {
			err = errors.New("not a folder")
		}
		if err != nil {
			return nil, errors.New("the folder " + folder + " cannot be used")
		}
	}
	absolute, err := current.Absolute(relative)
	if err != nil {
		return nil, errors.New("a file cannot be created there")
	}
	if err := atomicfile.WriteNew(absolute, []byte(content)); err != nil {
		return nil, errors.New("it could not be created; a file of that name may exist, so try another name")
	}
	tools.made[relative], tools.seen[relative] = true, true
	return map[string]string{"created": relative}, nil
}

// createdFiles are the files made for this request.
func (tools *toolbox) createdFiles() []string {
	return sorted(tools.made)
}
