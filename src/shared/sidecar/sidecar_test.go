package sidecar

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"dossier/src/shared/frontmatter"
)

const exampleProjectID = "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55"

// contractExample is the sidecar of the metadata contract, as the plan
// writes it.
const contractExample = `---
notebook_schema: 1
project_id: "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55"
project: "Annual planning"
org: "[[ppfa]]"
personal: false
status: active
priority: high
tags:
  - finance
  - reporting
color: "#087565"
aliases:
  - "Annual plan"
ticket: "EXAMPLE-42"
repo: "~/Work/example"
custom:
  fiscal_year: 2027
---
`

func exampleProperties() Properties {
	return Properties{
		Schema:    SchemaVersion,
		ProjectID: exampleProjectID,
		Project:   "Annual planning",
		OrgKey:    "ppfa",
		Personal:  false,
		Status:    "active",
		Priority:  "high",
		Tags:      []string{"finance", "reporting"},
		Color:     "#087565",
		Aliases:   []string{"Annual plan"},
		Ticket:    "EXAMPLE-42",
		Repo:      "~/Work/example",
		Custom:    map[string]any{"fiscal_year": 2027},
	}
}

// minimal is the smallest valid set of properties.
func minimalProperties() Properties {
	return Properties{ProjectID: exampleProjectID, Project: "Annual planning"}
}

func mustRender(t *testing.T, properties Properties) string {
	t.Helper()
	rendered, err := Render(properties)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return string(rendered)
}

func mustApply(t *testing.T, content string, properties Properties) string {
	t.Helper()
	applied, err := Apply([]byte(content), properties)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return string(applied)
}

