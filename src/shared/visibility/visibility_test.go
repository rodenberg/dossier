package visibility

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// compile builds rules and fails the test on a pattern problem.
func compile(t *testing.T, configuration Configuration) *Rules {
	t.Helper()
	rules, problems := Compile(configuration)
	if len(problems) > 0 {
		t.Fatalf("unexpected pattern problems: %v", problems)
	}
	return rules
}

// withPatterns builds rules on a case-insensitive volume from user patterns
// alone, so a result cannot come from the default exclusions.
func withPatterns(t *testing.T, patterns ...string) *Rules {
	t.Helper()
	return compile(t, Configuration{Patterns: patterns})
}

func TestInternalNamesAreHiddenAtEveryDepth(t *testing.T) {
	// No editable pattern and a shown inbox: nothing a user can set exposes
	// an internal path.
	rules := compile(t, Configuration{DatabaseName: "Catalog.db", InboxPath: "inbox", ShowInbox: true})
	internal := []string{
		"_.md",
		"projects/_.md",
		"projects/Annual planning/_.md",
		"projects/Annual planning/reports/2026/_.md",
		"_.MD",
		"index.db",
		"projects/index.db",
		"projects/a/b/c/index.db",
		"INDEX.DB",
		"index.db-journal",
		"index.db-wal",
		"index.db-shm",
		"projects/a/index.db-wal",
		"content.db",
		"content.db-journal",
		"content.db-wal",
		"content.db-shm",
		"dossier.db",
		"dossier.db-wal",
		"catalog.db",
		"Catalog.db",
		"projects/a/catalog.db-shm",
		"index (Ron's conflicted copy 2026-12-18).db",
		"projects/index (Ron's conflicted copy 2026-12-18).db",
		"index (Ron's conflicted copy 2026-12-18).db-wal",
		"content (conflicted copy).db",
		"dossier (Ron's conflicted copy 2026-12-18).db",
		"catalog (Ron's conflicted copy 2026-12-18).db",
		"_ (Ron's conflicted copy 2026-12-18).md",
		"projects/a/_ (Ron's conflicted copy 2026-12-18).md",
		".dossier-staging-0b0e4a",
		"projects/a/.dossier-staging-0b0e4a",
		"projects/a/.dossier-publish.tmp",
		"inbox/_.md",
		"inbox/unknown/index.db",
	}
	for _, relativePath := range internal {
		for _, isDirectory := range []bool{false, true} {
			if class := rules.Classify(relativePath, isDirectory); class != ClassInternal {
				t.Errorf("Classify(%q, directory %v) = %s, want %s", relativePath, isDirectory, class, ClassInternal)
			}
		}
		if !rules.Internal(relativePath, false) {
			t.Errorf("Internal(%q) = false", relativePath)
		}
		if rules.Listed(relativePath, false) || rules.Eligible(relativePath, false) || rules.Intake(relativePath) {
			t.Errorf("%q is internal but listed, eligible or taken in", relativePath)
		}
	}

	// Everything inside a transaction folder is internal too.
	if class := rules.Classify("projects/a/.dossier-staging-0b0e4a/notes.md", false); class != ClassInternal {
		t.Errorf("a file inside a staging folder is %s, want %s", class, ClassInternal)
	}

	ordinary := []string{
		"_index.md",
		"projects/a/_index.md",
		"__.md",
		"_.markdown",
		"_.md.txt",
		"index.md",
		"projects/a/index.db.md",
		"index.database",
		"dossier.md",
		"dossier-staging-notes.md",
		"content.dbx",
		"my index.db",
	}
	for _, relativePath := range ordinary {
		if class := rules.Classify(relativePath, false); class != ClassVisible {
			t.Errorf("Classify(%q) = %s, want %s", relativePath, class, ClassVisible)
		}
	}
}

// A conflicted copy of a note that shares its stem with a database is the
// user's own content: hiding it would hide the conflict to resolve.
func TestConflictedCopiesOfNotesStayVisible(t *testing.T) {
	rules := compile(t, Configuration{DatabaseName: "dossier.db"})
	for _, relativePath := range []string{
		"index (Ron's conflicted copy 2026-12-18).md",
		"projects/a/index (Ron's conflicted copy 2026-12-18).md",
		"content (Ron's conflicted copy 2026-12-18).docx",
		"dossier (conflicted copy).pdf",
	} {
		if class := rules.Classify(relativePath, false); class != ClassVisible {
			t.Errorf("Classify(%q) = %s, want %s", relativePath, class, ClassVisible)
		}
	}
}

