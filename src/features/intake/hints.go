package intake

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dossier/src/shared/filetypes"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/pathkeys"
)

// Limits of the metadata intake reads. Nothing beyond them is parsed.
const (
	maximumMetadataBytes = frontmatter.MaximumBytes
	maximumMetadataDepth = frontmatter.MaximumDepth
	// maximumHeadBytes bounds what is read of a Markdown file to find its
	// frontmatter.
	maximumHeadBytes = maximumMetadataBytes + 4096
)

// projectTagPrefix is the namespace that makes a tag a project reference.
// A bare topic tag such as "#finance" never selects a project.
const projectTagPrefix = "project/"

// allowedFields are the only metadata fields intake reads, at the top
// level and under "metadata".
var allowedFields = map[string]bool{
	"project_id": true, "project": true, "project_path": true, "tags": true, "org": true,
	"company": true, "entity": true, "personal": true, "date": true, "type": true, "title": true,
}

// hints is the routing metadata of an arrival. Values are data: nothing
// in them is executed, resolved outside the catalog or used as a path.
type hints struct {
	projectIDs   []string
	projectPaths []string
	// projectNames are display names, aliases or homepage links.
	projectNames []string
	// projectTags are the names of explicitly namespaced project tags.
	projectTags []string
	// topics are ordinary tags: they order suggestions only.
	topics   []string
	orgs     []string
	personal *bool
	date     string
	kind     string
	title    string
	// malformed tells the metadata could not be read, and why.
	malformed string
}

// explicit reports whether any project reference was supplied.
func (found hints) explicit() bool {
	return len(found.projectIDs)+len(found.projectPaths)+len(found.projectNames)+len(found.projectTags) > 0
}

// meeting reports whether the arrival says it is a meeting.
func (found hints) meeting() bool {
	return strings.EqualFold(found.kind, "meeting")
}

// meetingDate parses the supplied date. A date is never fabricated.
func (found hints) meetingDate() (time.Time, bool) {
	text := strings.TrimSpace(found.date)
	for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// readHints reads the routing metadata of a file: UTF-8 JSON, or YAML
// frontmatter at the beginning of Markdown. Any other file has none.
func readHints(absolute string, name string) hints {
	switch {
	case pathkeys.Extension(name) == "json" || pathkeys.Extension(name) == "meeting.json":
		return readJSONHints(absolute)
	case filetypes.IsMarkdown(name):
		return readMarkdownHints(absolute)
	}
	return hints{}
}

func readMarkdownHints(absolute string) hints {
	file, err := os.Open(absolute)
	if err != nil {
		return hints{malformed: "The file cannot be read."}
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, maximumHeadBytes))
	if err != nil {
		return hints{malformed: "The file cannot be read."}
	}
	document, err := frontmatter.ParseLimited(head, maximumMetadataBytes, maximumMetadataDepth)
	switch {
	case errors.Is(err, frontmatter.ErrTooLarge), errors.Is(err, frontmatter.ErrTooDeep):
		return hints{malformed: "Its frontmatter is too large to read safely."}
	case err != nil:
		return hints{malformed: "Its frontmatter is not valid YAML."}
	case !document.Found:
		return hints{}
	}
	found := hints{}
	values := document.Map()
	collect(&found, values)
	if nested, isMap := values["metadata"].(map[string]any); isMap {
		collect(&found, nested)
	}
	return found
}

// readJSONHints streams a JSON document and decodes only the allowlisted
// fields at the top level and under "metadata". Every other value is
// skipped token by token, so a huge transcript is never buffered.
func readJSONHints(absolute string) hints {
	file, err := os.Open(absolute)
	if err != nil {
		return hints{malformed: "The file cannot be read."}
	}
	defer file.Close()
	decoder := json.NewDecoder(bufio.NewReader(file))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return hints{malformed: "It is not valid JSON."}
	}
	if delimiter, isDelimiter := token.(json.Delim); !isDelimiter || delimiter != '{' {
		// An array or a scalar carries no routing metadata.
		return hints{}
	}
	found := hints{}
	if err := readObject(decoder, &found, true); err != nil {
		return hints{malformed: err.Error()}
	}
	return found
}

