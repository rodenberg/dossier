package confluence

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
)

// System is the Confluence site registered for an entity.
type System struct {
	EntityID string `json:"entityId"`
	// BaseURL is the site, empty for none; Account is the mail address.
	BaseURL string `json:"baseUrl"`
	Account string `json:"account"`
	// HasToken tells a token is in the keychain. It is never read back out.
	HasToken bool `json:"hasToken"`
}

// account names a token. It includes the host the token is sent to, so a site
// that is pointed elsewhere never takes the token along.
func account(current *session.Session, system System) string {
	host := ""
	if parsed, err := url.Parse(system.BaseURL); err == nil {
		host = parsed.Host
	}
	return current.WorkspaceID + "/" + system.EntityID + "/confluence/" + host
}

func load(current *session.Session, entityID string) (System, error) {
	system := System{EntityID: entityID}
	err := current.Catalog.QueryRow(`SELECT base_url, account FROM entity_confluence WHERE entity_id = ?`, entityID).
		Scan(&system.BaseURL, &system.Account)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return system, err
}

// inherited is the site of an entity, or of the nearest entity above it.
func inherited(current *session.Session, entityID string) (System, error) {
	for seen := map[string]bool{}; entityID != "" && !seen[entityID]; {
		seen[entityID] = true
		system, err := load(current, entityID)
		if err != nil || system.BaseURL != "" {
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

// System returns the site registered for an entity itself.
func (service *Service) System(entityID string) (System, error) {
	current, err := service.holder.Current()
	if err != nil {
		return System{}, err
	}
	system, err := load(current, entityID)
	if err == nil && system.BaseURL != "" {
		_, tokenError := service.secrets.Get(account(current, system))
		system.HasToken = tokenError == nil
	}
	return system, err
}

// Entities lists the entities whose projects have a Confluence site: their
// own, or one of an entity above.
func (service *Service) Entities() ([]string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`WITH RECURSIVE covered(id) AS (SELECT entity_id FROM entity_confluence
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
	system.BaseURL = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(system.BaseURL), "/"), "/wiki")
	system.Account = strings.TrimSpace(system.Account)
	parsed, err := url.Parse(system.BaseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" {
		return failures.New(failures.KindInvalidInput, "Enter the address of the Confluence site, such as https://name.atlassian.net.")
	}
	if system.Account == "" {
		return failures.New(failures.KindInvalidInput, "Enter the mail address of the Confluence account.")
	}
	return nil
}

// SaveSystem registers the site of an entity, or with no address removes it.
// An empty token keeps the one in the keychain.
func (service *Service) SaveSystem(mutation domain.Mutation, system System, token string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(system.BaseURL) == "" {
		previous, err := load(current, system.EntityID)
		if err != nil {
			return err
		}
		if _, err := current.Catalog.Exec(`DELETE FROM entity_confluence WHERE entity_id = ?`, system.EntityID); err != nil {
			return err
		}
		if previous.BaseURL != "" {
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
	_, err = current.Catalog.Exec(`INSERT INTO entity_confluence (entity_id, base_url, account) VALUES (?, ?, ?)
		ON CONFLICT (entity_id) DO UPDATE SET base_url = excluded.base_url, account = excluded.account`,
		system.EntityID, system.BaseURL, system.Account)
	return err
}
