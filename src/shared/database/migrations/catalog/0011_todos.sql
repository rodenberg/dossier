-- Action items pulled from meetings by a model. A meeting waits in the
-- 'pending' state until its items have been asked for.

CREATE TABLE todos (
    id         TEXT PRIMARY KEY,
    meeting_id TEXT REFERENCES meetings (id) ON DELETE SET NULL,
    title      TEXT NOT NULL,
    title_key  TEXT NOT NULL,
    owner      TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done', 'ignored')),
    created_at TEXT NOT NULL,
    seen_at    TEXT NOT NULL DEFAULT '',
    closed_at  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX todos_title ON todos (title_key);
CREATE INDEX todos_meeting ON todos (meeting_id);

ALTER TABLE meetings ADD COLUMN action_items_state TEXT NOT NULL DEFAULT ''
    CHECK (action_items_state IN ('', 'pending', 'done', 'failed'));
ALTER TABLE meetings ADD COLUMN action_items_attempts INTEGER NOT NULL DEFAULT 0;
