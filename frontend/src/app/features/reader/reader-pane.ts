import { Component, ElementRef, computed, effect, inject, signal, viewChild } from '@angular/core';
import { Service as Daybook } from '@backend/features/daybook';
import type { ProjectMeeting } from '@backend/features/daybook';
import { Service as Files } from '@backend/features/files';
import { Service as PDFConversion } from '@backend/features/pdfconversion';
import type { Pair } from '@backend/features/pdfconversion';
import type { Crumb } from '@backend/features/navigation';
import { Actions } from '@core/actions';
import { CatalogStore } from '@core/catalog-store';
import { EditStore } from '@core/edit-store';
import { MenuStore } from '@core/menu-store';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { baseName, formatSize, isWithin, parentPath, samePath } from '@core/paths';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Autofocus } from '@shared/autofocus';
import { FileIcon } from '@shared/file-icon';
import { Icon } from '@shared/icon';
import { IconButton } from '@shared/icon-button';
import { ConfluenceNote } from './confluence-note';
import { MarkdownPage } from './markdown-page';
import { PdfViewer } from './pdf-viewer';

/**
 * The reader pane: a sticky toolbar with the breadcrumb, Ask agent, the
 * project's meetings, Properties and the "…" menu, then the page. A folder shows its landing page; a file shows
 * the preview its type allows. Nothing is run or embedded as active
 * content. Double-clicking a Markdown, text or source page edits its text
 * in place; the "…" button then becomes Save.
 */
