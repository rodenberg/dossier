package pathkeys

import (
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"dossier/src/shared/failures"
)

// Decomposed and composed spellings of the same visible text.
const (
	decomposedCafe = "cafe\u0301"
	composedCafe   = "caf\u00e9"
)

func TestNormalizeCleansSeparatorsAndUnicode(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		expected string
	}{
		{"empty is the root", "", ""},
		{"a lone slash is the root", "/", ""},
		{"a dot is the root", ".", ""},
		{"a dot with slashes is the root", "./", ""},
		{"plain path is kept", "projects/Annual planning/notes.md", "projects/Annual planning/notes.md"},
		{"leading slash is dropped", "/projects/a", "projects/a"},
		{"trailing slash is dropped", "projects/a/", "projects/a"},
		{"doubled slashes collapse", "projects//a///b", "projects/a/b"},
		{"backslashes become slashes", `projects\a\b.md`, "projects/a/b.md"},
		{"current directory elements go away", "./projects/./a", "projects/a"},
		{"decomposed text becomes NFC", "projects/" + decomposedCafe + ".md", "projects/" + composedCafe + ".md"},
		{"composed text stays NFC", "projects/" + composedCafe + ".md", "projects/" + composedCafe + ".md"},
		{"original case is kept", "Projects/README.md", "Projects/README.md"},
		{"inner spaces are kept", "projects/a  b", "projects/a  b"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if actual := Normalize(testCase.input); actual != testCase.expected {
				t.Errorf("Normalize(%q) = %q, want %q", testCase.input, actual, testCase.expected)
			}
		})
	}
}

func TestNormalizeIsIdempotent(t *testing.T) {
	for _, input := range []string{"", "/a//b/", `a\b`, decomposedCafe + "/x", "./a/./b", "A/B c/d.md"} {
		once := Normalize(input)
		if twice := Normalize(once); twice != once {
			t.Errorf("Normalize(Normalize(%q)) = %q, want %q", input, twice, once)
		}
	}
}

func TestKeyFoldsCaseUnlessSensitive(t *testing.T) {
	cases := []struct {
		name          string
		input         string
		caseSensitive bool
		expected      string
	}{
		{"insensitive volumes fold case", "Projects/README.md", false, "projects/readme.md"},
		{"sensitive volumes keep case", "Projects/README.md", true, "Projects/README.md"},
		{"the key is normalized first", "/Projects//A/", false, "projects/a"},
		{"sensitive keys are still normalized", `/Projects\A/`, true, "Projects/A"},
		{"decomposed text folds like composed text", "Notes/" + strings.ToUpper(decomposedCafe), false, "notes/" + composedCafe},
		{"sensitive keys are still NFC", decomposedCafe, true, composedCafe},
		{"full case folding is used", "Stra\u00dfe", false, "strasse"},
		{"the root has an empty key", "", false, ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if actual := Key(testCase.input, testCase.caseSensitive); actual != testCase.expected {
				t.Errorf("Key(%q, %v) = %q, want %q", testCase.input, testCase.caseSensitive, actual, testCase.expected)
			}
		})
	}

	if Key("Report.MD", false) != Key("report.md", false) {
		t.Error("two spellings that differ by case must share a key on an insensitive volume")
	}
	if Key("Report.MD", true) == Key("report.md", true) {
		t.Error("two spellings that differ by case must not share a key on a sensitive volume")
	}
}

func TestNameKeyTrimsFoldsAndCollapsesWhitespace(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"Finance", "finance"},
		{"  Annual   Planning ", "annual planning"},
		{"Annual\tPlanning\n", "annual planning"},
		{strings.ToUpper(decomposedCafe), composedCafe},
		{"", ""},
		{"   ", ""},
	}
	for _, testCase := range cases {
		if actual := NameKey(testCase.input); actual != testCase.expected {
			t.Errorf("NameKey(%q) = %q, want %q", testCase.input, actual, testCase.expected)
		}
	}
}

func TestPathHelpers(t *testing.T) {
	if actual := Join("projects", "Annual planning", "notes.md"); actual != "projects/Annual planning/notes.md" {
		t.Errorf("Join of three elements = %q", actual)
	}
	if actual := Join("", "notes.md"); actual != "notes.md" {
		t.Errorf("Join with the root = %q, want %q", actual, "notes.md")
	}
	if actual := Join("projects/", "/a"); actual != "projects/a" {
		t.Errorf("Join with stray slashes = %q, want %q", actual, "projects/a")
	}

	parents := map[string]string{"": "", "notes.md": "", "projects/a": "projects", "projects/a/b.md": "projects/a"}
	for input, expected := range parents {
		if actual := Parent(input); actual != expected {
			t.Errorf("Parent(%q) = %q, want %q", input, actual, expected)
		}
	}
	bases := map[string]string{"": "", "notes.md": "notes.md", "projects/a": "a", "projects/a/b.md": "b.md"}
	for input, expected := range bases {
		if actual := Base(input); actual != expected {
			t.Errorf("Base(%q) = %q, want %q", input, actual, expected)
		}
	}
	depths := map[string]int{"": 0, "projects": 1, "projects/a": 2, "projects/a/b.md": 3}
	for input, expected := range depths {
		if actual := Depth(input); actual != expected {
			t.Errorf("Depth(%q) = %d, want %d", input, actual, expected)
		}
	}
}

