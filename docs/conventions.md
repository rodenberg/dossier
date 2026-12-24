# Conventions

This document is the reference for anyone contributing to Dossier. It covers
repository layout, naming, error handling, testing and commit rules.

## Repository layout

Code is split **vertically by feature**. A feature is a self-contained slice
that owns its model, its persistence and the service exposed to the frontend.

```
main.go                 entry point
src/
  app/                  bootstrap and dependency wiring only
  domain/               pure entities shared by several features
  features/<name>/      service.go, repository.go, *_test.go, ...
  shared/<name>/        low-level helpers without business rules
frontend/src/app/
  core/                 runtime bridge, theme, shortcuts, application-wide stores
  shared/               presentational components without business state
  features/<name>/      components and the feature store (`<name>-store.ts`)
```

Forbidden:

- horizontal packages such as `models/`, `services/`, `handlers/`, `utils/`;
- a feature importing another feature;
- business logic in `src/app`, which only wires dependencies.

Allowed:

- a feature importing `src/domain` and `src/shared`;
- a feature consuming another feature through an interface it declares itself
  (ports and adapters), with the implementation wired in `src/app`;
- cross-feature notifications through `shared/eventbus`.

## Rules that protect the dossier

The dossier folder belongs to the user. Quitting the app and opening the same folder in
Obsidian or a text editor must always work.

- One predicate decides what is shown: `shared/visibility`. Listings, landing pages,
  links, search, recents, previews, watcher jobs, PDF output and drop targets all ask it.
  Never filter paths by hand in a feature.
- Never replace or delete a file the user did not ask to move. New files are published
  with `atomicfile.WriteNew` or `MoveNoReplace`; rewrites go through `atomicfile.Replace`
  with the digest the edit was planned on.
- Record a multi-file operation in `shared/journal` before touching the folder, with the
  previous bytes of anything rewritten, so it can be resumed or undone.
- Raw file access stays in the backend. The web view gets paths relative to the dossier
  root and two checked routes (`/dossier-file/`, `/dossier-asset/`).
- Every mutation takes a `domain.Mutation` (workspace identifier, expected revision,
  idempotency key) and goes through `session.Holder.Writable`.
- Nothing in a file is ever executed or used as a path without validation: frontmatter,
  JSON metadata, links and scripts are data.
- Never open a database file the app does not own. Ownership is read from the SQLite
  header (`database.ProbeHeader`).
- The catalog (`dossier.db`) lives in Application Support with its backups. The dossier
  folder holds only `index.db`, which is derived from the files: never put anything in it
  that a scan cannot rebuild (rollback journal, one file).
- Several Macs may write to one dossier. What only the catalog holds is exchanged through
  `features/sharing`: a feature exports and merges its own records, merging twice changes
  nothing, and each Mac writes only its own file.

## Schema changes

Every change to the database schema updates the "Database schema" section of
`README.md` in the same change: tables, columns, notes, relationships and the
latest migration name. `src/shared/database/readme_test.go` checks the names,
types and latest migrations; the notes and relationships are checked by review.

## Naming

Write full words. Abbreviations are banned except canonical initialisms.

Allowed initialisms: `ID`, `URL`, `HTTP`, `HTTPS`, `JSON`, `YAML`, `XML`, `CSV`, `TSV`, `HTML`,
`SQL`, `API`, `UUID`, `CSS`, `PNG`, `PDF`, `OCR`, `MD5`, `SHA256`, `MIME`.

| Banned | Use instead |
| --- | --- |
| `cfg`, `conf` | `configuration` |
| `repo` | `repository` |
| `conn` | `connection` |
| `cmd` | `command` |
| `msg` | `message` |
| `ctx` (outside Go's `context.Context` parameters) | `operationContext` |
| `btn`, `dlg` | `button`, `dialog` |
| `i`, `j` | `index`, `position` |
| `err` in TypeScript | `error` |

Go keeps the idiomatic `ctx context.Context` and `err error` names, which the
standard library and every linter expect.

### Files and symbols

- Go files use lower snake case: `watcher_darwin.go`.
- Angular files omit the `.component` suffix: `file-row.ts`,
  `file-row.html`, `file-row.css`.
- Exported Go identifiers carry a doc comment starting with the identifier.
- TypeScript constants global to a module use `UPPER_SNAKE_CASE`.

## Small components

- A component does one thing. If a template needs a comment to separate two
  parts, split it into two components.
- Aim for at most about 150 lines of template plus TypeScript.
- Components read state from stores and emit outputs; stores call the backend.
- Presentational components in `shared/` take inputs and emit outputs only.

## Readability

No magic values in expressions. Extract named constants:

```go
const progressInterval = 100 * time.Millisecond
```

## Error handling

- Go: wrap errors with context and `%w`. Return typed failures from
  `shared/failures` when the frontend must react to a specific cause.
- Never swallow an error silently.
- TypeScript: components render a message, never a raw stack trace.

## Testing

- Tests live next to the code under test.
- Parsers and codecs (frontmatter, sidecars, ignore patterns, link scanning, routing
  metadata) use table-driven tests; sidecar edits are checked to keep unknown keys,
  comments and the body as they were.
- Feature tests build a dossier with `sessiontest.New(t)`: a temporary root with its
  catalog and local databases. Tests never reach the user's folders, the network or a
  real dossier (`t.TempDir()` only).
- A feature test fakes the other features it consumes through its own interfaces.
  Flows that cross features live in `src/app/acceptance_test.go`, which wires the real
  services with `newServices()` and a throwaway `DOSSIER_DATA_DIRECTORY`.
- Test names that start with an identifier such as `A04` implement that row of the
  acceptance suite in `dossier.plan.md`.
- Frontend logic that has no template (paths, name splitting, tag keys, formatting) has
  a Vitest spec next to it.
- Every bug fix ships with a regression test.

## Commits

Conventional Commits with a feature scope: `feat(intake): route dated meetings by month`.
