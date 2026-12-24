import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Navigation } from '@backend/features/navigation';
import type { Entry } from '@backend/features/navigation';
import { Service as Settings } from '@backend/features/settings';
import { CatalogStore } from './catalog-store';
import { GROUP_PREFIX, groupByEntity, groupsOf, type EntityGroup } from './entity-groups';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { ancestors, isWithin, samePath } from './paths';
import { WorkspaceStore } from './workspace-store';

const PAGE_SIZE = 2000;
const SAVE_DELAY_MILLISECONDS = 600;
const CLOSED_GROUPS_KEY = 'closedEntityGroups';

/** One visible row of the tree. */
export interface TreeRow {
  entry: Entry;
  /** The level of the row, 1 for a child of the root. */
  depth: number;
  expanded: boolean;
  /** A collapsed folder that holds the current selection. */
  containsSelection: boolean;
  /** Set on a row that stands for an entity instead of a file or folder. */
  group?: EntityGroup;
}

/** What is selected: a folder or a file. */
export interface Selection {
  path: string;
  folder: boolean;
}

/**
 * The folder tree: which folders are loaded and open, and what is selected.
 * Rows keep the order the backend gives: folders first, then files, in
 * natural order. Opening or editing never reorders them.
 */
@Injectable({ providedIn: 'root' })
export class TreeStore {
  private readonly workspace = inject(WorkspaceStore);
  /** Children of each loaded folder, by folder path. */
  private readonly children = signal(new Map<string, Entry[]>());
  readonly expanded = signal(new Set<string>());
  readonly selection = signal<Selection | undefined>(undefined);
  /** The row that has keyboard focus, separate from the selection. */
  readonly focusedPath = signal('');
  readonly sidebarWidth = signal(250);
  private readonly catalog = inject(CatalogStore);
  /** Entity groups are open unless they were closed. */
  private readonly closedGroups = signal(readClosedGroups());
  readonly loading = signal(false);
  private saveTimer: ReturnType<typeof setTimeout> | undefined;
  private loadedSequence = 0;

  /** The rows to draw, flattened in order. */
  readonly rows = computed<TreeRow[]>(() => {
    const rows: TreeRow[] = [];
    const children = this.children();
    const expanded = this.expanded();
    const selected = this.selection()?.path;
    const projectsFolder = this.workspace.state().paths?.projects;
    const add = (entry: Entry, depth: number) => {
      const isExpanded = entry.folder && expanded.has(entry.path);
      rows.push({
        entry,
        depth,
        expanded: isExpanded,
        containsSelection:
          entry.folder &&
          !isExpanded &&
          selected !== undefined &&
          selected !== entry.path &&
          isWithin(selected, entry.path),
      });
      if (isExpanded) {
        visit(entry.path, depth + 1);
      }
    };
    const visit = (folder: string, depth: number) => {
      const entries = children.get(folder) ?? [];
      if (!folder || !samePath(folder, projectsFolder ?? '') || !this.catalog.entities().length) {
        for (const entry of entries) add(entry, depth);
        return;
      }
      const grouped = groupByEntity(
        entries,
        this.catalog.entities(),
        this.catalog.projects(),
        this.closedGroups(),
      );
      for (const { entry, level, group, closed } of grouped) {
        if (group) {
          rows.push({
            entry,
            group,
            depth: depth + level,
            expanded: !closed,
            containsSelection: false,
          });
        } else {
          add(entry, depth + level);
        }
      }
    };
    visit('', 1);
    return rows;
  });

  constructor() {
    onRuntimeEvent<{ folders: string[] | null; files: string[] | null; all: boolean }>(
      'tree:changed',
      (event) => void this.refresh(event.all ? undefined : (event.folders ?? [])),
    );
  }

  /** Loads the tree of the dossier that just opened, with its saved layout. */
  async start(): Promise<void> {
    const sequence = this.workspace.sequence();
    clearTimeout(this.saveTimer);
    this.loadedSequence = sequence;
    this.expanded.set(new Set());
    this.loading.set(false);
    this.children.set(new Map());
    this.selection.set(undefined);
    this.focusedPath.set('');
    if (!this.workspace.open()) {
      this.expanded.set(new Set());
      return;
    }
    // The projects folder is grouped by entity.
    void this.catalog.reload().catch(() => undefined);
    const layout = await Settings.Layout();
    if (this.workspace.sequence() !== sequence) return;
    this.sidebarWidth.set(layout.sidebarWidth);
    this.expanded.set(new Set(layout.expanded ?? []));
    this.loading.set(true);
    try {
      await this.load('');
      // Restore the open folders, parents first.
      const open = [...this.expanded()].sort((left, right) => left.length - right.length);
      for (const folder of open) {
        if (this.workspace.sequence() !== sequence) {
          return;
        }
        await this.load(folder).catch(() => this.forget(folder));
      }
    } finally {
      if (this.workspace.sequence() === sequence) this.loading.set(false);
    }
  }

  entriesOf(folder: string): Entry[] {
    return this.children().get(folder) ?? [];
  }

  isLoaded(folder: string): boolean {
    return this.children().has(folder);
  }

  /** Finds a loaded entry by its path. */
  find(path: string): Entry | undefined {
    for (const entries of this.children().values()) {
      const found = entries.find((entry) => entry.path === path);
      if (found) {
        return found;
      }
    }
    return undefined;
  }

