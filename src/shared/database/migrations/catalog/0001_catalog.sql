-- The portable catalog: projects, companies, tags and the file index. A
-- closed snapshot of this database is published into the notebook folder.

CREATE TABLE workspace (
    id TEXT PRIMARY KEY,
    schema_version INTEGER NOT NULL,
    generation INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    published_at TEXT,
    writer_id TEXT NOT NULL,
    singleton INTEGER NOT NULL DEFAULT 1 UNIQUE CHECK (singleton = 1)
);

CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT NOT NULL
);

CREATE TABLE assets (
    id TEXT PRIMARY KEY,
    sha256 TEXT NOT NULL UNIQUE,
    mime TEXT NOT NULL,
    width INTEGER NOT NULL CHECK (width > 0),
    height INTEGER NOT NULL CHECK (height > 0),
    png BLOB NOT NULL
);

CREATE TABLE companies (
    id TEXT PRIMARY KEY,
    org_key TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL CHECK (name <> ''),
    name_key TEXT NOT NULL UNIQUE,
    color TEXT NOT NULL CHECK (color GLOB '#[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]'),
    icon_id TEXT REFERENCES assets (id),
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    archived_at TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    CHECK (NOT (is_default = 1 AND archived_at IS NOT NULL))
);

CREATE UNIQUE INDEX companies_one_default ON companies (is_default) WHERE is_default = 1;

CREATE TABLE tags (
    id TEXT PRIMARY KEY,
    key TEXT NOT NULL UNIQUE,
    label TEXT NOT NULL CHECK (label <> ''),
    color TEXT NOT NULL CHECK (color GLOB '#[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]'),
    revision INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE folders (
    id TEXT PRIMARY KEY,
    parent_id TEXT REFERENCES folders (id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    path_key TEXT NOT NULL UNIQUE,
    name_key TEXT NOT NULL DEFAULT '',
    disk_id TEXT,
    seen_run TEXT NOT NULL DEFAULT '',
    CHECK ((parent_id IS NULL) = (path = '')),
    CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE INDEX folders_parent ON folders (parent_id);

CREATE TABLE projects (
    id TEXT PRIMARY KEY,
    root_folder_id TEXT UNIQUE REFERENCES folders (id) ON DELETE SET NULL,
    display_name TEXT NOT NULL CHECK (display_name <> ''),
    company_id TEXT REFERENCES companies (id),
    personal INTEGER NOT NULL DEFAULT 0 CHECK (personal IN (0, 1)),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('potential', 'active', 'on-hold', 'done', 'archived')),
    priority TEXT CHECK (priority IS NULL OR priority IN ('high', 'medium', 'low')),
    color TEXT CHECK (color IS NULL OR color GLOB '#[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]'),
    icon_id TEXT REFERENCES assets (id),
    ticket TEXT,
    repo TEXT,
    custom_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(custom_json)),
    revision INTEGER NOT NULL DEFAULT 1,
    source_hash TEXT NOT NULL DEFAULT '',
    -- A project whose root folder went missing is detached until it is
    -- reconciled; its identity is kept.
    state TEXT NOT NULL DEFAULT 'enrolled' CHECK (state IN ('enrolled', 'detached')),
    -- The last verified root sidecar, to restore a missing one.
    snapshot TEXT NOT NULL DEFAULT ''
);

CREATE INDEX projects_company ON projects (company_id);

CREATE TABLE project_aliases (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    alias TEXT NOT NULL,
    alias_key TEXT NOT NULL,
    PRIMARY KEY (project_id, alias_key)
);

CREATE INDEX project_aliases_key ON project_aliases (alias_key);

CREATE TABLE project_tags (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    tag_id TEXT NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    position INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, tag_id)
);

CREATE INDEX project_tags_tag ON project_tags (tag_id, project_id);

