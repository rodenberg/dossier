-- An entity can belong to another one. Removing the parent leaves the child at
-- the top, although the app moves it up one level first.

ALTER TABLE entities ADD COLUMN parent_id TEXT REFERENCES entities (id) ON DELETE SET NULL;

CREATE INDEX entities_parent ON entities (parent_id);