func mustParse(t *testing.T, content string) Properties {
	t.Helper()
	properties, document, err := Parse([]byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if document == nil {
		t.Fatal("Parse gave no document")
	}
	return properties
}

func TestRenderMatchesContract(t *testing.T) {
	if rendered := mustRender(t, exampleProperties()); rendered != contractExample {
		t.Errorf("rendered\n%s\nwant\n%s", rendered, contractExample)
	}

	// Optional fields that are not set are left out; the required ones and
	// the defaults are written.
	const minimal = `---
notebook_schema: 1
project_id: "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55"
project: "Annual planning"
personal: false
status: active
---
`
	if rendered := mustRender(t, minimalProperties()); rendered != minimal {
		t.Errorf("rendered\n%s\nwant\n%s", rendered, minimal)
	}

	// An icon is written after the colour, a personal project as true.
	withIcon := minimalProperties()
	withIcon.Personal, withIcon.Icon, withIcon.Color = true, "asset-7f3a", "#AABBCC"
	rendered := mustRender(t, withIcon)
	for _, line := range []string{"personal: true\n", "color: \"#AABBCC\"\nicon: \"asset-7f3a\"\n"} {
		if !strings.Contains(rendered, line) {
			t.Errorf("the sidecar lacks %q:\n%s", line, rendered)
		}
	}

	// The key order of a new sidecar is the order of the contract.
	full := exampleProperties()
	full.Icon, full.Confluence = "asset-7f3a", "ENG"
	_, document, err := Parse([]byte(mustRender(t, full)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(document.Keys(), ManagedFields) {
		t.Errorf("keys = %v, want %v", document.Keys(), ManagedFields)
	}
}

func TestRenderNormalizesBeforeWriting(t *testing.T) {
	properties := Properties{
		ProjectID: exampleProjectID,
		Project:   "  Annual planning  ",
		OrgKey:    "PPFA",
		Status:    " Active ",
		Priority:  "HIGH",
		Tags:      []string{"#Finance", "finance", " Reporting ", "", "Year End"},
		Aliases:   []string{"Annual plan", "annual  PLAN", " ", "AP"},
		Ticket:    " EXAMPLE-42 ",
	}
	parsed := mustParse(t, mustRender(t, properties))
	expected := Properties{
		Schema: SchemaVersion, ProjectID: exampleProjectID, Project: "Annual planning", OrgKey: "ppfa",
		Status: "active", Priority: "high", Tags: []string{"finance", "reporting", "year-end"},
		Aliases: []string{"Annual plan", "AP"}, Ticket: "EXAMPLE-42", Custom: map[string]any{},
	}
	if !reflect.DeepEqual(parsed, expected) {
		t.Errorf("parsed\n%+v\nwant\n%+v", parsed, expected)
	}
}

func TestRenderRefusesInvalidProperties(t *testing.T) {
	cases := map[string]func(*Properties){
		"no project identifier":      func(properties *Properties) { properties.ProjectID = "" },
		"identifier that is no UUID": func(properties *Properties) { properties.ProjectID = "annual-planning" },
		"no display name":            func(properties *Properties) { properties.Project = "   " },
		"unknown status":             func(properties *Properties) { properties.Status = "someday" },
		"unknown priority":           func(properties *Properties) { properties.Priority = "urgent" },
		"colour name":                func(properties *Properties) { properties.Color = "green" },
		"short colour":               func(properties *Properties) { properties.Color = "#0875" },
		"colour without hash":        func(properties *Properties) { properties.Color = "087565" },
		"custom built-in name":       func(properties *Properties) { properties.Custom = map[string]any{"status": "x"} },
		"custom nested mapping":      func(properties *Properties) { properties.Custom = map[string]any{"a": map[string]any{"b": 1}} },
		"custom list of numbers":     func(properties *Properties) { properties.Custom = map[string]any{"a": []any{1, 2}} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			properties := exampleProperties()
			change(&properties)
			rendered, err := Render(properties)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Render = %v, want ErrInvalid", err)
			}
			if rendered != nil {
				t.Errorf("an invalid sidecar was still rendered: %q", rendered)
			}
		})
	}
}

func TestParseReadsContractExample(t *testing.T) {
	properties, document, err := Parse([]byte(contractExample + "\nLocal notes for this folder.\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(properties, exampleProperties()) {
		t.Errorf("parsed\n%+v\nwant\n%+v", properties, exampleProperties())
	}
	if string(document.Body) != "\nLocal notes for this folder.\n" {
		t.Errorf("Body = %q", document.Body)
	}
}

func TestParseValidatesManagedFields(t *testing.T) {
	// edit replaces one line of the contract example, or removes it.
	edit := func(prefix string, replacement string) string {
		lines := strings.Split(contractExample, "\n")
		kept := make([]string, 0, len(lines))
		replaced := false
		for _, line := range lines {
			if strings.HasPrefix(line, prefix) {
				replaced = true
				if replacement != "" {
					kept = append(kept, replacement)
				}
				continue
			}
			kept = append(kept, line)
		}
		if !replaced {
			t.Fatalf("the example has no line starting with %q", prefix)
		}
		return strings.Join(kept, "\n")
	}

	invalid := []struct {
		name    string
		content string
	}{
		{"schema zero", edit("notebook_schema:", "notebook_schema: 0")},
		{"negative schema", edit("notebook_schema:", "notebook_schema: -1")},
		{"schema as text", edit("notebook_schema:", "notebook_schema: one")},
		{"fractional schema", edit("notebook_schema:", "notebook_schema: 1.5")},
		{"empty schema", edit("notebook_schema:", "notebook_schema:")},
		{"missing project identifier", edit("project_id:", "")},
		{"project identifier that is no UUID", edit("project_id:", `project_id: "annual-planning"`)},
		{"truncated project identifier", edit("project_id:", `project_id: "63ed93bc-1fa8-4f8c-89ef"`)},
		{"missing display name", edit("project:", "")},
		{"blank display name", edit("project:", `project: "   "`)},
		{"missing personal", edit("personal:", "")},
		{"personal as text", edit("personal:", `personal: "false"`)},
		{"personal as a word", edit("personal:", "personal: sometimes")},
		{"personal as a number", edit("personal:", "personal: 0")},
		{"empty personal", edit("personal:", "personal:")},
		{"unknown status", edit("status:", "status: someday")},
		{"two statuses", edit("status:", "status: [active, done]")},
		{"unknown priority", edit("priority:", "priority: urgent")},
		{"colour name", edit("color:", "color: green")},
		{"short colour", edit("color:", `color: "#087"`)},
		{"colour with a stray character", edit("color:", `color: "#08756G"`)},
		{"custom reuses a built-in name", edit("  fiscal_year:", "  status: done")},
		{"custom nested mapping", edit("  fiscal_year:", "  fiscal:\n    year: 2027")},
		{"custom list of mappings", edit("  fiscal_year:", "  years:\n    - a: 1")},
	}
	for _, testCase := range invalid {
		t.Run(testCase.name, func(t *testing.T) {
			properties, document, err := Parse([]byte(testCase.content))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Parse = %v, want ErrInvalid", err)
			}
			if !reflect.DeepEqual(properties, Properties{}) {
				t.Errorf("an invalid sidecar still gave properties: %+v", properties)
			}
			if document == nil {
				t.Error("the document is needed to show the file for repair")
			}
		})
	}

	valid := []struct {
		name    string
		content string
		check   func(*testing.T, Properties)
	}{
		{"no org is unassigned", edit("org:", ""), func(t *testing.T, properties Properties) {
			if properties.OrgKey != "" {
				t.Errorf("OrgKey = %q, want unassigned", properties.OrgKey)
			}
		}},
		{"org link with folder and label", edit("org:", `org: "[[orgs/ppfa|PPFA]]"`), func(t *testing.T, properties Properties) {
			if properties.OrgKey != "ppfa" {
				t.Errorf("OrgKey = %q, want ppfa", properties.OrgKey)
			}
		}},
		{"org link written without quotes", edit("org:", "org: [[ppfa]]"), func(t *testing.T, properties Properties) {
			if properties.OrgKey != "ppfa" {
				t.Errorf("OrgKey = %q, want ppfa", properties.OrgKey)
			}
		}},
		{"personal project", edit("personal:", "personal: true"), func(t *testing.T, properties Properties) {
			if !properties.Personal {
				t.Error("Personal = false")
			}
		}},
		{"missing status is the default", edit("status:", ""), func(t *testing.T, properties Properties) {
			if properties.Status != DefaultStatus {
				t.Errorf("Status = %q, want %q", properties.Status, DefaultStatus)
			}
		}},
		{"status in another case", edit("status:", "status: On-Hold"), func(t *testing.T, properties Properties) {
			if properties.Status != "on-hold" {
				t.Errorf("Status = %q, want on-hold", properties.Status)
			}
		}},
		{"status as a one-element list", edit("status:", "status: [done]"), func(t *testing.T, properties Properties) {
			if properties.Status != "done" {
				t.Errorf("Status = %q, want done", properties.Status)
			}
		}},
		{"no priority", edit("priority:", ""), func(t *testing.T, properties Properties) {
			if properties.Priority != "" {
				t.Errorf("Priority = %q, want none", properties.Priority)
			}
		}},
		{"priority as a one-element list", edit("priority:", "priority:\n  - Low"), func(t *testing.T, properties Properties) {
			if properties.Priority != "low" {
				t.Errorf("Priority = %q, want low", properties.Priority)
			}
		}},
		{"no colour", edit("color:", ""), func(t *testing.T, properties Properties) {
			if properties.Color != "" {
				t.Errorf("Color = %q, want none", properties.Color)
			}
		}},
		{"schema written as a float", edit("notebook_schema:", "notebook_schema: 1.0"), func(t *testing.T, properties Properties) {
			if properties.Schema != 1 {
				t.Errorf("Schema = %d, want 1", properties.Schema)
			}
		}},
		{"tags are distinct keys in order", edit("  - finance", "  - \"#Reporting\"\n  - Finance\n  - Year End"), func(t *testing.T, properties Properties) {
			if expected := []string{"reporting", "finance", "year-end"}; !reflect.DeepEqual(properties.Tags, expected) {
				t.Errorf("Tags = %v, want %v", properties.Tags, expected)
			}
		}},
		{"tags on one line", edit("  - finance", "  - reporting"), func(t *testing.T, properties Properties) {
			if expected := []string{"reporting"}; !reflect.DeepEqual(properties.Tags, expected) {
				t.Errorf("Tags = %v, want %v", properties.Tags, expected)
			}
		}},
		{"aliases are distinct and readable", edit("  - \"Annual plan\"", "  - \"Annual plan\"\n  - \"ANNUAL  plan\"\n  - \"AP 2027\""), func(t *testing.T, properties Properties) {
			if expected := []string{"Annual plan", "AP 2027"}; !reflect.DeepEqual(properties.Aliases, expected) {
				t.Errorf("Aliases = %v, want %v", properties.Aliases, expected)
			}
		}},
		{"custom scalar, date, boolean and list of text", edit("  fiscal_year:",
			"  fiscal_year: 2027\n  owner: Ron\n  billable: true\n  rate: 1.5\n  due: 2027-06-30\n  reviewers:\n    - alice\n    - bob"),
			func(t *testing.T, properties Properties) {
				if properties.Custom["fiscal_year"] != 2027 || properties.Custom["owner"] != "Ron" ||
					properties.Custom["billable"] != true || properties.Custom["rate"] != 1.5 {
					t.Errorf("Custom = %#v", properties.Custom)
				}
				if due, isDate := properties.Custom["due"].(time.Time); !isDate || due.Format("2006-01-02") != "2027-06-30" {
					t.Errorf("Custom[due] = %#v, want the date 2027-06-30", properties.Custom["due"])
				}
				if !reflect.DeepEqual(properties.Custom["reviewers"], []any{"alice", "bob"}) {
					t.Errorf("Custom[reviewers] = %#v", properties.Custom["reviewers"])
				}
			}},
		{"unknown keys are not managed", contractExample[:len(contractExample)-len("---\n")] + "owner: Ron\nlinked:\n  nested: true\n---\n",
			func(t *testing.T, properties Properties) {
				if !reflect.DeepEqual(properties, exampleProperties()) {
					t.Errorf("unknown keys changed the managed fields: %+v", properties)
				}
			}},
	}
	for _, testCase := range valid {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.check(t, mustParse(t, testCase.content))
		})
	}
}

