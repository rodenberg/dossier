package markdown

import (
	"fmt"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"dossier/src/shared/frontmatter"
)

// ParserVersion changes whenever extraction would produce different text,
// so the search cache knows which rows to rebuild.
const ParserVersion = "1"

// Extracted is what the index keeps of a note.
type Extracted struct {
	// Title is the first level-one heading, empty when there is none.
	Title string
	// Headings are the other headings, one per line.
	Headings []string
	// Body is the plain text of the note.
	Body string
	// Links are the links of the note, in order.
	Links []Link
	// Tags are the tags of the frontmatter.
	Tags []string
	// FrontmatterError tells the frontmatter could not be parsed; the rest
	// of the note is still extracted.
	FrontmatterError error
}

// Extract reads title, headings, text, links and frontmatter tags out of
// the source of a note.
func Extract(source []byte) Extracted {
	extracted := Extracted{Links: ScanLinks(source)}
	if document, err := frontmatter.Parse(source); err != nil {
		extracted.FrontmatterError = err
	} else if document.Found {
		extracted.Tags = frontmatterTags(document)
	}

	_, rawBody, _, _ := frontmatter.Split(source)
	// Wikilinks are indexed by their label, not their syntax.
	body := prepareWikilinks(rawBody)
	root := newMarkdown(nil).Parser().Parse(text.NewReader(body))
	title := firstTitle(root)
	if title != nil {
		extracted.Title = nodeText(title, body)
	}
	var builder strings.Builder
	_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			if node.Type() == ast.TypeBlock {
				builder.WriteByte('\n')
			}
			return ast.WalkContinue, nil
		}
		switch typed := node.(type) {
		case *ast.Heading:
			if node != title {
				extracted.Headings = append(extracted.Headings, nodeText(node, body))
			}
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			builder.Write(typed.Segment.Value(body))
			if typed.SoftLineBreak() || typed.HardLineBreak() {
				builder.WriteByte(' ')
			}
		case *ast.String:
			builder.Write(typed.Value)
		case *ast.AutoLink:
			builder.Write(typed.Label(body))
		case *ast.FencedCodeBlock, *ast.CodeBlock, *ast.HTMLBlock:
			lines := node.Lines()
			for index := 0; index < lines.Len(); index++ {
				segment := lines.At(index)
				builder.Write(segment.Value(body))
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	extracted.Body = collapseBlankLines(builder.String())
	return extracted
}

func frontmatterTags(document *frontmatter.Document) []string {
	var tags []string
	for _, key := range []string{"tags", "tag"} {
		value, found := document.Value(key)
		if !found {
			continue
		}
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				if item != nil {
					tags = append(tags, strings.TrimSpace(fmt.Sprint(item)))
				}
			}
		case string:
			for _, item := range strings.FieldsFunc(typed, func(character rune) bool { return character == ',' || character == ' ' }) {
				tags = append(tags, strings.TrimSpace(item))
			}
		}
	}
	return tags
}

func collapseBlankLines(content string) string {
	lines := strings.Split(content, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n")
}
