package catalog

import (
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/logbook"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

// TagInput is the form of a tag.
type TagInput struct {
	// ID is empty for a new tag.
	ID    string `json:"id"`
	Label string `json:"label"`
	Color string `json:"color"`
}

// TagImpact tells what renaming, merging or deleting a tag touches.
type TagImpact struct {
	Projects []string `json:"projects"`
	// Folders counts the project folders whose sidecars carry the tag.
	Folders int `json:"folders"`
	// Files counts the notes tagged in their own frontmatter. Those notes
	// are never rewritten.
	Files int `json:"files"`
	// Duplicate names a tag that already has the normalized label.
	Duplicate string `json:"duplicate"`
}

// ListTags returns the tags with their usage counts.
func (service *Service) ListTags() ([]domain.Tag, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return listTags(current.Catalog)
}

func listTags(executor catalogrows.Executor) ([]domain.Tag, error) {
	rows, err := executor.Query(`SELECT t.id, t.key, t.label, t.color, t.revision,
		(SELECT COUNT(*) FROM project_tags pt WHERE pt.tag_id = t.id) FROM tags t ORDER BY t.key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []domain.Tag{}
	for rows.Next() {
		var tag domain.Tag
		if err := rows.Scan(&tag.ID, &tag.Key, &tag.Label, &tag.Color, &tag.Revision, &tag.UsageCount); err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

// PreviewTag tells what saving a tag under a label would touch, and whether
// the normalized label already belongs to another tag.
func (service *Service) PreviewTag(input TagInput) (TagImpact, error) {
	current, err := service.holder.Current()
	if err != nil {
		return TagImpact{}, err
	}
	impact, err := tagImpact(current, input.ID)
	if err != nil {
		return impact, err
	}
	key := sidecar.TagKey(input.Label)
	var duplicate string
	if err := current.Catalog.QueryRow(`SELECT label FROM tags WHERE key = ? AND id <> ?`, key, input.ID).Scan(&duplicate); err == nil {
		impact.Duplicate = duplicate
	}
	return impact, nil
}

func tagImpact(current *session.Session, tagID string) (TagImpact, error) {
	impact := TagImpact{Projects: []string{}}
	if tagID == "" {
		return impact, nil
	}
	rows, err := current.Catalog.Query(`SELECT p.display_name, (SELECT COUNT(*) FROM folder_context fc WHERE fc.project_id = p.id)
		FROM project_tags pt JOIN projects p ON p.id = pt.project_id WHERE pt.tag_id = ? ORDER BY p.display_name`, tagID)
	if err != nil {
		return impact, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var folders int
		if err := rows.Scan(&name, &folders); err != nil {
			return impact, err
		}
		impact.Projects = append(impact.Projects, name)
		impact.Folders += folders
	}
	_ = current.Catalog.QueryRow(`SELECT COUNT(*) FROM file_tags WHERE tag_id = ?`, tagID).Scan(&impact.Files)
	return impact, rows.Err()
}

// SaveTag creates or edits a tag. The label is unique after normalisation
// and the identifier is kept across renames. A rename rewrites the sidecars
// of the projects that carry the tag; inline hashtags in prose are left
// alone.
func (service *Service) SaveTag(mutation domain.Mutation, input TagInput) (domain.Tag, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return domain.Tag{}, err
	}
	defer relink(current)
	return session.Once(current, mutation.IdempotencyKey, func() (domain.Tag, error) {
		label := strings.TrimLeft(strings.TrimSpace(input.Label), "#@")
		key := sidecar.TagKey(label)
		if key == "" {
			return domain.Tag{}, failures.New(failures.KindInvalidInput, "Enter a tag name.")
		}
		color := strings.TrimSpace(input.Color)
		if color == "" {
			color = DefaultTagColor
		}
		if !sidecar.ValidColor(color) {
			return domain.Tag{}, failures.New(failures.KindInvalidInput, "The colour must look like #5B5BD6.")
		}
		var duplicate string
		if err := current.Catalog.QueryRow(`SELECT label FROM tags WHERE key = ? AND id <> ?`, key, input.ID).Scan(&duplicate); err == nil {
			return domain.Tag{}, failures.New(failures.KindNameTaken, "A tag called \""+duplicate+"\" already exists. Merge them instead.")
		}
		identifier, keyChanged := input.ID, false
		if identifier == "" {
			identifier = domain.NewIdentifier()
			if _, err := current.Catalog.Exec(`INSERT INTO tags (id, key, label, color) VALUES (?, ?, ?, ?)`, identifier, key, label, color); err != nil {
				return domain.Tag{}, err
			}
		} else {
			var revision int
			var previousKey string
			if err := current.Catalog.QueryRow(`SELECT revision, key FROM tags WHERE id = ?`, identifier).Scan(&revision, &previousKey); err != nil {
				return domain.Tag{}, notFound(err, "This tag no longer exists.")
			}
			if err := checkRevision(mutation, revision); err != nil {
				return domain.Tag{}, err
			}
			keyChanged = previousKey != key
			if _, err := current.Catalog.Exec(`UPDATE tags SET key = ?, label = ?, color = ?, revision = revision + 1 WHERE id = ?`,
				key, label, color, identifier); err != nil {
				return domain.Tag{}, err
			}
		}
		if keyChanged {
			service.rewriteProjectsWhere(current, `id IN (SELECT project_id FROM project_tags WHERE tag_id = ?)`, identifier)
		}
		service.changed("tags")
		return tagByID(current.Catalog, identifier)
	})
}

func tagByID(executor catalogrows.Executor, identifier string) (domain.Tag, error) {
	tags, err := listTags(executor)
	if err != nil {
		return domain.Tag{}, err
	}
	for _, tag := range tags {
		if tag.ID == identifier {
			return tag, nil
		}
	}
	return domain.Tag{}, failures.New(failures.KindNotFound, "This tag no longer exists.")
}

// PreviewMerge tells what merging one tag into another touches.
func (service *Service) PreviewMerge(sourceID string, targetID string) (TagImpact, error) {
	current, err := service.holder.Current()
	if err != nil {
		return TagImpact{}, err
	}
	return tagImpact(current, sourceID)
}

// MergeTags folds the source tag into the target: the associations are
// united, duplicate memberships removed, then the source tag is retired.
// The sidecars of the affected projects are rewritten.
func (service *Service) MergeTags(mutation domain.Mutation, sourceID string, targetID string) (domain.Tag, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return domain.Tag{}, err
	}
	defer relink(current)
	if sourceID == targetID || sourceID == "" || targetID == "" {
		return domain.Tag{}, failures.New(failures.KindInvalidInput, "Choose two different tags to merge.")
	}
	return session.Once(current, mutation.IdempotencyKey, func() (domain.Tag, error) {
		affected, err := projectIDsWhere(current.Catalog, `id IN (SELECT project_id FROM project_tags WHERE tag_id = ?)`, sourceID)
		if err != nil {
			return domain.Tag{}, err
		}
		transaction, err := current.Catalog.Begin()
		if err != nil {
			return domain.Tag{}, err
		}
		defer transaction.Rollback()
		for _, identifier := range []string{sourceID, targetID} {
			var exists int
			if err := transaction.QueryRow(`SELECT COUNT(*) FROM tags WHERE id = ?`, identifier).Scan(&exists); err != nil || exists == 0 {
				return domain.Tag{}, failures.New(failures.KindNotFound, "One of these tags no longer exists.")
			}
		}
		// Union first, then drop what is left of the source: a project that
		// had both keeps one membership.
		statements := []string{
			`INSERT OR IGNORE INTO project_tags (project_id, tag_id, position) SELECT project_id, ?2, position FROM project_tags WHERE tag_id = ?1`,
			`DELETE FROM project_tags WHERE tag_id = ?1`,
			`INSERT OR IGNORE INTO file_tags (file_id, tag_id) SELECT file_id, ?2 FROM file_tags WHERE tag_id = ?1`,
			`DELETE FROM file_tags WHERE tag_id = ?1`,
			`UPDATE projects SET revision = revision + 1 WHERE id IN (SELECT project_id FROM project_tags WHERE tag_id = ?2)`,
			`DELETE FROM tags WHERE id = ?1`,
			`UPDATE tags SET revision = revision + 1 WHERE id = ?2`,
		}
		for _, statement := range statements {
			if _, err := transaction.Exec(statement, sourceID, targetID); err != nil {
				return domain.Tag{}, err
			}
		}
		if err := transaction.Commit(); err != nil {
			return domain.Tag{}, err
		}
		for _, projectID := range affected {
			if _, err := service.rewriteProject(current, projectID); err != nil {
				service.noteFailure(current, projectID, err)
			}
		}
		service.changed("tags")
		service.changed("projects")
		return tagByID(current.Catalog, targetID)
	})
}

// DeleteTag removes a tag from the list and from the projects that carry
// it. Their sidecars are rewritten without it.
func (service *Service) DeleteTag(mutation domain.Mutation, tagID string) (failure error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	defer func() {
		if failure == nil {
			logbook.Add(current.Local, logbook.Delete, "Deleted a tag")
		}
	}()
	defer relink(current)
	affected, err := projectIDsWhere(current.Catalog, `id IN (SELECT project_id FROM project_tags WHERE tag_id = ?)`, tagID)
	if err != nil {
		return err
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(`UPDATE projects SET revision = revision + 1 WHERE id IN (SELECT project_id FROM project_tags WHERE tag_id = ?)`, tagID); err != nil {
		return err
	}
	if _, err := transaction.Exec(`DELETE FROM tags WHERE id = ?`, tagID); err != nil {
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
	service.changed("tags")
	if len(affected) > 0 {
		service.changed("projects")
	}
	return nil
}

// ensureTag returns the tag with a key, creating it with the label as
// written when the list does not have it yet.
func ensureTag(executor catalogrows.Executor, label string) (string, error) {
	key := sidecar.TagKey(label)
	if key == "" {
		return "", nil
	}
	var identifier string
	if err := executor.QueryRow(`SELECT id FROM tags WHERE key = ?`, key).Scan(&identifier); err == nil {
		return identifier, nil
	}
	identifier = domain.NewIdentifier()
	display := strings.TrimLeft(strings.TrimSpace(label), "#@")
	if display == key {
		// A tag known only by its key gets a readable label: "Reporting"
		// for "reporting", "Year end" for "year-end".
		display = strings.ToUpper(key[:1]) + strings.ReplaceAll(key[1:], "-", " ")
	}
	_, err := executor.Exec(`INSERT INTO tags (id, key, label, color) VALUES (?, ?, ?, ?)`, identifier, key, display, DefaultTagColor)
	return identifier, err
}

// projectIDsWhere returns the identifiers of the projects a condition
// selects.
func projectIDsWhere(executor catalogrows.Executor, condition string, arguments ...any) ([]string, error) {
	rows, err := executor.Query(`SELECT id FROM projects WHERE `+condition, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var identifiers []string
	for rows.Next() {
		var identifier string
		if err := rows.Scan(&identifier); err != nil {
			return nil, err
		}
		identifiers = append(identifiers, identifier)
	}
	return identifiers, rows.Err()
}