func TestParseRejectsUnmanagedAndNewerSchema(t *testing.T) {
	t.Run("a hand-written file is unmanaged", func(t *testing.T) {
		const content = "---\nproject: \"Annual planning\"\nstatus: active\n---\nMy own notes.\n"
		properties, document, err := Parse([]byte(content))
		if !errors.Is(err, ErrUnmanaged) {
			t.Fatalf("Parse = %v, want ErrUnmanaged", err)
		}
		if !reflect.DeepEqual(properties, Properties{}) {
			t.Errorf("an unmanaged file gave properties: %+v", properties)
		}
		// The document is returned for the merge preview.
		if document == nil {
			t.Fatal("no document for the merge preview")
		}
		if value, _ := document.Value("project"); value != "Annual planning" {
			t.Errorf("the document does not hold the existing keys: %v", value)
		}
	})

	t.Run("a file without frontmatter is unmanaged", func(t *testing.T) {
		for _, content := range []string{"", "Just some text.\n", "---\n---\n"} {
			if _, _, err := Parse([]byte(content)); !errors.Is(err, ErrUnmanaged) {
				t.Errorf("Parse(%q) = %v, want ErrUnmanaged", content, err)
			}
		}
	})

	t.Run("a newer schema is refused, not downgraded", func(t *testing.T) {
		for _, schema := range []string{"2", "99", "2.0"} {
			content := strings.Replace(contractExample, "notebook_schema: 1", "notebook_schema: "+schema, 1)
			properties, document, err := Parse([]byte(content))
			if !errors.Is(err, ErrUnsupportedSchema) {
				t.Fatalf("schema %s: Parse = %v, want ErrUnsupportedSchema", schema, err)
			}
			if errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnmanaged) {
				t.Errorf("schema %s: a newer schema must be told apart from an invalid or unmanaged file", schema)
			}
			if !reflect.DeepEqual(properties, Properties{}) || document == nil {
				t.Errorf("schema %s: properties %+v, document %v", schema, properties, document)
			}
		}
		// A newer schema is reported even when a field this build would
		// refuse is in the file: the newer contract may allow it.
		content := strings.Replace(contractExample, "notebook_schema: 1", "notebook_schema: 2", 1)
		content = strings.Replace(content, "status: active", "status: blocked", 1)
		if _, _, err := Parse([]byte(content)); !errors.Is(err, ErrUnsupportedSchema) {
			t.Errorf("Parse = %v, want ErrUnsupportedSchema", err)
		}
	})

	t.Run("the current schema is accepted", func(t *testing.T) {
		if properties := mustParse(t, contractExample); properties.Schema != SchemaVersion {
			t.Errorf("Schema = %d, want %d", properties.Schema, SchemaVersion)
		}
	})

	t.Run("broken YAML stops the read", func(t *testing.T) {
		if _, _, err := Parse([]byte("---\nnotebook_schema: 1\ntags: [unclosed\n---\n")); !errors.Is(err, frontmatter.ErrInvalid) {
			t.Errorf("Parse = %v, want frontmatter.ErrInvalid", err)
		}
		duplicate := strings.Replace(contractExample, "status: active", "status: active\nproject_id: \"0b2f6a1e-3c8d-4d0f-9e55-1f2a3b4c5d6e\"", 1)
		if _, _, err := Parse([]byte(duplicate)); !errors.Is(err, frontmatter.ErrDuplicateKey) {
			t.Errorf("a second project_id gave %v, want frontmatter.ErrDuplicateKey", err)
		}
	})
}

