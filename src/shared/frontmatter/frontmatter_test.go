package frontmatter

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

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

const byteOrderMark = "\xEF\xBB\xBF"

func mustParse(t *testing.T, content string) *Document {
	t.Helper()
	document, err := Parse([]byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return document
}

func mustRender(t *testing.T, document *Document) string {
	t.Helper()
	rendered, err := document.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	return string(rendered)
}

func TestSplitFindsBlockAndBody(t *testing.T) {
	cases := []struct {
		name    string
		content string
		found   bool
		block   string
		body    string
		newline string
	}{
		{"block and body", "---\ntitle: A\n---\n# Heading\n\nText\n", true, "title: A\n", "# Heading\n\nText\n", "\n"},
		{"block without body", "---\ntitle: A\n---\n", true, "title: A\n", "", "\n"},
		{"closing line without newline", "---\ntitle: A\n---", true, "title: A\n", "", "\n"},
		{"empty block", "---\n---\nBody\n", true, "", "Body\n", "\n"},
		{"three dots close the block", "---\ntitle: A\n...\nBody\n", true, "title: A\n", "Body\n", "\n"},
		{"spaces after the delimiters", "--- \ntitle: A\n---\t \nBody\n", true, "title: A\n", "Body\n", "\n"},
		{"carriage returns", "---\r\ntitle: A\r\n---\r\nBody\r\n", true, "title: A\r\n", "Body\r\n", "\r\n"},
		{"byte order mark", byteOrderMark + "---\ntitle: A\n---\nBody\n", true, "title: A\n", "Body\n", "\n"},
		{"the block decides the newline, not a pasted paragraph", "---\ntitle: A\n---\nBody\r\nPasted\r\n", true, "title: A\n", "Body\r\nPasted\r\n", "\n"},
		{"a carriage return block over a line feed body", "---\r\ntitle: A\r\n---\r\nBody\n", true, "title: A\r\n", "Body\n", "\r\n"},
		{"only the first block is frontmatter", "---\na: 1\n---\nBody\n---\nb: 2\n---\n", true, "a: 1\n", "Body\n---\nb: 2\n---\n", "\n"},
		{"a later rule in the body is kept", "---\na: 1\n---\n\n---\n\nText\n", true, "a: 1\n", "\n---\n\nText\n", "\n"},
		{"dashes inside a value do not close", "---\na: \"---\"\nb: x---\n---\nBody\n", true, "a: \"---\"\nb: x---\n", "Body\n", "\n"},
		{"indented dashes do not close", "---\na: |\n  ---\n---\nBody\n", true, "a: |\n  ---\n", "Body\n", "\n"},
		{"no frontmatter", "# Heading\n\nText\n", false, "", "# Heading\n\nText\n", "\n"},
		{"no frontmatter with carriage returns", "# Heading\r\nText\r\n", false, "", "# Heading\r\nText\r\n", "\r\n"},
		{"empty file", "", false, "", "", "\n"},
		{"block not on the first line", "\n---\ntitle: A\n---\n", false, "", "\n---\ntitle: A\n---\n", "\n"},
		{"indented opening line", " ---\ntitle: A\n---\n", false, "", " ---\ntitle: A\n---\n", "\n"},
		{"four dashes", "----\ntitle: A\n----\n", false, "", "----\ntitle: A\n----\n", "\n"},
		{"unclosed block", "---\ntitle: A\n# Heading\n", false, "", "---\ntitle: A\n# Heading\n", "\n"},
		{"only an opening line", "---\n", false, "", "---\n", "\n"},
		{"only dashes", "---", false, "", "---", "\n"},
		{"a rule followed by text", "---\n\nJust a rule above.\n", false, "", "---\n\nJust a rule above.\n", "\n"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			block, body, newline, found := Split([]byte(testCase.content))
			if found != testCase.found {
				t.Fatalf("found = %v, want %v", found, testCase.found)
			}
			if string(block) != testCase.block {
				t.Errorf("block = %q, want %q", block, testCase.block)
			}
			if string(body) != testCase.body {
				t.Errorf("body = %q, want %q", body, testCase.body)
			}
			if newline != testCase.newline {
				t.Errorf("newline = %q, want %q", newline, testCase.newline)
			}
		})
	}
}

