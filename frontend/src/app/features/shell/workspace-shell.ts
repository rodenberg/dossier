import { Component, HostListener, effect, inject, signal, untracked } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import { Service as Intake } from '@backend/features/intake';
import { Service as Settings } from '@backend/features/settings';
import { Actions } from '@core/actions';
import { CatalogStore } from '@core/catalog-store';
import { InboxStore } from '@core/inbox-store';
import { TodoStore } from '@core/todo-store';
import { IndexStore } from '@core/index-store';
import { ReviewStore } from '@core/review-store';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WindowChrome } from '@core/runtime/window-chrome';
import { ThemeStore } from '@core/theme-store';
import { ToastStore, type ToastAction } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { AgentDialog } from '@features/ask/agent-dialog';
import { ImportDialog } from '@features/files/import-dialog';
import { InboxPage } from '@features/inbox/inbox-page';
import { JournalPage } from '@features/journal/journal-page';
import { MeetingsDialog } from '@features/journal/meetings-dialog';
import { TodoPage } from '@features/journal/todo-page';
import { MoveDialog } from '@features/files/move-dialog';
import { NewNoteDialog } from '@features/files/new-note-dialog';
import { PathPicker } from '@features/files/path-picker';
import { RegenerateDialog } from '@features/files/regenerate-dialog';
import { AddPropertiesSheet } from '../project/add-properties-sheet';
import { ProjectOverview } from '@features/project/project-overview';
import { PropertiesSheet } from '@features/project/properties-sheet';
import { ReaderPane } from '@features/reader/reader-pane';
import { ReviewWorkspace } from '@features/review/review-workspace';
import { SearchPanel } from '@features/search/search-panel';
import { SettingsPage } from '@features/settings/settings-page';
import { Welcome } from '@features/welcome/welcome';
import { ConfirmationDialog } from '@shared/confirmation-dialog';
import { Icon } from '@shared/icon';
import { IconButton } from '@shared/icon-button';
import { MenuHost } from '@shared/menu-host';
import { ResizeHandle } from '@shared/resize-handle';
import { ToastStack } from '@shared/toast-stack';
import { ScanDetails } from './scan-details';
import { Sidebar } from './sidebar';

const DEFAULT_SIDEBAR_WIDTH = 250;
const MINIMUM_SIDEBAR_WIDTH = 200;
const MAXIMUM_SIDEBAR_WIDTH = 360;
/** The width always left for reading. */
const MINIMUM_READER_WIDTH = 520;
/** Below this width the sidebar becomes an overlay. */
const OVERLAY_BREAKPOINT = 960;
/** The drag type the tree puts on a dragged row. */
const TREE_DRAG_TYPE = 'application/x-dossier-path';

/**
 * The window: a draggable title bar with the dossier name and history,
 * the sidebar, and the reader. A tree, a reader, a search box and one
 * exception queue; everything else appears on demand.
 */
