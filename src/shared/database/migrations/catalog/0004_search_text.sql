-- The note text is indexed in the catalog itself, so the database in the
-- dossier folder holds the whole index.

CREATE VIRTUAL TABLE search_documents USING fts5 (
    title,
    headings,
    body,
    source_md5 UNINDEXED,
    parser_version UNINDEXED,
    tokenize = 'unicode61 remove_diacritics 2'
);
