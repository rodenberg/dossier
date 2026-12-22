-- Meetings and activity digests filed under the journal folder. The files stay
-- there, so these rows can be imported again from them.

CREATE TABLE meetings (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    calendar      TEXT NOT NULL DEFAULT '',
    started_at    TEXT NOT NULL,
    ended_at      TEXT NOT NULL DEFAULT '',
    document      TEXT NOT NULL,
    json_path     TEXT NOT NULL,
    markdown_path TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    UNIQUE (started_at, name)
);

CREATE TABLE meeting_people (
    meeting_id TEXT NOT NULL REFERENCES meetings (id) ON DELETE CASCADE,
    person_id  TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    PRIMARY KEY (meeting_id, person_id)
);

CREATE TABLE meeting_tags (
    meeting_id TEXT NOT NULL REFERENCES meetings (id) ON DELETE CASCADE,
    tag_id     TEXT NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (meeting_id, tag_id)
);

CREATE TABLE meeting_projects (
    meeting_id TEXT NOT NULL REFERENCES meetings (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (meeting_id, project_id)
);

-- One row per time block of an activity digest.
CREATE TABLE activities (
    id          TEXT PRIMARY KEY,
    started_at  TEXT NOT NULL UNIQUE,
    ended_at    TEXT NOT NULL,
    summary     TEXT NOT NULL DEFAULT '',
    work_items  TEXT NOT NULL DEFAULT '',
    source_path TEXT NOT NULL,
    created_at  TEXT NOT NULL
);

CREATE INDEX activities_source ON activities (source_path);
