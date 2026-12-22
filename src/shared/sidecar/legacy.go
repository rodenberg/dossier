package sidecar

import (
	"fmt"
	"strings"

	"dossier/src/shared/frontmatter"
)

// Conversion describes one legacy value and what adoption makes of it, so
// the setup preview can show every change before anything is written.
type Conversion struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	// Review tells the value was not understood and is kept for a person
	// to look at instead of being guessed.
	Review bool `json:"review"`
}

// statusSpellings maps the spellings found in older notes to the contract.
var statusSpellings = map[string]string{
	"potential": "potential", "backlog": "potential", "idea": "potential",
	"active": "active", "in progress": "active", "in-progress": "active", "current": "active",
	"on-hold": "on-hold", "on hold": "on-hold", "onhold": "on-hold", "paused": "on-hold", "blocked": "on-hold",
	"done": "done", "complete": "done", "completed": "done", "finished": "done",
	"archived": "archived", "archive": "archived",
}

// legacyListFields are names older notes used for the same list.
var legacyTagFields = []string{"tags", "tag"}

// environmentFields are legacy keys that point at env files or variables.
// They are opaque: never read, copied, interpolated or executed.
var environmentFields = []string{"env", "env_file", "environment"}

// Legacy reads project properties out of the frontmatter of a project
// homepage written before the app existed. It never infers an entity from a
// ticket prefix and never applies the new-project default: a missing org
// stays unassigned. The note itself is not modified.
func Legacy(homepage []byte) (Properties, []Conversion, error) {
	document, err := frontmatter.Parse(homepage)
	if err != nil {
		return Properties{}, nil, err
	}
	properties := Properties{Custom: map[string]any{}}
	var conversions []Conversion
	if !document.Found {
		return properties, nil, nil
	}

	if raw, found := document.Value(FieldOrg); found && raw != nil {
		key := OrgKeyFromLink(fmt.Sprint(raw))
		properties.OrgKey = key
		switch {
		case key != "":
			conversions = append(conversions, Conversion{Field: FieldOrg, From: fmt.Sprint(raw), To: "[[" + key + "]]"})
		case strings.TrimSpace(fmt.Sprint(raw)) != "":
			// A value without a usable key stays unassigned, for review.
			conversions = append(conversions, Conversion{Field: FieldOrg, From: describe(raw), To: "", Review: true})
		}
	}
	if value, found := document.Value(FieldPersonal); found {
		properties.Personal, _ = value.(bool)
	}

	if raw, found := document.Value(FieldStatus); found && raw != nil {
		spelled := scalarText(document, FieldStatus)
		status, known := statusSpellings[spelled]
		switch {
		case known:
			properties.Status = status
			if describe(raw) != status {
				conversions = append(conversions, Conversion{Field: FieldStatus, From: describe(raw), To: status})
			}
		default:
			// Unknown or multi-valued: kept for review, never guessed.
			properties.Custom[LegacyStatusField] = describe(raw)
			conversions = append(conversions, Conversion{Field: FieldStatus, From: describe(raw), To: DefaultStatus, Review: true})
		}
	}
	if raw, found := document.Value(FieldPriority); found && raw != nil {
		priority := scalarText(document, FieldPriority)
		if contains(Priorities, priority) {
			properties.Priority = priority
			if describe(raw) != priority {
				conversions = append(conversions, Conversion{Field: FieldPriority, From: describe(raw), To: priority})
			}
		} else {
			conversions = append(conversions, Conversion{Field: FieldPriority, From: describe(raw), To: "", Review: true})
		}
	}
	for _, field := range legacyTagFields {
		for _, tag := range list(document, field) {
			properties.Tags = append(properties.Tags, tag)
		}
	}
	properties.Aliases = append(list(document, FieldAliases), list(document, "alias")...)
	properties.Ticket = text(document, FieldTicket)
	properties.Repo = text(document, FieldRepo)
	properties.Confluence = text(document, FieldConfluence)
	if color := text(document, FieldColor); ValidColor(color) {
		properties.Color = color
	}
	for _, key := range environmentFields {
		if _, found := document.Value(key); found {
			conversions = append(conversions, Conversion{Field: key, From: "(left in the note)", To: "(not imported)"})
		}
	}
	return properties, conversions, nil
}

// describe renders a YAML value on one line for a preview.
func describe(value any) string {
	if items, isList := value.([]any); isList {
		parts := make([]string, len(items))
		for index, item := range items {
			parts[index] = fmt.Sprint(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// IsOrgNote reports whether the frontmatter of a note marks it as an org
// note ("type: org"), which setup offers to import as an entity.
func IsOrgNote(content []byte) bool {
	document, err := frontmatter.Parse(content)
	if err != nil || !document.Found {
		return false
	}
	return strings.EqualFold(scalarText(document, "type"), "org")
}