@Component({
  selector: 'app-workspace-shell',
  imports: [
    MeetingsDialog,
    Icon,
    IconButton,
    Sidebar,
    ReaderPane,
    ProjectOverview,
    Welcome,
    ScanDetails,
    ResizeHandle,
    MenuHost,
    ToastStack,
    ConfirmationDialog,
    NewNoteDialog,
    MoveDialog,
    ImportDialog,
    PathPicker,
    RegenerateDialog,
    AddPropertiesSheet,
    PropertiesSheet,
    ReviewWorkspace,
    InboxPage,
    JournalPage,
    TodoPage,
    AgentDialog,
    SearchPanel,
    SettingsPage,
  ],
  template: `
    <header class="title-bar">
      @if (workspace.open()) {
        @if (narrow()) {
          <button
            type="button"
            class="show-sidebar"
            (click)="ui.sidebarOverlayOpen.set(!ui.sidebarOverlayOpen())"
          >
            <app-icon name="sidebar" [size]="14" /> Show sidebar
          </button>
        }
        <button
          type="button"
          class="dossier-name"
          [attr.title]="workspace.state().root"
          [class.drop-valid]="rootDrop()"
          data-file-drop-target
          data-drop-folder=""
          (click)="view.openFolder('')"
          (dragover)="onRootDragOver($event)"
          (dragleave)="rootDrop.set(false)"
          (drop)="onRootDrop($event)"
        >
          <app-icon name="dossier" [size]="15" />
          <span>{{ workspace.state().name }}</span>
        </button>
        <app-icon-button
          icon="left"
          label="Back (⌘[)"
          [disabled]="!view.canGoBack()"
          (pressed)="view.back()"
        />
        <app-icon-button
          icon="right"
          label="Forward (⌘])"
          [disabled]="!view.canGoForward()"
          (pressed)="view.forward()"
        />
        @if (workspace.state().mode === 'readOnly') {
          <span class="read-only" [attr.title]="workspace.state().readOnlyReason">
            <app-icon name="lock" [size]="12" /> Read-only
          </span>
        }
      } @else {
        <span class="brand"><app-icon name="dossier" [size]="15" /> Dossier</span>
      }
    </header>

    @if (!workspace.ready()) {
      <main class="loading" aria-busy="true"></main>
    } @else if (!workspace.open() || ui.chooserOpen()) {
      <app-welcome />
    } @else {
      <main class="body" [class.narrow]="narrow()">
        @if (!narrow() || ui.sidebarOverlayOpen()) {
          @if (narrow()) {
            <div class="overlay-veil" (click)="ui.sidebarOverlayOpen.set(false)"></div>
          }
          <aside class="sidebar" [class.overlay]="narrow()" [style.width.px]="sidebarWidth()">
            <app-sidebar />
            @if (!narrow()) {
              <app-resize-handle
                class="divider"
                label="Resize sidebar. Double-click to reset"
                (moved)="resize($event)"
                (reset)="tree.setSidebarWidth(defaultWidth)"
              />
            }
          </aside>
        }
        <section class="reader">
          @if (view.target()?.kind === 'inbox') {
            <app-inbox-page />
          } @else if (view.target()?.kind === 'journal') {
            <app-journal-page />
          } @else if (view.target()?.kind === 'todo') {
            <app-todo-page />
          } @else if (view.target()?.kind === 'review') {
            <app-review-workspace />
          } @else {
            <app-reader-pane>
              <app-project-overview projectsPage />
            </app-reader-pane>
          }
        </section>
      </main>
    }

    @if (ui.scanDetailsOpen()) {
      <app-scan-details />
    }
    @if (ui.searchOpen()) {
      <app-search-panel />
    }
    @if (ui.agentFolder() !== undefined) {
      <app-agent-dialog />
    }
    @if (ui.newNoteFolder() !== undefined) {
      <app-new-note-dialog />
    }
    @if (ui.move()) {
      <app-move-dialog />
    }
    @if (ui.importPlan()) {
      <app-import-dialog />
    }
    @if (ui.ambiguousLink()) {
      <app-path-picker />
    }
    @if (ui.projectMeetings()) {
      <app-meetings-dialog />
    }
    @if (ui.regeneratePath()) {
      <app-regenerate-dialog />
    }
    @if (ui.newProperties()) {
      <app-add-properties-sheet />
    }
    @if (ui.propertiesProjectId()) {
      <app-properties-sheet />
    }
    @if (ui.settingsSection()) {
      <app-settings-page />
    }
    <app-confirmation-dialog />
    <app-menu-host />
    <app-toast-stack />
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      height: 100vh;
      background: var(--color-window);
    }
    .title-bar {
      display: flex;
      flex: none;
      align-items: center;
      gap: 5px;
      height: var(--title-bar-height);
      padding: 0 12px 0 var(--window-controls-inset);
      --wails-draggable: drag;
    }
    .title-bar > * {
      --wails-draggable: no-drag;
    }
    .dossier-name,
    .brand {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      height: 28px;
      margin-right: 10px;
      padding: 0 8px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-ink-strong);
      font-size: var(--text-md);
      font-weight: 600;
    }
    .dossier-name {
      cursor: pointer;
    }
    .dossier-name:hover {
      background: var(--color-hover);
    }
    .dossier-name.drop-valid {
      outline: 2px solid var(--color-accent);
      background: var(--color-selection);
    }
    .dossier-name app-icon,
    .brand app-icon {
      color: var(--color-accent);
    }
    .show-sidebar {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 26px;
      padding: 0 8px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-raised);
      cursor: pointer;
    }
    .read-only {
      display: inline-flex;
      align-items: center;
      gap: 5px;
      margin-left: 6px;
      padding: 3px 8px;
      border: 1px solid var(--color-border);
      border-radius: 999px;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .body {
      position: relative;
      display: flex;
      flex: 1;
      min-height: 0;
      padding: 0 10px 10px 0;
    }
    .body.narrow {
      padding-left: 10px;
    }
    .loading {
      flex: 1;
    }
    .sidebar {
      position: relative;
      flex: none;
      min-height: 0;
      padding-right: 10px;
    }
    .sidebar.overlay {
      position: absolute;
      top: 0;
      bottom: 10px;
      left: 0;
      z-index: 40;
      padding: 10px 0 0;
      border: 1px solid var(--color-border);
      border-left: none;
      border-radius: 0 var(--radius-lg) var(--radius-lg) 0;
      background: var(--color-window);
      box-shadow: var(--shadow-overlay);
    }
    .overlay-veil {
      position: absolute;
      inset: 0;
      z-index: 39;
      background: var(--color-backdrop);
    }
    .divider {
      right: 2px;
    }
    .reader {
      flex: 1;
      min-width: 0;
      min-height: 0;
    }
  `,
})
export class WorkspaceShell {
  protected readonly workspace = inject(WorkspaceStore);
  protected readonly tree = inject(TreeStore);
  protected readonly view = inject(ViewStore);
  protected readonly ui = inject(UiStore);
  private readonly catalog = inject(CatalogStore);
  private readonly review = inject(ReviewStore);
  private readonly inbox = inject(InboxStore);
  private readonly todos = inject(TodoStore);
  private readonly index = inject(IndexStore);
  private readonly theme = inject(ThemeStore);
  private readonly toasts = inject(ToastStore);
  private readonly actions = inject(Actions);