@Component({
  selector: 'app-reader-pane',
  imports: [Icon, IconButton, FileIcon, MarkdownPage, PdfViewer, Autofocus, ConfluenceNote],
  template: `
    <header class="toolbar">
      <nav class="breadcrumb" aria-label="Path">
        @for (crumb of crumbs(); track crumb.path; let last = $last) {
          @if (!$first) {
            <span class="separator" aria-hidden="true">/</span>
          }
          @if (last) {
            <span class="current" aria-current="page">{{ crumb.name }}</span>
          } @else {
            <button type="button" (click)="view.openFolder(crumb.path)">{{ crumb.name }}</button>
          }
        } @empty {
          <span class="current">{{ workspace.state().name }}</span>
        }
      </nav>
      @if (view.target()?.kind === 'folder') {
        <button type="button" class="button small ask-agent" (click)="askAgent()">
          <app-icon name="sparkle" [size]="13" /> Ask agent
        </button>
      }
      @if (meetings().length) {
        <app-icon-button
          icon="meetings"
          [label]="'Meetings (' + meetings().length + ')'"
          (pressed)="openMeetings()"
        />
      }
      @if (projectsPage()) {
        <app-icon-button
          icon="sliders"
          label="Filter projects"
          (pressed)="ui.projectFiltersOpen.set(!ui.projectFiltersOpen())"
        />
      } @else if (project() || shownFolder()) {
        <app-icon-button icon="sliders" [label]="propertiesLabel()" (pressed)="openProperties()" />
      }
      @if (editor.editing()) {
        <button
          type="button"
          class="save"
          [class.dirty]="editor.dirty()"
          aria-label="Save (⌘S)"
          [attr.title]="editor.dirty() ? 'Save (⌘S)' : 'No changes to save. Click to stop editing.'"
          [disabled]="editor.saving()"
          (click)="editor.save(true)"
        >
          <app-icon name="save" [size]="16" />
        </button>
      } @else {
        <app-icon-button icon="more" label="More actions" (pressed)="openFileMenu($event)" />
      }
    </header>

    @if (pair(); as found) {
      <div class="pair" role="note">
        @if (found.state === 'failed') {
          <app-icon name="warningCircle" [size]="14" />
          <span>{{ found.message }}</span>
          <button type="button" class="button small" (click)="convert(found.pdfPath)">Retry</button>
        } @else if (found.state === 'stale') {
          <app-icon name="info" [size]="14" />
          <span>The PDF changed after its note was generated.</span>
          <button type="button" class="button small" (click)="ui.regeneratePath.set(found.pdfPath)">
            Regenerate…
          </button>
        } @else if (found.notePath && isPdf()) {
          <app-icon name="fileText" [size]="14" />
          <span>This PDF has a note: {{ nameOf(found.notePath) }}</span>
          <button type="button" class="button small" (click)="view.openFile(found.notePath)">
            Open note
          </button>
        } @else if (found.pdfPath && !isPdf()) {
          <app-icon name="fileText" [size]="14" />
          <span>This note belongs to {{ nameOf(found.pdfPath) }}</span>
          <button type="button" class="button small" (click)="view.openFile(found.pdfPath)">
            Open PDF
          </button>
        } @else if (isPdf() && workspace.writable()) {
          <app-icon name="info" [size]="14" />
          <span>This PDF has no note yet.</span>
          <button type="button" class="button small" (click)="convert(found.pdfPath)">
            Create note
          </button>
        }
      </div>
    }

    @if (view.preview()?.kind === 'markdown' && !editor.editing()) {
      <app-confluence-note [preview]="view.preview()!" />
    }

    <div
      #scroller
      class="content scroll"
      [class.fill]="fills() || editor.editing()"
      (scroll)="view.rememberScroll(scroller.scrollTop)"
      (dblclick)="startEditing($event)"
    >
      @if (editor.editing()) {
        <textarea
          class="editor"
          autofocus
          spellcheck="false"
          [attr.aria-label]="'Text of ' + (view.preview()?.name ?? 'the file')"
          [value]="editor.loaded()"
          (input)="editor.draft.set($any($event.target).value)"
          (keydown)="onEditorKey($event)"
        ></textarea>
      } @else if (view.failure()) {
        <div class="state" role="alert">
          <app-icon name="warningCircle" [size]="22" />
          <h2>{{ view.failure() }}</h2>
          <p class="muted">{{ view.target()?.path }}</p>
          <button type="button" class="button" (click)="view.retry()">Retry</button>
        </div>
      } @else if (projectsPage()) {
        <ng-content select="[projectsPage]" />
      } @else if (view.preview(); as preview) {
        @switch (preview.kind) {
          @case ('markdown') {
            <app-markdown-page #page [preview]="preview" />
          }
          @case ('empty') {
            <div class="state">
              <h2>This note is empty.</h2>
              <button type="button" class="button" (click)="edit(preview.path)">
                Edit externally
              </button>
            </div>
          }
          @case ('error') {
            <div class="state" role="alert">
              <app-icon name="warningCircle" [size]="22" />
              <h2>{{ preview.message }}</h2>
              <p class="muted">{{ preview.name }}</p>
              <button type="button" class="button" (click)="view.retry()">Retry</button>
            </div>
          }
          @case ('unavailable') {
            <div class="state">
              <app-icon name="offline" [size]="22" />
              <h2>{{ preview.message }}</h2>
              <button type="button" class="button" (click)="reveal(preview.path)">
                Reveal in Finder
              </button>
            </div>
          }
          @case ('text') {
            <article class="plain">
              <h1>{{ preview.name }}</h1>
              <pre class="source">{{ preview.text }}</pre>
              @if (preview.truncated) {
                <p class="muted">Only the beginning of this file is shown.</p>
              }
            </article>
          }
          @case ('table') {
            <article class="plain wide">
              <h1>{{ preview.name }}</h1>
              @if (preview.table; as table) {
                <div class="table-wrap scroll">
                  <table>
                    <thead>
                      <tr>
                        @for (column of table.columns; track $index) {
                          <th scope="col">{{ column }}</th>
                        }
                      </tr>
                    </thead>
                    <tbody>
                      @for (row of table.rows; track $index) {
                        <tr>
                          @for (cell of row; track $index) {
                            <td>{{ cell }}</td>
                          }
                        </tr>
                      }
                    </tbody>
                  </table>
                </div>
                <p class="muted">
                  {{
                    table.truncated
                      ? 'First ' + (table.rows?.length ?? 0) + ' rows, read-only.'
                      : (table.rows?.length ?? 0) + ' rows, read-only.'
                  }}
                  Formulas are shown as text.
                </p>
              }
            </article>
          }
          @case ('image') {
            <div class="media" [class.actual]="actualSize()">
              <img
                [src]="preview.address"
                [alt]="preview.name"
                (click)="actualSize.set(!actualSize())"
              />
            </div>
            <div class="media-bar">
              <span class="muted">{{ preview.name }} · {{ size(preview.size) }}</span>
              <button type="button" class="button small" (click)="actualSize.set(!actualSize())">
                {{ actualSize() ? 'Fit to pane' : 'Actual size' }}
              </button>
            </div>
          }
          @case ('pdf') {
            <app-pdf-viewer [address]="preview.address" />
          }
          @case ('audio') {
            <div class="state">
              <app-file-icon [type]="preview.type" [size]="32" />
              <h2>{{ preview.name }}</h2>
              <audio controls preload="metadata" [src]="preview.address"></audio>
            </div>
          }
          @case ('video') {
            <div class="media">
              <video controls preload="metadata" [src]="preview.address"></video>
            </div>
          }
          @default {
            <div class="state">
              <app-file-icon [type]="preview.type" [size]="38" />
              <h2>{{ preview.name }}</h2>
              <p class="muted">{{ preview.type.label }} · {{ size(preview.size) }}</p>
              @if (preview.message) {
                <p class="muted">{{ preview.message }}</p>
              }
              <div class="buttons">
                <button type="button" class="button primary" (click)="openExternally(preview.path)">
                  Open externally
                </button>
                <button type="button" class="button" (click)="reveal(preview.path)">
                  Reveal in Finder
                </button>
              </div>
            </div>
          }
        }
      } @else if (view.landing(); as landing) {
        @if (landing.state === 'error') {
          <div class="state" role="alert">
            <app-icon name="warningCircle" [size]="22" />
            <h2>{{ landing.message }}</h2>
            <p class="muted">{{ landing.folderPath }}</p>
            <button type="button" class="button" (click)="view.retry()">Retry</button>
          </div>
        } @else if (landing.state === 'empty') {
          <div class="state">
            <app-icon name="folderOpen" [size]="26" />
            <h2>No Markdown files in this folder yet</h2>
            <div class="buttons">
              <button
                type="button"
                class="button primary"
                [disabled]="!workspace.writable()"
                (click)="ui.newNoteFolder.set(landing.folderPath)"
              >
                New note
              </button>
              <button
                type="button"
                class="button"
                [disabled]="!workspace.writable()"
                (click)="actions.newFolder(landing.folderPath)"
              >
                New folder
              </button>
            </div>
          </div>
        }
      } @else if (view.loading()) {
        <div class="state"><p class="muted">Loading…</p></div>
      }
    </div>
  `,
  styles: `
    .ask-agent {
      flex: none;
      gap: 5px;
    }
    :host {
      display: flex;
      flex-direction: column;
      height: 100%;
      min-height: 0;
      overflow: hidden;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-paper);
    }
    /* A sticky band: breadcrumb, Properties and the "…" menu or Save. */
    .toolbar {
      display: flex;
      flex: none;
      align-items: center;
      gap: 10px;
      height: 52px;
      padding: 0 16px 0 26px;
      border-bottom: 1px solid var(--color-border);
      background: var(--color-toolbar);
    }
    .breadcrumb {
      display: flex;
      flex: 1;
      align-items: center;
      gap: 8px;
      min-width: 0;
      overflow: hidden;
      color: var(--color-secondary);
      font-size: var(--text-lg);
      white-space: nowrap;
    }
    .breadcrumb button {
      flex: 0 1 auto;
      min-width: 22px;
      padding: 3px 2px;
      overflow: hidden;
      border: none;
      border-radius: var(--radius-sm);
      background: none;
      color: inherit;
      text-overflow: ellipsis;
      cursor: pointer;
    }
    .breadcrumb button:hover {
      color: var(--color-ink-strong);
      text-decoration: underline;
    }
    .separator {
      color: var(--color-subtle);
    }
    .current {
      flex: 0 0 auto;
      max-width: 60%;
      overflow: hidden;
      color: var(--color-ink-strong);
      text-overflow: ellipsis;
    }
    .pair {
      display: flex;
      flex: none;
      align-items: center;
      gap: 8px;
      padding: 6px 16px 6px 26px;
      border-bottom: 1px solid var(--color-border);
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .pair span {
      flex: 1;
      min-width: 0;
    }
    .content {
      flex: 1;
      min-height: 0;
    }
    .content.fill {
      display: flex;
      flex-direction: column;
      overflow: hidden;
    }
    .editor {
      flex: 1;
      width: 100%;
      max-width: calc(76ch * 1.22 + 52px);
      margin: 0 auto;
      padding: 30px 26px 60px;
      border: none;
      outline: none;
      resize: none;
      background: transparent;
      color: var(--color-ink);
      font-family: var(--font-mono);
      font-size: 13px;
      line-height: 1.7;
      tab-size: 4;
      user-select: text;
    }
    .save {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 26px;
      height: 26px;
      padding: 0;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-secondary);
      cursor: pointer;
    }
    .save:hover:not(:disabled) {
      background: var(--color-hover);
      color: var(--color-ink-strong);
    }
    /* Unsaved changes: the button takes the accent. */
    .save.dirty,
    .save.dirty:hover:not(:disabled) {
      color: var(--color-accent);
    }
    .save:disabled {
      opacity: 0.35;
      cursor: default;
    }
    .state {
      display: flex;
      flex-direction: column;
      align-items: center;
      justify-content: center;
      gap: 10px;
      min-height: 100%;
      padding: 38px 26px;
      color: var(--color-secondary);
      text-align: center;
    }
    .state h2 {
      margin: 0;
      color: var(--color-ink-strong);
      font-size: 16px;
      font-weight: 600;
      overflow-wrap: anywhere;
    }
    .state p {
      margin: 0;
      overflow-wrap: anywhere;
    }
    .buttons {
      display: flex;
      gap: 10px;
      margin-top: 6px;
    }
    .plain {
      max-width: 800px;
      margin: 0 auto;
      padding: 32px 26px 64px;
    }
    .plain.wide {
      max-width: none;
    }
    .plain h1 {
      margin: 0 0 16px;
      color: var(--color-ink-strong);
      font-size: 19px;
      overflow-wrap: anywhere;
    }
    .source {
      margin: 0;
      padding: 12px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-code);
      font-family: var(--font-mono);
      font-size: 12px;
      line-height: 1.6;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      user-select: text;
      cursor: auto;
    }
    .table-wrap {
      max-height: 70vh;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
    }
    table {
      border-collapse: collapse;
      font-size: var(--text-base);
      user-select: text;
    }
    th,
    td {
      max-width: 288px;
      padding: 5px 10px;
      overflow: hidden;
      border-right: 1px solid var(--color-border);
      border-bottom: 1px solid var(--color-border);
      text-align: left;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    th {
      position: sticky;
      top: 0;
      background: var(--color-toolbar);
      font-weight: 600;
    }
    .media {
      display: flex;
      flex: 1;
      align-items: center;
      justify-content: center;
      min-height: 0;
      padding: 20px;
      overflow: hidden;
    }
    .media img,
    .media video {
      max-width: 100%;
      max-height: 100%;
      border-radius: var(--radius-md);
      object-fit: contain;
      cursor: zoom-in;
    }
    .media.actual {
      display: block;
      overflow: auto;
    }
    .media.actual img {
      max-width: none;
      max-height: none;
      cursor: zoom-out;
    }
    .media-bar {
      display: flex;
      flex: none;
      align-items: center;
      justify-content: space-between;
      padding: 8px 16px;
      border-top: 1px solid var(--color-border);
    }
    audio {
      width: min(416px, 100%);
      margin-top: 6px;
    }
  `,
})
export class ReaderPane {
  protected readonly view = inject(ViewStore);
  protected readonly ui = inject(UiStore);
  protected readonly workspace = inject(WorkspaceStore);
  protected readonly actions = inject(Actions);
  private readonly menus = inject(MenuStore);
  private readonly catalog = inject(CatalogStore);
  private readonly toasts = inject(ToastStore);
  private readonly scroller = viewChild<ElementRef<HTMLElement>>('scroller');
  private readonly page = viewChild<MarkdownPage>('page');