func TestWithinMatchesWholeElements(t *testing.T) {
	cases := []struct {
		child    string
		parent   string
		expected bool
	}{
		{"projects/a", "projects", true},
		{"projects", "projects", true},
		{"projects/a/b.md", "projects/a", true},
		{"anything/at/all", "", true},
		{"", "", true},
		{"projects-old/a", "projects", false},
		{"projectsa", "projects", false},
		{"projects", "projects/a", false},
		{"", "projects", false},
	}
	for _, testCase := range cases {
		if actual := Within(testCase.child, testCase.parent); actual != testCase.expected {
			t.Errorf("Within(%q, %q) = %v, want %v", testCase.child, testCase.parent, actual, testCase.expected)
		}
	}
}

func TestCompareOrdersNaturally(t *testing.T) {
	cases := []struct {
		name  string
		left  string
		right string
		sign  int
	}{
		{"numbers compare by value", "file2.md", "file10.md", -1},
		{"numbers compare by value, reversed", "file10.md", "file2.md", 1},
		{"case is ignored first", "apple", "Banana", -1},
		{"case is ignored first, reversed", "Banana", "apple", 1},
		{"a prefix sorts first", "note", "notebook", -1},
		{"identical names are equal", "note.md", "note.md", 0},
		{"case breaks a tie deterministically", "Note", "note", -1},
		{"leading zeros do not change the value", "file02", "file10", -1},
		{"leading zeros break a tie deterministically", "file02", "file2", -1},
		{"long numbers do not overflow", "v99999999999999999999", "v100000000000000000000", -1},
		{"several number runs are compared in turn", "2026-2-10", "2026-10-2", -1},
		{"composed and decomposed text sort together", decomposedCafe + " a", composedCafe + " b", -1},
		{"a number sorts before a letter", "1 intro", "a intro", -1},
		{"the empty name sorts first", "", "a", -1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if actual := sign(Compare(testCase.left, testCase.right)); actual != testCase.sign {
				t.Errorf("Compare(%q, %q) = %d, want %d", testCase.left, testCase.right, actual, testCase.sign)
			}
			if actual := sign(Compare(testCase.right, testCase.left)); actual != -testCase.sign {
				t.Errorf("Compare(%q, %q) = %d, want %d", testCase.right, testCase.left, actual, -testCase.sign)
			}
		})
	}

	names := []string{"Chapter 10", "chapter 2", "Chapter 1", "appendix", "Zebra", "chapter 1", "10 things", "9 things"}
	sort.Slice(names, func(first int, second int) bool { return Compare(names[first], names[second]) < 0 })
	expected := []string{"9 things", "10 things", "appendix", "Chapter 1", "chapter 1", "chapter 2", "Chapter 10", "Zebra"}
	if strings.Join(names, "|") != strings.Join(expected, "|") {
		t.Errorf("sorted names = %q, want %q", names, expected)
	}
}

func sign(value int) int {
	switch {
	case value < 0:
		return -1
	case value > 0:
		return 1
	}
	return 0
}

func TestExtensionPicksLongestSuffix(t *testing.T) {
	cases := []struct {
		name     string
		expected string
	}{
		{"notes.md", "md"},
		{"Report.PDF", "pdf"},
		{"site.tar.gz", "tar.gz"},
		{"SITE.TAR.GZ", "tar.gz"},
		{"backup.tar.bz2", "tar.bz2"},
		{"backup.tar.xz", "tar.xz"},
		{"backup.tar.zst", "tar.zst"},
		{"standup.meeting.json", "meeting.json"},
		{"types.d.ts", "d.ts"},
		{"Report.v2.pdf", "pdf"},
		{"archive.gz", "gz"},
		{"Makefile", ""},
		{".gitignore", ""},
		{".env.local", "local"},
		{"trailing.", ""},
		{"", ""},
		// A name made only of a multi-part suffix has no stem to keep.
		{".tar.gz", "gz"},
		{"meeting.json", "json"},
	}
	for _, testCase := range cases {
		if actual := Extension(testCase.name); actual != testCase.expected {
			t.Errorf("Extension(%q) = %q, want %q", testCase.name, actual, testCase.expected)
		}
	}
}

func TestStemKeepsInternalDots(t *testing.T) {
	cases := map[string]string{
		"Report.v2.pdf": "Report.v2",
		"Scope.pdf":     "Scope",
		"Scope.md":      "Scope",
		"Makefile":      "Makefile",
		".gitignore":    ".gitignore",
		"index.db":      "index",
		"":              "",
	}
	for name, expected := range cases {
		if actual := Stem(name); actual != expected {
			t.Errorf("Stem(%q) = %q, want %q", name, actual, expected)
		}
	}
}

