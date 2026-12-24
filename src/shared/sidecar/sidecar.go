// Package sidecar reads and writes "_.md", the file that carries the
// properties of a project in its root folder and in every folder below it.
// It implements the metadata contract: the managed fields, their validation,
// round-trip edits that leave unknown keys alone, and the import of legacy
// frontmatter from a project homepage.
package sidecar

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"

	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
)

// SchemaVersion is the version of the contract this build writes.
const SchemaVersion = 1

// Names of the managed fields, in the order they are written.
const (
	// FieldSchema is the on-disk key of the file format. It keeps the name the
	// earlier version wrote, so existing project files are still recognized.
	FieldSchema    = "notebook_schema"
	FieldProjectID = "project_id"
	FieldProject   = "project"
	FieldOrg       = "org"
	FieldPersonal  = "personal"
	FieldStatus    = "status"
	FieldPriority  = "priority"
	FieldTags      = "tags"
	FieldColor     = "color"
	FieldIcon      = "icon"
	FieldAliases   = "aliases"
	FieldTicket    = "ticket"
	FieldRepo      = "repo"
	FieldCustom    = "custom"
	// FieldConfluence is the key of the project's Confluence space.
	FieldConfluence = "confluence_space"
)

// ManagedFields are the keys the app owns in a sidecar. Every other key is
// local to the file and never touched.
var ManagedFields = []string{
	FieldSchema, FieldProjectID, FieldProject, FieldOrg, FieldPersonal, FieldStatus, FieldPriority,
	FieldTags, FieldColor, FieldIcon, FieldAliases, FieldTicket, FieldRepo, FieldConfluence, FieldCustom,
}

// Statuses and priorities of the contract.
var (
	Statuses   = []string{"potential", "active", "on-hold", "done", "archived"}
	Priorities = []string{"high", "medium", "low"}
)

// DefaultStatus is the status of a new project.
const DefaultStatus = "active"

// LegacyStatusField keeps a status the contract does not know, for review.
const LegacyStatusField = "legacy_status"

// Errors a caller reacts to by cause.
var (
	// ErrUnmanaged tells the file has no notebook_schema: it was not written
	// by the app and needs a merge preview before adoption.
	ErrUnmanaged = errors.New("this _.md file is not managed by Dossier")
	// ErrUnsupportedSchema tells the file was written by a newer contract.
	ErrUnsupportedSchema = errors.New("this _.md file uses a newer metadata schema")
	// ErrInvalid tells a managed field has a value the contract refuses.
	ErrInvalid = errors.New("this _.md file has invalid project properties")
)

// Properties are the managed fields of a sidecar.
type Properties struct {
	Schema     int            `json:"schema"`
	ProjectID  string         `json:"projectId"`
	Project    string         `json:"project"`
	OrgKey     string         `json:"orgKey"`
	Personal   bool           `json:"personal"`
	Status     string         `json:"status"`
	Priority   string         `json:"priority"`
	Tags       []string       `json:"tags"`
	Color      string         `json:"color"`
	Icon       string         `json:"icon"`
	Aliases    []string       `json:"aliases"`
	Ticket     string         `json:"ticket"`
	Repo       string         `json:"repo"`
	Confluence string         `json:"confluence"`
	Custom     map[string]any `json:"custom"`
}

var (
	colorPattern  = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	orgKeyPattern = regexp.MustCompile(`[^a-z0-9]+`)
)

// ValidColor reports whether text is an RGB hex colour such as "#087565".
func ValidColor(text string) bool {
	return colorPattern.MatchString(text)
}

// TagKey normalises a tag label into its stored key: no leading "#", NFC,
// case folded, inner whitespace turned into hyphens.
func TagKey(label string) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(label), "#@")
	return strings.ReplaceAll(pathkeys.NameKey(trimmed), " ", "-")
}

