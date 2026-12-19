package markdown

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extensionast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
)

// wikiScheme carries a wikilink through the Markdown parser as an ordinary
// link destination. It never reaches the page.
const wikiScheme = "dossier-wiki:"

// safeRendererPriority puts the safe renderer ahead of the default one.
const safeRendererPriority = 100

// State tells what a link target resolved to.
type State string

// Resolution states.
const (
	StateResolved  State = "resolved"
	StateAmbiguous State = "ambiguous"
	StateBroken    State = "broken"
)

// Resolution is the answer of the dossier about one link target.
type Resolution struct {
	State State
	// Path is the dossier path of the target when resolved.
	Path string
	// Folder tells the target is a folder.
	Folder bool
	// Candidates are the paths an ambiguous target could mean.
	Candidates []string
}

// Resolver answers link targets for the note being rendered. It applies the
// visibility rules: a hidden target resolves as broken.
type Resolver interface {
	// Link resolves a path written in the note.
	Link(target string) Resolution
	// Image returns the address an eligible local image is served at.
	Image(target string) (address string, found bool)
}

// Heading is one heading of a note.
type Heading struct {
	Level      int    `json:"level"`
	Text       string `json:"text"`
	Identifier string `json:"identifier"`
}

// Rendered is a note ready for the reader.
type Rendered struct {
	// Title is the first level-one heading, empty when the note has none.
	Title string
	// HTML is the safe body, without the heading used as the title.
	HTML string
	// Headings lists the headings of the body in order.
	Headings []Heading
}

func newMarkdown(nodeRenderer renderer.NodeRenderer) goldmark.Markdown {
	options := []goldmark.Option{
		goldmark.WithExtensions(extension.GFM, extension.Footnote),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	}
	if nodeRenderer != nil {
		options = append(options, goldmark.WithRendererOptions(
			renderer.WithNodeRenderers(util.Prioritized(nodeRenderer, safeRendererPriority))))
	}
	return goldmark.New(options...)
}

// Render turns the source of a note into safe HTML. The frontmatter is left
// out, wikilinks are resolved, raw HTML is shown as text and remote images
// are replaced by a notice.
func Render(source []byte, resolver Resolver) Rendered {
	_, body, _, _ := frontmatter.Split(source)
	prepared := prepareWikilinks(body)
	engine := newMarkdown(&safeRenderer{resolver: resolver})
	document := engine.Parser().Parse(text.NewReader(prepared))

	rendered := Rendered{}
	if title := firstTitle(document); title != nil {
		rendered.Title = nodeText(title, prepared)
		title.Parent().RemoveChild(title.Parent(), title)
	}
	rendered.Headings = headings(document, prepared)

	var output bytes.Buffer
	if err := engine.Renderer().Render(&output, prepared, document); err != nil {
		rendered.HTML = "<pre>" + html.EscapeString(string(body)) + "</pre>"
		return rendered
	}
	rendered.HTML = output.String()
	return rendered
}

// prepareWikilinks rewrites "[[target|label]]" into ordinary links on a
// private scheme, so one renderer handles every link.
func prepareWikilinks(body []byte) []byte {
	links := scanLinksFrom(body, 0)
	if len(links) == 0 {
		return body
	}
	output := make([]byte, 0, len(body)+64)
	position := 0
	for _, link := range links {
		if link.Kind != LinkWiki && link.Kind != LinkEmbed {
			continue
		}
		output = append(output, body[position:link.Start]...)
		label := link.Label
		if label == "" {
			label = defaultWikiLabel(link)
		}
		destination := wikiScheme + url.QueryEscape(link.Target) + "#" + url.QueryEscape(link.Anchor)
		if link.Kind == LinkEmbed {
			output = append(output, '!')
		}
		output = append(output, "["+escapeLabel(label)+"](<"+destination+">)"...)
		position = link.End
	}
	return append(output, body[position:]...)
}