func TestParseReadsValues(t *testing.T) {
	document := mustParse(t, contractExample+"# Annual planning\n")
	if !document.Found {
		t.Fatal("the block was not found")
	}
	expectedKeys := []string{"notebook_schema", "project_id", "project", "org", "personal", "status", "priority",
		"tags", "color", "aliases", "ticket", "repo", "custom"}
	if !reflect.DeepEqual(document.Keys(), expectedKeys) {
		t.Errorf("Keys() = %v, want %v", document.Keys(), expectedKeys)
	}
	expectedValues := map[string]any{
		"notebook_schema": 1,
		"project_id":      "63ed93bc-1fa8-4f8c-89ef-042ed90d2a55",
		"org":             "[[ppfa]]",
		"personal":        false,
		"status":          "active",
		"tags":            []any{"finance", "reporting"},
		"color":           "#087565",
		"custom":          map[string]any{"fiscal_year": 2027},
	}
	for key, expected := range expectedValues {
		actual, found := document.Value(key)
		if !found || !reflect.DeepEqual(actual, expected) {
			t.Errorf("Value(%q) = %#v (found %v), want %#v", key, actual, found, expected)
		}
	}
	if _, found := document.Value("missing"); found {
		t.Error("a missing key was found")
	}
	if _, found := document.Node("missing"); found {
		t.Error("a missing node was found")
	}
	if values := document.Map(); len(values) != len(expectedKeys) || values["project"] != "Annual planning" {
		t.Errorf("Map() = %v", values)
	}
	if string(document.Body) != "# Annual planning\n" {
		t.Errorf("Body = %q", document.Body)
	}
}

func TestParseAcceptsFilesWithoutValues(t *testing.T) {
	cases := []struct {
		name    string
		content string
		found   bool
	}{
		{"no frontmatter", "# Heading\n", false},
		{"empty file", "", false},
		{"empty block", "---\n---\nBody\n", true},
		{"blank block", "---\n\n  \n---\nBody\n", true},
		{"null block", "---\n~\n---\nBody\n", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			document := mustParse(t, testCase.content)
			if document.Found != testCase.found {
				t.Errorf("Found = %v, want %v", document.Found, testCase.found)
			}
			if len(document.Keys()) != 0 || len(document.Map()) != 0 {
				t.Errorf("keys = %v, want none", document.Keys())
			}
			// Nothing was edited: the file is rendered as it was, apart from
			// an empty block that is normalized.
			if !testCase.found && mustRender(t, document) != testCase.content {
				t.Errorf("an untouched file without frontmatter changed: %q", mustRender(t, document))
			}
			if err := document.Set("status", "active"); err != nil {
				t.Fatalf("Set on a file without values: %v", err)
			}
			if value, _ := mustParse(t, mustRender(t, document)).Value("status"); value != "active" {
				t.Errorf("the key added to a file without values reads back as %v", value)
			}
		})
	}
}

func TestParseRejectsInvalidYAML(t *testing.T) {
	cases := map[string]string{
		"broken mapping":   "---\ntitle: [unclosed\n---\nBody\n",
		"tab indentation":  "---\na:\n\t- b\n---\n",
		"a list":           "---\n- a\n- b\n---\n",
		"a bare scalar":    "---\njust text\n---\n",
		"an alias":         "---\nbase: &base\n  a: 1\ncopy: *base\n---\n",
		"an alias in list": "---\nfirst: &first x\nitems:\n  - *first\n---\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			document, err := Parse([]byte(content))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Parse = %v, want ErrInvalid", err)
			}
			if document != nil {
				t.Error("an invalid file still gave a document")
			}
		})
	}
}

