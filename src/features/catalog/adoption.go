package catalog

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"regexp"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// OrgImport is an org note setup imports as a company.
type OrgImport struct {
	Key  string
	Name string
}

// AdoptionResult reports what enrolling the reviewed projects did.
type AdoptionResult struct {
	Enrolled []string
	// Skipped names the folders whose branch was not adopted, with the
	// reason: invalid YAML, a duplicate key or an unsupported schema.
	Skipped map[string]string
}

// ticketPrefix reads a ticket key written in brackets before a name.
var ticketPrefix = regexp.MustCompile(`^\[([A-Za-z][A-Za-z0-9]*-\d+)\]`)

// homepageNames are the notes whose frontmatter adoption inspects, in the
// order the reader prefers them.
var homepageNames = []string{"_index.md", "index.md"}

// Adopt enrolls the project folders selected in the setup review and
// imports the reviewed org notes as companies. A folder with a managed
// sidecar keeps its identifier. One without gets a sidecar built from
// confirmed values, then valid legacy fields of its homepage, then
// defaults; the homepage itself is not modified. An existing unmanaged
// "_.md" is merged: its own keys and body are preserved. Invalid YAML, a
// duplicate key or an unsupported schema stops the adoption of that branch.
// The company is never inferred from a ticket prefix and the new-project
// default is never applied to existing work.
//
//wails:ignore
func (service *Service) Adopt(current *session.Session, projects []string, orgs []OrgImport) AdoptionResult {
	result := AdoptionResult{Skipped: map[string]string{}}
	if !current.Writable() {
		return result
	}
	for _, org := range orgs {
		if _, err := ensureCompany(current.Catalog, sidecar.OrgKey(org.Key), org.Name); err != nil {
			slog.Warn("importing an org note", "error", err.Error())
		}
	}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	for _, folder := range projects {
		folder = pathkeys.Normalize(folder)
		if !RecognizedLocation(current, folder) || !current.Rules().Eligible(folder, true) {
			result.Skipped[folder] = "It is not in the projects folder."
			continue
		}
		if reason := service.adoptOne(current, folder); reason != "" {
			result.Skipped[folder] = reason
			continue
		}
		result.Enrolled = append(result.Enrolled, folder)
	}
	if len(result.Enrolled) > 0 {
		operations.Note("setup", "Enrolled projects from setup")
		service.changed("projects")
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{All: true})
	}
	if len(orgs) > 0 {
		service.changed("companies")
	}
	return result
}

// adoptOne enrolls one folder and returns why it was skipped, if it was.
func (service *Service) adoptOne(current *session.Session, folder string) string {
	directory, information, err := current.Locate(folder)
	if err != nil || information == nil || !information.IsDir() {
		return "The folder is not available."
	}
	sidecarPath := directory + string(os.PathSeparator) + visibility.SidecarName
	existing, readError := readSidecar(sidecarPath)
	if readError != nil && !errors.Is(readError, fs.ErrNotExist) {
		return "Its _.md file cannot be read right now."
	}

	var properties sidecar.Properties
	var content []byte
	if existing != nil {
		parsed, _, parseError := sidecar.Parse(existing)
		switch {
		case parseError == nil:
			properties, content = parsed, existing
		case errors.Is(parseError, sidecar.ErrUnmanaged):
			// Merge: managed fields are added, everything else is kept.
			legacy, reason := legacyProperties(directory, folder)
			if reason != "" {
				return reason
			}
			merged, mergeError := sidecar.Apply(existing, legacy)
			if mergeError != nil {
				return "Its _.md file cannot be merged safely: " + mergeError.Error()
			}
			if err := atomicfile.Replace(sidecarPath, merged, atomicfile.SHA256(existing)); err != nil {
				return "Its _.md file changed during setup. Nothing was overwritten."
			}
			properties, content = legacy.Normalize(), merged
		default:
			return "Its _.md file is not valid: " + parseError.Error()
		}
	} else {
		legacy, reason := legacyProperties(directory, folder)
		if reason != "" {
			return reason
		}
		rendered, renderError := sidecar.Render(legacy)
		if renderError != nil {
			return "Its properties are not valid: " + renderError.Error()
		}
		// Existence is rechecked by the no-replace publication itself.
		if err := atomicfile.WriteNew(sidecarPath, rendered); err != nil {
			return "Its _.md file could not be created."
		}
		properties, content = legacy.Normalize(), rendered
	}
	if other, err := loadProject(current.Catalog, properties.ProjectID); err == nil &&
		current.Key(other.RootPath) != current.Key(folder) && rootPresent(current, other) {
		return "It carries the identifier of \"" + other.DisplayName + "\". Relink it or assign a new ID."
	}
	if !service.enrollFromDisk(current, folder, properties, content) {
		return "It could not be added to the catalog."
	}
	if _, err := service.rewriteProject(current, properties.ProjectID); err != nil {
		service.noteFailure(current, properties.ProjectID, err)
	}
	return ""
}

// legacyProperties builds the properties of a folder that has no managed
// sidecar from the frontmatter of its homepage.
func legacyProperties(directory string, folder string) (sidecar.Properties, string) {
	properties := sidecar.Properties{Custom: map[string]any{}}
	for _, name := range homepageNames {
		content, err := readSidecar(directory + string(os.PathSeparator) + name)
		if err != nil {
			continue
		}
		legacy, _, legacyError := sidecar.Legacy(content)
		if legacyError != nil {
			return properties, "The frontmatter of " + name + " is not valid: " + legacyError.Error()
		}
		properties = legacy
		break
	}
	properties.ProjectID = domain.NewIdentifier()
	properties.Project = pathkeys.Base(folder)
	if properties.Ticket == "" {
		// "[ES-785] Data Warehouse" names its own ticket.
		if match := ticketPrefix.FindStringSubmatch(properties.Project); match != nil {
			properties.Ticket = match[1]
		}
	}
	return properties.Normalize(), ""
}
