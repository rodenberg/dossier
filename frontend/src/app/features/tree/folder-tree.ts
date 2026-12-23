import { Component, ElementRef, computed, effect, inject, signal, viewChild } from '@angular/core';
import { Service as Catalog } from '@backend/features/catalog';
import { Service as Files } from '@backend/features/files';
import { Actions } from '@core/actions';
import { CatalogStore } from '@core/catalog-store';
import { MenuStore } from '@core/menu-store';
import { parentPath, samePath } from '@core/paths';
import { ToastStore } from '@core/toast-store';
import { TreeStore, type TreeRow } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Autofocus } from '@shared/autofocus';
import { FileIcon } from '@shared/file-icon';
import { FolderGlyph, folderGlyph } from '@shared/folder-glyph';
import { Icon } from '@shared/icon';
import { ProjectTile } from '@shared/project-tile';

/** How long a dragged item hovers a closed folder before it opens. */
const SPRING_LOAD_MILLISECONDS = 600;
/** How long typed characters accumulate into one prefix. */
const TYPE_AHEAD_MILLISECONDS = 700;
const DRAG_TYPE = 'application/x-dossier-path';

const BUFFER_ROWS = 12;
const MINIMUM_WINDOWED_ROWS = 150;

/** Keep enough rows on both sides for continuous keyboard and wheel scrolling. */
export function visibleRange(count: number, offset: number, height: number, rowHeight: number) {
  if (count < MINIMUM_WINDOWED_ROWS || !height || rowHeight <= 0) return { start: 0, end: count };
  const visible = Math.ceil(height / rowHeight);
  const first = Math.max(0, Math.min(count - visible, Math.floor(offset / rowHeight)));
  return {
    start: Math.max(0, first - BUFFER_ROWS),
    end: Math.min(count, first + visible + BUFFER_ROWS + 1),
  };
}

/** Splits a file name so the extension stays visible when it is truncated. */
export function splitName(name: string, folder: boolean): [string, string] {
  const index = name.lastIndexOf('.');
  if (folder || index <= 0 || name.length - index > 9) {
    return [name, ''];
  }
  return [name.slice(0, index), name.slice(index)];
}

/**
 * The folder tree. Rows are 26 pixels high with 16 pixels of indentation
 * per level and thin branch guides. A click on a label selects, opens the
 * folder in place and loads its landing page, and a second click closes it;
 * the chevron only opens or closes. Arrow keys move through the visible rows.
 */