func TestParseRejectsDuplicateKeys(t *testing.T) {
	cases := []struct {
		name    string
		content string
		key     string
	}{
		{"top level", "---\nstatus: active\ntags: [a]\nstatus: done\n---\n", "status"},
		{"nested mapping", "---\ncustom:\n  year: 2026\n  year: 2027\n---\n", "year"},
		{"mapping inside a list", "---\nitems:\n  - name: a\n    name: b\n---\n", "name"},
		{"quoted and plain spelling", "---\nstatus: active\n\"status\": done\n---\n", "status"},
		{"flow mapping", "---\ncustom: {a: 1, a: 2}\n---\n", "a"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			document, err := Parse([]byte(testCase.content))
			if !errors.Is(err, ErrDuplicateKey) {
				t.Fatalf("Parse = %v, want ErrDuplicateKey", err)
			}
			if document != nil {
				t.Error("a file with a repeated key still gave a document")
			}
			if !strings.Contains(err.Error(), testCase.key) {
				t.Errorf("the error %q does not name the key %q", err, testCase.key)
			}
		})
	}

	// The same key in two different mappings is not a duplicate.
	if _, err := Parse([]byte("---\nname: a\ncustom:\n  name: b\nitems:\n  - name: c\n  - name: d\n---\n")); err != nil {
		t.Errorf("the same key in separate mappings was refused: %v", err)
	}
}

func TestParseLimitsSizeAndDepth(t *testing.T) {
	t.Run("size", func(t *testing.T) {
		const limit = 64
		atLimit := "note: " + strings.Repeat("a", limit-len("note: \n")) + "\n"
		if len(atLimit) != limit {
			t.Fatalf("the fixture is %d bytes, want %d", len(atLimit), limit)
		}
		if _, err := ParseLimited([]byte("---\n"+atLimit+"---\n"), limit, 0); err != nil {
			t.Errorf("a block of exactly the limit was refused: %v", err)
		}
		overLimit := "note: " + strings.Repeat("a", limit-len("note: \n")+1) + "\n"
		if _, err := ParseLimited([]byte("---\n"+overLimit+"---\n"), limit, 0); !errors.Is(err, ErrTooLarge) {
			t.Errorf("a block one byte over the limit gave %v, want ErrTooLarge", err)
		}
		// The limit is on the block: a long body is not metadata.
		longBody := "---\na: 1\n---\n" + strings.Repeat("text ", 1000)
		if _, err := ParseLimited([]byte(longBody), limit, 0); err != nil {
			t.Errorf("a long body was counted against the block limit: %v", err)
		}
		// Zero means no limit, which is what Parse uses.
		if _, err := ParseLimited([]byte("---\n"+overLimit+"---\n"), 0, 0); err != nil {
			t.Errorf("no limit still refused a block: %v", err)
		}
		// The size is checked before the YAML is read.
		if _, err := ParseLimited([]byte("---\n"+strings.Repeat("[", limit+1)+"\n---\n"), limit, 0); !errors.Is(err, ErrTooLarge) {
			t.Errorf("an oversized invalid block gave %v, want ErrTooLarge", err)
		}
	})

	t.Run("depth", func(t *testing.T) {
		nested := func(levels int) string {
			var builder strings.Builder
			builder.WriteString("---\n")
			for level := 0; level < levels; level++ {
				builder.WriteString(strings.Repeat("  ", level) + "level:\n")
			}
			builder.WriteString(strings.Repeat("  ", levels) + "leaf: 1\n---\n")
			return builder.String()
		}
		// nested(n) holds n+1 mappings, the innermost with a scalar: n+2 levels.
		const limit = 6
		if _, err := ParseLimited([]byte(nested(limit-2)), 0, limit); err != nil {
			t.Errorf("nesting at the limit was refused: %v", err)
		}
		if _, err := ParseLimited([]byte(nested(limit-1)), 0, limit); !errors.Is(err, ErrTooDeep) {
			t.Errorf("nesting one level over the limit gave %v, want ErrTooDeep", err)
		}
		lists := "---\nitems: " + strings.Repeat("[", limit) + "x" + strings.Repeat("]", limit) + "\n---\n"
		if _, err := ParseLimited([]byte(lists), 0, limit); !errors.Is(err, ErrTooDeep) {
			t.Errorf("nested lists over the limit gave %v, want ErrTooDeep", err)
		}
		if _, err := ParseLimited([]byte(nested(40)), 0, 0); err != nil {
			t.Errorf("no limit still refused nesting: %v", err)
		}
	})

	t.Run("the published limits accept the contract example", func(t *testing.T) {
		if _, err := ParseLimited([]byte(contractExample), MaximumBytes, MaximumDepth); err != nil {
			t.Errorf("the contract example was refused: %v", err)
		}
		large := "---\nnote: " + strings.Repeat("a", MaximumBytes) + "\n---\n"
		if _, err := ParseLimited([]byte(large), MaximumBytes, MaximumDepth); !errors.Is(err, ErrTooLarge) {
			t.Errorf("a block over MaximumBytes gave %v, want ErrTooLarge", err)
		}
	})
}

