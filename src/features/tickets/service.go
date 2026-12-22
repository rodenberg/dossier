// Package tickets reads the one ticket a project names from the ticket system
// of its entity, into the project's _.md. Nothing is changed at the source.
package tickets

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/logbook"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// The providers.
const (
	ProviderJira   = "jira"
	ProviderLinear = "linear"
)

// detailsKey is the key of the project's _.md that holds the ticket.
const detailsKey = "ticket_details"

var ticketKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,30}-[0-9]{1,10}$`)

// System is the ticket system registered for an entity.
type System struct {
	EntityID string `json:"entityId"`
	// Provider is jira, linear or empty for none.
	Provider string `json:"provider"`
	// BaseURL and Account are of Jira: the site and the mail address.
	BaseURL string `json:"baseUrl"`
	Account string `json:"account"`
	// HasToken tells a token is in the keychain. It is never read back out.
	HasToken bool `json:"hasToken"`
}

// Details is what is kept about the ticket of a project.
type Details struct {
	Key         string `json:"key" yaml:"key"`
	Title       string `json:"title" yaml:"title"`
	Status      string `json:"status" yaml:"status,omitempty"`
	Assignee    string `json:"assignee" yaml:"assignee,omitempty"`
	Labels      string `json:"labels" yaml:"labels,omitempty"`
	URL         string `json:"url" yaml:"url"`
	Updated     string `json:"updated" yaml:"updated,omitempty"`
	Synced      string `json:"synced" yaml:"synced"`
	Description string `json:"description" yaml:"description,omitempty"`
}

// Metadata writes a key into the root _.md of a project.
type Metadata interface {
	WriteRootMetadata(current *session.Session, projectID string, key string, value any) error
}

// Service is bound to the frontend as Tickets.
type Service struct {
	holder   *session.Holder
	metadata Metadata
	secrets  secrets
	// linearAddress is replaced in tests.
	linearAddress string
}

// NewService returns the tickets service.
func NewService(holder *session.Holder, metadata Metadata) *Service {
	return &Service{holder: holder, metadata: metadata, secrets: keychain{service: "app.dossier.tickets"}, linearAddress: "https://api.linear.app/graphql"}
}

// account names a token. It includes where the token is sent, so a system that
// is pointed elsewhere never takes the token along.
func account(current *session.Session, system System) string {
	host := "api.linear.app"
	if system.Provider == ProviderJira {
		if parsed, err := url.Parse(system.BaseURL); err == nil {
			host = parsed.Host
		}
	}
	return current.WorkspaceID + "/" + system.EntityID + "/" + system.Provider + "/" + host
}

func load(current *session.Session, entityID string) (System, error) {
	system := System{EntityID: entityID}
	err := current.Catalog.QueryRow(`SELECT provider, base_url, account FROM entity_boards WHERE entity_id = ?`, entityID).
		Scan(&system.Provider, &system.BaseURL, &system.Account)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return system, err
}

// inherited is the system of an entity, or of the nearest entity above it.
func inherited(current *session.Session, entityID string) (System, error) {
	for seen := map[string]bool{}; entityID != "" && !seen[entityID]; {
		seen[entityID] = true
		system, err := load(current, entityID)
		if err != nil || system.Provider != "" {
			return system, err
		}
		err = current.Catalog.QueryRow(`SELECT COALESCE(parent_id, '') FROM entities WHERE id = ?`, system.EntityID).Scan(&entityID)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return System{}, err
		}
	}
	return System{}, nil
}

// System returns the ticket system registered for an entity itself.
func (service *Service) System(entityID string) (System, error) {
	current, err := service.holder.Current()
	if err != nil {
		return System{}, err
	}
	system, err := load(current, entityID)
	if err == nil && system.Provider != "" {
		_, tokenError := service.secrets.Get(account(current, system))
		system.HasToken = tokenError == nil
	}
	return system, err
}

// Entities lists the entities whose projects have a ticket system: their own,
// or one of an entity above.
func (service *Service) Entities() ([]string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`WITH RECURSIVE covered(id) AS (SELECT entity_id FROM entity_boards
		UNION SELECT e.id FROM entities e JOIN covered c ON e.parent_id = c.id) SELECT id FROM covered`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entities := []string{}
	for rows.Next() {
		var entity string
		if err := rows.Scan(&entity); err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}

func validate(system *System) error {
	system.BaseURL, system.Account = strings.TrimRight(strings.TrimSpace(system.BaseURL), "/"), strings.TrimSpace(system.Account)
	invalid := func(message string) error { return failures.New(failures.KindInvalidInput, message) }
	switch system.Provider {
	case ProviderLinear:
		system.BaseURL, system.Account = "", ""
	case ProviderJira:
		parsed, err := url.Parse(system.BaseURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" {
			return invalid("Enter the address of the Jira site, such as https://name.atlassian.net.")
		}
		if system.Account == "" {
			return invalid("Enter the mail address of the Jira account.")
		}
	default:
		return invalid("Choose Jira or Linear.")
	}
	return nil
}

// SaveSystem registers the ticket system of an entity, or with no provider
// removes it. An empty token keeps the one in the keychain.
func (service *Service) SaveSystem(mutation domain.Mutation, system System, token string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	if system.Provider == "" {
		previous, err := load(current, system.EntityID)
		if err != nil {
			return err
		}
		if _, err := current.Catalog.Exec(`DELETE FROM entity_boards WHERE entity_id = ?`, system.EntityID); err != nil {
			return err
		}
		if previous.Provider != "" {
			service.secrets.Delete(account(current, previous))
		}
		return nil
	}
	if err := validate(&system); err != nil {
		return err
	}
	if token = strings.TrimSpace(token); token != "" {
		if err := service.secrets.Set(account(current, system), token); err != nil {
			return failures.Wrap(failures.KindUnavailable, "The token could not be kept in the keychain.", err)
		}
	}
	_, err = current.Catalog.Exec(`INSERT INTO entity_boards (entity_id, provider, base_url, account, board) VALUES (?, ?, ?, ?, '')
		ON CONFLICT (entity_id) DO UPDATE SET provider = excluded.provider, base_url = excluded.base_url,
		account = excluded.account`, system.EntityID, system.Provider, system.BaseURL, system.Account)
	return err
}

// project is what a ticket read needs of one.
type project struct{ entityID, ticket, root string }

func projectOf(current *session.Session, projectID string) (project, error) {
	var found project
	err := current.Catalog.QueryRow(`SELECT COALESCE(p.entity_id, ''), COALESCE(p.ticket, ''), f.path FROM projects p
		JOIN folders f ON f.id = p.root_folder_id WHERE p.id = ?`, projectID).Scan(&found.entityID, &found.ticket, &found.root)
	if errors.Is(err, sql.ErrNoRows) {
		return found, failures.New(failures.KindNotFound, "This project has no folder.")
	}
	// "[ES-785]" is the same ticket as "ES-785".
	found.ticket = strings.ToUpper(strings.Trim(strings.TrimSpace(found.ticket), "[]"))
	return found, err
}

// stored reads the ticket kept in a project's _.md.
func stored(current *session.Session, root string) (Details, bool) {
	var details Details
	absolute, err := current.Absolute(pathkeys.Join(root, visibility.SidecarName))
	if err != nil {
		return details, false
	}
	// A link is not followed out of the dossier.
	if information, err := os.Lstat(absolute); err != nil || !information.Mode().IsRegular() {
		return details, false
	}
	content, err := os.ReadFile(absolute)
	if err != nil {
		return details, false
	}
	document, err := frontmatter.Parse(content)
	if err != nil {
		return details, false
	}
	node, found := document.Node(detailsKey)
	if !found || node.Decode(&details) != nil {
		return Details{}, false
	}
	return details, true
}

// Details returns the ticket kept for a project; its key is empty when there
// is none.
func (service *Service) Details(projectID string) (Details, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Details{}, err
	}
	found, err := projectOf(current, projectID)
	if err != nil {
		return Details{}, err
	}
	details, _ := stored(current, found.root)
	return details, nil
}

// Sync reads the ticket of a project into its _.md. Details of another ticket
// are removed, also when the new one cannot be read.
func (service *Service) Sync(ctx context.Context, mutation domain.Mutation, projectID string) (Details, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Details{}, err
	}
	found, err := projectOf(current, projectID)
	if err != nil {
		return Details{}, err
	}
	kept, has := stored(current, found.root)
	if has && !strings.EqualFold(kept.Key, found.ticket) {
		if err := service.metadata.WriteRootMetadata(current, projectID, detailsKey, nil); err != nil {
			return Details{}, err
		}
	}
	if found.ticket == "" {
		return Details{}, nil
	}
	details, err := service.read(ctx, current, found)
	if err != nil {
		logbook.Add(current.Local, logbook.Tickets, "Not read "+found.ticket+": "+err.Error())
		return Details{}, failures.New(failures.KindUnavailable, found.ticket+" was not read: "+err.Error()+".")
	}
	if err := service.metadata.WriteRootMetadata(current, projectID, detailsKey, details); err != nil {
		return Details{}, err
	}
	logbook.Add(current.Local, logbook.Tickets, "Read "+found.ticket)
	return details, nil
}

func (service *Service) read(ctx context.Context, current *session.Session, found project) (Details, error) {
	if !ticketKey.MatchString(found.ticket) {
		return Details{}, errors.New("enter one ticket key, such as ES-785")
	}
	system, err := inherited(current, found.entityID)
	if err != nil {
		return Details{}, err
	}
	if system.Provider == "" {
		return Details{}, errors.New("the entity of this project has no ticket system")
	}
	// The catalog is a file: check what it says before a token goes there.
	if err := validate(&system); err != nil {
		return Details{}, err
	}
	token, err := service.secrets.Get(account(current, system))
	if err != nil {
		return Details{}, errors.New("enter the access token of the ticket system again")
	}
	var details Details
	if system.Provider == ProviderJira {
		details, err = jira(ctx, system, token, found.ticket)
	} else {
		details, err = linear(ctx, service.linearAddress, token, found.ticket)
	}
	details.Synced = database.FormatTime(time.Now())
	return details, err
}