func TestProtectedCredentialsAreHidden(t *testing.T) {
	// The user removed every pattern, ".*" included: credentials stay hidden.
	rules := compile(t, Configuration{InboxPath: "inbox", ShowInbox: true})
	cases := []struct {
		path        string
		isDirectory bool
	}{
		{".env", false},
		{".env.local", false},
		{".env.production", false},
		{".envrc", false},
		{".ENV", false},
		{"projects/a/.env", false},
		{".env", true},
		{".env/values.txt", false},
		{".ssh", true},
		{".ssh/config", false},
		{"backup/.ssh/known_hosts", false},
		{".gnupg", true},
		{".gnupg/pubring.kbx", false},
		{".aws", true},
		{".aws/credentials", false},
		{".netrc", false},
		{".npmrc", false},
		{".pypirc", false},
		{".htpasswd", false},
		{".pgpass", false},
		{"credentials", false},
		{"credentials.json", false},
		{"projects/a/Credentials.JSON", false},
		{"secrets.json", false},
		{"secrets.yaml", false},
		{"secrets.yml", false},
		{"id_rsa", false},
		{"id_dsa", false},
		{"id_ecdsa", false},
		{"keys/id_ed25519", false},
		{"server.pem", false},
		{"projects/a/Server.PEM", false},
		{"certificate.p12", false},
		{"certificate.pfx", false},
		{"release.keystore", false},
		{"release.jks", false},
		{"passwords.kdbx", false},
		{"putty.ppk", false},
		{"service-account.json", false},
		{"prod-service-account.json", false},
		{"inbox/unknown/.env", false},
		{"inbox/unknown/server.pem", false},
	}
	for _, testCase := range cases {
		if class := rules.Classify(testCase.path, testCase.isDirectory); class != ClassProtected {
			t.Errorf("Classify(%q, directory %v) = %s, want %s", testCase.path, testCase.isDirectory, class, ClassProtected)
		}
		if rules.Listed(testCase.path, testCase.isDirectory) || rules.Eligible(testCase.path, testCase.isDirectory) {
			t.Errorf("%q is protected but listed or eligible", testCase.path)
		}
		if !testCase.isDirectory && rules.Intake(testCase.path) {
			t.Errorf("%q is protected but taken in", testCase.path)
		}
	}

	ordinary := []struct {
		path        string
		isDirectory bool
	}{
		{"id_rsa.pub", false},
		{"credentials.md", false},
		{"my credentials.txt", false},
		{"secrets.md", false},
		{"environment.md", false},
		{"notes about .env files.md", false},
		{"pem.md", false},
		{"account.json", false},
		// Only files are keys: a folder named like one is a folder.
		{"exports.pem", true},
		{"credentials", true},
		{"credentials/readme.md", false},
	}
	for _, testCase := range ordinary {
		if class := rules.Classify(testCase.path, testCase.isDirectory); class != ClassVisible {
			t.Errorf("Classify(%q, directory %v) = %s, want %s", testCase.path, testCase.isDirectory, class, ClassVisible)
		}
	}
}

func TestProtectionWinsOverPatternsAndInbox(t *testing.T) {
	rules := compile(t, Configuration{Patterns: DefaultPatterns(), InboxPath: "inbox", ShowInbox: true})
	cases := map[string]Class{
		".env":                         ClassProtected,
		".ssh/config":                  ClassProtected,
		"inbox/.env":                   ClassProtected,
		".dossier-staging-1/note.md":   ClassInternal,
		"inbox/_.md":                   ClassInternal,
		"node_modules/pkg/_.md":        ClassInternal,
		"node_modules/pkg/server.pem":  ClassProtected,
		"inbox/unknown/.DS_Store":      ClassIgnored,
		"inbox/unknown/scan.pdf":       ClassInbox,
		"projects/a/scan.pdf":          ClassVisible,
		"":                             ClassVisible,
		"/":                            ClassVisible,
		"projects/a/.hidden/server.md": ClassIgnored,
	}
	for relativePath, expected := range cases {
		if class := rules.Classify(relativePath, false); class != expected {
			t.Errorf("Classify(%q) = %s, want %s", relativePath, class, expected)
		}
	}
}

