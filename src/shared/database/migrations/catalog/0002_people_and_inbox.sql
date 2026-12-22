-- People documents can be tied to, and the history of what left the inbox.
-- A document is tied to a project through file_projects, and a project to
-- its company through projects.company_id.

CREATE TABLE people (
    id TEXT PRIMARY KEY,
    first_name TEXT NOT NULL CHECK (first_name <> ''),
    last_name TEXT NOT NULL DEFAULT '',
    name_key TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX people_name ON people (name_key);

-- Up to five addresses per person: the position is bounded and unique.
CREATE TABLE person_emails (
    person_id TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position BETWEEN 1 AND 5),
    email TEXT NOT NULL CHECK (email <> ''),
    email_key TEXT NOT NULL UNIQUE,
    PRIMARY KEY (person_id, position)
);

CREATE TABLE file_people (
    file_id INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    person_id TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    PRIMARY KEY (file_id, person_id)
);

CREATE INDEX file_people_person ON file_people (person_id, file_id);

CREATE TABLE inbox_runs (
    id TEXT PRIMARY KEY,
    source_path TEXT NOT NULL,
    current_path TEXT NOT NULL,
    original_name TEXT NOT NULL,
    digest TEXT NOT NULL,
    rule_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('processed', 'review', 'failed', 'undone')),
    message TEXT NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(details)),
    processed_at TEXT NOT NULL,
    -- People and projects wait for the index to hold the filed document.
    link_pending INTEGER NOT NULL DEFAULT 0 CHECK (link_pending IN (0, 1))
);

CREATE INDEX inbox_runs_recent ON inbox_runs (processed_at DESC);
CREATE INDEX inbox_runs_digest ON inbox_runs (digest);