@Component({
  selector: 'app-folder-tree',
  imports: [Icon, FileIcon, FolderGlyph, ProjectTile, Autofocus],
  template: `
    <div
      #list
      class="tree scroll"
      role="tree"
      aria-label="Folders"
      (scroll)="offset.set(list.scrollTop)"
      (keydown)="onKey($event)"
      (dragover)="onRootDragOver($event)"
      (drop)="onDrop($event, '')"
      data-file-drop-target
      data-drop-folder=""
    >
      @if (ui.newFolderParent() === '') {
        <div class="row editing" [style.--depth]="1">
          <span class="disclosure"></span>
          <app-icon name="folder" [size]="15" />
          <input
            class="name-editor"
            autofocus
            aria-label="Folder name"
            placeholder="Folder name"
            (keydown.enter)="commitFolder($event)"
            (keydown.escape)="cancelFolder($event)"
            (blur)="ui.newFolderParent.set(undefined)"
          />
        </div>
      }
      <div aria-hidden="true" [style.height.px]="range().start * rowHeight()"></div>
      @for (row of rendered(); track row.entry.path) {
        <div
          class="row"
          role="treeitem"
          [attr.id]="rowId(row.entry.path)"
          [attr.aria-level]="row.depth"
          [attr.aria-expanded]="row.entry.folder && row.entry.expandable ? row.expanded : null"
          [attr.aria-selected]="isSelected(row)"
          [attr.aria-label]="accessibleName(row)"
          [attr.aria-description]="row.group ? null : row.entry.path"
          [attr.title]="row.group ? row.entry.name : row.entry.name + ' — ' + row.entry.path"
          [attr.tabindex]="tabStop() === row.entry.path ? 0 : -1"
          [class.project]="row.entry.project"
          [class.group]="row.group"
          [class.sandbox]="row.entry.sandbox"
          [class.selected]="isSelected(row)"
          [class.holds-selection]="row.containsSelection"
          [class.drop-valid]="dropTarget() === row.entry.path && !dropProblem()"
          [class.drop-invalid]="dropTarget() === row.entry.path && dropProblem()"
          [style.--depth]="row.depth"
          [attr.draggable]="!row.group"
          data-file-drop-target
          [attr.data-drop-folder]="folderOf(row)"
          (click)="activate(row)"
          (focus)="tree.focusedPath.set(row.entry.path)"
          (contextmenu)="openMenu($event, row)"
          (dragstart)="onDragStart($event, row)"
          (dragend)="clearDrag()"
          (dragover)="onDragOver($event, row)"
          (dragleave)="onDragLeave(row)"
          (drop)="onRowDrop($event, row)"
        >
          @for (level of guides(row.depth); track level) {
            <span class="guide" [style.left.px]="guideOffset(level)"></span>
          }
          @if (row.entry.folder && row.entry.expandable) {
            <button
              type="button"
              class="disclosure"
              tabindex="-1"
              [attr.aria-label]="(row.expanded ? 'Collapse ' : 'Expand ') + row.entry.label"
              (click)="toggle($event, row)"
            >
              <app-icon [name]="row.expanded ? 'chevronDown' : 'chevronRight'" [size]="14" />
            </button>
          } @else {
            <span class="disclosure"></span>
          }
          @if (row.group; as group) {
            <span class="dot" [style.background]="group.color || 'var(--color-subtle)'"></span>
          } @else if (row.entry.project; as project) {
            <app-project-tile
              [initial]="project.initial"
              [color]="project.color"
              [iconAddress]="project.iconAddress"
              [size]="18"
            />
          } @else if (row.entry.folder && glyphOf(row); as glyph) {
            <app-folder-glyph [name]="glyph" />
          } @else if (row.entry.folder) {
            <app-icon
              class="folder-icon"
              [name]="row.expanded ? 'folderOpen' : 'folder'"
              [size]="15"
            />
          } @else {
            <app-file-icon [type]="row.entry.type" [size]="15" />
          }
          <span class="caption">
            <span class="stem">{{ nameParts(row)[0] }}</span>
            @if (nameParts(row)[1]) {
              <span class="extension">{{ nameParts(row)[1] }}</span>
            }
          </span>
          @if (dropTarget() === row.entry.path) {
            <span class="drop-note">{{ dropProblem() || 'Move to ' + row.entry.label }}</span>
          }
          @if (!row.group) {
            <button
              type="button"
              class="row-action"
              tabindex="-1"
              [attr.aria-label]="'Actions for ' + row.entry.label"
              (click)="openMenu($event, row)"
            >
              <app-icon name="more" [size]="14" />
            </button>
          }
        </div>
        @if (ui.newFolderParent() === row.entry.path && row.entry.folder) {
          <div class="row editing" [style.--depth]="row.depth + 1">
            <span class="disclosure"></span>
            <app-icon name="folder" [size]="15" />
            <input
              class="name-editor"
              autofocus
              aria-label="Folder name"
              placeholder="Folder name"
              (keydown.enter)="commitFolder($event)"
              (keydown.escape)="cancelFolder($event)"
              (blur)="ui.newFolderParent.set(undefined)"
            />
          </div>
        }
      } @empty {
        @if (!tree.loading() && ui.newFolderParent() === undefined) {
          <p class="empty">This dossier has no visible files yet.</p>
        }
      }
      <div
        aria-hidden="true"
        [style.height.px]="(tree.rows().length - range().end) * rowHeight()"
      ></div>
    </div>
    <div class="visually-hidden" aria-live="polite">{{ announcement() }}</div>
  `,
  styles: `
    :host {
      display: flex;
      flex: 1;
      min-height: 0;
    }
    .tree {
      flex: 1;
      padding: 2px 0 10px;
    }
    .row {
      position: relative;
      display: flex;
      align-items: center;
      gap: 6px;
      height: var(--row-height);
      padding: 0 5px 0 calc((var(--depth) - 1) * 16px + 5px);
      border-radius: var(--radius-md);
      color: var(--color-ink);
      font-size: var(--text-md);
      cursor: pointer;
      content-visibility: auto;
      contain-intrinsic-size: auto var(--row-height);
    }
    .row.project {
      font-size: 12px;
    }
    .row.group {
      color: var(--color-secondary);
      font-size: 12px;
      font-weight: 600;
    }
    .dot {
      flex: none;
      width: 8px;
      height: 8px;
      margin: 0 5px;
      border-radius: 50%;
    }
    .row:hover {
      background: var(--color-hover);
    }
    /* Selection: mint fill, a 3px teal rail and a stronger weight. */
    /* The sandbox is set apart: nothing in it is indexed or kept. */
    .row.sandbox,
    .row.sandbox app-icon {
      color: var(--color-warning);
    }
    .row.selected {
      background: var(--color-selection);
      font-weight: 600;
    }
    .row.selected::before {
      content: '';
      position: absolute;
      left: 0;
      top: 4px;
      bottom: 4px;
      width: 3px;
      border-radius: 2px;
      background: var(--color-accent);
    }
    /* A closed folder that holds the current selection. */
    .row.holds-selection .caption {
      font-weight: 600;
      text-decoration: underline dotted var(--color-accent);
      text-underline-offset: 4px;
    }
    .row:focus-visible {
      outline-offset: -2px;
    }
    .row.drop-valid {
      outline: 2px solid var(--color-accent);
      outline-offset: -2px;
      background: var(--color-selection);
    }
    .row.drop-invalid {
      outline: 2px dashed var(--color-danger);
      outline-offset: -2px;
    }
    .guide {
      position: absolute;
      top: 0;
      bottom: 0;
      width: 1px;
      background: var(--color-border);
      pointer-events: none;
    }
    .disclosure {
      display: inline-flex;
      flex: none;
      align-items: center;
      justify-content: center;
      width: 20px;
      height: 20px;
      padding: 0;
      border: none;
      border-radius: var(--radius-sm);
      background: transparent;
      color: var(--color-subtle);
      cursor: pointer;
    }
    button.disclosure:hover {
      background: var(--color-active);
      color: var(--color-ink);
    }
    .folder-icon {
      color: var(--color-secondary);
    }
    .caption {
      display: flex;
      flex: 1;
      min-width: 0;
      white-space: nowrap;
    }
    .stem {
      overflow: hidden;
      text-overflow: ellipsis;
    }
    .extension {
      flex: none;
    }
    .drop-note {
      flex: none;
      max-width: 55%;
      overflow: hidden;
      color: var(--color-accent);
      font-size: var(--text-sm);
      font-weight: 600;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .drop-invalid .drop-note {
      color: var(--color-danger);
    }
    /* The trailing action slot shows on hover or keyboard focus. */
    .row-action {
      display: inline-flex;
      flex: none;
      align-items: center;
      justify-content: center;
      width: 20px;
      height: 20px;
      padding: 0;
      border: none;
      border-radius: var(--radius-sm);
      background: transparent;
      color: var(--color-secondary);
      opacity: 0;
      cursor: pointer;
    }
    .row:hover .row-action,
    .row:focus-visible .row-action,
    .row.selected .row-action {
      opacity: 1;
    }
    .row-action:hover {
      background: var(--color-active);
    }
    .row.editing {
      cursor: default;
    }
    .row.editing:hover {
      background: transparent;
    }
    .name-editor {
      flex: 1;
      min-width: 0;
      height: 20px;
      padding: 0 6px;
      border: 1px solid var(--color-accent);
      border-radius: var(--radius-sm);
      background: var(--color-field);
      user-select: text;
    }
    .empty {
      margin: 12px 10px;
      color: var(--color-secondary);
    }
  `,
})
export class FolderTree {
  protected readonly tree = inject(TreeStore);
  protected readonly ui = inject(UiStore);
  private readonly view = inject(ViewStore);
  private readonly menus = inject(MenuStore);
  private readonly actions = inject(Actions);
  private readonly toasts = inject(ToastStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly catalog = inject(CatalogStore);
  private readonly list = viewChild<ElementRef<HTMLElement>>('list');

  protected readonly dropTarget = signal<string | undefined>(undefined);
  protected readonly dropProblem = signal('');
  protected readonly announcement = signal('');
  private dragged: { path: string; folder: boolean; projectId?: string } | undefined;
  private springTimer: ReturnType<typeof setTimeout> | undefined;
  private typed = '';
  private typedAt = 0;
  private readonly selectedPath = computed(() =>
    ['review', 'inbox', 'journal', 'todo'].includes(this.view.target()?.kind ?? '')
      ? undefined
      : this.tree.selection()?.path,
  );

  protected readonly offset = signal(0);
  protected readonly rowHeight = signal(0);
  private readonly height = signal(0);
  protected readonly range = computed(() =>
    visibleRange(
      this.tree.rows().length,
      this.offset(),
      this.ui.newFolderParent() === undefined ? this.height() : 0,
      this.rowHeight(),
    ),
  );
  protected readonly rendered = computed(() =>
    this.tree.rows().slice(this.range().start, this.range().end),
  );
  protected readonly tabStop = computed(
    () =>
      this.rendered().find((row) => row.entry.path === this.tree.focusedPath())?.entry.path ??
      this.rendered()[0]?.entry.path,
  );

  constructor() {
    effect((cleanup) => {
      const element = this.list()?.nativeElement;
      if (!element) return;
      const observer = new ResizeObserver(() => {
        this.height.set(element.clientHeight);
        this.rowHeight.set(
          parseFloat(getComputedStyle(element).getPropertyValue('--row-height')) || 0,
        );
      });
      observer.observe(element);
      cleanup(() => observer.disconnect());
    });
    effect(() => {
      const selected = this.selectedPath();
      const position = this.tree.rows().findIndex((row) => row.entry.path === selected);
      if (position >= 0) queueMicrotask(() => this.scrollToRow(position));
    });
  }

  private scrollToRow(position: number): void {
    const element = this.list()?.nativeElement;
    const height = this.rowHeight();
    if (!element || !height) return;
    const top = position * height + 2;
    if (top < element.scrollTop) element.scrollTop = top;
    else if (top + height > element.scrollTop + element.clientHeight)
      element.scrollTop = top + height - element.clientHeight;
    this.offset.set(element.scrollTop);
  }

  protected rowId(path: string): string {
    return 'tree-row-' + encodeURIComponent(path);
  }

  protected glyphOf(row: TreeRow) {
    return folderGlyph(row.entry.path, this.workspace.state().paths?.projects ?? '');
  }

  protected parentOf(path: string): string {
    return parentPath(path);
  }

  protected nameParts(row: TreeRow): [string, string] {
    return row.entry.project ? [row.entry.label, ''] : splitName(row.entry.label, row.entry.folder);
  }

  protected isSelected(row: TreeRow): boolean {
    return this.selectedPath() === row.entry.path;
  }

  /** The file type and the name, read once. */
  protected accessibleName(row: TreeRow): string {
    const kind = row.group ? 'Entity' : row.entry.project ? 'Project' : row.entry.type.label;
    return `${row.entry.label}, ${kind}`;
  }

  protected guides(depth: number): number[] {
    return Array.from({ length: Math.max(0, depth - 1) }, (_, index) => index + 1);
  }

  protected guideOffset(level: number): number {
    return (level - 1) * 16 + 14;
  }

  /**
   * A click on the label selects and opens. A second click on the selected,
   * open folder closes it again and leaves its page in the reader.
   */
  protected activate(row: TreeRow): void {
    if (row.group) {
      void this.tree.toggle(row.entry.path);
    } else if (row.entry.folder && row.expanded && this.isSelected(row)) {
      this.tree.collapse(row.entry.path);
    } else if (row.entry.folder) {
      void this.view.openFolder(row.entry.path);
    } else {
      void this.view.openFile(row.entry.path);
    }
  }

  /** The chevron toggles expansion only. */
  protected toggle(event: Event, row: TreeRow): void {
    event.stopPropagation();
    void this.tree.toggle(row.entry.path);
  }

  protected openMenu(event: MouseEvent, row: TreeRow): void {
    event.preventDefault();
    event.stopPropagation();
    if (row.group) {
      return;
    }
    const origin = document.getElementById(this.rowId(row.entry.path));
    const items = this.actions.entryItems(row.entry);
    if (event.type === 'contextmenu') {
      this.menus.openAt(event.clientX, event.clientY, items, origin);
    } else {
      this.menus.openBelow(event.currentTarget as HTMLElement, items, true);
    }
  }

  protected onKey(event: KeyboardEvent): void {
    if ((event.target as HTMLElement).tagName === 'INPUT') {
      return;
    }
    const rows = this.tree.rows();
    if (rows.length === 0) {
      return;
    }
    const focused = this.tree.focusedPath();
    const index = Math.max(
      0,
      rows.findIndex((row) => row.entry.path === focused),
    );
    const row = rows[index];
    const focusAt = (position: number) => {
      const target = rows[Math.max(0, Math.min(rows.length - 1, position))];
      this.tree.focusedPath.set(target.entry.path);
      this.scrollToRow(rows.indexOf(target));
      requestAnimationFrame(() => {
        if (this.tree.focusedPath() === target.entry.path)
          document.getElementById(this.rowId(target.entry.path))?.focus();
      });
    };
    switch (event.key) {
      case 'ArrowDown':
        focusAt(index + 1);
        break;
      case 'ArrowUp':
        focusAt(index - 1);
        break;
      case 'Home':
        focusAt(0);
        break;
      case 'End':
        focusAt(rows.length - 1);
        break;
      case 'ArrowRight':
        // Expands, or enters the first child of an open folder.
        if (row.entry.folder && row.entry.expandable && !row.expanded) {
          void this.tree.expand(row.entry.path);
        } else if (row.expanded) {
          focusAt(index + 1);
        }
        break;
      case 'ArrowLeft':
        // Collapses, or goes to the parent.
        if (row.expanded) {
          this.tree.collapse(row.entry.path);
        } else {
          let parent = index - 1;
          while (parent >= 0 && rows[parent].depth >= row.depth) {
            parent--;
          }
          if (parent >= 0) {
            focusAt(parent);
          }
        }
        break;
      case 'Enter':
      case ' ':
        this.activate(row);
        break;
      case 'F10':
        if (!event.shiftKey) {
          return;
        }
        this.openRowMenu(row);
        break;
      case 'ContextMenu':
        this.openRowMenu(row);
        break;
      default:
        if (event.key.length === 1 && !event.metaKey && !event.ctrlKey && !event.altKey) {
          this.typeAhead(event.key, rows, index, focusAt);
          return;
        }
        return;
    }
    event.preventDefault();
  }

  private openRowMenu(row: TreeRow): void {
    const element = document.getElementById(this.rowId(row.entry.path));
    if (element && !row.group) {
      this.menus.openBelow(element, this.actions.entryItems(row.entry));
    }
  }

  /** Typing selects the next row whose name starts with what was typed. */
  private typeAhead(
    key: string,
    rows: TreeRow[],
    index: number,
    focusAt: (position: number) => void,
  ): void {
    const now = Date.now();
    this.typed = now - this.typedAt > TYPE_AHEAD_MILLISECONDS ? key : this.typed + key;
    this.typedAt = now;
    const prefix = this.typed.toLocaleLowerCase();
    const start = this.typed.length === 1 ? index + 1 : index;
    for (let offset = 0; offset < rows.length; offset++) {
      const position = (start + offset) % rows.length;
      if (rows[position].entry.label.toLocaleLowerCase().startsWith(prefix)) {
        focusAt(position);
        return;
      }
    }
  }

  protected onDragStart(event: DragEvent, row: TreeRow): void {
    this.dragged = {
      path: row.entry.path,
      folder: row.entry.folder,
      projectId: row.entry.project?.id,
    };
    event.dataTransfer?.setData(DRAG_TYPE, row.entry.path);
    event.dataTransfer?.setData('text/plain', row.entry.path);
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'move';
    }
  }

