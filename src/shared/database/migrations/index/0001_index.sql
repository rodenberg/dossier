-- The content index in the dossier folder. Everything here is derived from the
-- files, so it can be deleted and rebuilt at any time.

-- The dossier and the Mac the index was built for. File identifiers belong to
-- one catalog, so another owner means a rebuild.
CREATE TABLE dossier (
    workspace_id TEXT NOT NULL,
    writer_id    TEXT NOT NULL
);

-- One row per file the index has read, searchable text or not.
CREATE TABLE documents (
    file_id        INTEGER PRIMARY KEY,
    path           TEXT NOT NULL,
    source_md5     TEXT NOT NULL,
    parser_version TEXT NOT NULL
);

-- Search text of the notes, rowid = documents.file_id.
CREATE VIRTUAL TABLE search_documents USING fts5 (
    title,
    headings,
    body,
    source_md5 UNINDEXED,
    parser_version UNINDEXED,
    tokenize = 'unicode61 remove_diacritics 2'
);
