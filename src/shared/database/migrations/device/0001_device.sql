-- Preferences of this device. A row with an empty workspace_id applies to
-- every notebook; the others belong to one notebook. Absolute machine paths
-- live here only, never in a notebook catalog.

CREATE TABLE preferences (
    key TEXT NOT NULL,
    workspace_id TEXT NOT NULL DEFAULT '',
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (key, workspace_id)
);
