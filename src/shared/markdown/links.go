// Package markdown renders notes to safe HTML and reads what the index
// needs out of them: title, headings, text and links. Wikilinks are
// understood; raw HTML, remote images and scripts never reach the page.
package markdown

import (
	"net/url"
	"strings"

	"dossier/src/shared/frontmatter"
)

// LinkKind tells the syntax a link was written in.
type LinkKind string

// Link kinds.
const (
	// LinkWiki is "[[target#heading|label]]".
	LinkWiki LinkKind = "wikilink"
	// LinkEmbed is "![[target]]".
	LinkEmbed LinkKind = "embed"
	// LinkInline is "[label](target)".
	LinkInline LinkKind = "markdown"
	// LinkImage is "![alt](target)".
	LinkImage LinkKind = "image"
)

// Link is one link found in the source of a note, with the byte ranges
// needed to rewrite its target and nothing else.
type Link struct {
	Kind LinkKind
	// Target is the decoded path or address, without its anchor.
	Target string
	// Anchor is the heading after "#", without the "#".
	Anchor string
	// Label is the display text, empty when the link has none of its own.
	Label string
	// Start and End delimit the whole link in the source.
	Start, End int
	// TargetStart and TargetEnd delimit the target path, without anchor,
	// label, title or angle brackets.
	TargetStart, TargetEnd int
}

// External reports whether the target is an address with a scheme rather
// than a path inside the dossier.
func (link Link) External() bool {
	return hasScheme(link.Target)
}

