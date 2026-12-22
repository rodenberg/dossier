-- What the app did, kept for 90 days.
CREATE TABLE logs (
    id       INTEGER PRIMARY KEY,
    at       TEXT NOT NULL,
    category TEXT NOT NULL,
    message  TEXT NOT NULL
);

CREATE INDEX logs_at ON logs (at);

-- When each item of the sandbox folder was first seen there: its age counts
-- from then, not from the dates of the file.
CREATE TABLE sandbox_entries (
    path       TEXT PRIMARY KEY,
    identity   INTEGER NOT NULL DEFAULT 0,
    first_seen TEXT NOT NULL
);
