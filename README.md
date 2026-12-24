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

Choose a folder, or type its path. Dossier first inspects the folder without writing to it. It counts the Markdown files, the project candidates and the existing databases, then shows a review. **Set up** applies your choices: it creates the inbox, the `∞` folder and the project properties files, then builds the index. **Open read-only** lets you browse without changing anything. Changing the projects folder or the inbox folder in Settings never moves files.

Several Macs can write to the same synced folder. See [More than one Mac](#more-than-one-mac).

### Projects and properties

A project is a folder under the projects folder you choose during setup. Any other folder can become one too: choose **Tags & properties** from its menu or its page. Its properties file is written to it and to the folders below it, after the sheet says how many. A folder outside the projects folder is tracked in the catalog, so rename or move it from within Dossier. Its properties file holds the entity, status, priority, personal flag, tags, ticket, color and icon. Subfolders inherit those values, and new folders inside a project pick them up automatically. Updating a project's properties changes only the properties files, never the text of your notes.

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

### Code folder and Confluence

A project can name the **Code folder** that holds its code (`repo` in `_.md`).

Under **Settings → Entities**, register a Confluence Cloud site: its address, account mail and API token. An entity inside another uses the site above it unless it has its own. A project of such an entity can then name a **Confluence space** key.

- **Pull pages** (in the project's properties) writes the space's pages as notes into the project's `confluence/` folder.
- **Update in Confluence** (on a pulled note you edited) replaces that page with your text.

Neither side overwrites the other: a note you edited is left alone by a pull, and an update is refused when the page changed in Confluence. A page with macros, images or other formatting Markdown cannot hold is read-only here.

### Projects in the sidebar

The projects folder lists projects under their entity, nested as the entities are, with those without one under **unknown** at the bottom. Folders do not move on disk. Drag a project onto another entity to change the entity in its properties file (`_.md`).

### Projects page

Opening the projects folder lists the projects changed most recently, first. The filter button shows or hides projects by entity, tag and status; hiding an entity hides the entities inside it, and the choice is remembered on this Mac.

### Search

Command-K searches titles, headings, file names and the full text of notes. Exact title matches come first, then prefix matches, file names, and finally full-text relevance. Filters narrow results by project, entity, tag, file type, personal flag and folder. Filters from different groups combine with AND, and values inside one group combine with OR.

### Move, rename and organize

Move and rename from the file's actions menu or by dragging. Before a move, Dossier shows which links and inherited properties it will affect. It updates links in notes where the target is unambiguous and leaves the rest alone. Undo is offered while the original location is still free and the moved file is unchanged. Renaming a project's folder also renames the project, in its properties file (`_.md`) and in the folders below.

### Obsidian and Dataview

In **Properties**, save any project edits, then choose **Review Dataview homepage**. Check the proposed homepage path and each change before confirming. This one-time action sets `type` to `project` and updates `org`, `status` and `priority` from the saved project. It leaves the note body and tags alone. If the homepage changes after preview, review it again before saving.

### Inbox and Needs review

Files that arrive in the inbox folder are checked once they stop changing. Dossier reads routing information from JSON metadata or from YAML frontmatter at the top of a Markdown file. It accepts a project ID, a project path, an Obsidian project link, an exact project name or a namespaced project tag.

A file is filed automatically only when every reference resolves to one active project. Otherwise it moves to `inbox/unknown/` and appears in **Needs review** with the reason. Dossier never invents a date and never rewrites a transcript. It sends no content to a model unless you add an instructions rule (below) or ask an agent from a folder, which uses a model on this Mac, or Claude if you pick it. It does not learn routing rules from your corrections. An optional central meetings folder, off by default, can receive dated meetings.

To file several items together, check the files, choose a folder and click **Move selected**. Review the final paths, including numbered names for collisions. Files that cannot be moved stay in the queue. A destination change after confirmation requires another review.

The inbox never appears in the folder tree. The **Inbox** screen lists what is in it now, what was recently processed, with the people, projects and tags of each file, and the processing rules.

### Processing rules

Meetings and activity digests are processed by two built-in rules that cannot be edited (see below). For other files in the inbox, a rule pairs a file pattern, such as `inbox/notes/*.md` (`**` spans folders), with a way to process matching files. The first enabled rule that matches wins. Rules can run programs, so they are stored on this Mac only.

- **Script** runs your program, which must be outside the dossier folder, with the file path as its argument. `DOSSIER_ROOT`, `DOSSIER_FILE` and `DOSSIER_INSTRUCTIONS` are set. It prints one JSON object: `{"people": [{"firstName": "", "lastName": "", "email": ""}], "projects": [], "tags": [], "destination": "", "summary": ""}`.
- **Instructions** sends a text file and your instructions to a model and expects the same JSON: by default the `claude` command with its tools switched off, or an Ollama or Strata model on this Mac (**Settings → Models**).

A file goes to the destination the processor names, else the rule's destination, else the folder of the one matched project. Otherwise it waits in Needs review, and **Process again** reruns the rules. A person holds up to five email addresses and is matched by address, then by full name.

### Meetings and activities

Dossier creates a `∞` folder in the dossier folder. It never appears in the folder tree or in search. The **Inbox** screen lists what waits there and what was processed.

| Drop into | File | What happens |
|---|---|---|
| `∞/inbox/meetings/` | Meeting JSON with `meetingName`, `start`, `end`, `tags`, `recipients` and `journal` | The meeting is recorded with `journal` as its document. The JSON moves to the journal and `journal` is saved beside it as `<name>.md`. |
| `∞/inbox/activities/` (or `activity/`) | `mm-dd-yyyy_hh:mm-hh:mm.md` with `## hh:mm - hh:mm` blocks | Each block is recorded as an activity: its time, the summary and the work items. The file moves to the journal as `hh:mm-hh:mm_activity.md`. |

Dossier creates the capture folders that are missing, but not `activities/` when `activity/` is there.

The journal folder of a file is `∞/journal/<year>/<month name>/<day>/`, such as `∞/journal/2026/December/22/`, taken from the date of the meeting or digest.

A tag written `@name` names a project; other tags are tags, and a tag that is the name of a project also ties the meeting to it. Tags, people and projects that do not exist are created. A new project gets a folder in the projects folder.

A file that cannot be processed stays in the inbox with the reason until it changes. Journal files that the database does not hold, because another Mac filed them or it was rebuilt, are imported while the dossier is open. Online-only files are downloaded first. An import never creates a project: a meeting that names one this Mac does not have yet is linked once it does.

### Journal and todos

**Journal**, under Inbox in the sidebar, shows the meetings and activity blocks of a day. It opens on today; the arrows and the date field at the top show other days.

**Todo**, under Journal, lists the action items of meetings that are tagged to you: the owner names you by your macOS account's full name or first name, alone or among others. Items with another owner or none are stored, and exported in `todo.json`, but not listed. When a new meeting is filed, its `journal` text is sent to the model chosen for processing under **Settings → Models**. **If that model is Claude, the meeting text leaves this Mac.** An item is not added again while one with the same wording is open or ignored; once it is done, a later meeting adds a new one. Check an item to mark it done, or choose **Ignore**; **Ignore all** ignores every open item listed, after asking. The badge counts the listed open items added since you last opened the list. A model that does not answer is asked again every five minutes, three times in all; the reason is in the logs. Meetings filed before this feature, and journal files imported again, are not asked about.

A project's pages show a calendar button in the top bar when it has meetings: those that name it, mention one of its tags as `@tag`, or carry one of its tags or its name as a tag. It lists them, latest first, with their notes.

### More than one Mac

When the folder is in Dropbox or another synced folder, set it up on each Mac. Every Mac must run a version of Dossier with this feature.

- **Todos and the inbox history** are shared through `∞/shared`. Each Mac writes one file there, named after itself, and merges the files of the others within about 15 seconds of their arrival. The latest change of a todo wins. The files hold names and mail addresses from your meetings.
- **The journal** comes from the files in `∞/journal`.
- **The names allowed at the root** are shared, so one Mac does not move a folder made on another into the sandbox. While another Mac shares the dossier, an unknown item stays at the root for at least an hour.
- **Projects** travel in their properties files. Each Mac maps its own projects folder: after renaming it, choose it again under **Settings → General** on the other Macs.
- **Not shared:** entities, tag colors, people, tickets settings, processing rules and models. Set those on each Mac.

If two Macs process the same new file at the same moment, its history can show it twice.

### Ask an agent

**Ask agent** on the top bar of the home page, a project or any folder opens a popup where you ask a model to find out or write something. It uses the model chosen at the top of the popup or under **Settings → Models**, in [Ollama](https://ollama.com) or Strata on this Mac, or Claude if you set it up (see agents.md and models).

The agent can search note contents, search the meeting documents and activity digests of the journal, run read-only queries on the database, list folders, read files, and **create new** `.md`, `.txt`, `.csv` or `.json` files in `sandbox/` or in the folder you asked from. It cannot change, move or delete anything, or send anything beyond what the chosen model is given. It is given your `agents.md`. What it creates is linked under the answer: click to view it, or use **Show in Finder** to get the file. The conversation is kept until the app quits, you ask from another folder or another dossier opens. Answers can be wrong, so open the files an answer names when it matters.

### Project tags and @mentions

A project tag `atlas` is shown as `@atlas`. A meeting, activity digest or note that says `@atlas` (in its text, or as an `"@atlas"` frontmatter tag) is linked to every project with that tag. The links follow edits of tags and text, and the project's properties list them under **Linked records**.

### Tickets

Under **Settings → Entities**, register an entity's ticket system: a Jira site (address, mail address and API token) or Linear (API key). The **Ticket** field of a project can be edited only when its entity has one. An entity inside another uses the one above it unless it has its own.

Saving a new ticket key reads that one ticket into the project's root `_.md`, under `ticket_details`: title, status, assignee, labels, link, description (up to 4,000 characters) and when it was read. **Refresh ticket** in the project's properties reads it again. Changing or clearing the key removes the old details. Dossier reads nothing else from the ticket system and writes nothing to it. Access tokens are kept in the macOS Keychain.

### agents.md and models

**Settings → agents.md** shows and edits `agents.md` in the dossier folder, creating it when there is none. The file appears nowhere else: not in the sidebar, search or recents. **Settings → Models** chooses, for Ask and for instructions rules, a provider and a model: [Ollama](https://ollama.com) or Strata on this Mac, or for rules the `claude` command. Server addresses must be on this Mac (Ollama `127.0.0.1:11434` and Strata `127.0.0.1:47831` by default). Dossier sends no API key. The agent can also run on the `claude` command, when Claude Code is installed and signed in: name it for a job under **Settings → Models** and pick it in the Ask window. Your request, and whatever the agent looks up to answer it, is then sent to Anthropic. The command gets no tools of its own; Dossier runs the same limited tools for it. Dossier never picks Claude by itself.

### Indexing

Besides watching the folder, Dossier compares it with the index every 15 minutes (change it under **Settings → Files and indexing**, 0 turns it off): new and changed files are read and rows of deleted files are removed. **Re-index** there checks every file again.

### Sandbox and the root folder

`sandbox/` is the place for files made while working on a request, such as reports and research. It is shown last in the sidebar, in its own colour, and is never indexed or searched. At the top of the sidebar come `system`, the projects folder, `operations`, `personal`, `resources` and `reference`, in that order. `operations` and `personal` are standard folders: they are never moved into the sandbox.

On opening a dossier and before every index run, Dossier:

- **moves into the sandbox** any file or folder at the root that is not allowed there. The first time it sees a dossier it allows everything already at the root and moves nothing. The list is under **Settings → Files and indexing**. The sandbox, projects, inbox, meetings and capture folders and `agents.md` are always allowed, as is anything you create at the root in the app. Hidden files, databases, credential files, links and ignored names are never moved.
- **moves to the macOS Trash** whatever has been in the sandbox for more than 90 days, counted from when Dossier first saw it there, not from the dates of the file.

**Settings → Logs** shows what was indexed, filed, moved and removed over the last 90 days.

### PDFs

When a PDF has no note, Dossier creates a Markdown companion beside it with the extracted text, page by page and with a link back to the PDF. Scanned pages are read with Apple's Vision text recognition and marked as OCR. An existing note is never replaced, and a PDF that cannot be read gets a reason instead of an empty note.

Click the index status at the bottom of the sidebar for recent activity, failed PDFs and **Retry**. If a PDF changes, open it to compare the regenerated text with the existing note. You can save a separate copy.

### Data feeds

Dossier writes JSON files to `∞/feeds` in the dossier folder for other tools to read. Each is rewritten shortly after a project, tag or entity changes and after every index run, and only when the records of this Mac changed. A change that came from another Mac is written by that Mac. They are output: edits to them are overwritten.

| File | Content |
| --- | --- |
| `projects.json` | `projects`: name, folder path, entity, status, priority, personal flag, ticket, code folder, Confluence space, tag keys, aliases and custom fields |
| `tags.json` | `tags`: key, label and color |
| `entities.json` | `entities`: key, name, parent, color, default and archived flags |
| `todo.json` | `todos`: title, owner, status and the meeting each came from |

The `∞` folder is never indexed or shown. A dossier open read-only writes no feeds.

### Entities, tags and appearance

Settings has these sections:

- **General:** the dossier folder, the projects folder, the inbox folder and the default editor.
- **Files and indexing:** ignore rules, automatic filing of exact matches, PDF notes, the last scan, and a re-index command.
- **Entities:** the entity list, colors, and which entity new projects default to. An entity can sit inside another (**Inside**); deleting one moves those inside it up a level. A "Personal" entity is created and made the default.
- **Tags:** renaming, merging and colors. Project tags propagate to their folders.
- **Appearance:** System, Light or Dark, plus a color theme for each. There are three light themes and ten dark ones. Switching between light and dark brings back the theme you chose for that mode.

Dossier hides its own internal files, such as `_.md`, the database files and dot folders, along with credential files and dependency folders. You can add your own ignore rules in Settings.

## Where your data lives

| Location | Contents |
|---|---|
| `<dossier folder>/` | Your Markdown notes, attachments and folders, plus the project properties files (`_.md`), `index.md` pages and the inbox. |
| `<dossier folder>/index.db` | The content index: the searchable text of your notes. Built from your files, so it can be deleted and rebuilt at any time. If another tool owns that name, `dossier-index.db` is used. |
| `<project folder>/_.md` and one copy per subfolder | Project properties. Dossier never shows these as documents. |
| `<inbox>/unknown/` | Files waiting for a destination. |
| `∞/shared/<device>.json` | The todos, inbox history and allowed root names of one Mac, for the others. |
| `<name>.md` beside `<name>.pdf` | The extracted text of a PDF that had no note. |
| `~/Library/Application Support/notebook/device.db` | Preferences for this Mac: recent dossiers, theme, sidebar width and the last selection. |
| `~/Library/Application Support/notebook/workspaces/<id>/dossier.db` | The database of the dossier: entities, tags, projects, people, settings and the file list. Not rebuildable from your files alone. |
| `~/Library/Application Support/notebook/workspaces/<id>/` | Also the operations journal, saved previous versions for Undo and up to seven backups of `dossier.db`, taken at most once an hour, plus one each time you press Back up now. |

The Application Support folder keeps the name `notebook` from before the app was renamed, so unpublished local changes and preferences are still found.

Nothing is uploaded, except files matched by an instructions rule you add to the inbox. Notes are parsed on this Mac, and PDF text and OCR run locally.

The dossier folder can live in Dropbox or another synced folder, but Dossier does not sync files itself. `dossier.db` stays on this Mac; a second Mac sets the folder up itself, and shares only what [More than one Mac](#more-than-one-mac) lists. `index.db` is disposable.

### Rebuilding

A missing, damaged or out-of-date `index.db` is rebuilt from your files by the normal scan when the dossier opens. **Settings → Rebuild index** empties it and builds it again. A missing `dossier.db` is restored from its newest backup.

## Database schema

Dossier uses four SQLite databases. The migrations in `src/shared/database/migrations` are the source of truth, and `src/shared/database/readme_test.go` fails when this outline no longer matches them.

| Database | Latest migration | File | Holds |
|---|---|---|---|
| Catalog | `catalog/0012_shared_between_macs.sql` | `dossier.db` in the dossier's Application Support folder | Entities, projects, people, tags, meetings, activities and the file list |
| Local | `local/0003_logs_and_sandbox.sql` | `local.db` in the dossier's Application Support folder | Scan and job state and the operations journal of this Mac |
| Device | `device/0001_device.sql` | `device.db` in the Application Support folder | Preferences of this Mac |
| Content index | `index/0001_index.sql` | `index.db` in the dossier folder | The searchable text of the notes, rebuildable from the files |

Each database also has a `schema_migrations` table (`name`, `checksum`, `applied_at`) that records the migrations applied to it. Timestamps are stored as text.

How the main records relate:

- An **entity** has many **projects** (`projects.entity_id`), and can be inside another entity (`entities.parent_id`).
- A **project** has a root **folder**, aliases and tags. `folder_context` ties each folder inside it back to the project.
- A **file** belongs to a folder, and can be tied to many projects (`file_projects`), **people** (`file_people`) and tags (`file_tags`).
- A person has up to five addresses (`person_emails`).
- A **meeting** can be tied to people, tags and projects (`meeting_people`, `meeting_tags`, `meeting_projects`). An **activity** is one time block of a digest. A **todo** belongs to the meeting it came from (`todos.meeting_id`).

In the tables below, PK is a primary key and FK a foreign key.

### Catalog database (`catalog`)

#### `workspace`

The identity of the dossier. It holds one row.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `schema_version` | INTEGER | Version of the catalog schema when the dossier was set up |
| `generation` | INTEGER | Publication counter of the snapshot |
| `created_at` | TEXT | |
| `published_at` | TEXT | |
| `writer_id` | TEXT | The Mac that writes this dossier |
| `singleton` | INTEGER | Always 1, unique |

#### `settings`

Settings of the dossier.

| Column | Type | Notes |
|---|---|---|
| `key` | TEXT | PK |
| `value` | TEXT | JSON |
| `updated_at` | TEXT | |

#### `assets`

Images used as entity and project icons.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `sha256` | TEXT | Unique |
| `mime` | TEXT | |
| `width` | INTEGER | Above 0 |
| `height` | INTEGER | Above 0 |
| `png` | BLOB | |

#### `entities`

Who a project is for. "Personal" is created and made the default.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `org_key` | TEXT | Unique; the `org` link of the project properties files |
| `name` | TEXT | Required |
| `name_key` | TEXT | Unique |
| `color` | TEXT | `#RRGGBB` |
| `icon_id` | TEXT | FK `assets.id` |
| `is_default` | INTEGER | 0 or 1; only one entity is the default, and it cannot be archived |
| `archived_at` | TEXT | |
| `revision` | INTEGER | |
| `parent_id` | TEXT | FK `entities.id`; the entity this one is inside, empty at the top |

#### `tags`

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `key` | TEXT | Unique |
| `label` | TEXT | Required |
| `color` | TEXT | `#RRGGBB` |
| `revision` | INTEGER | |

#### `folders`

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `parent_id` | TEXT | FK `folders.id`; empty only for the root |
| `path` | TEXT | Relative to the dossier folder |
| `path_key` | TEXT | Unique |
| `name_key` | TEXT | |
| `disk_id` | TEXT | Identity of the folder on disk |
| `seen_run` | TEXT | Last scan that saw it |

#### `projects`

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `root_folder_id` | TEXT | FK `folders.id`, unique |
| `display_name` | TEXT | Required |
| `entity_id` | TEXT | FK `entities.id` |
| `personal` | INTEGER | 0 or 1 |
| `status` | TEXT | `potential`, `active`, `on-hold`, `done` or `archived` |
| `priority` | TEXT | `high`, `medium`, `low` or empty |
| `color` | TEXT | `#RRGGBB` |
| `icon_id` | TEXT | FK `assets.id` |
| `ticket` | TEXT | |
| `repo` | TEXT | The code folder |
| `confluence_space` | TEXT | Key of the Confluence space |
| `custom_json` | TEXT | Other properties, as JSON |
| `revision` | INTEGER | |
| `source_hash` | TEXT | |
| `state` | TEXT | `enrolled`, or `detached` when the root folder is missing |
| `snapshot` | TEXT | Last verified properties file, to restore a missing one |

#### `project_aliases`

Other names of a project. PK (`project_id`, `alias_key`).

| Column | Type | Notes |
|---|---|---|
| `project_id` | TEXT | FK `projects.id` |
| `alias` | TEXT | |
| `alias_key` | TEXT | |

#### `project_tags`

PK (`project_id`, `tag_id`).

| Column | Type | Notes |
|---|---|---|
| `project_id` | TEXT | FK `projects.id` |
| `tag_id` | TEXT | FK `tags.id` |
| `position` | INTEGER | Order of the tags |

#### `folder_context`

The project each folder belongs to.

| Column | Type | Notes |
|---|---|---|
| `folder_id` | TEXT | PK, FK `folders.id` |
| `project_id` | TEXT | FK `projects.id` |
| `sidecar_hash` | TEXT | Hash of the folder's properties file |
| `applied_revision` | INTEGER | Project revision last written to it |
| `state` | TEXT | `current`, `pending`, `conflict`, `invalid` or `missing` |

#### `files`

The file index.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER | PK |
| `folder_id` | TEXT | FK `folders.id` |
| `path` | TEXT | |
| `path_key` | TEXT | Unique |
| `name` | TEXT | |
| `name_key` | TEXT | |
| `extension` | TEXT | |
| `mime` | TEXT | |
| `size` | INTEGER | Bytes |
| `mtime_ns` | INTEGER | Modification time in nanoseconds |
| `disk_id` | TEXT | Identity of the file on disk |
| `md5` | TEXT | 32 lowercase characters |
| `title` | TEXT | |
| `seen_run` | TEXT | Last scan that saw it |
| `indexed_at` | TEXT | |

#### `file_tags`

PK (`file_id`, `tag_id`).

| Column | Type | Notes |
|---|---|---|
| `file_id` | INTEGER | FK `files.id` |
| `tag_id` | TEXT | FK `tags.id` |

#### `file_projects`

Documents tied to projects. PK (`file_id`, `project_id`, `origin`).

| Column | Type | Notes |
|---|---|---|
| `file_id` | INTEGER | FK `files.id` |
| `project_id` | TEXT | FK `projects.id` |
| `origin` | TEXT | What made the tie, such as `meeting` |

#### `people`

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `first_name` | TEXT | Required |
| `last_name` | TEXT | |
| `name_key` | TEXT | For matching by full name |
| `created_at` | TEXT | |

#### `person_emails`

PK (`person_id`, `position`).

| Column | Type | Notes |
|---|---|---|
| `person_id` | TEXT | FK `people.id` |
| `position` | INTEGER | 1 to 5, which limits a person to five addresses |
| `email` | TEXT | Required |
| `email_key` | TEXT | Unique across people |

#### `file_people`

Documents tied to people. PK (`file_id`, `person_id`).

| Column | Type | Notes |
|---|---|---|
| `file_id` | INTEGER | FK `files.id` |
| `person_id` | TEXT | FK `people.id` |

#### `links`

Links between notes. PK (`source_id`, `ordinal`).

| Column | Type | Notes |
|---|---|---|
| `source_id` | INTEGER | FK `files.id` |
| `ordinal` | INTEGER | Position of the link in the note |
| `target_id` | INTEGER | FK `files.id` |
| `target_folder_id` | TEXT | FK `folders.id` |
| `anchor` | TEXT | |
| `target_text` | TEXT | The target as written, kept while unresolved unless protected |
| `resolution` | TEXT | `resolved`, `ambiguous` or `broken` |

#### `pdf_pairs`

A PDF and its Markdown note.

| Column | Type | Notes |
|---|---|---|
| `pdf_id` | INTEGER | PK, FK `files.id` |
| `markdown_id` | INTEGER | FK `files.id`, unique |
| `source_md5` | TEXT | |
| `generated_md5` | TEXT | |
| `engine` | TEXT | |
| `state` | TEXT | `human`, `generated`, `edited`, `stale`, `failed` or `review` |
| `last_error_code` | TEXT | |

#### `inbox_items`

Files waiting in Needs review.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `relative_path` | TEXT | Unique |
| `original_name` | TEXT | |
| `digest` | TEXT | |
| `first_seen` | TEXT | |
| `state` | TEXT | `unknown` or `manual` |
| `reason` | TEXT | |
| `reason_code` | TEXT | |
| `selected_folder_id` | TEXT | FK `folders.id`; the chosen destination |

#### `inbox_runs`

History of what the inbox processed.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `source_path` | TEXT | Where the file was picked up |
| `current_path` | TEXT | Where it is now |
| `original_name` | TEXT | |
| `digest` | TEXT | |
| `rule_name` | TEXT | The processing rule used, if any |
| `status` | TEXT | `processed`, `review`, `failed` or `undone` |
| `message` | TEXT | |
| `details` | TEXT | People, projects and tags, as JSON |
| `processed_at` | TEXT | |
| `link_pending` | INTEGER | 1 while people and projects wait for the file to be indexed |
| `changed_at` | TEXT | The latest change wins between Macs |

#### `meetings`

One meeting from the capture inbox. Unique on (`started_at`, `name`).

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `name` | TEXT |  |
| `calendar` | TEXT |  |
| `started_at` | TEXT |  |
| `ended_at` | TEXT |  |
| `document` | TEXT | The Markdown of the meeting journal |
| `json_path` | TEXT | The filed JSON |
| `markdown_path` | TEXT | The filed Markdown |
| `created_at` | TEXT |  |
| `action_items_state` | TEXT | Empty, `pending` (waiting for a model), `done` or `failed` |
| `action_items_attempts` | INTEGER | Failed requests to the model |
| `unlinked_projects` | TEXT | Projects it names that are not in the catalog yet, as JSON |

#### `todos`

Action items of meetings.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `meeting_id` | TEXT | FK `meetings.id`; emptied if the meeting is removed |
| `title` | TEXT | Required |
| `title_key` | TEXT | The title without case or punctuation, to find repeats |
| `owner` | TEXT | Who is responsible, when the model says |
| `status` | TEXT | `open`, `done` or `ignored` |
| `created_at` | TEXT |  |
| `seen_at` | TEXT | When the list first showed it |
| `closed_at` | TEXT | When it was marked done or ignored |
| `changed_at` | TEXT | When its status last changed; the latest wins between Macs |

#### `meeting_people`

Who received a meeting.

| Column | Type | Notes |
|---|---|---|
| `meeting_id` | TEXT | PK, FK `meetings` |
| `person_id` | TEXT | PK, FK `people` |

#### `meeting_tags`

Tags of a meeting.

| Column | Type | Notes |
|---|---|---|
| `meeting_id` | TEXT | PK, FK `meetings` |
| `tag_id` | TEXT | PK, FK `tags` |

#### `meeting_projects`

Projects of a meeting.

| Column | Type | Notes |
|---|---|---|
| `meeting_id` | TEXT | PK, FK `meetings` |
| `project_id` | TEXT | PK, FK `projects` |
| `origin` | TEXT | `record` when the meeting named the project, `mention` when an @tag did |

#### `activity_projects`

Projects an activity block mentions by @tag.

| Column | Type | Notes |
|---|---|---|
| `activity_id` | TEXT | PK, FK `activities` |
| `project_id` | TEXT | PK, FK `projects` |

#### `entity_boards`

The ticket system registered for an entity. Access tokens are in the macOS Keychain, not here.

| Column | Type | Notes |
|---|---|---|
| `entity_id` | TEXT | PK, FK `entities` |
| `provider` | TEXT | `jira` or `linear` |
| `base_url` | TEXT | The Jira site |
| `account` | TEXT | The Jira mail address |
| `board` | TEXT | Unused since `0008` |
| `synced_at` | TEXT | Unused since `0008` |

#### `entity_confluence`

The Confluence site registered for an entity. API tokens are in the macOS Keychain, not here.

| Column | Type | Notes |
|---|---|---|
| `entity_id` | TEXT | PK, FK `entities` |
| `base_url` | TEXT | The site |
| `account` | TEXT | The mail address |

#### `activities`

One time block of an activity digest.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `started_at` | TEXT | Unique |
| `ended_at` | TEXT |  |
| `summary` | TEXT | The text before the first list item; may be empty |
| `work_items` | TEXT | The list items, as Markdown |
| `source_path` | TEXT | The filed digest |
| `created_at` | TEXT |  |

#### `scan_runs`

Recent index scans.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `started_at` | TEXT | |
| `ended_at` | TEXT | |
| `scope` | TEXT | |
| `state` | TEXT | `running`, `complete`, `partial`, `cancelled` or `failed` |
| `scanned` | INTEGER | Count |
| `added` | INTEGER | Count |
| `changed` | INTEGER | Count |
| `metadata_only` | INTEGER | Count |
| `unchanged` | INTEGER | Count |
| `removed` | INTEGER | Count |
| `skipped` | INTEGER | Count |
| `unavailable` | INTEGER | Count |
| `failed` | INTEGER | Count |

### Local database (`local`)

#### `scan_seen`

Staging for the running scan. PK (`run_id`, `path_key`).

| Column | Type | Notes |
|---|---|---|
| `run_id` | TEXT | |
| `path_key` | TEXT | |
| `state` | TEXT | |
| `digest` | TEXT | |
| `error_code` | TEXT | |

#### `coverage`

Paths a scan could not read, so old content is not shown as current.

| Column | Type | Notes |
|---|---|---|
| `path_key` | TEXT | PK |
| `state` | TEXT | |
| `error_code` | TEXT | |
| `updated_at` | TEXT | |

#### `jobs`

Background jobs.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT | PK |
| `kind` | TEXT | |
| `path_key` | TEXT | |
| `input_hash` | TEXT | |
| `state` | TEXT | `queued`, `running`, `done` or `failed` |
| `attempts` | INTEGER | |
| `next_attempt_at` | TEXT | |
| `error_code` | TEXT | |

#### `operations`

The journal of operations on files.

| Column | Type | Notes |
|---|---|---|
| `operation_id` | TEXT | PK |
| `root_id` | TEXT | |
| `kind` | TEXT | |
| `state` | TEXT | `pending`, `published`, `complete`, `undone` or `failed` |
| `created_at` | TEXT | |
| `summary` | TEXT | |
| `payload` | TEXT | JSON |

#### `operation_steps`

PK (`operation_id`, `sequence`).

| Column | Type | Notes |
|---|---|---|
| `operation_id` | TEXT | FK `operations.operation_id` |
| `sequence` | INTEGER | |
| `action` | TEXT | |
| `source` | TEXT | |
| `destination` | TEXT | |
| `before_hash` | TEXT | |
| `after_hash` | TEXT | |
| `backup_ref` | TEXT | Saved previous version, for Undo |
| `outcome` | TEXT | |

#### `logs`

What the app did, kept for 90 days.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER | PK |
| `at` | TEXT | When |
| `category` | TEXT | `indexing`, `reindex`, `inbox`, `sandbox`, `delete`, `files`, `pdf` or `tickets` |
| `message` | TEXT | What happened |

#### `sandbox_entries`

When each item of the sandbox folder was first seen there.

| Column | Type | Notes |
|---|---|---|
| `path` | TEXT | PK, path inside the sandbox |
| `identity` | INTEGER | File number, so another file of the same name starts again |
| `first_seen` | TEXT | Its age counts from here |

#### `activity`

Recent activity messages.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER | PK |
| `at` | TEXT | |
| `kind` | TEXT | |
| `message` | TEXT | |

### Device database (`device`)

#### `preferences`

PK (`key`, `workspace_id`). Machine paths and inbox processing rules live only here, never in a dossier folder.

| Column | Type | Notes |
|---|---|---|
| `key` | TEXT | |
| `workspace_id` | TEXT | Empty for a preference that applies to every dossier |
| `value` | TEXT | |
| `updated_at` | TEXT | |

### Content index (`index`)

`index.db` in the dossier folder (`dossier-index.db` if another tool owns that name). Latest migration: `index/0001_index.sql`. Everything in it is derived from your files.

#### `dossier`

The dossier and Mac the index was built for. Another owner means a rebuild.

| Column | Type | Notes |
| --- | --- | --- |
| `workspace_id` | TEXT | The dossier |
| `writer_id` | TEXT | The Mac that built the index |

#### `documents`

One row per file the index has read.

| Column | Type | Notes |
| --- | --- | --- |
| `file_id` | INTEGER | Primary key; `files.id` in the catalog |
| `path` | TEXT | Path in the dossier |
| `source_md5` | TEXT | Bytes the entry was made from |
| `parser_version` | TEXT | Parser that made it |

#### `search_documents`

A full-text (FTS5) table, so its columns have no type.

| Column | Type | Notes |
|---|---|---|
| `title` | | |
| `headings` | | |
| `body` | | |
| `source_md5` | | Not searched |
| `parser_version` | | Not searched |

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

The SQL files in `src/shared/database/migrations` are checksummed by their exact content. Changing an applied migration, even a comment, makes existing catalogs refuse to open. Add a new migration file for every schema change, and leave applied files as they are. In the same change, update [Database schema](#database-schema): the tables, the columns, the notes and the latest migration name.

The project-properties file format also has an on-disk key, `notebook_schema`. Keep that name. Renaming it would make existing properties files unrecognized.

### Layout

Go: `src/app` wires everything together. `src/features` holds one slice per concern: workspace, navigation, search, indexing, catalog, files, intake, pdfconversion, settings and windowchrome. `src/shared` holds the visibility rules, path keys, frontmatter and sidecar codecs, Markdown rendering, atomic file writes, the journal, sessions and the databases.

Frontend: stores live in `frontend/src/app/core`, and each screen has its own folder in `frontend/src/app/features`.

`docs/conventions.md` describes the rules for contributing.

## Status

Version 0.1 covers the read-only shell, the catalog and search, authoring, and automation. Still to do: a dry run on a copy of a real dossier, Dropbox conflict tests, and performance measurements on the target Mac. The performance targets in the plan are not measured yet.


## License

MIT. See [LICENSE](LICENSE).