func TestDefaultPatternsHideDotFilesNotUnderscores(t *testing.T) {
	if problems := ValidatePatterns(DefaultPatterns(), false); len(problems) > 0 {
		t.Fatalf("the default patterns do not validate: %v", problems)
	}
	rules := Permissive(false)
	hidden := []struct {
		path        string
		isDirectory bool
	}{
		{".git", true},
		{".git/config", false},
		{".obsidian", true},
		{".obsidian/workspace.json", false},
		{".DS_Store", false},
		{"projects/a/.DS_Store", false},
		{".trash", true},
		{"projects/a/.hidden.md", false},
		{"node_modules", true},
		{"projects/site/node_modules/left-pad/index.js", false},
		{"__pycache__", true},
		{"scripts/__pycache__/tool.cpython-312.pyc", false},
		{"report.pdf.crdownload", false},
		{"report.pdf.download", true},
		{"movie.mp4.part", false},
		{"movie.mp4.partial", false},
		{"scratch.tmp", false},
		{"~$Budget.xlsx", false},
		{"projects/a/~$Report.docx", false},
		{"Thumbs.db", false},
		{"desktop.ini", false},
		// The Finder custom folder icon is "Icon" followed by a carriage return.
		{"Icon\r", false},
		{"projects/a/Icon\r", false},
	}
	for _, testCase := range hidden {
		if class := rules.Classify(testCase.path, testCase.isDirectory); class != ClassIgnored {
			t.Errorf("Classify(%q, directory %v) = %s, want %s", testCase.path, testCase.isDirectory, class, ClassIgnored)
		}
	}

	shown := []struct {
		path        string
		isDirectory bool
	}{
		{"_index.md", false},
		{"projects/a/_index.md", false},
		{"_drafts", true},
		{"_drafts/idea.md", false},
		{"projects/_archive/2024/notes.md", false},
		{"__init__.py", false},
		{"notes.md", false},
		{"projects/Annual planning/Scope.pdf", false},
		{"a.b.c.md", false},
		{"template.md", false},
		{"partial.md", false},
		{"download", true},
		{"$budget.xlsx", false},
		{"modules", true},
		// Names close to an OS artifact are ordinary content.
		{"Icon", true},
		{"Icons", true},
		{"Icons/app.png", false},
		{"Icon1.png", false},
		{"Icon.png", false},
	}
	for _, testCase := range shown {
		if class := rules.Classify(testCase.path, testCase.isDirectory); class != ClassVisible {
			t.Errorf("Classify(%q, directory %v) = %s, want %s", testCase.path, testCase.isDirectory, class, ClassVisible)
		}
	}

	for _, pattern := range DefaultPatterns() {
		if strings.HasPrefix(pattern, "_") && strings.ContainsAny(pattern[1:2], "*?") {
			t.Errorf("default pattern %q hides every name with a leading underscore", pattern)
		}
	}
}

func TestDefaultPatternsFollowVolumeCase(t *testing.T) {
	if class := Permissive(false).Classify("THUMBS.DB", false); class != ClassIgnored {
		t.Errorf("on a case-insensitive volume THUMBS.DB is %s, want %s", class, ClassIgnored)
	}
	if class := Permissive(false).Classify("Node_Modules/pkg/index.js", false); class != ClassIgnored {
		t.Errorf("on a case-insensitive volume Node_Modules is %s, want %s", class, ClassIgnored)
	}
	if class := Permissive(true).Classify("Node_Modules/pkg/index.js", false); class != ClassVisible {
		t.Errorf("on a case-sensitive volume Node_Modules is %s, want %s", class, ClassVisible)
	}
	if class := Permissive(true).Classify("node_modules/pkg/index.js", false); class != ClassIgnored {
		t.Errorf("on a case-sensitive volume node_modules is %s, want %s", class, ClassIgnored)
	}
}

