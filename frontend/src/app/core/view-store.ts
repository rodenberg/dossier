import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Navigation } from '@backend/features/navigation';
import type { Landing, Preview } from '@backend/features/navigation';
import { readFailure } from '@core/runtime/failure';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { parentPath } from './paths';
import { TreeStore } from './tree-store';
import { UiStore } from './ui-store';
import { WorkspaceStore } from './workspace-store';

/** What the reader pane shows. */
export interface Target {
  kind: 'folder' | 'file' | 'review' | 'inbox' | 'journal' | 'todo';
  path: string;
  /** A heading to scroll to once the page shows. */
  anchor?: string;
}

/** A screen of its own, not a page of the folder tree. */
export function isScreen(target: Target): boolean {
  return ['review', 'inbox', 'journal', 'todo'].includes(target.kind);
}

interface HistoryEntry {
  target: Target;
  scroll: number;
  expanded: string[];
}

/**
 * The reader: the folder or file shown, its preview, and the back and
 * forward history. A response for an older request is dropped, so a slow
 * preview never replaces a newer one.
 */
@Injectable({ providedIn: 'root' })
export class ViewStore {
  private readonly workspace = inject(WorkspaceStore);
  private readonly tree = inject(TreeStore);
  private readonly ui = inject(UiStore);

  readonly target = signal<Target | undefined>(undefined);
  readonly preview = signal<Preview | undefined>(undefined);
  readonly landing = signal<Landing | undefined>(undefined);
  readonly loading = signal(false);
  /** A failure to show with Retry. */
  readonly failure = signal('');
  /** The scroll offset to restore once the page shows. */
  readonly restoreScroll = signal(0);
  /** Bumped when the same file was reloaded after a change on disk. */
  readonly reloaded = signal(0);

  /**
   * Asked before the reader shows another page, as while a file is being
   * edited; false keeps the current page.
   */
  private leaveGuard?: (target: Target) => Promise<boolean>;

  private history: HistoryEntry[] = [];
  private index = -1;
  private readonly position = signal(0);
  private request = 0;
  private currentScroll = 0;

  readonly canGoBack = computed(() => this.position() > 0);
  readonly canGoForward = computed(() => this.position() < this.historyLength() - 1);
  private readonly historyLength = signal(0);

  /** The folder new notes and folders go to: the selection, or its parent. */
  readonly currentFolder = computed(() => {
    const target = this.target();
    if (!target || isScreen(target)) {
      return '';
    }
    return target.kind === 'folder' ? target.path : parentPath(target.path);
  });

  constructor() {
    onRuntimeEvent<{ folders: string[] | null; files: string[] | null; all: boolean }>(
      'tree:changed',
      (event) => this.onDiskChange(event.files ?? [], event.folders ?? [], event.all),
    );
    // Chips and tiles follow a change of entities, tags or projects.
    onRuntimeEvent('catalog:changed', () => {
      if (this.preview()?.project) {
        void this.reloadInPlace(true);
      }
    });
  }

  /** Clears everything of the previous dossier from memory. */
  reset(): void {
    this.history = [];
    this.currentScroll = 0;
    this.restoreScroll.set(0);
    this.loading.set(false);
    this.index = -1;
    this.position.set(0);
    this.historyLength.set(0);
    this.target.set(undefined);
    this.preview.set(undefined);
    this.landing.set(undefined);
    this.failure.set('');
    this.request++;
  }

  rememberScroll(offset: number): void {
    this.currentScroll = offset;
  }

  async openFolder(path: string, record = true): Promise<void> {
    await this.show({ kind: 'folder', path }, record);
  }

  async openFile(path: string, anchor?: string, record = true): Promise<void> {
    await this.show({ kind: 'file', path, anchor }, record);
  }

  openInbox(record = true): void {
    void this.show({ kind: 'inbox', path: '' }, record);
  }

  /** The journal of a date as yyyy-mm-dd; today without one. */
  openJournal(date = '', record = true): void {
    void this.show({ kind: 'journal', path: date }, record);
  }

  openTodo(record = true): void {
    void this.show({ kind: 'todo', path: '' }, record);
  }

  openReview(record = true): void {
    void this.show({ kind: 'review', path: '' }, record);
  }

  async back(): Promise<void> {
    if (this.index > 0) {
      await this.travel(this.index - 1);
    }
  }

  async forward(): Promise<void> {
    if (this.index < this.history.length - 1) {
      await this.travel(this.index + 1);
    }
  }

  /** Shows the previous page, as "Return to last note" does. */
  async returnToLastNote(): Promise<void> {
    for (let position = this.index - 1; position >= 0; position--) {
      if (!isScreen(this.history[position].target)) {
        await this.travel(position);
        return;
      }
    }
    await this.openFolder('');
  }

  async retry(): Promise<void> {
    const target = this.target();
    if (target) {
      await this.show(target, false);
    }
  }

  /** Sets what is asked before the reader shows another page. */
  setLeaveGuard(guard: ((target: Target) => Promise<boolean>) | undefined): void {
    this.leaveGuard = guard;
  }