  protected readonly editor = inject(EditStore);
  protected readonly actualSize = signal(false);
  protected readonly pair = signal<Pair | undefined>(undefined);

  /** The breadcrumb always names the actual file, or the folder shown. */
  protected readonly crumbs = computed<Crumb[]>(() => {
    const preview = this.view.preview();
    if (preview) {
      return preview.breadcrumb ?? [];
    }
    const path = this.view.target()?.path ?? '';
    if (path === '') {
      return [];
    }
    const elements = path.split('/');
    return elements.map((name, index) => ({ name, path: elements.slice(0, index + 1).join('/') }));
  });

  protected readonly project = computed(() => this.view.preview()?.project ?? null);
  /** The folder whose page is shown, empty on a file or the dossier root. */
  protected readonly shownFolder = computed(() => {
    const target = this.view.target();
    return target?.kind === 'folder' ? target.path : '';
  });
  /** The projects folder has a page of its own: the list of projects. */
  protected readonly projectsPage = computed(() => {
    const projects = this.workspace.state().paths.projects;
    return projects !== '' && samePath(this.shownFolder(), projects);
  });
  protected readonly propertiesLabel = computed(() => {
    const context = this.project();
    return !context || context.isRoot
      ? 'Tags & properties'
      : 'Tags & properties of ' + context.project.displayName + ', which this folder belongs to';
  });

