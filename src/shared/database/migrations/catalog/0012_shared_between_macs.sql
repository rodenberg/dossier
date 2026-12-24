-- Todos and the inbox history are merged between the Macs that open the same
-- dossier: the latest change of a row wins.

ALTER TABLE todos ADD COLUMN changed_at TEXT NOT NULL DEFAULT '';
UPDATE todos SET changed_at = CASE WHEN closed_at <> '' THEN closed_at ELSE created_at END;

ALTER TABLE inbox_runs ADD COLUMN changed_at TEXT NOT NULL DEFAULT '';
UPDATE inbox_runs SET changed_at = processed_at;

-- Projects an imported meeting names that are not in the catalog yet. They are
-- linked once they are.
ALTER TABLE meetings ADD COLUMN unlinked_projects TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(unlinked_projects));