func TestApplyKeepsUnknownKeysAndRemovesClearedFields(t *testing.T) {
	const original = `---
# Folder notes, edited by hand.
notebook_schema: 1
project_id: "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55"
project: "Annual planning"
org: "[[ppfa]]"
personal: false
status: active # reviewed in March
priority: high
owner: Ron
tags:
  - finance
  - reporting
color: "#087565"
aliases:
  - "Annual plan"
ticket: "EXAMPLE-42"
repo: "~/Work/example"
reviewers:
  - alice
  - bob
custom:
  fiscal_year: 2027
---

Local notes for this folder.

- [[Scope]] with a --- rule and trailing spaces.  
`
	changed := Properties{
		ProjectID: exampleProjectID,
		Project:   "Annual planning 2027",
		Personal:  true,
		Status:    "on-hold",
		Tags:      []string{"finance"},
		Repo:      "~/Work/example",
	}
	applied := mustApply(t, original, changed)
	const expected = `---
# Folder notes, edited by hand.
notebook_schema: 1
project_id: "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55"
project: "Annual planning 2027"
personal: true
status: on-hold # reviewed in March
owner: Ron
tags:
  - finance
repo: "~/Work/example"
reviewers:
  - alice
  - bob
---

Local notes for this folder.

- [[Scope]] with a --- rule and trailing spaces.  
`
	if applied != expected {
		t.Errorf("applied\n%s\nwant\n%s", applied, expected)
	}

	// The managed fields match what was applied, tag removal included.
	parsed := mustParse(t, applied)
	if differences := Delta(parsed, changed); len(differences) != 0 {
		t.Errorf("the sidecar differs from what was applied on %v", differences)
	}
	for _, cleared := range []string{"org:", "priority:", "color:", "aliases:", "ticket:", "custom:", "reporting"} {
		if strings.Contains(applied, cleared) {
			t.Errorf("the cleared field %q is still in the file", cleared)
		}
	}

	// Applying the same properties again writes nothing new.
	if again := mustApply(t, applied, changed); again != applied {
		t.Errorf("a second Apply changed the file:\n%s", again)
	}
}

func TestApplyIsStableOnItsOwnOutput(t *testing.T) {
	for name, properties := range map[string]Properties{"full": exampleProperties(), "minimal": minimalProperties()} {
		rendered := mustRender(t, properties)
		if applied := mustApply(t, rendered, properties); applied != rendered {
			t.Errorf("%s: Apply on a rendered sidecar changed it:\n%s", name, applied)
		}
		if parsed := mustParse(t, rendered); !Equal(parsed, properties) {
			t.Errorf("%s: the rendered sidecar reads back differently on %v", name, Delta(parsed, properties))
		}
	}
}

func TestApplyAddsBlockToUnmanagedFile(t *testing.T) {
	applied := mustApply(t, "Hand-written notes.\n", minimalProperties())
	if !strings.HasPrefix(applied, "---\nnotebook_schema: 1\n") || !strings.HasSuffix(applied, "---\nHand-written notes.\n") {
		t.Errorf("applied = %q", applied)
	}

	// Existing unmanaged keys stay; the managed ones are added or replaced.
	merged := mustApply(t, "---\nowner: Ron\nstatus: paused\n---\nNotes.\n", minimalProperties())
	parsed, document, err := Parse([]byte(merged))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Status != DefaultStatus {
		t.Errorf("Status = %q, want %q", parsed.Status, DefaultStatus)
	}
	if value, _ := document.Value("owner"); value != "Ron" {
		t.Errorf("the unknown key owner was lost: %v", value)
	}
	if string(document.Body) != "Notes.\n" {
		t.Errorf("Body = %q", document.Body)
	}
}

func TestApplyKeepsNewlineConvention(t *testing.T) {
	original := strings.ReplaceAll(contractExample+"Body line\n", "\n", "\r\n")
	changed := exampleProperties()
	changed.Status, changed.Tags = "done", []string{"finance", "reporting", "archive"}
	applied := mustApply(t, original, changed)
	if strings.Contains(strings.ReplaceAll(applied, "\r\n", ""), "\n") {
		t.Errorf("a bare line feed was written into a CRLF sidecar: %q", applied)
	}
	if !strings.HasSuffix(applied, "---\r\nBody line\r\n") {
		t.Errorf("the body or its newlines changed: %q", applied)
	}
	if parsed := mustParse(t, applied); !Equal(parsed, changed) {
		t.Errorf("the CRLF sidecar reads back differently on %v", Delta(parsed, changed))
	}
}

func TestApplyRefusesInvalidInput(t *testing.T) {
	invalid := exampleProperties()
	invalid.Status = "someday"
	if applied, err := Apply([]byte(contractExample), invalid); !errors.Is(err, ErrInvalid) || applied != nil {
		t.Errorf("Apply with an invalid status = %q, %v; want nothing and ErrInvalid", applied, err)
	}
	if applied, err := Apply([]byte("---\ntags: [unclosed\n---\n"), exampleProperties()); !errors.Is(err, frontmatter.ErrInvalid) || applied != nil {
		t.Errorf("Apply on broken YAML = %q, %v; want nothing and frontmatter.ErrInvalid", applied, err)
	}
	if applied, err := Apply([]byte("---\nstatus: a\nstatus: b\n---\n"), exampleProperties()); !errors.Is(err, frontmatter.ErrDuplicateKey) || applied != nil {
		t.Errorf("Apply on a repeated key = %q, %v; want nothing and frontmatter.ErrDuplicateKey", applied, err)
	}
}

