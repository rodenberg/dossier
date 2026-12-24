package intake

import (
	"dossier/src/shared/llm"
	"regexp"
	"slices"
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Kinds of processing rules. Meetings and activity digests have no rule: the
// capture inbox always processes them.
const (
	// KindScript runs a program of the user.
	KindScript = "script"
	// KindInstructions asks an agent to follow written instructions.
	KindInstructions = "instructions"
)

const rulesKey = "inbox.rules"

// Rule matches inbox files to the way they are processed. Rules can run
// programs, so they are kept on this device and never travel with the
// dossier.
type Rule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Pattern is a glob such as "inbox/meetings/*.json"; "**" spans folders.
	Pattern      string `json:"pattern"`
	Kind         string `json:"kind"`
	Command      string `json:"command"`
	Instructions string `json:"instructions"`
	// Destination is the folder files go to; empty follows the project.
	Destination string `json:"destination"`
	Enabled     bool   `json:"enabled"`
	// choice is the model instructions rules ask.
	choice llm.Choice
}

// SetDevice wires the preferences of this device, where the rules live.
//
//wails:ignore
func (service *Service) SetDevice(device *preferences.DeviceStore) {
	service.device = device
}

// Rules lists the processing rules of the open dossier on this device.
func (service *Service) Rules() ([]Rule, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return service.rulesOf(current), nil
}

func (service *Service) rulesOf(current *session.Session) []Rule {
	rules := []Rule{}
	if service.device != nil {
		preferences.JSON(service.device.For(current.WorkspaceID), rulesKey, &rules)
	}
	// A meeting rule saved by an earlier version is superseded by the capture
	// inbox.
	return slices.DeleteFunc(rules, func(rule Rule) bool { return rule.Kind == "meeting" })
}

// SaveRules replaces the processing rules. The first enabled rule that
// matches a file processes it.
func (service *Service) SaveRules(mutation domain.Mutation, rules []Rule) ([]Rule, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if service.device == nil {
		return nil, failures.New(failures.KindUnavailable, "Rules cannot be saved on this device.")
	}
	saved := make([]Rule, 0, len(rules))
	for _, rule := range rules {
		rule.Name, rule.Pattern = strings.TrimSpace(rule.Name), strings.TrimSpace(rule.Pattern)
		rule.Command, rule.Instructions = strings.TrimSpace(rule.Command), strings.TrimSpace(rule.Instructions)
		if problem := ruleProblem(current, rule); problem != "" {
			return nil, failures.New(failures.KindConflict, problem)
		}
		rule.Destination = pathkeys.Normalize(strings.TrimSpace(rule.Destination))
		if rule.ID == "" {
			rule.ID = domain.NewIdentifier()
		}
		saved = append(saved, rule)
	}
	if err := preferences.SetJSON(service.device.For(current.WorkspaceID), rulesKey, saved); err != nil {
		return nil, err
	}
	service.Notify(current)
	service.changed()
	return saved, nil
}

func ruleProblem(current *session.Session, rule Rule) string {
	label := "\"" + rule.Name + "\": "
	switch {
	case rule.Name == "":
		return "Every rule needs a name."
	case rule.Pattern == "":
		return label + "give a file pattern, such as inbox/meetings/*.json."
	case rule.Kind != KindScript && rule.Kind != KindInstructions:
		return label + "choose how to process the file."
	case rule.Kind == KindScript && rule.Command == "":
		return label + "give the path of the script."
	case rule.Kind == KindInstructions && rule.Instructions == "":
		return label + "write the instructions."
	}
	if rule.Command != "" {
		if _, err := checkCommand(current.Root, rule.Command); err != nil {
			return label + err.Error() + "."
		}
	}
	if destination := strings.TrimSpace(rule.Destination); destination != "" &&
		(pathkeys.Escapes(destination) || !current.Rules().Eligible(pathkeys.Normalize(destination), true)) {
		return label + "files cannot be filed in that destination folder."
	}
	return ""
}

// matchRule returns the first enabled rule whose pattern matches the path,
// written from the dossier root or from the inbox.
func matchRule(rules []Rule, inbox string, relativePath string) (Rule, bool) {
	within := strings.TrimPrefix(relativePath, inbox+"/")
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		expression := globExpression(rule.Pattern)
		if expression.MatchString(relativePath) || expression.MatchString(within) {
			return rule, true
		}
	}
	return Rule{}, false
}

func globExpression(pattern string) *regexp.Regexp {
	quoted := regexp.QuoteMeta(strings.TrimPrefix(pattern, "/"))
	replaced := strings.NewReplacer(`\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(quoted)
	return regexp.MustCompile(`(?i)^` + replaced + `$`)
}