  protected readonly meetings = signal<ProjectMeeting[]>([]);
  /**
   * The project of the page, else of the folder: a project folder without a
   * note of its own has no page that names it.
   */
  private readonly meetingsProject = computed(() => {
    const context = this.project();
    if (context) return this.catalog.project(context.project.id) ?? context.project;
    const folder = this.shownFolder();
    return folder
      ? this.catalog.projects().find((found) => found.rootPath && isWithin(folder, found.rootPath))
      : undefined;
  });
  private readonly projectId = computed(() => this.meetingsProject()?.id ?? '');
  /** Bumped when meetings may have been filed or linked again. */
  private readonly meetingsChanged = signal(0);

  protected openMeetings(): void {
    const project = this.meetingsProject();
    if (project) {
      this.ui.projectMeetings.set({
        project: project.displayName,
        meetings: this.meetings(),
      });
    }
  }

  protected askAgent(): void {
    this.ui.agentFolder.set(this.shownFolder());
  }

  protected openProperties(): void {
    const context = this.project();
    if (context) {
      this.ui.propertiesProjectId.set(context.project.id);
    } else {
      void this.actions.openProperties(this.shownFolder());
    }
  }
  protected readonly isPdf = computed(() => this.view.preview()?.kind === 'pdf');
  /** Viewers that manage their own scrolling fill the pane. */
  protected readonly fills = computed(() => {
    const kind = this.view.preview()?.kind;
    return kind === 'pdf' || kind === 'image' || kind === 'video';
  });

