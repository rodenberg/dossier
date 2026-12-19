package catalog

import (
	"bytes"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// HomepagePreview compares saved project properties with one landing page.
type HomepagePreview struct {
	Path     string        `json:"path"`
	Changes  []FieldChange `json:"changes"`
	Token    string        `json:"token"`
	Revision int           `json:"revision"`
}

const maximumHomepageBytes = 16 << 20

func homepagePath(current *session.Session, folder string) (string, error) {
	if folder == "" || !current.Rules().Eligible(folder, true) {
		return "", failures.New(failures.KindTargetProtected, "The project folder is unavailable.")
	}
	directory, _, err := current.Locate(folder)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", failures.Wrap(failures.KindUnavailable, "Cannot list the project folder.", err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !filetypes.IsMarkdown(name) || !current.Rules().Eligible(pathkeys.Join(folder, name), false) {
			continue
		}
		information, err := entry.Info()
		if err != nil {
			return "", failures.Wrap(failures.KindUnavailable, "Cannot check the homepage.", err)
		}
		if information.Mode().IsRegular() && visibility.AllowedEntry(name, information.Mode()) {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(first, second int) bool { return pathkeys.Compare(names[first], names[second]) < 0 })
	index := filetypes.LandingIndex(names)
	if index < 0 {
		return "", failures.New(failures.KindNotFound, "Create a Markdown homepage first.")
	}
	return pathkeys.Join(folder, names[index]), nil
}

// PreviewHomepage compares only the four fields needed by Dataview.
func (service *Service) PreviewHomepage(projectID string) (HomepagePreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return HomepagePreview{}, err
	}
	preview, _, _, err := planHomepage(current, projectID)
	return preview, err
}

func planHomepage(current *session.Session, projectID string) (HomepagePreview, []byte, string, error) {
	var preview HomepagePreview
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return preview, nil, "", err
	}
	if project.Detached {
		return preview, nil, "", failures.New(failures.KindNotFound, "The project folder is missing.")
	}
	path, err := homepagePath(current, project.RootPath)
	if err != nil {
		return preview, nil, "", err
	}
	root, _, err := current.Locate(pathkeys.Join(project.RootPath, visibility.SidecarName))
	if err != nil {
		return preview, nil, "", err
	}
	content, err := readSidecar(root)
	if err != nil || atomicfile.SHA256(content) != sourceHash(current, projectID) {
		return preview, nil, "", failures.New(failures.KindSourceChanged, "The project file changed. Re-index and review again.")
	}
	properties, _, err := sidecar.Parse(content)
	if err != nil || properties.ProjectID != projectID {
		return preview, nil, "", failures.New(failures.KindConflict, "Check the project file before updating the homepage.")
	}
	absolute, information, err := current.Locate(path)
	if err != nil {
		return preview, nil, "", err
	}
	if information.Size() > maximumHomepageBytes || atomicfile.Dataless(information) {
		return preview, nil, "", failures.New(failures.KindUnavailable, "The homepage is online-only or too large to edit.")
	}
	before, err := readSidecar(absolute)
	if err != nil || !utf8.Valid(before) {
		return preview, nil, "", failures.New(failures.KindUnavailable, "Cannot read the homepage as UTF-8.")
	}
	document, err := frontmatter.ParseLimited(before, frontmatter.MaximumBytes, frontmatter.MaximumDepth)
	first, _, _ := bytes.Cut(bytes.TrimPrefix(before, []byte("\xef\xbb\xbf")), []byte("\n"))
	if err != nil || (!document.Found && strings.TrimSpace(string(first)) == "---") {
		return preview, nil, "", failures.New(failures.KindConflict, "Repair the homepage frontmatter before updating it.")
	}
	org := ""
	if properties.OrgKey != "" {
		org = "[[" + properties.OrgKey + "]]"
	}
	preview = HomepagePreview{Path: path, Revision: project.Revision, Changes: []FieldChange{}}
	for _, field := range []struct{ key, value string }{{"type", "project"}, {"org", org}, {"status", properties.Status}, {"priority", properties.Priority}} {
		node, exists := document.Node(field.key)
		from := ""
		if exists {
			if node.Tag != "!!str" && node.Tag != "!!null" {
				return HomepagePreview{}, nil, "", failures.New(failures.KindConflict, "Review the non-text "+field.key+" field in the homepage first.")
			}
			from = node.Value
			if node.Tag == "!!str" && from == field.value && field.value != "" {
				continue
			}
		} else if field.value == "" {
			continue
		}
		preview.Changes = append(preview.Changes, FieldChange{Field: field.key, Label: field.key, From: from, To: field.value})
		if field.value == "" {
			document.Delete(field.key)
		} else if err := document.Set(field.key, frontmatter.Quoted(field.value)); err != nil {
			return HomepagePreview{}, nil, "", err
		}
	}
	after, err := document.Bytes()
	if err != nil {
		return HomepagePreview{}, nil, "", err
	}
	digest := atomicfile.SHA256(before)
	preview.Token = atomicfile.SHA256([]byte(path + "\x00" + digest + atomicfile.SHA256(content) + atomicfile.SHA256(after)))
	return preview, after, digest, nil
}

// UpdateHomepage applies a single explicit preview. Ordinary saves never
// write to the homepage or propagate its type to another note.
func (service *Service) UpdateHomepage(mutation domain.Mutation, projectID, token string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	_, err = session.Once(current, mutation.IdempotencyKey, func() (bool, error) {
		defer service.lockProject(projectID)()
		preview, after, digest, err := planHomepage(current, projectID)
		if err != nil {
			return false, err
		}
		if err := checkRevision(mutation, preview.Revision); err != nil {
			return false, err
		}
		if token != preview.Token {
			return false, failures.New(failures.KindPlanExpired, "The project or homepage changed. Review the changes again.")
		}
		if len(preview.Changes) == 0 {
			return true, nil
		}
		if service.holder.Peek() != current || !current.Rules().Eligible(preview.Path, false) {
			return false, failures.New(failures.KindTargetProtected, "The homepage is no longer available.")
		}
		absolute, _, err := current.Locate(preview.Path)
		if err != nil {
			return false, err
		}
		if err := atomicfile.Replace(absolute, after, digest); err != nil {
			return false, failures.Wrap(failures.KindSourceChanged, "The homepage could not be updated. Review it again.", err)
		}
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Files: []string{preview.Path}})
		return true, nil
	})
	return err
}