func TestPatternSyntax(t *testing.T) {
	const decomposedCafe, composedCafe = "cafe\u0301", "caf\u00e9"
	cases := []struct {
		name          string
		patterns      []string
		path          string
		isDirectory   bool
		caseSensitive bool
		ignored       bool
	}{
		{"a bare name matches at the root", []string{"drafts"}, "drafts", true, false, true},
		{"a bare name matches a basename anywhere", []string{"drafts"}, "projects/a/drafts", true, false, true},
		{"a bare name matches a file too", []string{"drafts"}, "projects/a/drafts", false, false, true},
		{"a bare name is a whole name, not a prefix", []string{"drafts"}, "projects/a/drafts-2026", true, false, false},
		{"a bare name is a whole name, not a suffix", []string{"drafts"}, "projects/a/old drafts", true, false, false},
		{"a bare pattern matches a basename anywhere", []string{"*.bak"}, "projects/a/b/notes.md.bak", false, false, true},
		{"a bare pattern leaves other names alone", []string{"*.bak"}, "projects/a/b/notes.bak.md", false, false, false},
		{"a star matches nothing", []string{"notes*"}, "notes", false, false, true},
		{"a star matches several characters", []string{"notes*"}, "notes-2026.md", false, false, true},
		{"several stars in one name", []string{"a*b*c"}, "a1b22c", false, false, true},
		{"several stars need every literal", []string{"a*b*c"}, "a1c", false, false, false},
		{"a question mark is one character", []string{"note?.md"}, "note1.md", false, false, true},
		{"a question mark is not zero characters", []string{"note?.md"}, "note.md", false, false, false},
		{"a question mark is not two characters", []string{"note?.md"}, "note12.md", false, false, false},
		{"a question mark is one character, not one byte", []string{"caf?"}, composedCafe, false, false, true},
		{"a leading slash anchors to the root", []string{"/drafts"}, "drafts", true, false, true},
		{"an anchored name does not match deeper", []string{"/drafts"}, "projects/drafts", true, false, false},
		{"an inner slash anchors to the root", []string{"projects/drafts"}, "projects/drafts", true, false, true},
		{"an anchored path does not match deeper", []string{"projects/drafts"}, "archive/projects/drafts", true, false, false},
		{"an anchored path matches whole elements", []string{"projects/drafts"}, "projects/drafts-old", true, false, false},
		{"a star stays within one element", []string{"projects/*/drafts"}, "projects/a/drafts", true, false, true},
		{"a star does not span two elements", []string{"projects/*/drafts"}, "projects/a/b/drafts", true, false, false},
		{"a star does not span zero elements", []string{"projects/*/drafts"}, "projects/drafts", true, false, false},
		{"a star does not cross a slash inside a name", []string{"projects/a*"}, "projects/a/b", true, false, true},
		{"two stars span zero elements", []string{"projects/**/drafts"}, "projects/drafts", true, false, true},
		{"two stars span one element", []string{"projects/**/drafts"}, "projects/a/drafts", true, false, true},
		{"two stars span several elements", []string{"projects/**/drafts"}, "projects/a/b/c/drafts", true, false, true},
		{"two stars keep the anchor before them", []string{"projects/**/drafts"}, "archive/a/drafts", true, false, false},
		{"leading two stars match at the root", []string{"**/drafts"}, "drafts", true, false, true},
		{"leading two stars match at any depth", []string{"**/drafts"}, "a/b/drafts", true, false, true},
		{"trailing two stars match everything below", []string{"archive/**"}, "archive/2024/notes.md", false, false, true},
		{"trailing two stars stay under their anchor", []string{"archive/**"}, "projects/archive/notes.md", false, false, false},
		{"a trailing slash matches a directory", []string{"build/"}, "projects/site/build", true, false, true},
		{"a trailing slash does not match a file", []string{"build/"}, "projects/site/build", false, false, false},
		{"a trailing slash on an anchored path", []string{"projects/site/build/"}, "projects/site/build", true, false, true},
		{"a hash is an ordinary character", []string{"#archive"}, "projects/#archive", true, false, true},
		{"a hash line is not a comment that hides its text", []string{"# archive"}, "archive", true, false, false},
		{"a hash line matches its own text", []string{"# archive"}, "# archive", true, false, true},
		{"there is no negation", []string{"*.log", "!keep.log"}, "keep.log", false, false, true},
		{"an exclamation mark is an ordinary character", []string{"!keep.log"}, "!keep.log", false, false, true},
		{"brackets are not a character class", []string{"note[12].md"}, "note1.md", false, false, false},
		{"brackets match themselves", []string{"note[12].md"}, "note[12].md", false, false, true},
		{"a dot is not any character", []string{"a.md"}, "axmd", false, false, false},
		{"regular expression syntax is literal", []string{"a+(b|c)$"}, "a+(b|c)$", false, false, true},
		{"regular expression syntax does not run", []string{"a+(b|c)$"}, "aab", false, false, false},
		{"case is ignored on an insensitive volume", []string{"Drafts"}, "projects/a/DRAFTS", true, false, true},
		{"case counts on a sensitive volume", []string{"Drafts"}, "projects/a/drafts", true, true, false},
		{"the same case matches on a sensitive volume", []string{"Drafts"}, "projects/a/Drafts", true, true, true},
		{"an anchored path ignores case on an insensitive volume", []string{"Projects/Old"}, "projects/old", true, false, true},
		{"a decomposed pattern matches a composed path", []string{decomposedCafe}, "projects/" + composedCafe, true, false, true},
		{"a composed pattern matches a decomposed path", []string{composedCafe}, "projects/" + decomposedCafe, true, true, true},
		{"spaces around a pattern are dropped", []string{"   drafts\t"}, "drafts", true, false, true},
		{"spaces inside a pattern are kept", []string{"My Drafts"}, "projects/My Drafts", true, false, true},
		{"blank lines match nothing", []string{"", "   ", "\t"}, "projects/a/notes.md", false, false, false},
		{"no pattern matches nothing", nil, "projects/a/notes.md", false, false, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rules := compile(t, Configuration{Patterns: testCase.patterns, CaseSensitive: testCase.caseSensitive})
			class := rules.Classify(testCase.path, testCase.isDirectory)
			if testCase.ignored && class != ClassIgnored {
				t.Errorf("patterns %q: Classify(%q) = %s, want %s", testCase.patterns, testCase.path, class, ClassIgnored)
			}
			if !testCase.ignored && class != ClassVisible {
				t.Errorf("patterns %q: Classify(%q) = %s, want %s", testCase.patterns, testCase.path, class, ClassVisible)
			}
		})
	}
}

