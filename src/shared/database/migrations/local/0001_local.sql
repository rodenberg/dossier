-- Derived and device-local state of one notebook: rebuildable search text,
-- scan staging, background jobs and the operations journal.

CREATE VIRTUAL TABLE search_documents USING fts5 (
    title,
    headings,
    body,
    source_md5 UNINDEXED,
    parser_version UNINDEXED,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TABLE scan_seen (
    run_id TEXT NOT NULL,
    path_key TEXT NOT NULL,
    state TEXT NOT NULL,
    digest TEXT,
    error_code TEXT,
    PRIMARY KEY (run_id, path_key)
);

-- Paths a scan could not read keep their old index row; this marks them so
-- stale content is never presented as current.
CREATE TABLE coverage (
    path_key TEXT PRIMARY KEY,
    state TEXT NOT NULL,
    error_code TEXT,
    updated_at TEXT NOT NULL
);

CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    path_key TEXT NOT NULL,
    input_hash TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'done', 'failed')),
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT,
    error_code TEXT
);

CREATE UNIQUE INDEX jobs_live ON jobs (kind, path_key, input_hash) WHERE state IN ('queued', 'running');

CREATE TABLE operations (
    operation_id TEXT PRIMARY KEY,
    root_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'published', 'complete', 'undone', 'failed')),
    created_at TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload))
);

CREATE TABLE operation_steps (
    operation_id TEXT NOT NULL REFERENCES operations (operation_id) ON DELETE CASCADE,
    sequence INTEGER NOT NULL,
    action TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    destination TEXT NOT NULL DEFAULT '',
    before_hash TEXT NOT NULL DEFAULT '',
    after_hash TEXT NOT NULL DEFAULT '',
    backup_ref TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT 'pending',
    PRIMARY KEY (operation_id, sequence)
);

CREATE TABLE activity (
    id INTEGER PRIMARY KEY,
    at TEXT NOT NULL,
    kind TEXT NOT NULL,
    message TEXT NOT NULL
);