// readObject reads the members of an object whose opening brace was
// consumed.
func readObject(decoder *json.Decoder, found *hints, topLevel bool) error {
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return errors.New("It is not valid JSON.")
		}
		key, _ := keyToken.(string)
		switch {
		case topLevel && key == "metadata":
			token, err := decoder.Token()
			if err != nil {
				return errors.New("It is not valid JSON.")
			}
			if delimiter, isDelimiter := token.(json.Delim); isDelimiter && delimiter == '{' {
				if err := readObject(decoder, found, false); err != nil {
					return err
				}
				continue
			}
			if err := skipRest(decoder, token); err != nil {
				return err
			}
		case allowedFields[key]:
			value, err := readValue(decoder)
			if err != nil {
				return err
			}
			collect(found, map[string]any{key: value})
		default:
			token, err := decoder.Token()
			if err != nil {
				return errors.New("It is not valid JSON.")
			}
			if err := skipRest(decoder, token); err != nil {
				return err
			}
		}
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("It is not valid JSON.")
	}
	return nil
}

// skipRest discards a value whose first token was read, without keeping
// any of it.
func skipRest(decoder *json.Decoder, first json.Token) error {
	delimiter, isDelimiter := first.(json.Delim)
	if !isDelimiter || (delimiter != '{' && delimiter != '[') {
		return nil
	}
	nesting := 1
	for nesting > 0 {
		token, err := decoder.Token()
		if err != nil {
			return errors.New("It is not valid JSON.")
		}
		if inner, isInner := token.(json.Delim); isInner {
			if inner == '{' || inner == '[' {
				nesting++
			} else {
				nesting--
			}
		}
	}
	return nil
}

// readValue decodes one allowlisted value token by token. It stops as soon
// as the value is larger or deeper than the limits, so an oversize value is
// refused without being buffered or parsed.
func readValue(decoder *json.Decoder) (any, error) {
	start := decoder.InputOffset()
	var read func(level int) (any, error)
	read = func(level int) (any, error) {
		token, err := decoder.Token()
		if err != nil {
			return nil, errors.New("It is not valid JSON.")
		}
		if decoder.InputOffset()-start > maximumMetadataBytes {
			return nil, errors.New("Its metadata is too large to read safely.")
		}
		delimiter, isDelimiter := token.(json.Delim)
		if !isDelimiter {
			return token, nil
		}
		if level >= maximumMetadataDepth {
			return nil, errors.New("Its metadata nests too deeply.")
		}
		var list []any
		members := map[string]any{}
		for decoder.More() {
			key := ""
			if delimiter == '{' {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, errors.New("It is not valid JSON.")
				}
				key, _ = keyToken.(string)
			}
			value, err := read(level + 1)
			if err != nil {
				return nil, err
			}
			if delimiter == '{' {
				members[key] = value
			} else {
				list = append(list, value)
			}
		}
		if _, err := decoder.Token(); err != nil {
			return nil, errors.New("It is not valid JSON.")
		}
		if decoder.InputOffset()-start > maximumMetadataBytes {
			return nil, errors.New("Its metadata is too large to read safely.")
		}
		if delimiter == '{' {
			return members, nil
		}
		return list, nil
	}
	return read(0)
}

// collect reads the allowlisted fields of one metadata map.
func collect(found *hints, values map[string]any) {
	for key, value := range values {
		if !allowedFields[key] || value == nil {
			continue
		}
		switch key {
		case "project_id":
			found.projectIDs = append(found.projectIDs, texts(value)...)
		case "project_path":
			found.projectPaths = append(found.projectPaths, texts(value)...)
		case "project":
			found.projectNames = append(found.projectNames, texts(value)...)
		case "tags":
			for _, tag := range texts(value) {
				trimmed := strings.TrimLeft(strings.TrimSpace(tag), "#")
				if len(trimmed) > len(projectTagPrefix) && strings.EqualFold(trimmed[:len(projectTagPrefix)], projectTagPrefix) {
					found.projectTags = append(found.projectTags, trimmed[len(projectTagPrefix):])
				} else if trimmed != "" {
					found.topics = append(found.topics, trimmed)
				}
			}
		case "org", "company", "entity":
			found.orgs = append(found.orgs, texts(value)...)
		case "personal":
			if flag, isBoolean := value.(bool); isBoolean {
				found.personal = &flag
			}
		case "date":
			found.date = scalar(value)
		case "type":
			found.kind = scalar(value)
		case "title":
			found.title = scalar(value)
		}
	}
}

// texts flattens a scalar or a list into trimmed strings.
func texts(value any) []string {
	switch typed := value.(type) {
	case []any:
		var items []string
		for _, item := range typed {
			if text := scalar(item); text != "" {
				items = append(items, text)
			}
		}
		return items
	default:
		if text := scalar(value); text != "" {
			return []string{text}
		}
	}
	return nil
}

func scalar(value any) string {
	switch typed := value.(type) {
	case nil, map[string]any, []any:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case time.Time:
		return typed.Format("2006-01-02")
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}