CREATE TABLE folder_context (
    folder_id TEXT PRIMARY KEY REFERENCES folders (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sidecar_hash TEXT NOT NULL DEFAULT '',
    applied_revision INTEGER NOT NULL DEFAULT 0,
    state TEXT NOT NULL DEFAULT 'current' CHECK (state IN ('current', 'pending', 'conflict', 'invalid', 'missing'))
);

CREATE INDEX folder_context_project ON folder_context (project_id, state);

CREATE TABLE files (
    id INTEGER PRIMARY KEY,
    folder_id TEXT NOT NULL REFERENCES folders (id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    path_key TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    name_key TEXT NOT NULL DEFAULT '',
    extension TEXT NOT NULL DEFAULT '',
    mime TEXT NOT NULL DEFAULT '',
    size INTEGER NOT NULL CHECK (size >= 0),
    mtime_ns INTEGER NOT NULL,
    disk_id TEXT,
    md5 TEXT NOT NULL CHECK (length(md5) = 32 AND md5 = lower(md5)),
    title TEXT NOT NULL DEFAULT '',

    seen_run TEXT NOT NULL DEFAULT '',
    indexed_at TEXT NOT NULL
);

CREATE INDEX files_folder_name ON files (folder_id, name);
CREATE INDEX files_md5_size ON files (md5, size);
CREATE INDEX files_name_key ON files (name_key);

CREATE TABLE file_tags (
    file_id INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    tag_id TEXT NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (file_id, tag_id)
);

CREATE TABLE file_projects (
    file_id INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    origin TEXT NOT NULL,
    PRIMARY KEY (file_id, project_id, origin)
);

-- Links between notes, for the impact of a move. A protected target keeps
-- no path or excerpt here: only a null target and its resolution.
CREATE TABLE links (
    source_id INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    target_id INTEGER REFERENCES files (id) ON DELETE SET NULL,
    target_folder_id TEXT REFERENCES folders (id) ON DELETE SET NULL,
    anchor TEXT,
    -- The target as written, kept only while the link is unresolved and its
    -- target is not protected, so it can be resolved again later.
    target_text TEXT,
    resolution TEXT NOT NULL CHECK (resolution IN ('resolved', 'ambiguous', 'broken')),
    PRIMARY KEY (source_id, ordinal)
);

CREATE INDEX links_target ON links (target_id);
CREATE INDEX links_target_folder ON links (target_folder_id);

CREATE TABLE pdf_pairs (
    pdf_id INTEGER PRIMARY KEY REFERENCES files (id) ON DELETE CASCADE,
    markdown_id INTEGER UNIQUE REFERENCES files (id) ON DELETE SET NULL,
    source_md5 TEXT NOT NULL,
    generated_md5 TEXT,
    engine TEXT,
    state TEXT NOT NULL CHECK (state IN ('human', 'generated', 'edited', 'stale', 'failed', 'review')),
    last_error_code TEXT
);

CREATE TABLE inbox_items (
    id TEXT PRIMARY KEY,
    relative_path TEXT NOT NULL UNIQUE,
    original_name TEXT NOT NULL,
    digest TEXT NOT NULL,
    first_seen TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('unknown', 'manual')),
    reason TEXT,
    reason_code TEXT,
    selected_folder_id TEXT REFERENCES folders (id) ON DELETE SET NULL
);

CREATE TABLE scan_runs (
    id TEXT PRIMARY KEY,
    started_at TEXT NOT NULL,
    ended_at TEXT,
    scope TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'complete', 'partial', 'cancelled', 'failed')),
    scanned INTEGER NOT NULL DEFAULT 0,
    added INTEGER NOT NULL DEFAULT 0,
    changed INTEGER NOT NULL DEFAULT 0,
    metadata_only INTEGER NOT NULL DEFAULT 0,
    unchanged INTEGER NOT NULL DEFAULT 0,
    removed INTEGER NOT NULL DEFAULT 0,
    skipped INTEGER NOT NULL DEFAULT 0,
    unavailable INTEGER NOT NULL DEFAULT 0,
    failed INTEGER NOT NULL DEFAULT 0
);