  private async load(folder: string): Promise<void> {
    const sequence = this.workspace.sequence();
    const entries = new Map<string, Entry>();
    let offset = 0;
    while (true) {
      const listing = await Navigation.ListChildren(folder, offset, PAGE_SIZE);
      if (this.workspace.sequence() !== sequence || listing.sequence !== sequence) return;
      const page = listing.entries ?? [];
      for (const entry of page) entries.set(entry.path, entry);
      offset += page.length;
      if (!page.length || offset >= listing.total) break;
    }
    this.children.update((children) => new Map(children).set(folder, [...entries.values()]));
  }

  private forget(folder: string): void {
    this.children.update((children) => {
      const next = new Map(children);
      for (const key of next.keys()) {
        if (key !== '' && isWithin(key, folder)) {
          next.delete(key);
        }
      }
      return next;
    });
    this.expanded.update((expanded) => {
      const next = new Set(expanded);
      for (const key of next) {
        if (isWithin(key, folder)) {
          next.delete(key);
        }
      }
      return next;
    });
  }

  /** Opens a folder in place; the other branches stay as they are. */
  async expand(folder: string): Promise<void> {
    if (folder.startsWith(GROUP_PREFIX)) {
      this.setGroup(folder, false);
      return;
    }
    if (folder === '') {
      return;
    }
    if (!this.isLoaded(folder)) {
      const sequence = this.workspace.sequence();
      await this.load(folder);
      if (sequence !== this.workspace.sequence()) return;
    }
    this.expanded.update((expanded) => new Set(expanded).add(folder));
    this.scheduleSave();
  }

  collapse(folder: string): void {
    if (folder.startsWith(GROUP_PREFIX)) {
      this.setGroup(folder, true);
      return;
    }
    this.expanded.update((expanded) => {
      const next = new Set(expanded);
      next.delete(folder);
      return next;
    });
    this.scheduleSave();
  }

  async toggle(folder: string): Promise<void> {
    const open = folder.startsWith(GROUP_PREFIX)
      ? !this.closedGroups().has(folder)
      : this.expanded().has(folder);
    if (open) {
      this.collapse(folder);
    } else {
      await this.expand(folder);
    }
  }

  collapseAll(): void {
    this.expanded.set(new Set());
    this.scheduleSave();
  }

  /** History may include a collapsed parent of the current note. */
  restoreExpansion(paths: string[]): void {
    this.expanded.set(new Set(paths.filter((path) => this.isLoaded(path))));
    this.scheduleSave();
  }

  /** Opens every ancestor of a path so its row shows. */
  async reveal(path: string): Promise<void> {
    const sequence = this.workspace.sequence();
    for (const folder of ancestors(path)) {
      if (this.workspace.sequence() !== sequence) return;
      await this.expand(folder).catch(() => undefined);
    }
    // The groups above a project open too.
    const projects = this.catalog.projects();
    const project = projects.find((found) => found.rootPath && isWithin(path, found.rootPath));
    if (project) {
      for (const group of groupsOf(this.catalog.entities(), project.entity?.id ?? '')) {
        this.setGroup(group, false);
      }
    }
  }

  private setGroup(path: string, closed: boolean): void {
    const next = new Set(this.closedGroups());
    if (closed) {
      next.add(path);
    } else {
      next.delete(path);
    }
    this.closedGroups.set(next);
    localStorage.setItem(CLOSED_GROUPS_KEY, JSON.stringify([...next]));
  }

  select(path: string, folder: boolean): void {
    this.selection.set({ path, folder });
    this.focusedPath.set(path);
    this.scheduleSave();
  }

  setSidebarWidth(width: number): void {
    this.sidebarWidth.set(width);
    this.scheduleSave();
  }

  /** Reloads loaded folders after a change on disk; all when none is named. */
  async refresh(folders?: string[]): Promise<void> {
    if (!this.workspace.open() || this.loadedSequence !== this.workspace.sequence()) {
      return;
    }
    const loaded = [...this.children().keys()];
    const targets = folders ? loaded.filter((folder) => folders.includes(folder)) : loaded;
    targets.sort((left, right) => left.length - right.length);
    for (const folder of targets) {
      if (folder !== '' && !this.isLoaded(folder)) {
        continue;
      }
      await this.load(folder).catch(() => this.forget(folder));
    }
    // A parent may have gained or lost its disclosure triangle.
    const parents = new Set<string>();
    for (const folder of folders ?? []) {
      const index = folder.lastIndexOf('/');
      parents.add(index < 0 ? '' : folder.slice(0, index));
    }
    for (const parent of parents) {
      if (this.isLoaded(parent) && !targets.includes(parent)) {
        await this.load(parent).catch(() => undefined);
      }
    }
  }

  private scheduleSave(): void {
    clearTimeout(this.saveTimer);
    const sequence = this.workspace.sequence();
    this.saveTimer = setTimeout(() => {
      if (!this.workspace.open() || sequence !== this.workspace.sequence()) {
        return;
      }
      void Settings.SaveLayout({
        sidebarWidth: this.sidebarWidth(),
        expanded: [...this.expanded()],
        lastSelection: this.selection()?.path ?? '',
        settingsSection: '',
      }).catch(() => undefined);
    }, SAVE_DELAY_MILLISECONDS);
  }
}

function readClosedGroups(): Set<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(CLOSED_GROUPS_KEY) ?? '[]'));
  } catch {
    return new Set();
  }
}