func TestParsePatternsKeepsLinePositions(t *testing.T) {
	lines := ParsePatterns("drafts\r\n\r\n  *.tmp  \n# kept\n\narchive/")
	expected := []string{"drafts", "", "*.tmp", "# kept", "", "archive/"}
	if strings.Join(lines, "|") != strings.Join(expected, "|") {
		t.Fatalf("ParsePatterns = %q, want %q", lines, expected)
	}
	rules, problems := Compile(Configuration{Patterns: lines})
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if len(rules.patterns) != 4 {
		t.Errorf("%d patterns were compiled, want 4: blank lines are dropped", len(rules.patterns))
	}
	if class := rules.Classify("projects/a/x.tmp", false); class != ClassIgnored {
		t.Errorf("the pattern after a blank line is not applied: %s", class)
	}
}

func TestInvalidPatternsReportLineNumbers(t *testing.T) {
	text := strings.Join([]string{
		"drafts",          // 1
		"",                // 2
		"../outside",      // 3: traversal
		"# literal",       // 4
		"projects/../etc", // 5: traversal inside
		"draft**",         // 6: ** inside a name
		"**",              // 7: ** alone
		"a//b",            // 8: empty element
		"/",               // 9: no name
		`back\slash`,      // 10: backslash
		"./here/x",        // 11: current directory
		"*.tmp",           // 12
		"**/",             // 13: ** alone, as a directory
		"a/**b/c",         // 14: ** inside a name of a path
	}, "\n")
	invalidLines := []int{3, 5, 6, 7, 8, 9, 10, 11, 13, 14}

	for _, newline := range []string{"\n", "\r\n"} {
		lines := ParsePatterns(strings.ReplaceAll(text, "\n", newline))
		problems := ValidatePatterns(lines, false)
		if len(problems) != len(invalidLines) {
			t.Fatalf("ValidatePatterns found %d problems, want %d: %v", len(problems), len(invalidLines), problems)
		}
		for index, problem := range problems {
			if problem.Line != invalidLines[index] {
				t.Errorf("problem %d is on line %d, want line %d (%q)", index, problem.Line, invalidLines[index], problem.Pattern)
			}
			if problem.Pattern != lines[problem.Line-1] {
				t.Errorf("problem on line %d names %q, want %q", problem.Line, problem.Pattern, lines[problem.Line-1])
			}
			if problem.Message == "" {
				t.Errorf("problem on line %d has no message", problem.Line)
			}
			if expected := "line " + itoa(problem.Line) + ": "; !strings.HasPrefix(problem.Error(), expected) {
				t.Errorf("problem text %q does not start with %q", problem.Error(), expected)
			}
		}

		// Compile reports the same lines, leaves them out and keeps the rest.
		rules, compileProblems := Compile(Configuration{Patterns: lines})
		if len(compileProblems) != len(invalidLines) {
			t.Fatalf("Compile found %d problems, want %d", len(compileProblems), len(invalidLines))
		}
		for index, problem := range compileProblems {
			if problem.Line != invalidLines[index] {
				t.Errorf("Compile problem %d is on line %d, want %d", index, problem.Line, invalidLines[index])
			}
		}
		if class := rules.Classify("projects/a/drafts", true); class != ClassIgnored {
			t.Errorf("a valid pattern beside invalid ones is not applied: %s", class)
		}
		if class := rules.Classify("projects/a/x.tmp", false); class != ClassIgnored {
			t.Errorf("a valid pattern after invalid ones is not applied: %s", class)
		}
		if class := rules.Classify("projects/a/notes.md", false); class != ClassVisible {
			t.Errorf("an invalid pattern hides ordinary content: %s", class)
		}
		if class := rules.Classify("projects/a/_.md", false); class != ClassInternal {
			t.Errorf("the built-in protections were lost with invalid patterns: %s", class)
		}
	}

	if problems := ValidatePatterns([]string{"drafts", "", "*.tmp", "projects/**/old", "#x", "!y"}, false); len(problems) != 0 {
		t.Errorf("valid patterns were refused: %v", problems)
	}
	if problems := ValidatePatterns([]string{"a\x00b"}, false); len(problems) != 1 || problems[0].Line != 1 {
		t.Errorf("a null byte in a pattern gave %v, want one problem on line 1", problems)
	}
}

