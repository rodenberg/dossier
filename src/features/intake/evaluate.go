package intake

import (
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

// Reason codes of a file that needs review.
const (
	ReasonNoProject       = "NO_PROJECT"
	ReasonAmbiguous       = "AMBIGUOUS"
	ReasonConflict        = "CONFLICTING_REFERENCES"
	ReasonUnknown         = "UNKNOWN_REFERENCE"
	ReasonInvalidID       = "INVALID_ID"
	ReasonNotActive       = "NOT_ACTIVE"
	ReasonNameCollision   = "NAME_COLLISION"
	ReasonDuplicate       = "POSSIBLE_DUPLICATE"
	ReasonMalformed       = "MALFORMED"
	ReasonMissingDate     = "MISSING_DATE"
	ReasonAutoFilingOff   = "AUTO_FILING_OFF"
	ReasonManual          = "MANUAL_REVIEW"
	ReasonDestinationGone = "DESTINATION_UNAVAILABLE"
)

// homepageStems are the names a project homepage link may end with.
var homepageStems = map[string]bool{"_index": true, "index": true}

// decision is the outcome of evaluating one arrival.
type decision struct {
	// project is set when exactly one project was identified.
	project *domain.Project
	// folder is where the file goes when it can be filed without review.
	folder string
	// meeting tells the file is routed to the central meetings folder.
	meeting bool
	// code and reason explain a review in plain language.
	code   string
	reason string
	// candidates are the projects the references point at, for the
	// suggestions of the review.
	candidates []string
	// place names the destination in a reason: the project, or the month
	// folder of a meeting. A name collision keeps it with the folder, so
	// the file already there can be compared.
	place string
}

func (outcome decision) resolved() bool {
	return outcome.code == "" && outcome.project != nil
}

func review(code string, reason string, candidates ...string) decision {
	return decision{code: code, reason: reason, candidates: candidates}
}

// evaluate decides where an arrival goes. Every explicit reference is
// evaluated; the file is filed only when each one resolves and their
// intersection is exactly one writable, active project consistent with
// any company and personal field. A file name, body terms and ordinary
// tags never select a project.
func evaluate(current *session.Session, projects []domain.Project, found hints, name string) decision {
	if found.malformed != "" {
		return review(ReasonMalformed, found.malformed)
	}
	if !found.explicit() {
		return review(ReasonNoProject, "No project identified")
	}
	companyKeys := map[string]bool{}
	for _, org := range found.orgs {
		if key := sidecar.OrgKeyFromLink(org); key != "" {
			companyKeys[key] = true
		}
	}
	var sets []map[string]bool
	union := map[string]bool{}
	note := func(set map[string]bool) {
		sets = append(sets, set)
		for identifier := range set {
			union[identifier] = true
		}
	}
	for _, identifier := range found.projectIDs {
		if _, err := uuid.Parse(identifier); err != nil {
			return review(ReasonInvalidID, "The project ID in this file is not valid.")
		}
		set := map[string]bool{}
		for _, project := range projects {
			if strings.EqualFold(project.ID, identifier) {
				set[project.ID] = true
			}
		}
		if len(set) == 0 {
			return review(ReasonInvalidID, "The project ID in this file does not match any project.")
		}
		note(set)
	}
	for _, projectPath := range found.projectPaths {
		set := byPath(current, projects, projectPath)
		if len(set) == 0 {
			return review(ReasonUnknown, "The project path \""+projectPath+"\" does not match a project folder.")
		}
		note(set)
	}
	for _, reference := range append(append([]string{}, found.projectNames...), found.projectTags...) {
		set, label := byName(current, projects, reference, companyKeys)
		switch len(set) {
		case 0:
			return review(ReasonUnknown, "No project is called \""+label+"\".", keys(union)...)
		case 1:
		default:
			return review(ReasonAmbiguous, plural(len(set))+" projects use the name or alias \""+label+"\".", keys(set)...)
		}
		note(set)
	}
	intersection := sets[0]
	for _, set := range sets[1:] {
		next := map[string]bool{}
		for identifier := range intersection {
			if set[identifier] {
				next[identifier] = true
			}
		}
		intersection = next
	}
	if len(intersection) != 1 {
		return review(ReasonConflict, "The project references in this file point at different projects.", keys(union)...)
	}
	var chosen domain.Project
	for _, project := range projects {
		if intersection[project.ID] {
			chosen = project
		}
	}
	if len(companyKeys) > 0 && (chosen.Company == nil || !companyKeys[chosen.Company.OrgKey]) {
		return review(ReasonConflict, "The company in this file does not match \""+chosen.DisplayName+"\".", chosen.ID)
	}
	if found.personal != nil && *found.personal != chosen.Personal {
		return review(ReasonConflict, "The personal flag in this file does not match \""+chosen.DisplayName+"\".", chosen.ID)
	}
	if chosen.Detached || chosen.Status != domain.StatusActive {
		return review(ReasonNotActive, "\""+chosen.DisplayName+"\" is not an active project.", chosen.ID)
	}

	outcome := decision{project: &chosen, folder: chosen.RootPath, candidates: []string{chosen.ID}}
	if meetings := current.Paths().Meetings; meetings != "" && found.meeting() {
		// A central meetings folder was explicitly enabled: dated meetings
		// go to meetings/YYYY/Month. A date is never invented.
		date, valid := found.meetingDate()
		if !valid {
			return review(ReasonMissingDate, "This meeting has no valid date, so it cannot be filed by month.", chosen.ID)
		}
		outcome.folder = pathkeys.Join(meetings, date.Format("2006"), date.Format("January"))
		outcome.meeting = true
	}
	outcome.place = chosen.DisplayName
	if outcome.meeting {
		outcome.place = strings.ReplaceAll(outcome.folder, "/", " / ")
	}
	if code, reason := destinationProblem(current, outcome, name); code != "" {
		problem := review(code, reason, chosen.ID)
		problem.folder, problem.place = outcome.folder, outcome.place
		return problem
	}
	return outcome
}

func plural(count int) string {
	words := map[int]string{2: "Two", 3: "Three", 4: "Four", 5: "Five"}
	if word, known := words[count]; known {
		return word
	}
	return "Several"
}

func keys(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for identifier := range set {
		list = append(list, identifier)
	}
	sort.Strings(list)
	return list
}

// byPath matches a configured relative project path.
func byPath(current *session.Session, projects []domain.Project, projectPath string) map[string]bool {
	set := map[string]bool{}
	if pathkeys.Escapes(projectPath) {
		return set
	}
	wanted := current.Key(strings.TrimSuffix(projectPath, "/"))
	for _, project := range projects {
		if project.RootPath != "" && current.Key(project.RootPath) == wanted {
			set[project.ID] = true
		}
	}
	return set
}

// byName resolves a reference written as a homepage link, a display name
// or an alias. Brackets, the label after "|", the optional homepage
// extension, whitespace, case and Unicode form are normalised. A supplied
// company narrows the candidates; it never selects a project alone.
func byName(current *session.Session, projects []domain.Project, reference string, companyKeys map[string]bool) (map[string]bool, string) {
	target := strings.TrimSpace(reference)
	target = strings.TrimSuffix(strings.TrimPrefix(target, "[["), "]]")
	if index := strings.IndexAny(target, "|#"); index >= 0 {
		target = target[:index]
	}
	target = strings.TrimSpace(target)
	label := target
	set := map[string]bool{}
	if strings.Contains(target, "/") {
		// A homepage link: the folder of the homepage is the project.
		folder := strings.TrimSuffix(target, ".md")
		if homepageStems[strings.ToLower(pathkeys.Base(folder))] {
			folder = pathkeys.Parent(pathkeys.Normalize(folder))
		}
		label = pathkeys.Base(folder)
		if matched := byPath(current, projects, folder); len(matched) > 0 {
			return matched, label
		}
		// A stale or unmapped path is not guessed from its last element.
		return set, label
	}
	wanted := pathkeys.NameKey(strings.TrimSuffix(target, ".md"))
	if wanted == "" {
		return set, label
	}
	for _, project := range projects {
		matched := pathkeys.NameKey(project.DisplayName) == wanted
		for _, alias := range project.Aliases {
			matched = matched || pathkeys.NameKey(alias) == wanted
		}
		if matched {
			set[project.ID] = true
		}
	}
	if len(set) > 1 && len(companyKeys) > 0 {
		narrowed := map[string]bool{}
		for _, project := range projects {
			if set[project.ID] && project.Company != nil && companyKeys[project.Company.OrgKey] {
				narrowed[project.ID] = true
			}
		}
		if len(narrowed) > 0 {
			return narrowed, label
		}
	}
	return set, label
}

// destinationProblem checks that the destination can take the file: it
// must be there and writable, and hold no file of the same name.
func destinationProblem(current *session.Session, outcome decision, name string) (string, string) {
	if !current.Rules().Eligible(outcome.folder, true) || !current.Rules().Eligible(pathkeys.Join(outcome.folder, name), false) {
		return ReasonDestinationGone, "The destination folder is hidden by the dossier rules."
	}
	absolute, information, err := current.Locate(outcome.folder)
	if err != nil {
		if outcome.meeting && failures.Is(err, failures.KindNotFound) {
			// The month folder is created when the file is moved.
			return "", ""
		}
		return ReasonDestinationGone, "The folder of \"" + outcome.project.DisplayName + "\" is not available right now."
	}
	if !information.IsDir() || !atomicfile.MayWrite(absolute) {
		return ReasonDestinationGone, "The folder of \"" + outcome.project.DisplayName + "\" cannot be written."
	}
	if taken := sameName(absolute, name); taken != "" {
		return ReasonNameCollision, "\"" + taken + "\" already exists in \"" + outcome.place + "\"."
	}
	return "", ""
}

// sameName returns the entry of a folder with the same name after case and
// Unicode comparison.
func sameName(absoluteFolder string, name string) string {
	entries, err := os.ReadDir(absoluteFolder)
	if err != nil {
		return ""
	}
	wanted := pathkeys.NameKey(name)
	for _, entry := range entries {
		if pathkeys.NameKey(entry.Name()) == wanted {
			return entry.Name()
		}
	}
	return ""
}