  /** Whether the page shown can be edited in place. */
  protected readonly editable = computed(() => {
    const preview = this.view.preview();
    return (
      !!preview &&
      this.workspace.writable() &&
      !preview.truncated &&
      (preview.kind === 'markdown' || preview.kind === 'text' || preview.kind === 'empty')
    );
  });

  /** The file or folder the "…" menu acts on. */
  protected readonly menuEntry = computed(() => {
    const preview = this.view.preview();
    const target = this.view.target();
    if (target?.kind === 'file' && preview) {
      return { path: preview.path, name: preview.name, folder: false };
    }
    if (target?.kind === 'folder' && target.path !== '') {
      return { path: target.path, name: baseName(target.path), folder: true };
    }
    return undefined;
  });

  constructor() {
    for (const event of ['inbox:changed', 'catalog:changed'] as const) {
      onRuntimeEvent(event, () => this.meetingsChanged.update((count) => count + 1));
    }
    // The meetings of the project shown.
    effect((cleanup) => {
      const projectId = this.projectId();
      this.meetingsChanged();
      this.meetings.set([]);
      if (!projectId) return;
      let current = true;
      cleanup(() => (current = false));
      void Daybook.ProjectMeetings(projectId)
        .then((found) => current && this.meetings.set(found ?? []))
        .catch(() => undefined);
    });
    // Restore the scroll offset, or go to the linked heading.
    effect(() => {
      const preview = this.view.preview();
      const scroll = this.view.restoreScroll();
      const anchor = this.view.target()?.anchor;
      this.view.reloaded();
      this.actualSize.set(false);
      if (!preview) {
        return;
      }
      requestAnimationFrame(() => {
        const scroller = this.scroller()?.nativeElement;
        if (!scroller) {
          return;
        }
        scroller.scrollTop = scroll;
        if (anchor && scroll === 0) {
          this.page()?.scrollToHeading(anchor);
        }
      });
    });
    // The pair of a PDF or of a note.
    effect(() => {
      const preview = this.view.preview();
      this.pair.set(undefined);
      if (!preview || (preview.kind !== 'pdf' && preview.kind !== 'markdown')) {
        return;
      }
      const path = preview.path;
      void PDFConversion.PairOf(path).then((pair) => {
        if (this.view.preview()?.path !== path) {
          return;
        }
        const relevant =
          preview.kind === 'pdf'
            ? pair.pdfPath !== ''
            : pair.pdfPath !== '' && pair.notePath === path;
        this.pair.set(relevant ? pair : undefined);
      });
    });
  }