// defaultWikiLabel is what a wikilink shows without a label of its own.
func defaultWikiLabel(link Link) string {
	name := strings.TrimSuffix(pathkeys.Base(link.Target), ".md")
	switch {
	case name == "":
		return link.Anchor
	case link.Anchor != "":
		return name + " > " + link.Anchor
	}
	return name
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`")

func escapeLabel(label string) string {
	return labelEscaper.Replace(label)
}

func firstTitle(document ast.Node) ast.Node {
	for node := document.FirstChild(); node != nil; node = node.NextSibling() {
		if heading, isHeading := node.(*ast.Heading); isHeading && heading.Level == 1 {
			return node
		}
	}
	return nil
}

func headings(document ast.Node, source []byte) []Heading {
	var found []Heading
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if heading, isHeading := node.(*ast.Heading); isHeading && entering {
			identifier := ""
			if value, hasIdentifier := heading.AttributeString("id"); hasIdentifier {
				if bytesValue, isBytes := value.([]byte); isBytes {
					identifier = string(bytesValue)
				}
			}
			found = append(found, Heading{Level: heading.Level, Text: nodeText(node, source), Identifier: identifier})
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

// nodeText collects the plain text under a node.
func nodeText(node ast.Node, source []byte) string {
	var builder strings.Builder
	_ = ast.Walk(node, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch typed := child.(type) {
		case *ast.Text:
			builder.Write(typed.Segment.Value(source))
			if typed.SoftLineBreak() || typed.HardLineBreak() {
				builder.WriteByte(' ')
			}
		case *ast.String:
			builder.Write(typed.Value)
		case *ast.AutoLink:
			builder.Write(typed.Label(source))
		}
		return ast.WalkContinue, nil
	})
	return strings.TrimSpace(builder.String())
}

// safeRenderer renders the nodes that could reach outside the note: links,
// images and raw HTML.
type safeRenderer struct {
	resolver Resolver
}

// RegisterFuncs replaces the default renderers of those nodes.
func (safe *safeRenderer) RegisterFuncs(registerer renderer.NodeRendererFuncRegisterer) {
	registerer.Register(ast.KindLink, safe.renderLink)
	registerer.Register(ast.KindAutoLink, safe.renderAutoLink)
	registerer.Register(ast.KindImage, safe.renderImage)
	registerer.Register(ast.KindHTMLBlock, safe.renderHTMLBlock)
	registerer.Register(ast.KindRawHTML, safe.renderRawHTML)
	registerer.Register(extensionast.KindTaskCheckBox, safe.renderCheckBox)
}

const closingTagAttribute = "dossier-closing-tag"

func (safe *safeRenderer) renderLink(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	link := node.(*ast.Link)
	if !entering {
		closing, _ := node.AttributeString(closingTagAttribute)
		_, _ = writer.WriteString("</" + closing.(string) + ">")
		return ast.WalkContinue, nil
	}
	opening, closing := safe.anchor(string(link.Destination))
	node.SetAttributeString(closingTagAttribute, closing)
	_, _ = writer.WriteString(opening)
	return ast.WalkContinue, nil
}

// anchor returns the opening tag for a destination and the name of the tag
// to close.
func (safe *safeRenderer) anchor(destination string) (string, string) {
	if strings.HasPrefix(destination, "#") {
		return `<a class="anchor-link" href="` + html.EscapeString(destination) + `">`, "a"
	}
	target, anchor, external := splitDestination(destination)
	if external {
		lowered := strings.ToLower(target)
		if strings.HasPrefix(lowered, "http://") || strings.HasPrefix(lowered, "https://") || strings.HasPrefix(lowered, "mailto:") {
			return `<a class="external-link" href="` + html.EscapeString(target) + `" rel="noreferrer noopener">`, "a"
		}
		return `<span class="broken-link" title="This kind of link is not opened">`, "span"
	}
	resolution := Resolution{State: StateBroken}
	if safe.resolver != nil && target != "" {
		resolution = safe.resolver.Link(target)
	}
	switch resolution.State {
	case StateResolved:
		folder := "false"
		if resolution.Folder {
			folder = "true"
		}
		return `<a class="internal-link" href="#" data-path="` + html.EscapeString(resolution.Path) +
			`" data-folder="` + folder + `" data-anchor="` + html.EscapeString(anchor) + `">`, "a"
	case StateAmbiguous:
		candidates, _ := json.Marshal(resolution.Candidates)
		return `<a class="internal-link ambiguous" href="#" data-candidates="` + html.EscapeString(string(candidates)) +
			`" data-anchor="` + html.EscapeString(anchor) + `" title="More than one file matches this link">`, "a"
	default:
		return `<span class="broken-link" title="This link target is unavailable">`, "span"
	}
}