  protected onDragOver(event: DragEvent, row: TreeRow): void {
    if (!this.dragged) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const entityId = this.entityUnder(row);
    const target = row.entry.folder ? row.entry.path : undefined;
    const problem =
      entityId === undefined
        ? row.group
          ? 'Only projects belong to an entity'
          : this.actions.dropProblem(this.dragged.path, this.dragged.folder, this.folderOf(row))
        : entityId === this.entityOf(this.dragged.projectId)
          ? 'Already here'
          : '';
    if (event.dataTransfer) {
      event.dataTransfer.dropEffect = problem ? 'none' : 'move';
    }
    if (this.dropTarget() !== target) {
      this.dropTarget.set(target);
      this.dropProblem.set(problem);
      clearTimeout(this.springTimer);
      if (target !== undefined && !row.expanded && row.entry.expandable) {
        // A closed folder opens after a pause under the dragged item.
        this.springTimer = setTimeout(
          () => void this.tree.expand(row.entry.path),
          SPRING_LOAD_MILLISECONDS,
        );
      }
    }
    this.scrollNearEdges(event);
  }

  protected onRootDragOver(event: DragEvent): void {
    if (this.dragged) {
      event.preventDefault();
    }
  }

  /** The folder a drop on a row goes into; a group stands in the projects folder. */
  protected folderOf(row: TreeRow): string {
    if (row.group) {
      return this.workspace.state().paths.projects;
    }
    return row.entry.folder ? row.entry.path : parentPath(row.entry.path);
  }