func TestValidateNameRejectsReservedAndControl(t *testing.T) {
	cases := []struct {
		name  string
		input string
		valid bool
	}{
		{"an ordinary name", "Annual planning", true},
		{"a name with an extension", "notes.md", true},
		{"a leading underscore", "_index.md", true},
		{"interior dots and spaces", "Report v2.1 final.pdf", true},
		{"accents and other scripts", composedCafe + " \u65e5\u672c\u8a9e.md", true},
		{"the longest allowed name", strings.Repeat("a", MaximumNameBytes), true},
		{"empty", "", false},
		{"only spaces", "   ", false},
		{"leading space", " notes.md", false},
		{"trailing space", "notes.md ", false},
		{"trailing tab", "notes.md\t", false},
		{"a single dot", ".", false},
		{"two dots", "..", false},
		{"a slash", "a/b", false},
		{"a backslash", `a\b`, false},
		{"a leading period", ".hidden", false},
		{"one byte too long", strings.Repeat("a", MaximumNameBytes+1), false},
		{"too long in bytes, not in characters", strings.Repeat("\u00e9", MaximumNameBytes/2+1), false},
		{"a null byte", "a\x00b", false},
		{"a line break", "a\nb", false},
		{"a tab inside", "a\tb", false},
		{"an escape character", "a\x1bb", false},
		{"a delete character", "a\x7fb", false},
		{"invalid text", "a\xffb", false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := ValidateName(testCase.input)
			if testCase.valid {
				if err != nil {
					t.Fatalf("ValidateName(%q) = %v, want no error", testCase.input, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateName(%q) accepted the name", testCase.input)
			}
			if !failures.Is(err, failures.KindNameInvalid) {
				t.Errorf("ValidateName(%q) = %v, want a %s failure", testCase.input, err, failures.KindNameInvalid)
			}
			if failures.MessageOf(err) == "" {
				t.Errorf("ValidateName(%q) gave no message for the user", testCase.input)
			}
		})
	}
}

func TestValidateDestinationLimitsWholePath(t *testing.T) {
	if err := ValidateDestination("/" + strings.Repeat("a", MaximumPathBytes-1)); err != nil {
		t.Errorf("a path of exactly %d bytes was refused: %v", MaximumPathBytes, err)
	}
	err := ValidateDestination("/" + strings.Repeat("a", MaximumPathBytes))
	if !failures.Is(err, failures.KindNameInvalid) {
		t.Errorf("a path of %d bytes gave %v, want a %s failure", MaximumPathBytes+1, err, failures.KindNameInvalid)
	}
}

func TestNumberedNameKeepsExtension(t *testing.T) {
	cases := []struct {
		name     string
		number   int
		expected string
	}{
		{"notes.md", 2, "notes 2.md"},
		{"notes.md", 10, "notes 10.md"},
		{"notes.md", 123, "notes 123.md"},
		{"Report.PDF", 3, "Report 3.PDF"},
		{"site.tar.gz", 2, "site 2.tar.gz"},
		{"standup.meeting.json", 2, "standup 2.meeting.json"},
		{"Report.v2.pdf", 2, "Report.v2 2.pdf"},
		{"Makefile", 2, "Makefile 2"},
		{"Annual planning", 4, "Annual planning 4"},
		{".gitignore", 2, ".gitignore 2"},
		{"trailing.", 2, "trailing. 2"},
		{"notes.md", 0, "notes 0.md"},
	}
	for _, testCase := range cases {
		if actual := NumberedName(testCase.name, testCase.number); actual != testCase.expected {
			t.Errorf("NumberedName(%q, %d) = %q, want %q", testCase.name, testCase.number, actual, testCase.expected)
		}
	}
}

// An extension whose lowercase form has another byte length must not make
// the numbered name cut a character in two: the Kelvin sign is three bytes
// and lowercases to the one-byte "k".
func TestNumberedNameKeepsExtensionBytes(t *testing.T) {
	cases := map[string]string{
		"Temperature.\u212a": "Temperature 2.\u212a",
		"notes.\u0130":       "notes 2.\u0130",
		"\u212a.md":          "\u212a 2.md",
	}
	for name, expected := range cases {
		actual := NumberedName(name, 2)
		if !utf8.ValidString(actual) {
			t.Errorf("NumberedName(%q, 2) = %q, which is not valid text", name, actual)
		}
		if actual != expected {
			t.Errorf("NumberedName(%q, 2) = %q, want %q", name, actual, expected)
		}
	}
}

func TestEscapesDetectsTraversal(t *testing.T) {
	cases := []struct {
		input    string
		expected bool
	}{
		{"", false},
		{"projects/a/notes.md", false},
		{"projects/..hidden/notes.md", false},
		{"projects/a..b", false},
		{"projects/.../a", false},
		{"./projects", false},
		{"..", true},
		{"../outside", true},
		{"projects/../../outside", true},
		{"projects/a/..", true},
		{"projects/../a", true},
		{`projects\..\..\outside`, true},
		{`..\outside`, true},
		{"/etc/passwd", true},
		{`\etc\passwd`, true},
		{"projects/a\x00/../b", true},
		{"notes\x00.md", true},
	}
	for _, testCase := range cases {
		if actual := Escapes(testCase.input); actual != testCase.expected {
			t.Errorf("Escapes(%q) = %v, want %v", testCase.input, actual, testCase.expected)
		}
	}
}
