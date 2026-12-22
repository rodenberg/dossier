# Dossier

![The Atlas Migration project page in Dossier, in the light theme](docs/screenshots/overview-light.png)

Dossier is a macOS desktop app for working with a folder of Markdown notes, PDFs and other project files. It reads the folder as it is. Nothing is imported into a private format, nothing is uploaded to an account, and there is no sync engine of its own. You can quit Dossier, open the same folder in Obsidian or a text editor, and carry on.

## Overview

Project work spreads across many files: a brief, meeting notes, a forecast spreadsheet, a vendor PDF. Deciding where each new file belongs takes more attention than it should. Dossier adds a light layer of project context on top of ordinary folders.

- **Projects are folders.** Each project has a small properties file, so its entity, status, tags and ticket apply to every subfolder under it. Change a tag once and the whole project picks it up.
- **Reading comes first.** Markdown renders as a page. CSV and TSV open as read-only tables. PDFs, images, audio and video preview in place.
- **Editing is simple.** Double-click a note to edit its text. Dossier saves only if the file has not changed on disk since you opened it, so another editor's changes are never overwritten.
- **Incoming files wait for a decision.** A transcript that names its project is filed there automatically. Anything else waits in Needs review, with the reason and a destination picker.
- **Your files stay put.** Dossier keeps a search index and a catalog beside your files. The search index can always be rebuilt from the folder.