// OrgKey turns an entity name into the stable slug used in org links.
func OrgKey(name string) string {
	return strings.Trim(orgKeyPattern.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
}

// OrgKeyFromLink reads the key out of an org value: "[[ppfa]]",
// "[[orgs/ppfa|PPFA]]" or a bare "ppfa".
func OrgKeyFromLink(value string) string {
	target := strings.TrimSpace(value)
	target = strings.TrimSuffix(strings.TrimPrefix(target, "[["), "]]")
	if index := strings.IndexAny(target, "|#"); index >= 0 {
		target = target[:index]
	}
	target = strings.TrimSuffix(pathkeys.Base(strings.TrimSpace(target)), ".md")
	return OrgKey(target)
}

// Normalize cleans the lists and defaults of properties before they are
// validated or written: distinct tags as keys, distinct aliases, default
// status and schema.
func (properties Properties) Normalize() Properties {
	properties.Schema = SchemaVersion
	properties.Project = strings.TrimSpace(properties.Project)
	properties.OrgKey = OrgKey(properties.OrgKey)
	properties.Status = strings.ToLower(strings.TrimSpace(properties.Status))
	if properties.Status == "" {
		properties.Status = DefaultStatus
	}
	properties.Priority = strings.ToLower(strings.TrimSpace(properties.Priority))
	properties.Ticket = strings.TrimSpace(properties.Ticket)
	properties.Repo = strings.TrimSpace(properties.Repo)
	properties.Confluence = strings.TrimSpace(properties.Confluence)
	properties.Icon = strings.TrimSpace(properties.Icon)
	properties.Color = strings.TrimSpace(properties.Color)

	tags, seenTags := []string{}, map[string]bool{}
	for _, tag := range properties.Tags {
		if key := TagKey(tag); key != "" && !seenTags[key] {
			seenTags[key] = true
			tags = append(tags, key)
		}
	}
	properties.Tags = tags

	aliases, seenAliases := []string{}, map[string]bool{}
	for _, alias := range properties.Aliases {
		trimmed := strings.TrimSpace(alias)
		if key := pathkeys.NameKey(trimmed); key != "" && !seenAliases[key] {
			seenAliases[key] = true
			aliases = append(aliases, trimmed)
		}
	}
	properties.Aliases = aliases
	if properties.Custom == nil {
		properties.Custom = map[string]any{}
	}
	return properties
}

// Validate checks normalized properties against the contract.
func (properties Properties) Validate() error {
	if _, err := uuid.Parse(properties.ProjectID); err != nil {
		return fmt.Errorf("%w: project_id is not a UUID", ErrInvalid)
	}
	if properties.Project == "" {
		return fmt.Errorf("%w: project needs a display name", ErrInvalid)
	}
	if !contains(Statuses, properties.Status) {
		return fmt.Errorf("%w: status %q is not one of %s", ErrInvalid, properties.Status, strings.Join(Statuses, ", "))
	}
	if properties.Priority != "" && !contains(Priorities, properties.Priority) {
		return fmt.Errorf("%w: priority %q is not high, medium or low", ErrInvalid, properties.Priority)
	}
	if properties.Color != "" && !ValidColor(properties.Color) {
		return fmt.Errorf("%w: color must look like #087565", ErrInvalid)
	}
	for name, value := range properties.Custom {
		if contains(ManagedFields, name) {
			return fmt.Errorf("%w: %q is a built-in property name", ErrInvalid, name)
		}
		if !customValueAllowed(value) {
			return fmt.Errorf("%w: custom property %q must be text, a number, a date, yes/no or a list of text", ErrInvalid, name)
		}
	}
	return nil
}

func customValueAllowed(value any) bool {
	switch typed := value.(type) {
	case nil, string, bool, int, int64, float64, uint64:
		return true
	case []any:
		for _, item := range typed {
			if _, isText := item.(string); !isText {
				return false
			}
		}
		return true
	case []string:
		return true
	default:
		// yaml decodes dates as time.Time; fmt keeps that out of the import list.
		return fmt.Sprintf("%T", value) == "time.Time"
	}
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// Parse reads the managed fields of a sidecar. The document is returned
// too, so the caller can rewrite the file around its unknown keys.
func Parse(content []byte) (Properties, *frontmatter.Document, error) {
	document, err := frontmatter.Parse(content)
	if err != nil {
		return Properties{}, nil, err
	}
	schemaValue, managed := document.Value(FieldSchema)
	if !managed {
		return Properties{}, document, ErrUnmanaged
	}
	schema, isNumber := toInt(schemaValue)
	if !isNumber || schema < 1 {
		return Properties{}, document, fmt.Errorf("%w: notebook_schema must be a positive number", ErrInvalid)
	}
	if schema > SchemaVersion {
		return Properties{}, document, ErrUnsupportedSchema
	}
	// A list of several values is not a status: it is refused instead of
	// read as the default, which the next write would then save over it.
	for _, field := range []string{FieldStatus, FieldPriority} {
		if value, found := document.Value(field); found {
			if items, isList := value.([]any); isList && len(items) != 1 {
				return Properties{}, document, fmt.Errorf("%w: %s must be a single value", ErrInvalid, field)
			}
		}
	}
	properties := read(document)
	properties.Schema = schema
	personal, hasPersonal := document.Value(FieldPersonal)
	if _, isBoolean := personal.(bool); !hasPersonal || !isBoolean {
		return Properties{}, document, fmt.Errorf("%w: personal must be true or false", ErrInvalid)
	}
	normalized := properties.Normalize()
	normalized.Schema = schema
	if err := normalized.Validate(); err != nil {
		return Properties{}, document, err
	}
	return normalized, document, nil
}

// read decodes the fields without validating them.
func read(document *frontmatter.Document) Properties {
	properties := Properties{Custom: map[string]any{}}
	properties.ProjectID = text(document, FieldProjectID)
	properties.Project = text(document, FieldProject)
	properties.OrgKey = OrgKeyFromLink(text(document, FieldOrg))
	if value, found := document.Value(FieldPersonal); found {
		properties.Personal, _ = value.(bool)
	}
	properties.Status = scalarText(document, FieldStatus)
	properties.Priority = scalarText(document, FieldPriority)
	properties.Tags = list(document, FieldTags)
	properties.Color = text(document, FieldColor)
	properties.Icon = text(document, FieldIcon)
	properties.Aliases = list(document, FieldAliases)
	properties.Ticket = text(document, FieldTicket)
	properties.Repo = text(document, FieldRepo)
	properties.Confluence = text(document, FieldConfluence)
	if value, found := document.Value(FieldCustom); found {
		if custom, isMap := value.(map[string]any); isMap {
			properties.Custom = custom
		}
	}
	return properties
}

func text(document *frontmatter.Document, key string) string {
	value, found := document.Value(key)
	if !found || value == nil {
		return ""
	}
	if typed, isText := value.(string); isText {
		return strings.TrimSpace(typed)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// scalarText reads a scalar that legacy notes store as a one-element list.
func scalarText(document *frontmatter.Document, key string) string {
	value, found := document.Value(key)
	if !found || value == nil {
		return ""
	}
	if items, isList := value.([]any); isList {
		if len(items) != 1 {
			return ""
		}
		value = items[0]
	}
	return strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
}

func list(document *frontmatter.Document, key string) []string {
	value, found := document.Value(key)
	if !found || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			if item != nil {
				items = append(items, strings.TrimSpace(fmt.Sprint(item)))
			}
		}
		return items
	case string:
		// "a, b" written on one line.
		var items []string
		for _, item := range strings.Split(typed, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				items = append(items, trimmed)
			}
		}
		return items
	}
	return nil
}

func toInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case uint64:
		return int(typed), true
	case float64:
		return int(typed), typed == float64(int(typed))
	}
	return 0, false
}

