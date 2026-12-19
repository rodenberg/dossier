package visibility

import (
	"fmt"
	"strings"

	"dossier/src/shared/pathkeys"
)

// PatternError names an exclusion line that cannot be used.
type PatternError struct {
	Line    int    `json:"line"`
	Pattern string `json:"pattern"`
	Message string `json:"message"`
}

// Error describes the problem with its line number.
func (problem PatternError) Error() string {
	return fmt.Sprintf("line %d: %s", problem.Line, problem.Message)
}

const spanningElement = "**"

// pattern is one compiled exclusion.
type pattern struct {
	// elements are the path elements to match; one element for a bare name.
	elements []string
	// anchored patterns hold a slash and match from the dossier root; the
	// others match a basename anywhere.
	anchored bool
	// directoryOnly patterns end with a slash.
	directoryOnly bool
}

// ParsePatterns splits the text of the ignore field into lines. Blank lines
// are dropped; a # is an ordinary character, not a comment.
func ParsePatterns(text string) []string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	return lines
}

// ValidatePatterns returns the problems of the lines, with line numbers
// counted from one over the text as typed, blank lines included.
func ValidatePatterns(lines []string, caseSensitive bool) []PatternError {
	var problems []PatternError
	for index, line := range lines {
		if _, problem := compilePattern(line, caseSensitive); problem != "" {
			problems = append(problems, PatternError{Line: index + 1, Pattern: line, Message: problem})
		}
	}
	return problems
}

// compilePattern returns nil without a problem for a blank line.
func compilePattern(line string, caseSensitive bool) (*pattern, string) {
	text := strings.TrimSpace(line)
	if text == "" {
		return nil, ""
	}
	if strings.ContainsRune(text, 0) || strings.ContainsAny(text, "\n\r") {
		return nil, "A pattern cannot contain control characters."
	}
	if strings.Contains(text, "\\") {
		return nil, "Use forward slashes in patterns."
	}
	compiled := pattern{}
	if strings.HasSuffix(text, "/") {
		compiled.directoryOnly = true
		text = strings.TrimRight(text, "/")
	}
	if strings.Contains(text, "/") {
		compiled.anchored = true
		text = strings.TrimLeft(text, "/")
	}
	if text == "" {
		return nil, "A pattern needs a name."
	}
	for _, element := range strings.Split(text, "/") {
		switch {
		case element == "":
			return nil, "A pattern cannot contain an empty path element."
		case element == ".." || element == ".":
			return nil, "A pattern cannot leave the dossier with \".\" or \"..\"."
		case strings.Contains(element, spanningElement) && element != spanningElement:
			return nil, "\"**\" must be a whole path element, such as \"**/drafts\"."
		}
		compiled.elements = append(compiled.elements, pathkeys.Key(element, caseSensitive))
	}
	if !compiled.anchored && compiled.elements[0] == spanningElement {
		return nil, "\"**\" needs a path, such as \"**/drafts\"."
	}
	return &compiled, ""
}

// matches reports whether the pattern excludes the path made of elements.
func (candidate pattern) matches(elements []string, isDirectory bool) bool {
	if candidate.directoryOnly && !isDirectory {
		return false
	}
	if !candidate.anchored {
		return matchElement(candidate.elements[0], elements[len(elements)-1])
	}
	return matchElements(candidate.elements, elements)
}

// matchElements matches whole path elements; "**" spans zero or more.
func matchElements(patternElements []string, elements []string) bool {
	if len(patternElements) == 0 {
		return len(elements) == 0
	}
	if patternElements[0] == spanningElement {
		for skipped := 0; skipped <= len(elements); skipped++ {
			if matchElements(patternElements[1:], elements[skipped:]) {
				return true
			}
		}
		return false
	}
	if len(elements) == 0 || !matchElement(patternElements[0], elements[0]) {
		return false
	}
	return matchElements(patternElements[1:], elements[1:])
}

// matchElement matches one path element: "*" stays within it, "?" is one
// character, everything else is literal.
func matchElement(glob string, name string) bool {
	return matchRunes([]rune(glob), []rune(name))
}

func matchRunes(glob []rune, name []rune) bool {
	for len(glob) > 0 {
		switch glob[0] {
		case '*':
			for len(glob) > 0 && glob[0] == '*' {
				glob = glob[1:]
			}
			if len(glob) == 0 {
				return true
			}
			for start := 0; start <= len(name); start++ {
				if matchRunes(glob, name[start:]) {
					return true
				}
			}
			return false
		case '?':
			if len(name) == 0 {
				return false
			}
		default:
			if len(name) == 0 || glob[0] != name[0] {
				return false
			}
		}
		glob, name = glob[1:], name[1:]
	}
	return len(name) == 0
}