func TestDeltaNamesChangedFields(t *testing.T) {
	cases := []struct {
		name     string
		change   func(*Properties)
		expected []string
	}{
		{"nothing", func(*Properties) {}, nil},
		{"project identifier", func(properties *Properties) { properties.ProjectID = "0b2f6a1e-3c8d-4d0f-9e55-1f2a3b4c5d6e" }, []string{FieldProjectID}},
		{"display name", func(properties *Properties) { properties.Project = "Annual planning 2027" }, []string{FieldProject}},
		{"entity", func(properties *Properties) { properties.OrgKey = "acme" }, []string{FieldOrg}},
		{"entity removed", func(properties *Properties) { properties.OrgKey = "" }, []string{FieldOrg}},
		{"personal", func(properties *Properties) { properties.Personal = true }, []string{FieldPersonal}},
		{"status", func(properties *Properties) { properties.Status = "done" }, []string{FieldStatus}},
		{"priority", func(properties *Properties) { properties.Priority = "low" }, []string{FieldPriority}},
		{"priority removed", func(properties *Properties) { properties.Priority = "" }, []string{FieldPriority}},
		{"tag added", func(properties *Properties) { properties.Tags = []string{"finance", "reporting", "archive"} }, []string{FieldTags}},
		{"tag removed", func(properties *Properties) { properties.Tags = []string{"finance"} }, []string{FieldTags}},
		{"every tag removed", func(properties *Properties) { properties.Tags = nil }, []string{FieldTags}},
		{"tags reordered", func(properties *Properties) { properties.Tags = []string{"reporting", "finance"} }, []string{FieldTags}},
		{"colour", func(properties *Properties) { properties.Color = "#112233" }, []string{FieldColor}},
		{"colour removed", func(properties *Properties) { properties.Color = "" }, []string{FieldColor}},
		{"icon", func(properties *Properties) { properties.Icon = "asset-7f3a" }, []string{FieldIcon}},
		{"alias added", func(properties *Properties) { properties.Aliases = []string{"Annual plan", "AP"} }, []string{FieldAliases}},
		{"alias respelled", func(properties *Properties) { properties.Aliases = []string{"Annual Plan"} }, []string{FieldAliases}},
		{"ticket", func(properties *Properties) { properties.Ticket = "EXAMPLE-43" }, []string{FieldTicket}},
		{"repository", func(properties *Properties) { properties.Repo = "~/Work/other" }, []string{FieldRepo}},
		{"custom value", func(properties *Properties) { properties.Custom = map[string]any{"fiscal_year": 2028} }, []string{FieldCustom}},
		{"custom key added", func(properties *Properties) {
			properties.Custom = map[string]any{"fiscal_year": 2027, "owner": "Ron"}
		}, []string{FieldCustom}},
		{"custom key renamed", func(properties *Properties) { properties.Custom = map[string]any{"year": 2027} }, []string{FieldCustom}},
		{"custom removed", func(properties *Properties) { properties.Custom = nil }, []string{FieldCustom}},
		{"several fields, in contract order", func(properties *Properties) {
			properties.Repo, properties.Status, properties.Tags, properties.Project = "", "archived", []string{"finance"}, "Renamed"
		}, []string{FieldProject, FieldStatus, FieldTags, FieldRepo}},

		// Differences that normalization removes are not changes.
		{"schema is not a managed difference", func(properties *Properties) { properties.Schema = 0 }, nil},
		{"tag spelling", func(properties *Properties) { properties.Tags = []string{"#Finance", " REPORTING "} }, nil},
		{"repeated tag", func(properties *Properties) { properties.Tags = []string{"finance", "reporting", "Finance"} }, nil},
		{"colour case", func(properties *Properties) { properties.Color = "#087565" }, nil},
		{"status case and spaces", func(properties *Properties) { properties.Status = " Active " }, nil},
		{"entity case", func(properties *Properties) { properties.OrgKey = "PPFA" }, nil},
		{"spaces around text", func(properties *Properties) {
			properties.Project, properties.Ticket, properties.Repo = " Annual planning ", " EXAMPLE-42", "~/Work/example "
		}, nil},
		{"repeated alias", func(properties *Properties) { properties.Aliases = []string{"Annual plan", "annual PLAN"} }, nil},
		{"number decoded from JSON", func(properties *Properties) { properties.Custom = map[string]any{"fiscal_year": float64(2027)} }, nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			before, after := exampleProperties(), exampleProperties()
			testCase.change(&after)
			if differences := Delta(before, after); !reflect.DeepEqual(differences, testCase.expected) {
				t.Errorf("Delta = %v, want %v", differences, testCase.expected)
			}
			// The same fields are named whichever side changed.
			if differences := Delta(after, before); !reflect.DeepEqual(differences, testCase.expected) {
				t.Errorf("reversed Delta = %v, want %v", differences, testCase.expected)
			}
			if equal := Equal(before, after); equal != (len(testCase.expected) == 0) {
				t.Errorf("Equal = %v with differences %v", equal, testCase.expected)
			}
		})
	}

	upper := exampleProperties()
	upper.Color = "#0875AB"
	lower := exampleProperties()
	lower.Color = "#0875ab"
	if !Equal(upper, lower) {
		t.Error("two spellings of one colour are a difference")
	}

	// Delta leaves its arguments alone.
	before := exampleProperties()
	before.Tags = []string{"#Finance", "Reporting"}
	Delta(before, exampleProperties())
	if !reflect.DeepEqual(before.Tags, []string{"#Finance", "Reporting"}) {
		t.Errorf("Delta rewrote the tags of its argument: %v", before.Tags)
	}
}

func TestDeltaComparesCustomListsByItem(t *testing.T) {
	withCustom := func(value any) Properties {
		properties := minimalProperties()
		properties.Custom = map[string]any{"reviewers": value}
		return properties
	}
	same := []struct {
		name   string
		first  any
		second any
	}{
		{"a list from YAML and one from the form", []any{"alice", "bob"}, []string{"alice", "bob"}},
		{"two lists from YAML", []any{"alice", "bob"}, []any{"alice", "bob"}},
		{"a number from YAML and one from JSON", 3, float64(3)},
	}
	for _, testCase := range same {
		if differences := Delta(withCustom(testCase.first), withCustom(testCase.second)); len(differences) != 0 {
			t.Errorf("%s: Delta = %v, want none", testCase.name, differences)
		}
	}
	different := []struct {
		name   string
		first  any
		second any
	}{
		{"one item split in two", []any{"alice bob"}, []any{"alice", "bob"}},
		{"one item split in two, from the form", []string{"alice bob"}, []string{"alice", "bob"}},
		{"a list and the text that prints like it", []any{"alice", "bob"}, "[alice bob]"},
		{"an item added", []any{"alice"}, []any{"alice", "bob"}},
		{"items reordered", []any{"alice", "bob"}, []any{"bob", "alice"}},
		{"an empty item added", []any{"alice"}, []any{"alice", ""}},
	}
	for _, testCase := range different {
		if differences := Delta(withCustom(testCase.first), withCustom(testCase.second)); !reflect.DeepEqual(differences, []string{FieldCustom}) {
			t.Errorf("%s: Delta = %v, want [%s]", testCase.name, differences, FieldCustom)
		}
	}
}

