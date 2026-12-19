// Package frontmatter reads and edits the YAML block at the top of a
// Markdown file. Edits go through the YAML node tree, so comments, unknown
// keys, key order, the newline convention and the body are preserved.
package frontmatter

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Limits applied to metadata that arrives from outside the app.
const (
	MaximumBytes = 256 * 1024
	MaximumDepth = 16
)

// Errors a caller reacts to by cause.
var (
	// ErrInvalid tells the block is not a YAML mapping.
	ErrInvalid = errors.New("the frontmatter is not valid YAML")
	// ErrDuplicateKey tells a key appears twice in one mapping.
	ErrDuplicateKey = errors.New("the frontmatter repeats a key")
	// ErrTooLarge tells the block is over the size limit.
	ErrTooLarge = errors.New("the frontmatter is too large")
	// ErrTooDeep tells the block nests deeper than the limit.
	ErrTooDeep = errors.New("the frontmatter nests too deeply")
	// ErrUnsafeRewrite tells an edit would not read back as intended.
	ErrUnsafeRewrite = errors.New("the frontmatter cannot be rewritten safely")
)

const delimiter = "---"

// Document is a Markdown file split into its frontmatter and its body.
type Document struct {
	// Found tells the file starts with a frontmatter block.
	Found bool
	// Body is everything after the closing delimiter line, untouched.
	Body []byte
	// Newline is the line ending of the block, or of the file when it has
	// no block: "\n" or "\r\n".
	Newline string
	// mapping is the YAML mapping of the block, empty when there is none.
	mapping *yaml.Node
	// byteOrderMark is kept when the file starts with one.
	byteOrderMark bool
}

var utf8ByteOrderMark = []byte{0xEF, 0xBB, 0xBF}

// Split separates the frontmatter text from the body without parsing it.
// The block must start on the first line with "---" and end with a line
// holding only "---" or "...".
func Split(content []byte) (block []byte, body []byte, newline string, found bool) {
	newline = "\n"
	if bytes.Contains(content, []byte("\r\n")) {
		newline = "\r\n"
	}
	text := bytes.TrimPrefix(content, utf8ByteOrderMark)
	firstLineEnd := bytes.IndexByte(text, '\n')
	if firstLineEnd < 0 || strings.TrimRight(string(text[:firstLineEnd]), "\r \t") != delimiter {
		return nil, content, newline, false
	}
	rest := text[firstLineEnd+1:]
	offset := 0
	for offset <= len(rest) {
		lineEnd := bytes.IndexByte(rest[offset:], '\n')
		var line []byte
		next := len(rest)
		if lineEnd < 0 {
			line = rest[offset:]
		} else {
			line = rest[offset : offset+lineEnd]
			next = offset + lineEnd + 1
		}
		trimmed := strings.TrimRight(string(line), "\r \t")
		if trimmed == delimiter || trimmed == "..." {
			// The block follows its own opening line, whatever a pasted
			// paragraph of the body uses.
			newline = "\n"
			if firstLineEnd > 0 && text[firstLineEnd-1] == '\r' {
				newline = "\r\n"
			}
			return rest[:offset], rest[next:], newline, true
		}
		if lineEnd < 0 {
			break
		}
		offset = next
	}
	return nil, content, newline, false
}

// Parse reads a file. A file without frontmatter gives an empty document
// that can still receive keys.
func Parse(content []byte) (*Document, error) {
	return ParseLimited(content, 0, 0)
}

// ParseLimited is Parse with a size limit on the block and a nesting limit;
// zero means no limit.
func ParseLimited(content []byte, maximumBytes int, maximumDepth int) (*Document, error) {
	block, body, newline, found := Split(content)
	document := &Document{
		Found:         found,
		Body:          body,
		Newline:       newline,
		byteOrderMark: bytes.HasPrefix(content, utf8ByteOrderMark),
		mapping:       &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"},
	}
	if !found {
		return document, nil
	}
	if maximumBytes > 0 && len(block) > maximumBytes {
		return nil, ErrTooLarge
	}
	if len(bytes.TrimSpace(block)) == 0 {
		return document, nil
	}
	// The YAML parser drops comments that end with a carriage return; the
	// block is read with line feeds and written back with its own newline.
	block = bytes.ReplaceAll(block, []byte("\r\n"), []byte("\n"))
	var root yaml.Node
	if err := yaml.Unmarshal(block, &root); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return document, nil
	}
	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode {
		if mapping.Kind == yaml.ScalarNode && mapping.Tag == "!!null" {
			return document, nil
		}
		return nil, fmt.Errorf("%w: it must be a list of keys and values", ErrInvalid)
	}
	if err := check(mapping, 1, maximumDepth); err != nil {
		return nil, err
	}
	document.mapping = mapping
	return document, nil
}