Dossier is version 0.1. It covers the core features described below. Some planned checks, such as a pilot on a copy of a real dossier and measured performance targets, are still to do. See [Status](#status).

## Screens

| | |
|---|---|
| ![Needs review in the dark theme, with a preview, the reason for review and a destination picker](docs/screenshots/needs-review-dark.png) | ![Editing a Markdown note in place, with the Save button in the toolbar](docs/screenshots/edit-mode-light.png) |
| **Needs review.** A file without a project waits here. Its preview, the reason and the destination appear together. | **Edit mode.** Double-click a note to edit its text. Command-S saves, and Escape asks before discarding changes. |
| ![Appearance settings with a color theme chosen for dark mode](docs/screenshots/appearance-themes.png) | |
| **Appearance.** System, Light or Dark, with a color theme for each. | |

The screenshots use a synthetic demo dossier, not real project data.

## Core functionality

### Open a dossier

Choose a folder, or type its path. Dossier first inspects the folder without writing to it. It counts the Markdown files, the project candidates and the existing databases, then shows a review. **Set up** applies your choices: it creates the inbox and the project properties files, then builds the index. **Open read-only** lets you browse without changing anything. Changing the projects folder or the inbox folder in Settings never moves files.

One Mac writes a dossier at a time. Other Macs that open the same folder work read-only.

### Projects and properties

A project is a folder under the projects folder you choose during setup. Its properties file holds the entity, status, priority, personal flag, tags, ticket, color and icon. Subfolders inherit those values, and new folders inside a project pick them up automatically. Updating a project's properties changes only the properties files, never the text of your notes.

### Browse the tree

The sidebar lists folders first, then files, in natural order (so `file2` comes before `file10`). Click a folder to open its landing page, which is `_index.md`, then `index.md`, then the first note in the folder. The chevron only expands or collapses. Clicking an open, selected folder closes it. Drag files and folders onto a folder to move them. Dropping files from the Finder copies them and leaves the originals alone.

Keyboard shortcuts:

| Shortcut | Action |
|---|---|
| Command-K | Search |
| Command-N | New note |
| Command-Shift-N | New folder |
| Command-, | Settings |
| Command-[ and Command-] | Back and forward |
| Up, Down, Left, Right, Return | Move through the tree and open items |

### Read

- **Markdown** renders headings, tables, task lists, footnotes, code blocks, local images, links and Obsidian-style `[[wikilinks]]`. Active HTML, scripts and remote images are not loaded.
- **CSV and TSV** show the first 100 rows as a read-only table. Formulas are shown as text and never run.
- **Text and source files** appear as escaped, monospaced text.
- **PDFs, images, audio and video** preview in the reader.
- **Other formats** open in their own app.

### Edit

Double-click a Markdown or text file to edit it in place. The editor is plain text with the file's raw source. Command-S saves and keeps you in the editor. Saving writes the file only if it still has the bytes you started from. If another app changed the file in the meantime, the save is refused and your text stays in the editor.

Escape closes the editor. If you have unsaved changes, Dossier asks before discarding them. Leaving for another file or folder asks the same question. Editing is not available for PDFs, for files over 4 MB, or for files that are not UTF-8 text.

### Search

Command-K searches titles, headings, file names and the full text of notes. Exact title matches come first, then prefix matches, file names, and finally full-text relevance. Filters narrow results by project, entity, tag, file type, personal flag and folder. Filters from different groups combine with AND, and values inside one group combine with OR.

### Move, rename and organize

Move and rename from the file's actions menu or by dragging. Before a move, Dossier shows which links and inherited properties it will affect. It updates links in notes where the target is unambiguous and leaves the rest alone. Undo is offered while the original location is still free and the moved file is unchanged.

### Obsidian and Dataview

In **Properties**, save any project edits, then choose **Review Dataview homepage**. Check the proposed homepage path and each change before confirming. This one-time action sets `type` to `project` and updates `org`, `status` and `priority` from the saved project. It leaves the note body and tags alone. If the homepage changes after preview, review it again before saving.

### Inbox and Needs review

Files that arrive in the inbox folder are checked once they stop changing. Dossier reads routing information from JSON metadata or from YAML frontmatter at the top of a Markdown file. It accepts a project ID, a project path, an Obsidian project link, an exact project name or a namespaced project tag.

A file is filed automatically only when every reference resolves to one active project. Otherwise it moves to `inbox/unknown/` and appears in **Needs review** with the reason. Dossier never invents a date and never rewrites a transcript. It sends no content to a model unless you add an instructions rule (below). It does not learn routing rules from your corrections. An optional central meetings folder, off by default, can receive dated meetings.

To file several items together, check the files, choose a folder and click **Move selected**. Review the final paths, including numbered names for collisions. Files that cannot be moved stay in the queue. A destination change after confirmation requires another review.

The inbox never appears in the folder tree. The **Inbox** screen lists what is in it now, what was recently processed, with the people, projects and tags of each file, and the processing rules.

### Processing rules

A rule pairs a file pattern, such as `inbox/meetings/*.json` (`**` spans folders), with a way to process matching files. The first enabled rule that matches wins. Rules can run programs, so they are stored on this Mac only.

- **Meeting document** reads `recipients`, `attendees`, `participants` or `invitees` as people, and `tags`. A tag that is the name, alias or ticket of one active project, or `project/<name>`, ties the document to that project.
- **Script** runs your program, which must be outside the dossier folder, with the file path as its argument. `DOSSIER_ROOT`, `DOSSIER_FILE` and `DOSSIER_INSTRUCTIONS` are set. It prints one JSON object: `{"people": [{"firstName": "", "lastName": "", "email": ""}], "projects": [], "tags": [], "destination": "", "summary": ""}`.
- **Instructions** sends a text file and your instructions to the `claude` command with its tools switched off, and expects the same JSON.

A file goes to the destination the processor names, else the rule's destination, else the folder of the one matched project. Otherwise it waits in Needs review, and **Process again** reruns the rules. A person holds up to five email addresses and is matched by address, then by full name.

### PDFs

When a PDF has no note, Dossier creates a Markdown companion beside it with the extracted text, page by page and with a link back to the PDF. Scanned pages are read with Apple's Vision text recognition and marked as OCR. An existing note is never replaced, and a PDF that cannot be read gets a reason instead of an empty note.

Click the index status at the bottom of the sidebar for recent activity, failed PDFs and **Retry**. If a PDF changes, open it to compare the regenerated text with the existing note. You can save a separate copy.

### Entities, tags and appearance

Settings has these sections:

- **General:** the dossier folder, the projects folder, the inbox folder and the default editor.
- **Files and indexing:** ignore rules, automatic filing of exact matches, PDF notes, the last scan, and a re-index command.
- **Entities:** the entity list, colors, and which entity new projects default to. A "Personal" entity is created and made the default.
- **Tags:** renaming, merging and colors. Project tags propagate to their folders.
- **Appearance:** System, Light or Dark, plus a color theme for each. There are three light themes and ten dark ones. Switching between light and dark brings back the theme you chose for that mode.

Dossier hides its own internal files, such as `_.md`, the database files and dot folders, along with credential files and dependency folders. You can add your own ignore rules in Settings.

## Where your data lives

| Location | Contents |
|---|---|
| `<dossier folder>/` | Your Markdown notes, attachments and folders, plus the project properties files (`_.md`), `index.md` pages and the inbox. |
| `<dossier folder>/index.db` | A closed snapshot of the catalog: entities, tags, projects and the file index. The name is `dossier.db` if `index.db` belongs to another tool. |
| `<project folder>/_.md` and one copy per subfolder | Project properties. Dossier never shows these as documents. |
| `<inbox>/unknown/` | Files waiting for a destination. |
| `<name>.md` beside `<name>.pdf` | The extracted text of a PDF that had no note. |
| `~/Library/Application Support/notebook/device.db` | Preferences for this Mac: recent dossiers, theme, sidebar width and the last selection. |
| `~/Library/Application Support/notebook/workspaces/<id>/` | The working catalog, search text, operations journal, saved previous versions for Undo and the rolling catalog backups. |

The Application Support folder keeps the name `notebook` from before the app was renamed, so unpublished local changes and preferences are still found.

Nothing is uploaded, except files matched by an instructions rule you add to the inbox. Notes are parsed on this Mac, and PDF text and OCR run locally.

The dossier folder can live in Dropbox or another synced folder, but Dossier does not sync files itself. If a sync tool creates a conflicted copy of the database, publishing pauses until you resolve the conflict. Dossier never merges two versions of the catalog automatically.

## Build from source

### Dependencies

| Dependency | Version | Used for |
|---|---|---|
| macOS | 13 or later | The minimum deployment target. Builds set `MACOSX_DEPLOYMENT_TARGET=13.0`. |
| Xcode Command Line Tools | Current | The clang compiler for cgo, and the PDFKit and Vision frameworks behind PDF text and OCR. Install with `xcode-select --install`. |
| Go | 1.26 or later | The backend and the Go tests. `go.mod` declares `go 1.26.0`. |
| Node.js and npm | Node 22 or later | The Angular frontend, its build and its unit tests. The first build installs the npm packages. |
| Wails v3 CLI (`wails3`) | v3.1.0 | Development server, builds, packaging, TypeScript bindings and icons. It also runs the project's tasks, so no separate task runner is needed. |
| golangci-lint | Optional | The Go checks in `wails3 task lint`. |
| garble | Optional | Obfuscated server builds, with `OBFUSCATED=true` on `wails3 task common:build:server`. |
| Docker | Optional | Building a container image of the server mode, with `wails3 task common:build:docker`. |

Go modules and npm packages are downloaded automatically. The main libraries are Wails v3, `modernc.org/sqlite` (a pure Go SQLite, so no C compiler is needed for the database), goldmark for Markdown, fsnotify for file watching, Angular 22, pdf.js for PDF display, Phosphor icons and Vitest.

### Set up the tools

```bash
xcode-select --install
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
```

Make sure `$HOME/go/bin` is on your `PATH`. The build script adds it for itself, but your shell needs it to find `wails3`.

### Get the source

Clone or unpack the source, then change into the project folder:

```bash
cd dossier
```

Keep the source and build output outside your dossier folders.

### Run, test and build

```bash
wails3 task dev        # run with hot reload
wails3 task test       # Go tests and frontend unit tests
wails3 task build      # build the binary in bin/
wails3 task package    # create bin/Dossier.app
wails3 task lint       # golangci-lint and frontend formatting checks
wails3 task format     # format the Go and frontend sources
```

To install the app in `/Applications`, run:

```bash
./build.sh
```

The script builds the app, quits a running copy, replaces the one in `/Applications` and reopens it if it was running. It needs `/Applications` to be writable for your account.

### Work on a throwaway profile

Use a separate data folder so your real catalog, preferences and backups are untouched:

```bash
DOSSIER_DATA_DIRECTORY=/tmp/dossier-test wails3 task dev
```

### Browser mode

To work on the interface in a browser, run the backend in server mode and open the page:

```bash
cd frontend && npx ng build && cd ..
go build -tags server -o bin/dossier-server .
DOSSIER_DATA_DIRECTORY=/tmp/dossier-test WAILS_SERVER_PORT=8432 ./bin/dossier-server
```

Then open http://localhost:8432. The native folder picker does not open in server mode, so type the folder path instead. Dropping files from the Finder needs the desktop window.

### Regenerated files

- **TypeScript bindings:** run `wails3 task bindings` after you change an exported Go service. The bindings are written to `frontend/bindings`.
- **App icons:** the source is `build/appicon.png`, a 1024 px transparent PNG. After you replace it, regenerate the macOS and Windows icons:

  ```bash
  cd build
  wails3 generate icons -input appicon.png -macfilename darwin/icons.icns -windowsfilename windows/icon.ico
  ```

### Rules for changing the database schema

The SQL files in `src/shared/database/migrations` are checksummed by their exact content. Changing an applied migration, even a comment, makes existing catalogs refuse to open. Add a new migration file for every schema change, and leave applied files as they are.

The project-properties file format also has an on-disk key, `notebook_schema`. Keep that name. Renaming it would make existing properties files unrecognized.

### Layout

Go: `src/app` wires everything together. `src/features` holds one slice per concern: workspace, navigation, search, indexing, catalog, files, intake, pdfconversion, settings and windowchrome. `src/shared` holds the visibility rules, path keys, frontmatter and sidecar codecs, Markdown rendering, atomic file writes, the journal, sessions and the databases.

Frontend: stores live in `frontend/src/app/core`, and each screen has its own folder in `frontend/src/app/features`.

`docs/conventions.md` describes the rules for contributing.

## Status

Version 0.1 covers the read-only shell, the catalog and search, authoring, and automation. Still to do: a dry run on a copy of a real dossier, Dropbox conflict tests, and performance measurements on the target Mac. The performance targets in the plan are not measured yet.


## License

MIT. See [LICENSE](LICENSE).