func itoa(number int) string {
	digits := ""
	for number > 0 {
		digits = string(rune('0'+number%10)) + digits
		number /= 10
	}
	return digits
}

func TestDirectoryMatchPrunesDescendants(t *testing.T) {
	rules := compile(t, Configuration{Patterns: []string{"archive/", "projects/old", "*.bundle", "**/generated"}})
	cases := []struct {
		path        string
		isDirectory bool
		expected    Class
	}{
		{"archive", true, ClassIgnored},
		{"archive/2024", true, ClassIgnored},
		{"archive/2024/notes.md", false, ClassIgnored},
		{"projects/a/archive", true, ClassIgnored},
		{"projects/a/archive/deep/down/notes.md", false, ClassIgnored},
		// The directory-only pattern leaves a file of that name alone.
		{"projects/a/archive", false, ClassVisible},
		{"projects/old", true, ClassIgnored},
		{"projects/old/x/y/z.md", false, ClassIgnored},
		{"projects/older/x.md", false, ClassVisible},
		{"projects/a/data.bundle/manifest.json", false, ClassIgnored},
		{"projects/a/generated/api/index.md", false, ClassIgnored},
		{"projects/a/notes.md", false, ClassVisible},
	}
	for _, testCase := range cases {
		if class := rules.Classify(testCase.path, testCase.isDirectory); class != testCase.expected {
			t.Errorf("Classify(%q, directory %v) = %s, want %s", testCase.path, testCase.isDirectory, class, testCase.expected)
		}
	}

	// The built-in classes prune the same way.
	builtIn := compile(t, Configuration{})
	if class := builtIn.Classify(".ssh/keys/work/config", false); class != ClassProtected {
		t.Errorf("a file deep inside .ssh is %s, want %s", class, ClassProtected)
	}
	if class := builtIn.Classify(".dossier-staging-1/a/b/c.md", false); class != ClassInternal {
		t.Errorf("a file deep inside a staging folder is %s, want %s", class, ClassInternal)
	}
	if class := Permissive(false).Classify(".git/objects/ab/cdef", false); class != ClassIgnored {
		t.Errorf("a file deep inside a dot directory is %s, want %s", class, ClassIgnored)
	}
}