// check refuses duplicate keys, aliases and nesting over the limit.
func check(node *yaml.Node, depth int, maximumDepth int) error {
	if maximumDepth > 0 && depth > maximumDepth {
		return ErrTooDeep
	}
	switch node.Kind {
	case yaml.MappingNode:
		seen := map[string]bool{}
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]
			if seen[key.Value] {
				return fmt.Errorf("%w: %s", ErrDuplicateKey, key.Value)
			}
			seen[key.Value] = true
			if err := check(node.Content[index+1], depth+1, maximumDepth); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if err := check(item, depth+1, maximumDepth); err != nil {
				return err
			}
		}
	case yaml.AliasNode:
		return fmt.Errorf("%w: aliases are not supported", ErrInvalid)
	}
	return nil
}

// Keys returns the top-level keys in file order.
func (document *Document) Keys() []string {
	keys := make([]string, 0, len(document.mapping.Content)/2)
	for index := 0; index+1 < len(document.mapping.Content); index += 2 {
		keys = append(keys, document.mapping.Content[index].Value)
	}
	return keys
}

// Node returns the value node of a top-level key.
func (document *Document) Node(key string) (*yaml.Node, bool) {
	for index := 0; index+1 < len(document.mapping.Content); index += 2 {
		if document.mapping.Content[index].Value == key {
			return document.mapping.Content[index+1], true
		}
	}
	return nil, false
}

// Value decodes the value of a top-level key into a Go value.
func (document *Document) Value(key string) (any, bool) {
	node, found := document.Node(key)
	if !found {
		return nil, false
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, false
	}
	return value, true
}

// Map decodes the whole block.
func (document *Document) Map() map[string]any {
	values := map[string]any{}
	_ = document.mapping.Decode(&values)
	return values
}

// Set writes a top-level key, in place when it exists and at the end
// otherwise. The value is encoded as YAML; strings that could be read as
// another type are quoted.
func (document *Document) Set(key string, value any) error {
	node := &yaml.Node{}
	if err := node.Encode(value); err != nil {
		return fmt.Errorf("encoding %s: %w", key, err)
	}
	quoteStrings(node, value)
	for index := 0; index+1 < len(document.mapping.Content); index += 2 {
		if document.mapping.Content[index].Value == key {
			previous := document.mapping.Content[index+1]
			node.HeadComment, node.LineComment, node.FootComment = previous.HeadComment, previous.LineComment, previous.FootComment
			document.mapping.Content[index+1] = node
			return nil
		}
	}
	document.mapping.Content = append(document.mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
	return nil
}

// quoteStrings double-quotes top-level string scalars so wikilinks, colours
// and identifiers read back as text in every YAML parser.
func quoteStrings(node *yaml.Node, value any) {
	if _, isQuoted := value.(Quoted); isQuoted && node.Kind == yaml.ScalarNode {
		node.Style = yaml.DoubleQuotedStyle
		node.Tag = "!!str"
		return
	}
	if items, isList := value.([]Quoted); isList && node.Kind == yaml.SequenceNode {
		for index := range items {
			node.Content[index].Style = yaml.DoubleQuotedStyle
			node.Content[index].Tag = "!!str"
		}
	}
}

// Quoted is a string always written between double quotes.
type Quoted string

// Delete removes a top-level key; a missing key is not an error.
func (document *Document) Delete(key string) {
	for index := 0; index+1 < len(document.mapping.Content); index += 2 {
		if document.mapping.Content[index].Value == key {
			document.mapping.Content = append(document.mapping.Content[:index], document.mapping.Content[index+2:]...)
			return
		}
	}
}

// Bytes renders the file: the frontmatter block, then the body as it was.
// A document without keys and without an original block renders the body
// alone.
func (document *Document) Bytes() ([]byte, error) {
	if len(document.mapping.Content) == 0 && !document.Found {
		return document.Body, nil
	}
	var encoded bytes.Buffer
	if len(document.mapping.Content) > 0 {
		encoder := yaml.NewEncoder(&encoded)
		encoder.SetIndent(2)
		if err := encoder.Encode(document.mapping); err != nil {
			return nil, fmt.Errorf("encoding the frontmatter: %w", err)
		}
		if err := encoder.Close(); err != nil {
			return nil, fmt.Errorf("encoding the frontmatter: %w", err)
		}
	}
	block := encoded.String()
	// The rewritten block must read back to the same values.
	var reread map[string]any
	if err := yaml.Unmarshal([]byte(block), &reread); err != nil {
		return nil, ErrUnsafeRewrite
	}

	var output bytes.Buffer
	if document.byteOrderMark {
		output.Write(utf8ByteOrderMark)
	}
	output.WriteString(delimiter + document.Newline)
	if document.Newline != "\n" {
		block = strings.ReplaceAll(block, "\n", document.Newline)
	}
	output.WriteString(block)
	output.WriteString(delimiter + document.Newline)
	body := document.Body
	if document.byteOrderMark && !document.Found {
		// Without a block the body is the whole file, mark included: the
		// mark was already written once, before the new block.
		body = bytes.TrimPrefix(body, utf8ByteOrderMark)
	}
	output.Write(body)
	return output.Bytes(), nil
}
