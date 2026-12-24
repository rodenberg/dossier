package confluence

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

// node is an element or a run of text of a page in storage format.
type node struct {
	name     string
	attr     map[string]string
	text     string
	children []*node
}

func parseStorage(storage string) (*node, error) {
	decoder := xml.NewDecoder(strings.NewReader("<root>" + storage + "</root>"))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	decoder.AutoClose = xml.HTMLAutoClose
	root := &node{}
	stack := []*node{root}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			// The wrapper is the only child.
			if len(root.children) > 0 {
				return root.children[0], nil
			}
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		top := stack[len(stack)-1]
		switch token := token.(type) {
		case xml.StartElement:
			element := &node{name: token.Name.Local, attr: map[string]string{}}
			if token.Name.Space != "" {
				element.name = token.Name.Space + ":" + element.name
			}
			for _, attribute := range token.Attr {
				element.attr[attribute.Name.Local] = attribute.Value
			}
			top.children = append(top.children, element)
			stack = append(stack, element)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			top.children = append(top.children, &node{text: string(token)})
		}
	}
}

// writer turns storage format into Markdown. lossy is set by anything
// Markdown cannot hold, so that such a page is never written back.
type writer struct{ lossy bool }

var (
	spaces     = regexp.MustCompile(`[ \t\r\n]+`)
	special    = regexp.MustCompile("[\\\\`*_\\[\\]<>|~]")
	lineStart  = regexp.MustCompile(`(?m)^([#+\-=]|\d+[.)])`)
	nestedList = regexp.MustCompile(`\n\n(\s*(?:- |\d+\. ))`)
)

// Attributes Confluence adds that carry nothing a reader sees.
var harmless = map[string]bool{"local-id": true, "macro-id": true, "data-layout": true, "data-table-width": true}

func (markdown *writer) check(element *node) {
	for name := range element.attr {
		if !harmless[name] && !(element.name == "a" && name == "href") && !(element.name == "ol" && name == "start") {
			markdown.lossy = true
		}
	}
}

// inline renders the content of a paragraph, heading, item or cell.
func (markdown *writer) inline(nodes []*node) string {
	var out strings.Builder
	for _, child := range nodes {
		if child.name == "" {
			out.WriteString(special.ReplaceAllString(spaces.ReplaceAllString(child.text, " "), `\$0`))
			continue
		}
		markdown.check(child)
		wrap := func(mark string) {
			inner := markdown.inline(child.children)
			if trimmed := strings.TrimSpace(inner); trimmed != "" {
				out.WriteString(strings.Replace(inner, trimmed, mark+trimmed+mark, 1))
			}
		}
		switch child.name {
		case "strong", "b":
			wrap("**")
		case "em", "i":
			wrap("*")
		case "del", "s":
			wrap("~~")
		case "code":
			out.WriteString("`" + plain(child) + "`")
		case "br":
			out.WriteString("\\\n")
		case "a":
			out.WriteString("[" + markdown.inline(child.children) + "](<" + child.attr["href"] + ">)")
		default:
			markdown.lossy = true
			out.WriteString(markdown.inline(child.children))
		}
	}
	return out.String()
}

func plain(element *node) string {
	var out strings.Builder
	out.WriteString(element.text)
	for _, child := range element.children {
		out.WriteString(plain(child))
	}
	return out.String()
}

