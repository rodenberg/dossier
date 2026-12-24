-- The Confluence site of an entity and the space of a project. Access tokens
-- are in the macOS Keychain.

CREATE TABLE entity_confluence (
    entity_id TEXT PRIMARY KEY REFERENCES entities (id) ON DELETE CASCADE,
    base_url TEXT NOT NULL,
    account TEXT NOT NULL
);

ALTER TABLE projects ADD COLUMN confluence_space TEXT;
