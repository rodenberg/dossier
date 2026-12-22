package catalog

import (
	"database/sql"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/logbook"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

// EntityInput is the detail form of an entity.
type EntityInput struct {
	// ID is empty for a new entity.
	ID   string `json:"id"`
	Name string `json:"name"`
	// OrgKey is the stable slug for links; empty derives it from the name
	// of a new entity and keeps it on an existing one.
	OrgKey    string `json:"orgKey"`
	Color     string `json:"color"`
	IconID    string `json:"iconId"`
	IsDefault bool   `json:"isDefault"`
	// ParentID is the entity it belongs to, empty at the top.
	ParentID string `json:"parentId"`
}

// ListEntities returns the entities with their usage counts, archived
// ones last.
func (service *Service) ListEntities() ([]domain.Entity, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return listEntities(current.Catalog)
}

func listEntities(executor catalogrows.Executor) ([]domain.Entity, error) {
	rows, err := executor.Query(`SELECT c.id, c.org_key, c.name, c.color, COALESCE(c.icon_id, ''), c.is_default,
		c.archived_at IS NOT NULL, c.revision, (SELECT COUNT(*) FROM projects p WHERE p.entity_id = c.id),
		COALESCE(c.parent_id, '')
		FROM entities c ORDER BY c.archived_at IS NOT NULL, c.name_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entities := []domain.Entity{}
	for rows.Next() {
		var entity domain.Entity
		if err := rows.Scan(&entity.ID, &entity.OrgKey, &entity.Name, &entity.Color, &entity.IconID,
			&entity.IsDefault, &entity.Archived, &entity.Revision, &entity.UsageCount, &entity.ParentID); err != nil {
			return nil, err
		}
		entity.IconAddress = assetAddress(entity.IconID)
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}

// SaveEntity creates or edits an entity. Names are unique after
// normalisation; the identifier is kept across renames, and a rename never
// renames an org note. Setting the default clears the previous one in the
// same transaction and affects future projects only.
func (service *Service) SaveEntity(mutation domain.Mutation, input EntityInput) (domain.Entity, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return domain.Entity{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (domain.Entity, error) {
		transaction, err := current.Catalog.Begin()
		if err != nil {
			return domain.Entity{}, err
		}
		defer transaction.Rollback()
		identifier, keyChanged, err := saveEntity(transaction, mutation, input)
		if err != nil {
			return domain.Entity{}, err
		}
		if err := transaction.Commit(); err != nil {
			return domain.Entity{}, err
		}
		if keyChanged {
			// The org link lives in every sidecar of the entity's projects.
			service.rewriteProjectsWhere(current, `entity_id = ?`, identifier)
		}
		service.changed("entities")
		return entityByID(current.Catalog, identifier)
	})
}

func saveEntity(transaction *sql.Tx, mutation domain.Mutation, input EntityInput) (string, bool, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return "", false, failures.New(failures.KindInvalidInput, "Enter an entity name.")
	}
	color := strings.TrimSpace(input.Color)
	if color == "" {
		color = domain.DefaultProjectColor
	}
	if !sidecar.ValidColor(color) {
		return "", false, failures.New(failures.KindInvalidInput, "The colour must look like #087565.")
	}
	nameKey := pathkeys.NameKey(name)
	var clash string
	err := transaction.QueryRow(`SELECT id FROM entities WHERE name_key = ? AND id <> ?`, nameKey, input.ID).Scan(&clash)
	if err == nil {
		return "", false, failures.New(failures.KindNameTaken, "Another entity is already called \""+name+"\".")
	}
	orgKey := sidecar.OrgKey(input.OrgKey)
	if err := checkParent(transaction, input.ID, input.ParentID); err != nil {
		return "", false, err
	}

	if input.ID == "" {
		if orgKey == "" {
			orgKey = sidecar.OrgKey(name)
		}
		if orgKey == "" {
			return "", false, failures.New(failures.KindInvalidInput, "The entity key needs at least one letter or digit.")
		}
		if err := transaction.QueryRow(`SELECT id FROM entities WHERE org_key = ?`, orgKey).Scan(&clash); err == nil {
			return "", false, failures.New(failures.KindNameTaken, "Another entity already uses the key \""+orgKey+"\".")
		}
		identifier := domain.NewIdentifier()
		if input.IsDefault {
			if _, err := transaction.Exec(`UPDATE entities SET is_default = 0 WHERE is_default = 1`); err != nil {
				return "", false, err
			}
		}
		_, err := transaction.Exec(`INSERT INTO entities (id, org_key, name, name_key, color, icon_id, is_default, parent_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, identifier, orgKey, name, nameKey, color, nullable(input.IconID), input.IsDefault,
			nullable(input.ParentID))
		return identifier, false, err
	}

	var revision int
	var previousKey string
	var archived bool
	err = transaction.QueryRow(`SELECT revision, org_key, archived_at IS NOT NULL FROM entities WHERE id = ?`, input.ID).
		Scan(&revision, &previousKey, &archived)
	if err != nil {
		return "", false, notFound(err, "This entity no longer exists.")
	}
	if err := checkRevision(mutation, revision); err != nil {
		return "", false, err
	}
	if orgKey == "" {
		orgKey = previousKey
	}
	if orgKey != previousKey {
		if err := transaction.QueryRow(`SELECT id FROM entities WHERE org_key = ? AND id <> ?`, orgKey, input.ID).Scan(&clash); err == nil {
			return "", false, failures.New(failures.KindNameTaken, "Another entity already uses the key \""+orgKey+"\".")
		}
	}
	if input.IsDefault && archived {
		return "", false, failures.New(failures.KindInvalidInput, "An archived entity cannot be the default.")
	}
	if input.IsDefault {
		if _, err := transaction.Exec(`UPDATE entities SET is_default = 0 WHERE is_default = 1 AND id <> ?`, input.ID); err != nil {
			return "", false, err
		}
	}
	_, err = transaction.Exec(`UPDATE entities SET org_key = ?, name = ?, name_key = ?, color = ?, icon_id = ?, is_default = ?,
		parent_id = ?, revision = revision + 1 WHERE id = ?`, orgKey, name, nameKey, color, nullable(input.IconID), input.IsDefault,
		nullable(input.ParentID), input.ID)
	return input.ID, orgKey != previousKey, err
}

// checkParent refuses a parent that is missing, or that would make an entity
// its own ancestor.
func checkParent(transaction *sql.Tx, identifier string, parentID string) error {
	for seen := map[string]bool{}; parentID != "" && !seen[parentID]; {
		if parentID == identifier {
			return failures.New(failures.KindInvalidInput, "An entity cannot be inside itself.")
		}
		seen[parentID] = true
		var above string
		if err := transaction.QueryRow(`SELECT COALESCE(parent_id, '') FROM entities WHERE id = ?`, parentID).Scan(&above); err != nil {
			return notFound(err, "The parent entity no longer exists.")
		}
		parentID = above
	}
	return nil
}

func entityByID(executor catalogrows.Executor, identifier string) (domain.Entity, error) {
	entities, err := listEntities(executor)
	if err != nil {
		return domain.Entity{}, err
	}
	for _, entity := range entities {
		if entity.ID == identifier {
			return entity, nil
		}
	}
	return domain.Entity{}, failures.New(failures.KindNotFound, "This entity no longer exists.")
}

// SetDefaultEntity makes an entity the default for new projects, or
// clears the default with an empty identifier. Existing projects are not
// reassigned.
func (service *Service) SetDefaultEntity(mutation domain.Mutation, entityID string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(`UPDATE entities SET is_default = 0 WHERE is_default = 1`); err != nil {
		return err
	}
	if entityID != "" {
		result, err := transaction.Exec(`UPDATE entities SET is_default = 1, revision = revision + 1 WHERE id = ? AND archived_at IS NULL`, entityID)
		if err != nil {
			return err
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			return failures.New(failures.KindInvalidInput, "An archived or missing entity cannot be the default.")
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	service.changed("entities")
	return nil
}

// ArchiveEntity archives or restores an entity. An archived entity keeps
// its projects, leaves the pickers and stops being the default.
func (service *Service) ArchiveEntity(mutation domain.Mutation, entityID string, archived bool) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	var archivedAt any
	if archived {
		archivedAt = database.FormatTime(time.Now())
	}
	result, err := current.Catalog.Exec(`UPDATE entities SET archived_at = ?, is_default = CASE WHEN ? THEN 0 ELSE is_default END,
		revision = revision + 1 WHERE id = ?`, archivedAt, archived, entityID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return failures.New(failures.KindNotFound, "This entity no longer exists.")
	}
	service.changed("entities")
	return nil
}

// DeleteEntity deletes an entity. One that still has projects is refused
// unless reassignTo names where they go: another entity identifier, or
// "unassigned".
func (service *Service) DeleteEntity(mutation domain.Mutation, entityID string, reassignTo string) (failure error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	defer func() {
		if failure == nil {
			logbook.Add(current.Local, logbook.Delete, "Deleted an entity")
		}
	}()
	var usage int
	if err := current.Catalog.QueryRow(`SELECT COUNT(*) FROM projects WHERE entity_id = ?`, entityID).Scan(&usage); err != nil {
		return err
	}
	var affected []string
	if usage > 0 {
		if reassignTo == "" {
			return failures.New(failures.KindInUse, "This entity still has projects. Archive it, or reassign its projects first.")
		}
		if reassignTo == entityID {
			return failures.New(failures.KindInvalidInput, "Choose another entity for its projects.")
		}
		affected, err = projectIDsWhere(current.Catalog, `entity_id = ?`, entityID)
		if err != nil {
			return err
		}
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if usage > 0 {
		var target any
		if reassignTo != "unassigned" {
			var exists int
			if err := transaction.QueryRow(`SELECT COUNT(*) FROM entities WHERE id = ?`, reassignTo).Scan(&exists); err != nil || exists == 0 {
				return failures.New(failures.KindNotFound, "The entity to reassign to no longer exists.")
			}
			target = reassignTo
		}
		if _, err := transaction.Exec(`UPDATE projects SET entity_id = ?, revision = revision + 1 WHERE entity_id = ?`, target, entityID); err != nil {
			return err
		}
	}
	// Entities inside it move up one level.
	if _, err := transaction.Exec(`UPDATE entities SET parent_id = (SELECT parent_id FROM entities WHERE id = ?1),
		revision = revision + 1 WHERE parent_id = ?1`, entityID); err != nil {
		return err
	}
	if _, err := transaction.Exec(`DELETE FROM entities WHERE id = ?`, entityID); err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	for _, projectID := range affected {
		if _, err := service.rewriteProject(current, projectID); err != nil {
			service.noteFailure(current, projectID, err)
		}
	}
	service.changed("entities")
	if len(affected) > 0 {
		service.changed("projects")
	}
	return nil
}

// ensureEntity returns the entity with an org key, creating a plain
// record for a key found in a sidecar or an org note that has none yet.
func ensureEntity(executor catalogrows.Executor, orgKey string, name string) (string, error) {
	if orgKey == "" {
		return "", nil
	}
	var identifier string
	if err := executor.QueryRow(`SELECT id FROM entities WHERE org_key = ?`, orgKey).Scan(&identifier); err == nil {
		return identifier, nil
	}
	if strings.TrimSpace(name) == "" {
		name = defaultEntityName(orgKey)
	}
	nameKey := pathkeys.NameKey(name)
	var clash int
	if err := executor.QueryRow(`SELECT COUNT(*) FROM entities WHERE name_key = ?`, nameKey).Scan(&clash); err == nil && clash > 0 {
		name = name + " (" + orgKey + ")"
		nameKey = pathkeys.NameKey(name)
	}
	identifier = domain.NewIdentifier()
	_, err := executor.Exec(`INSERT INTO entities (id, org_key, name, name_key, color) VALUES (?, ?, ?, ?, ?)`,
		identifier, orgKey, name, nameKey, domain.DefaultProjectColor)
	return identifier, err
}

// shortKeyLength is the length up to which an org key reads as an acronym.
const shortKeyLength = 4

// defaultEntityName names an entity known only by its org key: "PPFA"
// for "ppfa", "Personal" for "personal".
func defaultEntityName(orgKey string) string {
	if len(orgKey) <= shortKeyLength {
		return strings.ToUpper(orgKey)
	}
	return strings.ToUpper(orgKey[:1]) + strings.ReplaceAll(orgKey[1:], "-", " ")
}