  private async mayLeave(target: Target): Promise<boolean> {
    return this.leaveGuard ? this.leaveGuard(target) : true;
  }

  private async travel(position: number): Promise<void> {
    const destination = this.history[position];
    if (
      !destination ||
      !(await this.mayLeave(destination.target)) ||
      destination !== this.history[position]
    ) {
      return;
    }
    if (this.index >= 0) {
      this.history[this.index].scroll = this.currentScroll;
      this.history[this.index].expanded = [...this.tree.expanded()];
    }
    this.index = position;
    this.position.set(position);
    const entry = this.history[position];
    this.tree.restoreExpansion(entry.expanded);
    await this.show(entry.target, false, entry.scroll, true);
  }

  private async show(target: Target, record: boolean, scroll = 0, guarded = false): Promise<void> {
    const sequence = this.workspace.sequence();
    if (!guarded && (!(await this.mayLeave(target)) || this.workspace.sequence() !== sequence)) {
      return;
    }
    if (record) {
      if (this.index >= 0) {
        this.history[this.index].scroll = this.currentScroll;
        this.history[this.index].expanded = [...this.tree.expanded()];
      }
      const current = this.history[this.index]?.target;
      if (!current || current.kind !== target.kind || current.path !== target.path) {
        this.history = this.history.slice(0, this.index + 1);
        this.history.push({ target, scroll: 0, expanded: [...this.tree.expanded()] });
        this.index = this.history.length - 1;
        this.position.set(this.index);
        this.historyLength.set(this.history.length);
      }
    }
    const request = ++this.request;
    this.target.set(target);
    this.failure.set('');
    this.restoreScroll.set(scroll);
    this.ui.sidebarOverlayOpen.set(false);
    if (isScreen(target)) {
      this.preview.set(undefined);
      this.landing.set(undefined);
      return;
    }
    this.loading.set(true);
    try {
      if (target.kind === 'folder') {
        this.tree.select(target.path, true);
        if (!guarded)
          void this.tree.reveal(target.path).then(() => {
            if (request === this.request) this.tree.expand(target.path).catch(() => undefined);
          });
        const landing = await Navigation.ResolveLanding(target.path);
        if (request !== this.request) {
          return;
        }
        this.landing.set(landing);
        if (landing.state === 'page') {
          const preview = await Navigation.ReadPreview(landing.filePath);
          if (request !== this.request) {
            return;
          }
          this.preview.set(preview);
        } else {
          this.preview.set(undefined);
        }
      } else {
        this.tree.select(target.path, false);
        if (!guarded) void this.tree.reveal(target.path);
        const preview = await Navigation.ReadPreview(target.path);
        if (request !== this.request) {
          return;
        }
        this.landing.set(undefined);
        this.preview.set(preview);
        void Navigation.Opened(target.path);
      }
    } catch (error) {
      if (request === this.request) {
        this.preview.set(undefined);
        this.failure.set(readFailure(error).message);
      }
    } finally {
      if (request === this.request) {
        this.loading.set(false);
      }
    }
  }

  /** Reloads the page shown when its file or its folder changed on disk. */
  private onDiskChange(files: string[], folders: string[], all: boolean): void {
    const target = this.target();
    if (!target || isScreen(target) || !this.workspace.open()) {
      return;
    }
    const shown = this.preview()?.path ?? '';
    const concerned =
      all ||
      files.includes(shown) ||
      (target.kind === 'folder' && folders.includes(target.path)) ||
      (shown !== '' && folders.includes(parentPath(shown)));
    if (!concerned) {
      return;
    }
    void this.reloadInPlace();
  }

  /**
   * Reads the current page again, keeping the scroll position. With force
   * the page is replaced even when its file did not change, as after a
   * change of project properties.
   */
  async reloadInPlace(force = false): Promise<void> {
    const target = this.target();
    if (!target || isScreen(target)) {
      return;
    }
    const request = ++this.request;
    try {
      if (target.kind === 'folder') {
        const landing = await Navigation.ResolveLanding(target.path);
        if (request !== this.request) {
          return;
        }
        this.landing.set(landing);
        if (landing.state !== 'page') {
          this.preview.set(undefined);
          return;
        }
        const preview = await Navigation.ReadPreview(landing.filePath);
        if (request === this.request && (force || preview.revision !== this.preview()?.revision)) {
          this.restoreScroll.set(this.currentScroll);
          this.preview.set(preview);
          this.reloaded.update((count) => count + 1);
        }
        return;
      }
      const preview = await Navigation.ReadPreview(target.path);
      if (request === this.request && (force || preview.revision !== this.preview()?.revision)) {
        this.restoreScroll.set(this.currentScroll);
        this.preview.set(preview);
        this.reloaded.update((count) => count + 1);
      }
    } catch (error) {
      if (request === this.request) {
        // The file is gone or hidden now: nothing stale stays on screen.
        this.preview.set(undefined);
        this.failure.set(readFailure(error).message);
      }
    }
  }
}