  protected size(bytes: number): string {
    return formatSize(bytes);
  }

  protected nameOf(path: string): string {
    return baseName(path);
  }

  /** A double-click on the page starts editing its text. */
  protected startEditing(event: MouseEvent): void {
    const preview = this.view.preview();
    if (!preview || !this.editable() || this.editor.editing()) {
      return;
    }
    // A double-click selects a word; the editor starts with no selection.
    window.getSelection()?.removeAllRanges();
    event.preventDefault();
    void this.editor.start(preview.path);
  }

  /** Escape leaves the editor, asking first about unsaved changes; Command-S saves. */
  protected onEditorKey(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      void this.editor.cancel();
    } else if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') {
      event.preventDefault();
      event.stopPropagation();
      void this.editor.save(false);
    }
  }

  /**
   * The "…" menu. A folder lists its own New note and New folder; a file
   * offers them in its folder above its file actions, and the dossier root
   * offers only them.
   */
  protected openFileMenu(event: MouseEvent): void {
    const entry = this.menuEntry();
    let items = this.actions.newItems(this.view.currentFolder());
    if (entry?.folder) {
      items = this.actions.entryItems(entry);
    } else if (entry) {
      const [first, ...rest] = this.actions.entryItems(entry);
      items = [...items, { ...first, separated: true }, ...rest];
    }
    this.menus.openBelow(event.currentTarget as HTMLElement, items, true);
  }

  protected edit(path: string): void {
    void Files.EditExternally(path).catch((error) => this.toasts.showFailure(error));
  }

  protected reveal(path: string): void {
    void Files.Reveal(path).catch((error) => this.toasts.showFailure(error));
  }

  protected openExternally(path: string): void {
    void Files.OpenExternally(path).catch((error) => this.toasts.showFailure(error));
  }

  protected async convert(pdfPath: string): Promise<void> {
    try {
      const result = await PDFConversion.Convert(this.workspace.mutation(), pdfPath);
      this.toasts.show(result.message, result.created ? 'success' : 'information', [
        ...(result.created
          ? [{ label: 'Open note', run: () => void this.view.openFile(result.notePath) }]
          : []),
      ]);
      this.pair.set(await PDFConversion.PairOf(pdfPath));
    } catch (error) {
      this.toasts.showFailure(error);
      this.pair.set(await PDFConversion.PairOf(pdfPath));
    }
  }

  protected parent(path: string): string {
    return parentPath(path);
  }
}