// paragraph keeps text that looks like a heading or a list from becoming one.
func paragraph(text string) string {
	return lineStart.ReplaceAllStringFunc(strings.TrimSpace(text), func(found string) string {
		return found[:len(found)-1] + `\` + found[len(found)-1:]
	})
}

var blockNames = map[string]bool{"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "blockquote": true, "pre": true, "hr": true, "table": true, "div": true, "ac:structured-macro": true}

// blocks renders block content; text between blocks reads as a paragraph.
func (markdown *writer) blocks(nodes []*node) string {
	var parts []string
	var loose []*node
	flush := func() {
		if text := paragraph(markdown.inline(loose)); text != "" {
			parts = append(parts, text)
		}
		loose = nil
	}
	for _, child := range nodes {
		if !blockNames[child.name] {
			loose = append(loose, child)
			continue
		}
		flush()
		if text := markdown.block(child); text != "" {
			parts = append(parts, text)
		}
	}
	flush()
	return strings.Join(parts, "\n\n")
}

func (markdown *writer) block(element *node) string {
	markdown.check(element)
	switch element.name {
	case "p":
		return paragraph(markdown.inline(element.children))
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level, _ := strconv.Atoi(element.name[1:])
		return strings.Repeat("#", level) + " " + strings.TrimSpace(markdown.inline(element.children))
	case "ul", "ol":
		return markdown.list(element)
	case "blockquote":
		return "> " + strings.ReplaceAll(markdown.blocks(element.children), "\n", "\n> ")
	case "pre":
		return "```\n" + strings.TrimRight(plain(element), "\n") + "\n```"
	case "hr":
		return "---"
	case "table":
		return markdown.table(element)
	}
	markdown.lossy = true
	if element.name == "ac:structured-macro" {
		// The text of a macro is kept for reading.
		for _, child := range element.children {
			switch child.name {
			case "ac:plain-text-body":
				return "```\n" + strings.TrimRight(plain(child), "\n") + "\n```"
			case "ac:rich-text-body":
				return markdown.blocks(child.children)
			}
		}
		return ""
	}
	return markdown.blocks(element.children)
}

func (markdown *writer) list(element *node) string {
	var items []string
	number := 1
	if start, err := strconv.Atoi(element.attr["start"]); err == nil {
		number = start
	}
	for _, item := range element.children {
		if item.name != "li" {
			continue
		}
		markdown.check(item)
		marker := "- "
		if element.name == "ol" {
			marker = strconv.Itoa(number) + ". "
			number++
		}
		// A nested list follows its item directly.
		content := nestedList.ReplaceAllString(markdown.blocks(item.children), "\n$1")
		items = append(items, marker+strings.ReplaceAll(content, "\n", "\n"+strings.Repeat(" ", len(marker))))
	}
	return strings.Join(items, "\n")
}

func (markdown *writer) table(element *node) string {
	var rows []string
	var visit func(*node)
	visit = func(parent *node) {
		for _, child := range parent.children {
			switch child.name {
			case "tbody", "thead":
				markdown.check(child)
				visit(child)
			case "tr":
				var cells []string
				header := true
				for _, cell := range child.children {
					if cell.name != "th" && cell.name != "td" {
						continue
					}
					markdown.check(cell)
					header = header && cell.name == "th"
					content := cell.children
					// A cell usually holds its text in one paragraph.
					if len(content) == 1 && content[0].name == "p" {
						markdown.check(content[0])
						content = content[0].children
					}
					cells = append(cells, strings.TrimSpace(markdown.inline(content)))
				}
				// Markdown tables begin with a row of headings, and only there.
				if header != (len(rows) == 0) {
					markdown.lossy = true
				}
				rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
				if len(rows) == 1 {
					rows = append(rows, "|"+strings.Repeat(" --- |", len(cells)))
				}
			}
		}
	}
	visit(element)
	return strings.Join(rows, "\n")
}

func convert(storage string) (string, bool, error) {
	root, err := parseStorage(storage)
	if err != nil {
		return "", true, err
	}
	markdown := &writer{}
	text := markdown.blocks(root.children)
	return text, markdown.lossy, nil
}

var converter = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough),
	goldmark.WithRendererOptions(html.WithXHTML()))

// toStorage turns Markdown into storage format. Raw HTML is left out.
func toStorage(markdown string) (string, error) {
	var out bytes.Buffer
	err := converter.Convert([]byte(markdown), &out)
	return out.String(), err
}

// toMarkdown turns a page into Markdown and tells whether writing that back
// would keep the page: nothing unknown, and a round trip that changes nothing.
func toMarkdown(storage string) (string, bool) {
	markdown, lossy, err := convert(storage)
	if err != nil {
		return storage, false
	}
	again, err := toStorage(markdown)
	if err != nil || lossy {
		return markdown, false
	}
	second, _, err := convert(again)
	return markdown, err == nil && second == markdown
}