// splitDestination separates a destination into target and anchor and
// tells whether it is an external address.
func splitDestination(destination string) (target string, anchor string, external bool) {
	if strings.HasPrefix(destination, wikiScheme) {
		encoded := strings.TrimPrefix(destination, wikiScheme)
		parts := strings.SplitN(encoded, "#", 2)
		target, _ = url.QueryUnescape(parts[0])
		if len(parts) == 2 {
			anchor, _ = url.QueryUnescape(parts[1])
		}
		return target, anchor, false
	}
	if hasScheme(destination) {
		return destination, "", true
	}
	if strings.HasPrefix(destination, "//") {
		return destination, "", true
	}
	pathText := destination
	if hash := strings.Index(destination, "#"); hash >= 0 {
		pathText, anchor = destination[:hash], unescape(destination[hash+1:])
	}
	return unescape(pathText), anchor, false
}

func (safe *safeRenderer) renderAutoLink(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	link := node.(*ast.AutoLink)
	address := string(link.URL(source))
	label := html.EscapeString(string(link.Label(source)))
	if link.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(address), "mailto:") {
		address = "mailto:" + address
	}
	lowered := strings.ToLower(address)
	if strings.HasPrefix(lowered, "http://") || strings.HasPrefix(lowered, "https://") || strings.HasPrefix(lowered, "mailto:") {
		_, _ = writer.WriteString(`<a class="external-link" href="` + html.EscapeString(address) + `" rel="noreferrer noopener">` + label + `</a>`)
	} else {
		_, _ = writer.WriteString(label)
	}
	return ast.WalkContinue, nil
}

func (safe *safeRenderer) renderImage(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	image := node.(*ast.Image)
	alternative := html.EscapeString(nodeText(node, source))
	target, anchor, external := splitDestination(string(image.Destination))
	switch {
	case external:
		_, _ = writer.WriteString(`<span class="blocked-image" title="Remote images are not loaded">Remote image not loaded: ` + alternative + `</span>`)
	case safe.resolver == nil:
		_, _ = writer.WriteString(`<span class="broken-link">` + alternative + `</span>`)
	default:
		if address, found := safe.resolver.Image(target); found {
			_, _ = writer.WriteString(`<img src="` + html.EscapeString(address) + `" alt="` + alternative + `" loading="lazy">`)
			break
		}
		// An embedded note, or a file that is not an image, becomes a link.
		opening, closing := safe.anchor(wikiScheme + url.QueryEscape(target) + "#" + url.QueryEscape(anchor))
		_, _ = writer.WriteString(opening + alternative + "</" + closing + ">")
	}
	return ast.WalkSkipChildren, nil
}

func (safe *safeRenderer) renderHTMLBlock(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	block := node.(*ast.HTMLBlock)
	_, _ = writer.WriteString(`<pre class="blocked-html" title="HTML is shown as text"><code>`)
	lines := block.Lines()
	for index := 0; index < lines.Len(); index++ {
		segment := lines.At(index)
		_, _ = writer.WriteString(html.EscapeString(string(segment.Value(source))))
	}
	if block.HasClosure() {
		_, _ = writer.WriteString(html.EscapeString(string(block.ClosureLine.Value(source))))
	}
	_, _ = writer.WriteString("</code></pre>\n")
	return ast.WalkSkipChildren, nil
}

func (safe *safeRenderer) renderRawHTML(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	raw := node.(*ast.RawHTML)
	for index := 0; index < raw.Segments.Len(); index++ {
		segment := raw.Segments.At(index)
		_, _ = writer.WriteString(html.EscapeString(string(segment.Value(source))))
	}
	return ast.WalkSkipChildren, nil
}

// renderCheckBox shows the state on disk; checkboxes are read-only.
func (safe *safeRenderer) renderCheckBox(writer util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	checkBox := node.(*extensionast.TaskCheckBox)
	if checkBox.IsChecked {
		_, _ = writer.WriteString(`<input type="checkbox" checked disabled aria-label="Done"> `)
	} else {
		_, _ = writer.WriteString(`<input type="checkbox" disabled aria-label="Not done"> `)
	}
	return ast.WalkContinue, nil
}
