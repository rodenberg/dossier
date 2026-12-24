package intake

import (
	"context"
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/journal"
	"dossier/src/shared/llm"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Reason codes of a rule that could not finish.
const (
	ReasonProcessingFailed = "PROCESSING_FAILED"
	ReasonNoDestination    = "NO_DESTINATION"
)

// linkedProject is a project a document is tied to.
type linkedProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// linkedPerson is a person a document is tied to.
type linkedPerson struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// runDetails is what the history keeps about one document.
type runDetails struct {
	Size     int64           `json:"size"`
	People   []linkedPerson  `json:"people"`
	Projects []linkedProject `json:"projects"`
	Tags     []string        `json:"tags"`
	// Unmatched are project references that named no single active project.
	Unmatched []string `json:"unmatched"`
	Summary   string   `json:"summary"`
}

// applyRule processes one stable arrival with its rule, then files it or
// sends it to review. Either way the outcome is recorded.
func (service *Service) applyRule(current *session.Session, found arrival, digest string, rule Rule, projects []domain.Project) bool {
	name := pathkeys.Base(found.path)
	details := runDetails{Size: found.information.Size()}
	record := run{source: found.path, name: name, digest: digest, rule: rule.Name}
	toReview := func(status string, code string, reason string) bool {
		destination, ok := service.sendToReview(current, found, digest, review(code, reason))
		if ok {
			record.current, record.status, record.message, record.details = destination, status, reason, details
			service.record(current, record)
		}
		return ok
	}
	if !current.AutoFile() {
		return toReview(runReview, ReasonAutoFilingOff, "Automatic filing is off.")
	}
	service.setProcessing(found.path, true)
	defer service.setProcessing(found.path, false)
	ctx := service.operationContext()
	store := service.device.For(current.WorkspaceID)
	rule.choice = llm.Load(store, llm.RoleRules)
	if rule.choice.Provider == "" && rule.choice.Model == "" {
		rule.choice.Model = preferences.String(store, "intake.model", "")
	}
	result, err := runProcessor(ctx, rule, current.Root, found.absolute)
	if ctx.Err() != nil {
		// The dossier is closing: the file stays for the next start.
		return true
	}
	if err != nil {
		return toReview(runFailed, ReasonProcessingFailed, "\""+rule.Name+"\" could not process this file: "+err.Error())
	}
	details.Tags, details.Summary = result.Tags, result.Summary
	linked := resolveProjects(current, projects, result, readHints(found.absolute, name))
	details.Projects, details.Unmatched = linked.projects, linked.unmatched
	for _, value := range result.People {
		reference, ok := parsePerson(value)
		if !ok {
			continue
		}
		identifier, err := savePerson(current.Catalog, reference)
		if err != nil {
			return toReview(runFailed, ReasonProcessingFailed, "A person in this file could not be saved.")
		}
		person := linkedPerson{ID: identifier, Name: strings.TrimSpace(reference.firstName + " " + reference.lastName)}
		if len(reference.emails) > 0 {
			person.Email = reference.emails[0]
		}
		details.People = append(details.People, person)
	}

	folder := result.Destination
	if folder == "" {
		folder = rule.Destination
	}
	create := folder != ""
	if folder == "" && len(linked.roots) == 1 {
		folder = linked.roots[0]
	}
	if folder == "" {
		return toReview(runReview, ReasonNoDestination, "No single project or destination folder for this file.")
	}
	if pathkeys.Escapes(folder) || !current.Rules().Eligible(pathkeys.Normalize(folder), true) {
		return toReview(runReview, ReasonDestinationGone, "Files cannot be filed in \""+folder+"\".")
	}
	folder = pathkeys.Normalize(folder)
	var absolute string
	if create {
		absolute, err = ensureDirectory(current, folder)
	} else {
		absolute, _, err = current.Locate(folder)
	}
	if err != nil {
		return toReview(runReview, ReasonDestinationGone, "The folder \""+folder+"\" is not available.")
	}
	if taken := sameName(absolute, name); taken != "" {
		return toReview(runReview, ReasonNameCollision, "\""+taken+"\" already exists in \""+folder+"\".")
	}
	destination := pathkeys.Join(folder, name)
	operationID, err := service.move(current, found.path, destination, name, digest, false)
	if err != nil {
		return false
	}
	service.forget(found.path)
	record.current, record.status, record.details = destination, runProcessed, details
	record.message = "Moved to " + placeOf(current, projects, folder)
	record.pending = true
	service.record(current, record)
	service.afterFiling(current, destination, decision{})
	service.linkRuns(current)
	message := "Moved " + name + " to " + placeOf(current, projects, folder)
	journal.New(current.Local, current.Files.PreimagesDirectory()).Note("intake", message)
	service.publisher.Publish(domain.EventNotice, domain.NoticeEvent{Message: message, Tone: "success", OperationID: operationID, Path: destination})
	return true
}

// resolution is what the references of a document point at.
type resolution struct {
	projects  []linkedProject
	roots     []string
	unmatched []string
}

// resolveProjects ties a document to every active project its processor,
// its tags or its routing metadata name. A plain tag counts when it is the
// name, an alias or the ticket of one project.
func resolveProjects(current *session.Session, projects []domain.Project, result processed, found hints) resolution {
	var linked resolution
	seen := map[string]bool{}
	match := func(reference string, explicit bool) {
		set, _ := byName(current, projects, reference, nil)
		for _, project := range projects {
			if strings.EqualFold(project.ID, reference) || (project.Ticket != "" && strings.EqualFold(project.Ticket, reference)) {
				set[project.ID] = true
			}
		}
		for _, project := range projects {
			if len(set) != 1 || !set[project.ID] || project.Detached || project.Status != domain.StatusActive {
				continue
			}
			if !seen[project.ID] {
				seen[project.ID] = true
				linked.projects = append(linked.projects, linkedProject{ID: project.ID, Name: project.DisplayName})
				if project.RootPath != "" {
					linked.roots = append(linked.roots, project.RootPath)
				}
			}
			return
		}
		if explicit {
			linked.unmatched = append(linked.unmatched, reference)
		}
	}
	for _, references := range [][]string{result.Projects, found.projectIDs, found.projectNames, found.projectTags} {
		for _, reference := range references {
			match(reference, true)
		}
	}
	for _, projectPath := range found.projectPaths {
		for identifier := range byPath(current, projects, projectPath) {
			match(identifier, true)
		}
	}
	for _, tag := range result.Tags {
		tag = strings.TrimPrefix(strings.TrimSpace(tag), "#")
		if prefix, rest, ok := cutNamespace(tag); ok && strings.EqualFold(prefix, "project") {
			match(rest, true)
		} else {
			match(tag, false)
		}
	}
	return linked
}

func cutNamespace(tag string) (string, string, bool) {
	index := strings.IndexAny(tag, "/:")
	if index < 0 {
		return "", "", false
	}
	return tag[:index], tag[index+1:], true
}

// operationContext is cancelled when intake stops.
func (service *Service) operationContext() context.Context {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.running == nil {
		service.running, service.cancel = context.WithCancel(context.Background())
	}
	return service.running
}

func (service *Service) setProcessing(path string, processing bool) {
	service.mutex.Lock()
	if processing {
		service.processing[path] = true
	} else {
		delete(service.processing, path)
	}
	service.mutex.Unlock()
	service.changed()
}

// reprocessSource puts a waiting file back where it arrived, so the rules
// see it again.
func (service *Service) reprocessSource(current *session.Session, item ReviewItem) (string, error) {
	source := pathkeys.Join(current.Paths().Inbox, item.Name)
	var recorded string
	if current.Catalog.QueryRow(`SELECT source_path FROM inbox_runs WHERE current_path = ? ORDER BY processed_at DESC LIMIT 1`,
		item.Path).Scan(&recorded) == nil && !pathkeys.Escapes(recorded) && current.Rules().Intake(recorded) &&
		!pathkeys.Within(current.Key(recorded), current.Key(current.Paths().Unknown())) {
		source = recorded
	}
	absolute, _, err := current.Locate(item.Path)
	if err != nil {
		return "", err
	}
	folder, err := ensureDirectory(current, pathkeys.Parent(source))
	if err != nil {
		return "", err
	}
	name := freeName(folder, pathkeys.Base(source))
	if name == "" {
		return "", atomicfile.ErrExists
	}
	source = pathkeys.Join(pathkeys.Parent(source), name)
	target, err := current.Absolute(source)
	if err != nil {
		return "", err
	}
	return source, atomicfile.MoveNoReplace(absolute, target)
}