  /**
   * The entity a dragged project would join on this row: that of a group, or
   * of another project listed under one. Undefined when the drop moves files.
   */
  private entityUnder(row: TreeRow): string | undefined {
    const dragged = this.dragged;
    if (!dragged?.projectId) {
      return undefined;
    }
    if (row.group) {
      return row.group.entityId;
    }
    const listed = samePath(parentPath(row.entry.path), this.workspace.state().paths.projects);
    return row.entry.project && listed && row.entry.path !== dragged.path
      ? this.entityOf(row.entry.project.id)
      : undefined;
  }

  private entityOf(projectId: string | undefined): string {
    return this.catalog.project(projectId ?? '')?.entity?.id ?? '';
  }

  protected onRowDrop(event: DragEvent, row: TreeRow): void {
    const entityId = this.entityUnder(row);
    const projectId = this.dragged?.projectId;
    if (entityId === undefined && !(this.dragged && row.group)) {
      this.onDrop(event, this.folderOf(row));
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    this.clearDrag();
    if (entityId !== undefined && projectId && entityId !== this.entityOf(projectId)) {
      void this.moveToEntity(projectId, entityId);
    }
  }

  /** Writes the new entity into the project file, which is then indexed again. */
  private async moveToEntity(projectId: string, entityId: string): Promise<void> {
    const project = this.catalog.project(projectId);
    if (!project) {
      return;
    }
    try {
      await Catalog.SetProjectEntity(
        this.workspace.mutation(project.revision),
        projectId,
        entityId,
      );
      await this.catalog.reload();
      const name = this.catalog.entities().find((entity) => entity.id === entityId)?.name;
      const message = `Moved ${project.displayName} to ${name ?? 'unknown'}`;
      this.toasts.show(message, 'success');
      this.announcement.set(message);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected onDragLeave(row: TreeRow): void {
    if (this.dropTarget() === row.entry.path) {
      this.dropTarget.set(undefined);
      clearTimeout(this.springTimer);
    }
  }

  /** Scrolls the tree while an item is dragged near its top or bottom. */
  private scrollNearEdges(event: DragEvent): void {
    const list = this.list()?.nativeElement;
    if (!list) {
      return;
    }
    const bounds = list.getBoundingClientRect();
    const margin = 36;
    if (event.clientY < bounds.top + margin) {
      list.scrollTop -= 12;
    } else if (event.clientY > bounds.bottom - margin) {
      list.scrollTop += 12;
    }
  }

  protected onDrop(event: DragEvent, folder: string): void {
    const dragged = this.dragged;
    this.clearDrag();
    if (!dragged) {
      // A drop from the Finder is delivered by the application.
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const problem = this.actions.dropProblem(dragged.path, dragged.folder, folder);
    if (problem) {
      this.toasts.show(problem, 'warning');
      this.announcement.set(problem);
      return;
    }
    this.actions.drop(dragged.path, dragged.folder, folder);
  }

  protected clearDrag(): void {
    this.dragged = undefined;
    this.dropTarget.set(undefined);
    this.dropProblem.set('');
    clearTimeout(this.springTimer);
  }

  protected async commitFolder(event: Event): Promise<void> {
    const input = event.target as HTMLInputElement;
    const parent = this.ui.newFolderParent();
    const name = input.value.trim();
    if (parent === undefined || name === '') {
      this.ui.newFolderParent.set(undefined);
      return;
    }
    try {
      const created = await Files.CreateFolder(this.workspace.mutation(), parent, name);
      this.ui.newFolderParent.set(undefined);
      await this.tree.refresh([parent]);
      await this.view.openFolder(created.path);
      this.announcement.set('Created folder ' + created.name);
    } catch (error) {
      // The value stays in the field for another try.
      this.toasts.showFailure(error);
      input.focus();
    }
  }

  protected cancelFolder(event: Event): void {
    event.stopPropagation();
    this.ui.newFolderParent.set(undefined);
  }
}