func hasScheme(target string) bool {
	index := strings.Index(target, ":")
	if index <= 0 {
		return false
	}
	for position, character := range target[:index] {
		isLetter := (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
		isOther := position > 0 && ((character >= '0' && character <= '9') || character == '+' || character == '-' || character == '.')
		if !isLetter && !isOther {
			return false
		}
	}
	// "C:\notes" is a drive letter, not a scheme.
	return index > 1
}

// ScanLinks finds the links of a note, skipping frontmatter, fenced code
// blocks and inline code.
func ScanLinks(source []byte) []Link {
	return scanLinksFrom(source, bodyOffset(source))
}

// scanLinksFrom scans from an offset. A body already cut from its
// frontmatter is scanned from zero: a rule on its first line is not a
// second frontmatter block.
func scanLinksFrom(source []byte, offset int) []Link {
	var links []Link
	inFence, fenceMarker := false, ""
	for offset < len(source) {
		lineEnd := offset
		for lineEnd < len(source) && source[lineEnd] != '\n' {
			lineEnd++
		}
		line := string(source[offset:lineEnd])
		trimmed := strings.TrimLeft(line, " \t")
		switch {
		case inFence:
			if strings.HasPrefix(trimmed, fenceMarker) && strings.TrimRight(strings.TrimLeft(trimmed, fenceMarker[:1]), " \t\r") == "" {
				inFence = false
			}
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			inFence, fenceMarker = true, trimmed[:3]
		default:
			links = append(links, scanLine(line, offset)...)
		}
		offset = lineEnd + 1
	}
	return links
}

// bodyOffset returns where the body starts, after a frontmatter block. It
// follows frontmatter.Split, so a byte order mark or spaces after a
// delimiter do not expose the block as text to scan.
func bodyOffset(source []byte) int {
	_, body, _, found := frontmatter.Split(source)
	if !found {
		return 0
	}
	return len(source) - len(body)
}

func scanLine(line string, base int) []Link {
	var links []Link
	for index := 0; index < len(line); {
		switch {
		case line[index] == '\\':
			index += 2
		case line[index] == '`':
			index = skipCodeSpan(line, index)
		case strings.HasPrefix(line[index:], "![["):
			if link, end, found := scanWiki(line, index+1, base); found {
				link.Kind, link.Start = LinkEmbed, base+index
				links = append(links, link)
				index = end
			} else {
				index++
			}
		case strings.HasPrefix(line[index:], "[["):
			if link, end, found := scanWiki(line, index, base); found {
				links = append(links, link)
				index = end
			} else {
				index += 2
			}
		case line[index] == '[':
			image := index > 0 && line[index-1] == '!'
			if link, end, found := scanInline(line, index, base); found {
				if image {
					link.Kind, link.Start = LinkImage, base+index-1
				}
				links = append(links, link)
				index = end
			} else {
				index++
			}
		default:
			index++
		}
	}
	return links
}

// skipCodeSpan returns the index after a code span starting at index, or
// after the backticks when the span is never closed.
func skipCodeSpan(line string, index int) int {
	run := 0
	for index+run < len(line) && line[index+run] == '`' {
		run++
	}
	marker := line[index : index+run]
	if closing := strings.Index(line[index+run:], marker); closing >= 0 {
		return index + run + closing + run
	}
	return index + run
}

// scanWiki parses "[[target#anchor|label]]" starting at index.
func scanWiki(line string, index int, base int) (Link, int, bool) {
	closing := strings.Index(line[index+2:], "]]")
	if closing < 0 {
		return Link{}, 0, false
	}
	inner := line[index+2 : index+2+closing]
	if inner == "" || strings.ContainsAny(inner, "[]") {
		return Link{}, 0, false
	}
	end := index + 2 + closing + 2
	link := Link{Kind: LinkWiki, Start: base + index, End: base + end}
	targetText := inner
	if pipe := strings.Index(inner, "|"); pipe >= 0 {
		// Inside a table the separator is written "\|", so the row is not
		// cut there: the backslash belongs to neither target nor label.
		targetText = strings.TrimSuffix(inner[:pipe], `\`)
		link.Label = strings.TrimSpace(inner[pipe+1:])
	}
	pathText := targetText
	if hash := strings.Index(targetText, "#"); hash >= 0 {
		pathText = targetText[:hash]
		link.Anchor = strings.TrimSpace(targetText[hash+1:])
	}
	leading := len(pathText) - len(strings.TrimLeft(pathText, " "))
	link.Target = strings.TrimSpace(pathText)
	link.TargetStart = base + index + 2 + leading
	link.TargetEnd = link.TargetStart + len(link.Target)
	return link, end, true
}

// scanInline parses "[label](target "title")" starting at the "[".
func scanInline(line string, index int, base int) (Link, int, bool) {
	depth, labelEnd := 0, -1
	for position := index; position < len(line); position++ {
		switch line[position] {
		case '\\':
			position++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				labelEnd = position
			}
		}
		if labelEnd >= 0 {
			break
		}
	}
	if labelEnd < 0 || labelEnd+1 >= len(line) || line[labelEnd+1] != '(' {
		return Link{}, 0, false
	}
	position := labelEnd + 2
	for position < len(line) && line[position] == ' ' {
		position++
	}
	link := Link{Kind: LinkInline, Start: base + index, Label: line[index+1 : labelEnd]}
	var destination string
	destinationStart := position
	if position < len(line) && line[position] == '<' {
		closing := strings.Index(line[position:], ">")
		if closing < 0 {
			return Link{}, 0, false
		}
		destinationStart = position + 1
		destination = line[destinationStart : position+closing]
		position += closing + 1
	} else {
		parentheses := 0
		start := position
		for position < len(line) {
			character := line[position]
			if character == '\\' && position+1 < len(line) {
				position += 2
				continue
			}
			if character == ' ' || character == '\t' {
				break
			}
			if character == '(' {
				parentheses++
			}
			if character == ')' {
				if parentheses == 0 {
					break
				}
				parentheses--
			}
			position++
		}
		destination = line[start:position]
	}
	// An optional title, then the closing parenthesis.
	rest := strings.TrimLeft(line[position:], " \t")
	position = len(line) - len(rest)
	if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
		closing := strings.Index(rest[1:], rest[:1])
		if closing < 0 {
			return Link{}, 0, false
		}
		position += closing + 2
		rest = strings.TrimLeft(line[position:], " \t")
		position = len(line) - len(rest)
	}
	if rest == "" || rest[0] != ')' {
		return Link{}, 0, false
	}
	link.End = base + position + 1

	pathText := destination
	if !hasScheme(destination) {
		if hash := strings.Index(destination, "#"); hash >= 0 {
			pathText = destination[:hash]
			link.Anchor = unescape(destination[hash+1:])
		}
	}
	link.Target = unescape(pathText)
	link.TargetStart = base + destinationStart
	link.TargetEnd = link.TargetStart + len(pathText)
	return link, position + 1, true
}

// unescape decodes the percent escapes of a link target; a target that is
// not valid escaping is used as written.
func unescape(target string) string {
	if decoded, err := url.PathUnescape(target); err == nil {
		return decoded
	}
	return target
}

// EscapeTarget encodes a path for an inline link target, keeping slashes.
func EscapeTarget(target string) string {
	elements := strings.Split(target, "/")
	for index, element := range elements {
		elements[index] = url.PathEscape(element)
	}
	return strings.Join(elements, "/")
}

// RewriteLinks replaces the targets the callback changes and returns the
// new source with the number of links rewritten. Anchors, labels, titles
// and every other byte are preserved. For an inline link the callback
// returns the plain path; it is percent-encoded here.
func RewriteLinks(source []byte, rewrite func(link Link) (string, bool)) ([]byte, int) {
	links := ScanLinks(source)
	output := make([]byte, 0, len(source))
	position, count := 0, 0
	for _, link := range links {
		if link.External() {
			continue
		}
		replacement, changed := rewrite(link)
		if !changed {
			continue
		}
		if link.Kind == LinkInline || link.Kind == LinkImage {
			replacement = EscapeTarget(replacement)
		}
		output = append(output, source[position:link.TargetStart]...)
		output = append(output, replacement...)
		position = link.TargetEnd
		count++
	}
	output = append(output, source[position:]...)
	return output, count
}