  protected readonly narrow = signal(window.innerWidth < OVERLAY_BREAKPOINT);
  protected readonly defaultWidth = DEFAULT_SIDEBAR_WIDTH;
  /** An item of the tree is dragged over the dossier name. */
  protected readonly rootDrop = signal(false);
  private readonly windowWidth = signal(window.innerWidth);

  constructor() {
    inject(WindowChrome);
    void this.theme.load();
    void this.workspace.start();

    // Another dossier is open: every view of the previous one is dropped
    // from memory and the preferences of the new one are loaded.
    effect(() => {
      const sequence = this.workspace.sequence();
      const open = this.workspace.open();
      untracked(() => void this.onDossierChanged(sequence, open));
    });

    onRuntimeEvent<{ message: string; tone: string; operationId: string; path: string }>(
      'activity:notice',
      (notice) => {
        const actions: ToastAction[] = [];
        if (notice.path) {
          actions.push({
            label: 'Reveal',
            run: () =>
              void Files.Reveal(notice.path).catch((error) => this.toasts.showFailure(error)),
          });
        }
        if (notice.operationId) {
          actions.push({ label: 'Undo', run: () => void this.undoFiling(notice.operationId) });
        }
        this.toasts.show(notice.message, (notice.tone || 'information') as 'information', actions);
      },
    );
    onRuntimeEvent<{ folder: string; paths: string[] | null }>(
      'files:dropped',
      (dropped) => void this.planImport(dropped.folder, dropped.paths ?? []),
    );
  }

  protected sidebarWidth(): number {
    if (this.narrow()) {
      return Math.min(DEFAULT_SIDEBAR_WIDTH, this.windowWidth() - 48);
    }
    // The reader always keeps its minimum width.
    const available = this.windowWidth() - MINIMUM_READER_WIDTH;
    return Math.max(
      MINIMUM_SIDEBAR_WIDTH,
      Math.min(this.tree.sidebarWidth(), MAXIMUM_SIDEBAR_WIDTH, available),
    );
  }