// Render returns the bytes of a new sidecar.
func Render(properties Properties) ([]byte, error) {
	return Apply(nil, properties)
}

// Apply writes the managed fields into an existing sidecar and returns the
// new bytes. Removed optional fields are deleted; unknown keys, comments,
// the newline convention and the body stay as they are.
func Apply(content []byte, properties Properties) ([]byte, error) {
	normalized := properties.Normalize()
	if err := normalized.Validate(); err != nil {
		return nil, err
	}
	document, err := frontmatter.Parse(content)
	if err != nil {
		return nil, err
	}
	if err := write(document, normalized); err != nil {
		return nil, err
	}
	return document.Bytes()
}

func write(document *frontmatter.Document, properties Properties) error {
	steps := []struct {
		key     string
		value   any
		present bool
	}{
		{FieldSchema, properties.Schema, true},
		{FieldProjectID, frontmatter.Quoted(properties.ProjectID), true},
		{FieldProject, frontmatter.Quoted(properties.Project), true},
		{FieldOrg, frontmatter.Quoted("[[" + properties.OrgKey + "]]"), properties.OrgKey != ""},
		{FieldPersonal, properties.Personal, true},
		{FieldStatus, properties.Status, true},
		{FieldPriority, properties.Priority, properties.Priority != ""},
		{FieldTags, properties.Tags, len(properties.Tags) > 0},
		{FieldColor, frontmatter.Quoted(properties.Color), properties.Color != ""},
		{FieldIcon, frontmatter.Quoted(properties.Icon), properties.Icon != ""},
		{FieldAliases, quotedList(properties.Aliases), len(properties.Aliases) > 0},
		{FieldTicket, frontmatter.Quoted(properties.Ticket), properties.Ticket != ""},
		{FieldRepo, frontmatter.Quoted(properties.Repo), properties.Repo != ""},
		{FieldConfluence, frontmatter.Quoted(properties.Confluence), properties.Confluence != ""},
		{FieldCustom, sortedCustom(properties.Custom), len(properties.Custom) > 0},
	}
	for _, step := range steps {
		if !step.present {
			document.Delete(step.key)
			continue
		}
		if err := document.Set(step.key, step.value); err != nil {
			return err
		}
	}
	return nil
}