func TestLegacyFlattensListsAndKeepsUnknownStatus(t *testing.T) {
	t.Run("one-element lists become scalars", func(t *testing.T) {
		const homepage = `---
type: project
org: "[[orgs/ppfa|PPFA]]"
status: [Active]
priority:
  - High
tags: [Finance, "#reporting"]
tag: budget
aliases:
  - Annual plan
alias: AP
ticket: EXAMPLE-42
repo: ~/Work/example
color: "#087565"
personal: true
---
# Annual planning
`
		original := []byte(homepage)
		properties, conversions, err := Legacy(original)
		if err != nil {
			t.Fatal(err)
		}
		if string(original) != homepage {
			t.Error("the note was modified")
		}
		if properties.Status != "active" || properties.Priority != "high" {
			t.Errorf("status %q and priority %q, want active and high", properties.Status, properties.Priority)
		}
		if properties.OrgKey != "ppfa" || !properties.Personal {
			t.Errorf("org %q and personal %v, want ppfa and true", properties.OrgKey, properties.Personal)
		}
		if properties.Ticket != "EXAMPLE-42" || properties.Repo != "~/Work/example" || properties.Color != "#087565" {
			t.Errorf("ticket %q, repo %q, color %q", properties.Ticket, properties.Repo, properties.Color)
		}
		normalized := properties.Normalize()
		if expected := []string{"finance", "reporting", "budget"}; !reflect.DeepEqual(normalized.Tags, expected) {
			t.Errorf("Tags = %v, want %v", normalized.Tags, expected)
		}
		if expected := []string{"Annual plan", "AP"}; !reflect.DeepEqual(normalized.Aliases, expected) {
			t.Errorf("Aliases = %v, want %v", normalized.Aliases, expected)
		}
		if _, kept := properties.Custom[LegacyStatusField]; kept {
			t.Error("a recognized status was also kept for review")
		}
		// Identity is never read from a homepage.
		if properties.ProjectID != "" || properties.Project != "" {
			t.Errorf("identity was read from the homepage: %q %q", properties.ProjectID, properties.Project)
		}

		expectedConversions := []Conversion{
			{Field: FieldOrg, From: "[[orgs/ppfa|PPFA]]", To: "[[ppfa]]"},
			{Field: FieldStatus, From: "[Active]", To: "active"},
			{Field: FieldPriority, From: "[High]", To: "high"},
		}
		if !reflect.DeepEqual(conversions, expectedConversions) {
			t.Errorf("conversions\n%+v\nwant\n%+v", conversions, expectedConversions)
		}
	})

	t.Run("status spellings", func(t *testing.T) {
		cases := []struct {
			written   string
			status    string
			converted bool
		}{
			{"active", "active", false},
			{"potential", "potential", false},
			{"on-hold", "on-hold", false},
			{"done", "done", false},
			{"archived", "archived", false},
			{"Active", "active", true},
			{"In Progress", "active", true},
			{"in-progress", "active", true},
			{"backlog", "potential", true},
			{"idea", "potential", true},
			{"on hold", "on-hold", true},
			{"Paused", "on-hold", true},
			{"blocked", "on-hold", true},
			{"completed", "done", true},
			{"finished", "done", true},
			{"archive", "archived", true},
			{"[done]", "done", true},
			{"\n  - on hold", "on-hold", true},
		}
		for _, testCase := range cases {
			properties, conversions, err := Legacy([]byte("---\nstatus: " + testCase.written + "\n---\n"))
			if err != nil {
				t.Fatalf("status %q: %v", testCase.written, err)
			}
			if properties.Status != testCase.status {
				t.Errorf("status %q became %q, want %q", testCase.written, properties.Status, testCase.status)
			}
			if _, kept := properties.Custom[LegacyStatusField]; kept {
				t.Errorf("status %q is recognized but was kept for review", testCase.written)
			}
			if testCase.converted != (len(conversions) == 1) {
				t.Errorf("status %q gave conversions %+v, converted should be %v", testCase.written, conversions, testCase.converted)
			}
			for _, conversion := range conversions {
				if conversion.Field != FieldStatus || conversion.To != testCase.status || conversion.Review {
					t.Errorf("status %q gave the conversion %+v", testCase.written, conversion)
				}
			}
		}
	})

	t.Run("an unknown status is kept for review, never guessed", func(t *testing.T) {
		cases := map[string]string{
			"someday-maybe":         "someday-maybe",
			"Waiting on Legal":      "Waiting on Legal",
			"[active, done]":        "[active, done]",
			"\n  - draft\n  - idea": "[draft, idea]",
			"7":                     "7",
		}
		for written, kept := range cases {
			properties, conversions, err := Legacy([]byte("---\nstatus: " + written + "\n---\n"))
			if err != nil {
				t.Fatalf("status %q: %v", written, err)
			}
			if properties.Status != "" {
				t.Errorf("status %q was guessed as %q", written, properties.Status)
			}
			if properties.Custom[LegacyStatusField] != kept {
				t.Errorf("status %q is kept as %#v, want %q", written, properties.Custom[LegacyStatusField], kept)
			}
			expected := []Conversion{{Field: FieldStatus, From: kept, To: DefaultStatus, Review: true}}
			if !reflect.DeepEqual(conversions, expected) {
				t.Errorf("status %q gave conversions %+v, want %+v", written, conversions, expected)
			}
			// The kept value is a valid custom property and survives a
			// sidecar round trip.
			properties.ProjectID, properties.Project = exampleProjectID, "Annual planning"
			parsed := mustParse(t, mustRender(t, properties))
			if parsed.Status != DefaultStatus || parsed.Custom[LegacyStatusField] != kept {
				t.Errorf("status %q after a round trip: status %q, kept %#v", written, parsed.Status, parsed.Custom[LegacyStatusField])
			}
		}
	})

	t.Run("an unknown priority is shown for review and not imported", func(t *testing.T) {
		properties, conversions, err := Legacy([]byte("---\npriority: urgent\n---\n"))
		if err != nil {
			t.Fatal(err)
		}
		if properties.Priority != "" {
			t.Errorf("priority was guessed as %q", properties.Priority)
		}
		expected := []Conversion{{Field: FieldPriority, From: "urgent", To: "", Review: true}}
		if !reflect.DeepEqual(conversions, expected) {
			t.Errorf("conversions %+v, want %+v", conversions, expected)
		}
	})

	t.Run("tags in every legacy shape", func(t *testing.T) {
		cases := map[string][]string{
			"tags: [Finance, Reporting]":                 {"finance", "reporting"},
			"tags:\n  - Finance\n  - \"#Reporting\"":     {"finance", "reporting"},
			"tags: Finance, Reporting":                   {"finance", "reporting"},
			"tags: finance":                              {"finance"},
			"tag: finance":                               {"finance"},
			"tags: [finance]\ntag: [reporting, finance]": {"finance", "reporting"},
			"tags: [2027, true, ~, Year End]":            {"2027", "true", "year-end"},
			"tags: []":                                   {},
			"tags:":                                      {},
			"title: no tags here":                        {},
		}
		for written, expected := range cases {
			properties, _, err := Legacy([]byte("---\n" + written + "\n---\n"))
			if err != nil {
				t.Fatalf("%q: %v", written, err)
			}
			if tags := properties.Normalize().Tags; !reflect.DeepEqual(tags, expected) {
				t.Errorf("%q gave the tags %v, want %v", written, tags, expected)
			}
		}
	})

	t.Run("an invalid colour is not imported", func(t *testing.T) {
		properties, _, err := Legacy([]byte("---\ncolor: teal\n---\n"))
		if err != nil {
			t.Fatal(err)
		}
		if properties.Color != "" {
			t.Errorf("Color = %q, want none", properties.Color)
		}
	})

	t.Run("a note without frontmatter has nothing to import", func(t *testing.T) {
		for _, homepage := range []string{"", "# Annual planning\n\nstatus: active\n", "---\n---\n# Heading\n"} {
			properties, conversions, err := Legacy([]byte(homepage))
			if err != nil {
				t.Fatalf("%q: %v", homepage, err)
			}
			if len(conversions) != 0 {
				t.Errorf("%q gave conversions %+v", homepage, conversions)
			}
			if properties.Status != "" || properties.OrgKey != "" || len(properties.Tags) != 0 || len(properties.Custom) != 0 {
				t.Errorf("%q gave properties %+v", homepage, properties)
			}
		}
	})

	t.Run("broken frontmatter stops the import", func(t *testing.T) {
		if _, _, err := Legacy([]byte("---\ntags: [unclosed\n---\n")); !errors.Is(err, frontmatter.ErrInvalid) {
			t.Errorf("Legacy = %v, want frontmatter.ErrInvalid", err)
		}
		if _, _, err := Legacy([]byte("---\nstatus: a\nstatus: b\n---\n")); !errors.Is(err, frontmatter.ErrDuplicateKey) {
			t.Errorf("Legacy = %v, want frontmatter.ErrDuplicateKey", err)
		}
	})
}