func TestUntouchedDocumentRoundTripsByteForByte(t *testing.T) {
	cases := map[string]string{
		"contract example":           contractExample,
		"contract example with body": contractExample + "\n# Annual planning\n\nNotes with --- dashes.\n",
		"comments and unknown keys":  "---\n# written by hand\nstatus: active # for now\nowner: Ron\nlinks:\n  - \"[[one]]\"\n  - two\n---\nBody\n",
		"no frontmatter":             "# Just a note\n\nText\n",
		"carriage returns":           "---\r\nstatus: active\r\ntags:\r\n  - a\r\n---\r\nBody\r\n",
		"byte order mark":            byteOrderMark + "---\nstatus: active\n---\nBody\n",
		"body without final newline": "---\nstatus: active\n---\nBody",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if rendered := mustRender(t, mustParse(t, content)); rendered != content {
				t.Errorf("rendered\n%q\nwant\n%q", rendered, content)
			}
		})
	}
}

func TestSetPreservesCommentsUnknownKeysAndBody(t *testing.T) {
	const original = `---
# Maintained by hand, do not sort.
notebook_schema: 1
status: active # reviewed in March
owner: "Ron"
# Where the work happens.
repo: "~/Work/example"
reviewers:
  - alice # lead
  - bob
tags:
  - finance
nested:
  keep: [1, 2, 3]
  note: 'single quoted'
---

# Annual planning

Body text with a --- rule, a "quote" and trailing spaces.
` + "```yaml\nstatus: untouched\n```\n"

	document := mustParse(t, original)
	if err := document.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if err := document.Set("tags", []string{"finance", "reporting"}); err != nil {
		t.Fatal(err)
	}
	if err := document.Set("priority", "high"); err != nil {
		t.Fatal(err)
	}
	rendered := mustRender(t, document)

	const expected = `---
# Maintained by hand, do not sort.
notebook_schema: 1
status: done # reviewed in March
owner: "Ron"
# Where the work happens.
repo: "~/Work/example"
reviewers:
  - alice # lead
  - bob
tags:
  - finance
  - reporting
nested:
  keep: [1, 2, 3]
  note: 'single quoted'
priority: high
---

# Annual planning

Body text with a --- rule, a "quote" and trailing spaces.
` + "```yaml\nstatus: untouched\n```\n"
	if rendered != expected {
		t.Errorf("rendered\n%s\nwant\n%s", rendered, expected)
	}

	reread := mustParse(t, rendered)
	expectedKeys := []string{"notebook_schema", "status", "owner", "repo", "reviewers", "tags", "nested", "priority"}
	if !reflect.DeepEqual(reread.Keys(), expectedKeys) {
		t.Errorf("key order = %v, want %v: existing keys stay in place and new ones go last", reread.Keys(), expectedKeys)
	}
	if !bytes.Equal(reread.Body, mustParse(t, original).Body) {
		t.Errorf("the body changed: %q", reread.Body)
	}
}