func quotedList(values []string) []frontmatter.Quoted {
	quoted := make([]frontmatter.Quoted, len(values))
	for index, value := range values {
		quoted[index] = frontmatter.Quoted(value)
	}
	return quoted
}

// sortedCustom is the custom map; yaml writes map keys sorted.
func sortedCustom(custom map[string]any) map[string]any {
	return custom
}

// Equal reports whether two sets of managed fields are the same.
func Equal(first Properties, second Properties) bool {
	return len(Delta(first, second)) == 0
}

// Delta names the managed fields that differ between two property sets.
func Delta(before Properties, after Properties) []string {
	before, after = before.Normalize(), after.Normalize()
	var changed []string
	compare := func(field string, same bool) {
		if !same {
			changed = append(changed, field)
		}
	}
	compare(FieldProjectID, before.ProjectID == after.ProjectID)
	compare(FieldProject, before.Project == after.Project)
	compare(FieldOrg, before.OrgKey == after.OrgKey)
	compare(FieldPersonal, before.Personal == after.Personal)
	compare(FieldStatus, before.Status == after.Status)
	compare(FieldPriority, before.Priority == after.Priority)
	compare(FieldTags, sameList(before.Tags, after.Tags))
	compare(FieldColor, strings.EqualFold(before.Color, after.Color))
	compare(FieldIcon, before.Icon == after.Icon)
	compare(FieldAliases, sameList(before.Aliases, after.Aliases))
	compare(FieldTicket, before.Ticket == after.Ticket)
	compare(FieldRepo, before.Repo == after.Repo)
	compare(FieldConfluence, before.Confluence == after.Confluence)
	compare(FieldCustom, sameCustom(before.Custom, after.Custom))
	return changed
}

func sameList(first []string, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

func sameCustom(first map[string]any, second map[string]any) bool {
	if len(first) != len(second) {
		return false
	}
	keys := make([]string, 0, len(first))
	for key := range first {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		other, found := second[key]
		if !found || customText(first[key]) != customText(other) {
			return false
		}
	}
	return true
}

// customText renders a custom value for comparison. A number reads the same
// whether YAML or JSON decoded it; a list is compared item by item, so
// ["a b"] is neither ["a", "b"] nor the text "[a b]".
func customText(value any) string {
	var items []string
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			items = append(items, fmt.Sprint(item))
		}
	case []string:
		items = typed
	default:
		return "value:" + fmt.Sprint(value)
	}
	return "list:" + fmt.Sprintf("%q", items)
}