func TestLegacyNeverInfersEntity(t *testing.T) {
	const homepage = `---
type: project
status: active
ticket: PPFA-1234
repo: ~/Work/ppfa/annual-planning
tags: [ppfa, finance]
aliases: [PPFA annual plan]
---
# PPFA annual planning
`
	properties, conversions, err := Legacy([]byte(homepage))
	if err != nil {
		t.Fatal(err)
	}
	if properties.OrgKey != "" {
		t.Errorf("an entity was inferred: %q", properties.OrgKey)
	}
	if normalized := properties.Normalize(); normalized.OrgKey != "" {
		t.Errorf("normalization assigned an entity: %q", normalized.OrgKey)
	}
	for _, conversion := range conversions {
		if conversion.Field == FieldOrg {
			t.Errorf("an entity conversion was proposed without an org field: %+v", conversion)
		}
	}
	// The ticket and the repository are imported as plain text references.
	if properties.Ticket != "PPFA-1234" || properties.Repo != "~/Work/ppfa/annual-planning" {
		t.Errorf("ticket %q and repo %q", properties.Ticket, properties.Repo)
	}

	// The sidecar written from it carries no org line.
	properties.ProjectID, properties.Project = exampleProjectID, "PPFA annual planning"
	if rendered := mustRender(t, properties); strings.Contains(rendered, "org:") {
		t.Errorf("the sidecar assigns an entity:\n%s", rendered)
	}

	// An org field without a usable value stays unassigned and proposes no
	// empty link.
	for _, written := range []string{"org:", "org: ~", `org: ""`, `org: "   "`, `org: "[[]]"`, `org: "???"`} {
		properties, conversions, err := Legacy([]byte("---\n" + written + "\nticket: PPFA-1\n---\n"))
		if err != nil {
			t.Fatalf("%q: %v", written, err)
		}
		if properties.OrgKey != "" {
			t.Errorf("%q gave the entity %q", written, properties.OrgKey)
		}
		for _, conversion := range conversions {
			if conversion.Field == FieldOrg && !conversion.Review {
				t.Errorf("%q proposes the entity conversion %+v", written, conversion)
			}
			if strings.Contains(conversion.To, "[[]]") {
				t.Errorf("%q proposes an empty link: %+v", written, conversion)
			}
		}
	}

	// An explicit org is the only source of an entity.
	explicit, conversions, err := Legacy([]byte("---\norg: \"[[acme]]\"\nticket: PPFA-1\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	if explicit.OrgKey != "acme" {
		t.Errorf("OrgKey = %q, want acme: the ticket prefix must not win", explicit.OrgKey)
	}
	if expected := []Conversion{{Field: FieldOrg, From: "[[acme]]", To: "[[acme]]"}}; !reflect.DeepEqual(conversions, expected) {
		t.Errorf("conversions %+v, want %+v", conversions, expected)
	}
}

func TestLegacyLeavesEnvironmentKeysOpaque(t *testing.T) {
	const secret = "s3cr3t-value"
	const homepage = "---\nstatus: active\nenvironment: " + secret + "\nenv_file: .env." + secret +
		"\nenv:\n  API_KEY: " + secret + "\nENV_NAME: " + secret + "\n---\n"
	var first []Conversion
	for attempt := 0; attempt < 20; attempt++ {
		properties, conversions, err := Legacy([]byte(homepage))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(describeAll(properties, conversions), "\n"), secret) {
			t.Fatalf("an environment value was read: %+v %+v", properties, conversions)
		}
		expected := []Conversion{
			{Field: "env", From: "(left in the note)", To: "(not imported)"},
			{Field: "env_file", From: "(left in the note)", To: "(not imported)"},
			{Field: "environment", From: "(left in the note)", To: "(not imported)"},
		}
		if !reflect.DeepEqual(conversions, expected) {
			t.Fatalf("conversions %+v, want %+v", conversions, expected)
		}
		if attempt == 0 {
			first = conversions
		} else if !reflect.DeepEqual(conversions, first) {
			t.Fatalf("the preview changes between runs: %+v then %+v", first, conversions)
		}
	}
}