  protected resize(delta: number): void {
    const width = Math.max(
      MINIMUM_SIDEBAR_WIDTH,
      Math.min(MAXIMUM_SIDEBAR_WIDTH, this.sidebarWidth() + delta),
    );
    this.tree.setSidebarWidth(width);
  }

  private async onDossierChanged(sequence: number, open: boolean): Promise<void> {
    this.ui.closeAll();
    this.view.reset();
    this.toasts.toasts.set([]);
    void this.catalog.reload();
    void this.review.reload();
    void this.inbox.reload();
    void this.todos.reload();
    void this.index.reload();
    await this.tree.start();
    if (!open || this.workspace.sequence() !== sequence) {
      return;
    }
    const layout = await Settings.Layout();
    if (this.workspace.sequence() !== sequence) {
      return;
    }
    // Back to where the dossier was left, or its root page.
    const last = layout.lastSelection;
    if (last && this.tree.find(last)) {
      await this.actions.show(last, this.tree.find(last)?.folder ?? false);
    } else {
      await this.view.openFolder('');
    }
  }

  /** The dossier name accepts drops for the root folder. */
  protected onRootDragOver(event: DragEvent): void {
    if (event.dataTransfer?.types.includes(TREE_DRAG_TYPE)) {
      event.preventDefault();
      this.rootDrop.set(true);
    }
  }

  protected onRootDrop(event: DragEvent): void {
    this.rootDrop.set(false);
    const path = event.dataTransfer?.getData(TREE_DRAG_TYPE);
    if (!path) {
      return;
    }
    event.preventDefault();
    const folder = this.tree.find(path)?.folder ?? false;
    const problem = this.actions.dropProblem(path, folder, '');
    if (problem) {
      this.toasts.show(problem, 'warning');
      return;
    }
    this.actions.drop(path, folder, '');
  }

  private async undoFiling(operationId: string): Promise<void> {
    try {
      await Intake.UndoFiling(this.workspace.mutation(), operationId);
      this.toasts.show('Returned the file to Needs review');
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  /** Files dropped from the Finder are previewed before anything is copied. */
  private async planImport(folder: string, paths: string[]): Promise<void> {
    if (paths.length === 0 || !this.workspace.open()) {
      return;
    }
    try {
      this.ui.importPlan.set(await Files.PlanImport(paths, folder));
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  @HostListener('window:resize')
  protected onResize(): void {
    this.windowWidth.set(window.innerWidth);
    this.narrow.set(window.innerWidth < OVERLAY_BREAKPOINT);
    if (!this.narrow()) {
      this.ui.sidebarOverlayOpen.set(false);
    }
  }

  @HostListener('document:keydown', ['$event'])
  protected onShortcut(event: KeyboardEvent): void {
    if (event.key === 'Escape' && this.ui.sidebarOverlayOpen()) {
      this.ui.sidebarOverlayOpen.set(false);
      return;
    }
    if (!(event.metaKey || event.ctrlKey) || !this.workspace.open()) {
      return;
    }
    const key = event.key.toLowerCase();
    const folder = this.view.currentFolder();
    let handled = true;
    if (key === 'k') {
      this.ui.searchOpen.set(true);
    } else if (key === ',') {
      this.ui.settingsSection.set('general');
    } else if (key === '[') {
      void this.view.back();
    } else if (key === ']') {
      void this.view.forward();
    } else if (this.ui.anyDialogOpen() || !this.workspace.writable() || event.altKey) {
      // Command-Option-N created a project; projects are not created here.
      handled = false;
    } else if (key === 'n' && event.shiftKey) {
      this.actions.newFolder(folder);
    } else if (key === 'n') {
      this.ui.newNoteFolder.set(folder);
    } else {
      handled = false;
    }
    if (handled) {
      event.preventDefault();
    }
  }
}