func TestSetQuotesTextThatReadsAsAnotherType(t *testing.T) {
	document := mustParse(t, "")
	values := []struct {
		key   string
		value any
	}{
		{"org", Quoted("[[ppfa]]")},
		{"color", Quoted("#087565")},
		{"project", Quoted("Annual planning")},
		{"quote", Quoted(`say "hi" \ bye`)},
		{"aliases", []Quoted{"Annual plan", "2027", "true"}},
		{"plain_true", "true"},
		{"plain_number", "2027"},
		{"plain_null", "null"},
		{"plain_colon", "a: b"},
		{"plain_hash", "#087565"},
		{"plain_link", "[[ppfa]]"},
		{"empty", ""},
		{"year", 2027},
		{"personal", false},
		{"ratio", 0.5},
		{"tags", []string{"finance", "2027", "yes"}},
		{"nothing", nil},
	}
	for _, entry := range values {
		if err := document.Set(entry.key, entry.value); err != nil {
			t.Fatalf("Set(%q): %v", entry.key, err)
		}
	}
	rendered := mustRender(t, document)
	for _, line := range []string{
		`org: "[[ppfa]]"`,
		`color: "#087565"`,
		`project: "Annual planning"`,
		`  - "Annual plan"`,
		`  - "2027"`,
		"year: 2027",
		"personal: false",
	} {
		if !strings.Contains(rendered, line+"\n") {
			t.Errorf("the block lacks the line %q:\n%s", line, rendered)
		}
	}

	reread := mustParse(t, rendered)
	expected := map[string]any{
		"org":          "[[ppfa]]",
		"color":        "#087565",
		"project":      "Annual planning",
		"quote":        `say "hi" \ bye`,
		"aliases":      []any{"Annual plan", "2027", "true"},
		"plain_true":   "true",
		"plain_number": "2027",
		"plain_null":   "null",
		"plain_colon":  "a: b",
		"plain_hash":   "#087565",
		"plain_link":   "[[ppfa]]",
		"empty":        "",
		"year":         2027,
		"personal":     false,
		"ratio":        0.5,
		"tags":         []any{"finance", "2027", "yes"},
		"nothing":      nil,
	}
	for key, want := range expected {
		actual, found := reread.Value(key)
		if !found || !reflect.DeepEqual(actual, want) {
			t.Errorf("%q reads back as %#v (found %v), want %#v", key, actual, found, want)
		}
	}
}

func TestSetCreatesBlockInFileWithoutOne(t *testing.T) {
	document := mustParse(t, "# Heading\n\nText\n")
	if err := document.Set("status", "active"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, document), "---\nstatus: active\n---\n# Heading\n\nText\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}

	empty := mustParse(t, "")
	if err := empty.Set("status", "active"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, empty), "---\nstatus: active\n---\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}
}

func TestKeepsCarriageReturnNewlines(t *testing.T) {
	const original = "---\r\n# comment\r\nstatus: active\r\ntags:\r\n  - finance\r\n---\r\n# Heading\r\n\r\nText\r\n"
	document := mustParse(t, original)
	if document.Newline != "\r\n" {
		t.Fatalf("Newline = %q, want CRLF", document.Newline)
	}
	if value, _ := document.Value("status"); value != "active" {
		t.Errorf("status = %q: the carriage return leaked into the value", value)
	}
	if err := document.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if err := document.Set("tags", []string{"finance", "reporting"}); err != nil {
		t.Fatal(err)
	}
	if err := document.Set("priority", "high"); err != nil {
		t.Fatal(err)
	}
	rendered := mustRender(t, document)
	const expected = "---\r\n# comment\r\nstatus: done\r\ntags:\r\n  - finance\r\n  - reporting\r\npriority: high\r\n---\r\n# Heading\r\n\r\nText\r\n"
	if rendered != expected {
		t.Errorf("rendered\n%q\nwant\n%q", rendered, expected)
	}
	if strings.Contains(strings.ReplaceAll(rendered, "\r\n", ""), "\n") {
		t.Errorf("a bare line feed was written into a CRLF file: %q", rendered)
	}
	if strings.Contains(rendered, "\r\r") {
		t.Errorf("a carriage return was doubled: %q", rendered)
	}

	// A block added to a CRLF file without one uses CRLF too.
	plain := mustParse(t, "# Heading\r\nText\r\n")
	if err := plain.Set("status", "active"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, plain), "---\r\nstatus: active\r\n---\r\n# Heading\r\nText\r\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}

	// Comments survive in a CRLF block, wherever they sit.
	commented := mustParse(t, "---\r\n# head\r\nstatus: active # line\r\n# before tags\r\ntags:\r\n  - a # item\r\n---\r\n")
	if err := commented.Set("priority", "low"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, commented), "---\r\n# head\r\nstatus: active # line\r\n# before tags\r\ntags:\r\n  - a # item\r\npriority: low\r\n---\r\n"; rendered != expected {
		t.Errorf("rendered\n%q\nwant\n%q", rendered, expected)
	}

	// A line feed block stays one when only the body holds carriage returns.
	mixed := mustParse(t, "---\nstatus: active\n---\nBody\r\nPasted\r\n")
	if err := mixed.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, mixed), "---\nstatus: done\n---\nBody\r\nPasted\r\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}

	// A line feed file stays a line feed file.
	unix := mustParse(t, "---\nstatus: active\n---\nText\n")
	if err := unix.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if rendered := mustRender(t, unix); strings.Contains(rendered, "\r") {
		t.Errorf("a carriage return was added to a line feed file: %q", rendered)
	}
}