// describeAll renders everything Legacy returned as text.
func describeAll(properties Properties, conversions []Conversion) []string {
	parts := []string{properties.ProjectID, properties.Project, properties.OrgKey, properties.Status, properties.Priority,
		properties.Color, properties.Icon, properties.Ticket, properties.Repo}
	parts = append(parts, properties.Tags...)
	parts = append(parts, properties.Aliases...)
	for key, value := range properties.Custom {
		parts = append(parts, key, describe(value))
	}
	for _, conversion := range conversions {
		parts = append(parts, conversion.Field, conversion.From, conversion.To)
	}
	return parts
}

func TestIsOrgNote(t *testing.T) {
	cases := map[string]bool{
		"---\ntype: org\n---\n# PPFA\n":        true,
		"---\ntype: Org\n---\n":                true,
		"---\ntype: [org]\n---\n":              true,
		"---\ntype: project\n---\n":            false,
		"---\ntype: [org, project]\n---\n":     false,
		"---\ntitle: org\n---\n":               false,
		"# type: org\n":                        false,
		"":                                     false,
		"---\ntype: org\ntype: project\n---\n": false,
		"---\ntype: [org\n---\n":               false,
	}
	for content, expected := range cases {
		if actual := IsOrgNote([]byte(content)); actual != expected {
			t.Errorf("IsOrgNote(%q) = %v, want %v", content, actual, expected)
		}
	}
}

func TestTagAndOrgKeysNormalize(t *testing.T) {
	const decomposedCafe, composedCafe = "cafe\u0301", "caf\u00e9"
	tags := []struct {
		label    string
		expected string
	}{
		{"finance", "finance"},
		{"Finance", "finance"},
		{"#finance", "finance"},
		{"##Finance", "finance"},
		{"  #Finance  ", "finance"},
		{"Year End", "year-end"},
		{"Year   End\tReports", "year-end-reports"},
		{"year-end", "year-end"},
		{"area/finance", "area/finance"},
		{strings.ToUpper(decomposedCafe), composedCafe},
		{"C#", "c#"},
		{"2027", "2027"},
		{"", ""},
		{"   ", ""},
		{"#", ""},
	}
	for _, testCase := range tags {
		if actual := TagKey(testCase.label); actual != testCase.expected {
			t.Errorf("TagKey(%q) = %q, want %q", testCase.label, actual, testCase.expected)
		}
		// A key is its own key: normalizing once is enough.
		if again := TagKey(testCase.expected); again != testCase.expected {
			t.Errorf("TagKey(%q) = %q, want it unchanged", testCase.expected, again)
		}
	}

	organizations := []struct {
		name     string
		expected string
	}{
		{"ppfa", "ppfa"},
		{"PPFA", "ppfa"},
		{"  PPFA  ", "ppfa"},
		{"Acme, Inc.", "acme-inc"},
		{"Planned Parenthood (PPFA)", "planned-parenthood-ppfa"},
		{"Hope   Cottage", "hope-cottage"},
		{"hope-cottage", "hope-cottage"},
		{"--Hope--Cottage--", "hope-cottage"},
		{"Area 51", "area-51"},
		{"", ""},
		{"!!!", ""},
	}
	for _, testCase := range organizations {
		if actual := OrgKey(testCase.name); actual != testCase.expected {
			t.Errorf("OrgKey(%q) = %q, want %q", testCase.name, actual, testCase.expected)
		}
		if again := OrgKey(testCase.expected); again != testCase.expected {
			t.Errorf("OrgKey(%q) = %q, want it unchanged", testCase.expected, again)
		}
	}

	links := []struct {
		value    string
		expected string
	}{
		{"[[ppfa]]", "ppfa"},
		{"[[PPFA]]", "ppfa"},
		{"  [[ppfa]]  ", "ppfa"},
		{"[[orgs/ppfa]]", "ppfa"},
		{"[[orgs/ppfa|PPFA]]", "ppfa"},
		{"[[orgs/ppfa.md]]", "ppfa"},
		{"[[ppfa#Contacts]]", "ppfa"},
		{"[[orgs/Hope Cottage|HC]]", "hope-cottage"},
		{"[[ ppfa ]]", "ppfa"},
		{"ppfa", "ppfa"},
		{"Hope Cottage", "hope-cottage"},
		{"", ""},
		{"[[]]", ""},
	}
	for _, testCase := range links {
		if actual := OrgKeyFromLink(testCase.value); actual != testCase.expected {
			t.Errorf("OrgKeyFromLink(%q) = %q, want %q", testCase.value, actual, testCase.expected)
		}
	}

	colors := map[string]bool{
		"#087565": true, "#ABCDEF": true, "#abcdef": true, "#000000": true,
		"087565": false, "#08756": false, "#0875655": false, "#08756G": false, "": false,
		"#087": false, " #087565": false, "#087565\n": false, "green": false,
	}
	for text, expected := range colors {
		if actual := ValidColor(text); actual != expected {
			t.Errorf("ValidColor(%q) = %v, want %v", text, actual, expected)
		}
	}
}

func TestNormalizeDoesNotChangeItsReceiver(t *testing.T) {
	properties := Properties{ProjectID: exampleProjectID, Project: " A ", Tags: []string{"#B", "b"}, Aliases: []string{" c "}}
	normalized := properties.Normalize()
	if properties.Project != " A " || !reflect.DeepEqual(properties.Tags, []string{"#B", "b"}) || properties.Custom != nil {
		t.Errorf("Normalize changed its receiver: %+v", properties)
	}
	if normalized.Schema != SchemaVersion || normalized.Status != DefaultStatus || normalized.Custom == nil ||
		!reflect.DeepEqual(normalized.Tags, []string{"b"}) || !reflect.DeepEqual(normalized.Aliases, []string{"c"}) {
		t.Errorf("normalized = %+v", normalized)
	}
	if again := normalized.Normalize(); !reflect.DeepEqual(again, normalized) {
		t.Errorf("normalizing twice changed the result: %+v", again)
	}
}
