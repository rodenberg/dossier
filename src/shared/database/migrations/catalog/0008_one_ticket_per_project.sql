-- Boards are no longer copied into the catalog: a project names its ticket and
-- the details are kept in its _.md. entity_boards stays as the registration of
-- an entity's ticket system; its board column is unused.

DROP TABLE ticket_projects;
DROP TABLE tickets;