func TestKeepsByteOrderMark(t *testing.T) {
	document := mustParse(t, byteOrderMark+"---\nstatus: active\n---\nBody\n")
	if err := document.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if rendered, expected := mustRender(t, document), byteOrderMark+"---\nstatus: done\n---\nBody\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}

	// A file with a mark and no block gets its block after the one mark.
	plain := mustParse(t, byteOrderMark+"# Heading\n")
	if rendered := mustRender(t, plain); rendered != byteOrderMark+"# Heading\n" {
		t.Errorf("an untouched file with a mark changed: %q", rendered)
	}
	if err := plain.Set("status", "active"); err != nil {
		t.Fatal(err)
	}
	rendered := mustRender(t, plain)
	if expected := byteOrderMark + "---\nstatus: active\n---\n# Heading\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}
	if count := strings.Count(rendered, byteOrderMark); count != 1 {
		t.Errorf("the file holds %d byte order marks, want 1", count)
	}
	reread := mustParse(t, rendered)
	if value, _ := reread.Value("status"); value != "active" || string(reread.Body) != "# Heading\n" {
		t.Errorf("the file reads back as status %v and body %q", value, reread.Body)
	}
}

func TestDeleteRemovesKey(t *testing.T) {
	const original = "---\n# header\nstatus: active\npriority: high # soon\ntags:\n  - finance\n  - reporting\nowner: Ron\n---\nBody\n"
	document := mustParse(t, original)
	document.Delete("priority")
	document.Delete("tags")
	document.Delete("missing")
	if _, found := document.Value("priority"); found {
		t.Error("the deleted key is still there")
	}
	if !reflect.DeepEqual(document.Keys(), []string{"status", "owner"}) {
		t.Errorf("Keys() = %v, want [status owner]", document.Keys())
	}
	if rendered, expected := mustRender(t, document), "---\n# header\nstatus: active\nowner: Ron\n---\nBody\n"; rendered != expected {
		t.Errorf("rendered %q, want %q", rendered, expected)
	}

	// Deleting a key that is not there changes nothing.
	untouched := mustParse(t, original)
	untouched.Delete("missing")
	if rendered := mustRender(t, untouched); rendered != original {
		t.Errorf("deleting a missing key changed the file: %q", rendered)
	}

	// Deleting the first and the last key keeps the others.
	edges := mustParse(t, original)
	edges.Delete("status")
	edges.Delete("owner")
	if !reflect.DeepEqual(edges.Keys(), []string{"priority", "tags"}) {
		t.Errorf("Keys() = %v, want [priority tags]", edges.Keys())
	}

	// Deleting every key leaves a file that still parses, with its body.
	all := mustParse(t, "---\nstatus: active\n---\nBody\n")
	all.Delete("status")
	reread := mustParse(t, mustRender(t, all))
	if len(reread.Keys()) != 0 || string(reread.Body) != "Body\n" {
		t.Errorf("after deleting every key: keys %v, body %q", reread.Keys(), reread.Body)
	}

	// A deleted key can be set again; it goes to the end.
	again := mustParse(t, original)
	again.Delete("status")
	if err := again.Set("status", "done"); err != nil {
		t.Fatal(err)
	}
	if keys := again.Keys(); keys[len(keys)-1] != "status" {
		t.Errorf("Keys() = %v, want status last", keys)
	}
}

func TestBytesRefusesBlockThatDoesNotReadBack(t *testing.T) {
	// A key that is itself a list cannot be read back as a plain mapping.
	document, err := Parse([]byte("---\n? [a, b]\n: value\nstatus: active\n---\nBody\n"))
	if err != nil {
		t.Skipf("the parser refuses this block outright: %v", err)
	}
	if _, err := document.Bytes(); !errors.Is(err, ErrUnsafeRewrite) {
		t.Errorf("Bytes = %v, want ErrUnsafeRewrite", err)
	}
}
