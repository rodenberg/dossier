-- Ticket boards of entities, the tickets read from them, and the links made
-- from "@tag" mentions. Access tokens are never stored here.

CREATE TABLE entity_boards (
    entity_id  TEXT PRIMARY KEY REFERENCES entities (id) ON DELETE CASCADE,
    provider   TEXT NOT NULL CHECK (provider IN ('jira', 'linear')),
    base_url   TEXT NOT NULL DEFAULT '',
    account    TEXT NOT NULL DEFAULT '',
    board      TEXT NOT NULL,
    synced_at  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE tickets (
    id          TEXT PRIMARY KEY,
    entity_id   TEXT NOT NULL REFERENCES entities (id) ON DELETE CASCADE,
    ticket_key  TEXT NOT NULL,
    title       TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT '',
    assignee    TEXT NOT NULL DEFAULT '',
    url         TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    labels      TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL DEFAULT '',
    UNIQUE (entity_id, ticket_key)
);

CREATE TABLE ticket_projects (
    ticket_id  TEXT NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (ticket_id, project_id)
);

CREATE TABLE activity_projects (
    activity_id TEXT NOT NULL REFERENCES activities (id) ON DELETE CASCADE,
    project_id  TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (activity_id, project_id)
);

-- 'record' is a link the meeting itself named; 'mention' follows the project tags.
ALTER TABLE meeting_projects ADD COLUMN origin TEXT NOT NULL DEFAULT 'record';