func TestInboxIsListedOnlyWhenShown(t *testing.T) {
	hidden := compile(t, Configuration{Patterns: DefaultPatterns(), InboxPath: "inbox"})
	shown := compile(t, Configuration{Patterns: DefaultPatterns(), InboxPath: "inbox", ShowInbox: true})
	inside := []struct {
		path        string
		isDirectory bool
	}{
		{"inbox", true},
		{"inbox/unknown", true},
		{"inbox/scan.pdf", false},
		{"inbox/unknown/scan.pdf", false},
		{"Inbox/Unknown/Scan.PDF", false},
	}
	for _, testCase := range inside {
		for name, rules := range map[string]*Rules{"hidden": hidden, "shown": shown} {
			if class := rules.Classify(testCase.path, testCase.isDirectory); class != ClassInbox {
				t.Errorf("%s inbox: Classify(%q) = %s, want %s", name, testCase.path, class, ClassInbox)
			}
			if !rules.InInbox(testCase.path) {
				t.Errorf("%s inbox: InInbox(%q) = false", name, testCase.path)
			}
			// The inbox never is ordinary content: no search, recents or links.
			if rules.Eligible(testCase.path, testCase.isDirectory) {
				t.Errorf("%s inbox: %q is eligible", name, testCase.path)
			}
			if !testCase.isDirectory && !rules.Intake(testCase.path) {
				t.Errorf("%s inbox: intake may not handle %q", name, testCase.path)
			}
		}
		if hidden.Listed(testCase.path, testCase.isDirectory) {
			t.Errorf("%q is listed although the inbox is not shown", testCase.path)
		}
		if !shown.Listed(testCase.path, testCase.isDirectory) {
			t.Errorf("%q is not listed although the inbox is shown", testCase.path)
		}
	}

	// A rule or a protection still applies inside a shown inbox.
	for relativePath, expected := range map[string]Class{
		"inbox/.DS_Store":          ClassIgnored,
		"inbox/unknown/x.tmp":      ClassIgnored,
		"inbox/unknown/server.pem": ClassProtected,
		"inbox/unknown/_.md":       ClassInternal,
	} {
		if class := shown.Classify(relativePath, false); class != expected {
			t.Errorf("Classify(%q) = %s, want %s", relativePath, class, expected)
		}
		if shown.Listed(relativePath, false) || shown.Intake(relativePath) {
			t.Errorf("%q is listed or taken in inside a shown inbox", relativePath)
		}
	}

	// Only whole path elements make a path part of the inbox.
	for _, relativePath := range []string{"inbox-archive/scan.pdf", "inboxes", "projects/inbox/scan.pdf", "projects/a/notes.md", ""} {
		if hidden.InInbox(relativePath) {
			t.Errorf("InInbox(%q) = true", relativePath)
		}
		if class := hidden.Classify(relativePath, false); class != ClassVisible {
			t.Errorf("Classify(%q) = %s, want %s", relativePath, class, ClassVisible)
		}
		if hidden.Intake(relativePath) {
			t.Errorf("intake may handle %q, which is outside the inbox", relativePath)
		}
	}

	nested := compile(t, Configuration{InboxPath: "/intake/Inbox/"})
	if !nested.InInbox("intake/inbox/unknown/a.pdf") || nested.InInbox("intake/a.pdf") {
		t.Error("a nested inbox path is not matched by whole elements")
	}

	sensitive := compile(t, Configuration{InboxPath: "inbox", CaseSensitive: true})
	if sensitive.InInbox("Inbox/scan.pdf") {
		t.Error("on a case-sensitive volume Inbox is not the inbox")
	}
	if !sensitive.InInbox("inbox/scan.pdf") {
		t.Error("on a case-sensitive volume inbox is the inbox")
	}

	none := compile(t, Configuration{ShowInbox: true})
	if none.InInbox("inbox/scan.pdf") || none.InInbox("") {
		t.Error("a dossier without an inbox has nothing in it")
	}
	if class := none.Classify("inbox/scan.pdf", false); class != ClassVisible {
		t.Errorf("without an inbox, inbox/scan.pdf is %s, want %s", class, ClassVisible)
	}
}

