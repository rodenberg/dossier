-- Companies are called entities, and "Personal" is the default one. The
-- org_key column keeps its name: it is the "org" link of the sidecars.

ALTER TABLE companies RENAME TO entities;
ALTER TABLE projects RENAME COLUMN company_id TO entity_id;

DROP INDEX companies_one_default;
CREATE UNIQUE INDEX entities_one_default ON entities (is_default) WHERE is_default = 1;
DROP INDEX projects_company;
CREATE INDEX projects_entity ON projects (entity_id);

-- An existing Personal record is kept; either way it becomes the default.
INSERT OR IGNORE INTO entities (id, org_key, name, name_key, color)
    VALUES ('00000000-0000-4000-8000-000000000001', 'personal', 'Personal', 'personal', '#087565');
UPDATE entities SET is_default = 0 WHERE is_default = 1;
UPDATE entities SET is_default = 1, archived_at = NULL, revision = revision + 1
    WHERE id = (SELECT id FROM entities WHERE org_key = 'personal' OR name_key = 'personal'
        ORDER BY org_key <> 'personal' LIMIT 1);