func TestConfigurationIsKept(t *testing.T) {
	configuration := Configuration{Patterns: []string{"drafts"}, DatabaseName: "catalog.db", InboxPath: "inbox", ShowInbox: true, CaseSensitive: true}
	rules := compile(t, configuration)
	kept := rules.Configuration()
	if kept.DatabaseName != configuration.DatabaseName || kept.InboxPath != configuration.InboxPath ||
		kept.ShowInbox != configuration.ShowInbox || kept.CaseSensitive != configuration.CaseSensitive ||
		strings.Join(kept.Patterns, "|") != "drafts" {
		t.Errorf("Configuration() = %+v, want %+v", kept, configuration)
	}
}

func TestPackagesAndLinksAreNotAllowed(t *testing.T) {
	packages := []string{
		"Dossier.app", "Photos Library.photoslibrary", "Budget.numbers", "Letter.pages", "Deck.key",
		"Notes.rtfd", "App.xcodeproj", "Backup.sparsebundle", "Song.band", "Report.pdf.download", "DOSSIER.APP",
	}
	for _, name := range packages {
		if !IsPackage(name) {
			t.Errorf("IsPackage(%q) = false", name)
		}
		if AllowedEntry(name, fs.ModeDir|0o755) {
			t.Errorf("the package %q is allowed as a directory", name)
		}
		// A regular file with such a name is a file: modern Pages and
		// Keynote documents are single files.
		if !AllowedEntry(name, 0o644) {
			t.Errorf("the regular file %q is not allowed", name)
		}
	}
	for _, name := range []string{"projects", "Annual planning", "v1.2", "app", "notes.md", "archive.2024"} {
		if IsPackage(name) {
			t.Errorf("IsPackage(%q) = true", name)
		}
		if !AllowedEntry(name, fs.ModeDir|0o755) {
			t.Errorf("the folder %q is not allowed", name)
		}
	}

	modes := []struct {
		name    string
		mode    fs.FileMode
		allowed bool
	}{
		{"regular file", 0o644, true},
		{"read-only file", 0o400, true},
		{"directory", fs.ModeDir | 0o755, true},
		{"symbolic link", fs.ModeSymlink | 0o777, false},
		{"symbolic link to a directory", fs.ModeDir | fs.ModeSymlink | 0o777, false},
		{"named pipe", fs.ModeNamedPipe | 0o644, false},
		{"socket", fs.ModeSocket | 0o644, false},
		{"device", fs.ModeDevice | 0o644, false},
		{"character device", fs.ModeDevice | fs.ModeCharDevice | 0o644, false},
		{"irregular file", fs.ModeIrregular | 0o644, false},
	}
	for _, testCase := range modes {
		if actual := AllowedMode(testCase.mode); actual != testCase.allowed {
			t.Errorf("AllowedMode(%s) = %v, want %v", testCase.name, actual, testCase.allowed)
		}
		if actual := AllowedEntry("item", testCase.mode); actual != testCase.allowed {
			t.Errorf("AllowedEntry(%s) = %v, want %v", testCase.name, actual, testCase.allowed)
		}
	}
}

// The modes a real directory listing reports for links are refused.
func TestLinksOnDiskAreNotAllowed(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "note.md"), []byte("# Note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(directory, "note.md"), filepath.Join(directory, "link-to-file.md")); err != nil {
		t.Skipf("this volume does not support symbolic links: %v", err)
	}
	if err := os.Symlink(filepath.Join(directory, "folder"), filepath.Join(directory, "link-to-folder")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(directory, "missing"), filepath.Join(directory, "dangling")); err != nil {
		t.Fatal(err)
	}
	expected := map[string]bool{"note.md": true, "folder": true, "link-to-file.md": false, "link-to-folder": false, "dangling": false}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(expected) {
		t.Fatalf("listed %d entries, want %d", len(entries), len(expected))
	}
	for _, entry := range entries {
		if actual := AllowedEntry(entry.Name(), entry.Type()); actual != expected[entry.Name()] {
			t.Errorf("AllowedEntry(%q) from the listing = %v, want %v", entry.Name(), actual, expected[entry.Name()])
		}
		information, err := os.Lstat(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if actual := AllowedMode(information.Mode()); actual != expected[entry.Name()] {
			t.Errorf("AllowedMode(%q) from Lstat = %v, want %v", entry.Name(), actual, expected[entry.Name()])
		}
	}
}
