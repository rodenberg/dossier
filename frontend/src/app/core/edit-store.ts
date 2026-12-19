import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import { ConfirmationStore } from './confirmation-store';
import { baseName } from './paths';
import { ToastStore } from './toast-store';
import { ViewStore, type Target } from './view-store';
import { WorkspaceStore } from './workspace-store';

/**
 * Editing a Markdown, text or source file in the reader. The text is read
 * whole when editing starts and saved only while the file still has the
 * bytes it was read with, so a change made elsewhere is never overwritten.
 * Leaving the file with unsaved changes asks first.
 */
@Injectable({ providedIn: 'root' })
export class EditStore {
  private readonly view = inject(ViewStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly confirmations = inject(ConfirmationStore);
  private readonly toasts = inject(ToastStore);

  /** The file being edited, if any. */
  readonly path = signal<string | undefined>(undefined);
  readonly draft = signal('');
  /**
   * The text the editor starts with. The editor is not bound to the draft,
   * so typing never resets the caret.
   */
  readonly loaded = signal('');
  readonly saving = signal(false);
  private readonly original = signal('');
  private digest = '';
  private starting = false;

  readonly editing = computed(() => this.path() !== undefined);
  readonly dirty = computed(() => this.editing() && this.draft() !== this.original());

  constructor() {
    this.view.setLeaveGuard((target) => this.mayLeave(target));
  }

  /** Starts editing a file. */
  async start(path: string): Promise<void> {
    if (this.starting || this.path() === path || !this.workspace.writable()) {
      return;
    }
    this.starting = true;
    try {
      const source = await Files.ReadSource(path);
      if (this.view.preview()?.path !== path) {
        // The reader moved on while the file was read.
        return;
      }
      this.original.set(source.text);
      this.draft.set(source.text);
      this.loaded.set(source.text);
      this.digest = source.digest;
      this.path.set(path);
    } catch (error) {
      this.toasts.showFailure(error);
    } finally {
      this.starting = false;
    }
  }

  /** Saves the draft; with close, editing ends once it is saved. */
  async save(close: boolean): Promise<void> {
    const path = this.path();
    if (path === undefined || this.saving()) {
      return;
    }
    if (!this.dirty()) {
      if (close) {
        this.stop();
      }
      return;
    }
    this.saving.set(true);
    const text = this.draft();
    try {
      const saved = await Files.SaveSource(this.workspace.mutation(), path, text, this.digest);
      this.digest = saved.digest;
      this.original.set(text);
      if (close) {
        this.stop();
      }
      await this.view.reloadInPlace(true);
    } catch (error) {
      // The draft stays, so nothing typed is lost.
      this.toasts.showFailure(error);
    } finally {
      this.saving.set(false);
    }
  }

  /** Escape: ends editing, asking first when there are unsaved changes. */
  async cancel(): Promise<void> {
    if (await this.confirmDiscard()) {
      this.stop();
    }
  }

  /** Ends editing without saving. */
  stop(): void {
    this.path.set(undefined);
    this.draft.set('');
    this.loaded.set('');
    this.original.set('');
    this.digest = '';
  }

  private async mayLeave(target: Target): Promise<boolean> {
    const path = this.path();
    if (path === undefined || (target.kind === 'file' && target.path === path)) {
      return true;
    }
    if (!(await this.confirmDiscard())) {
      return false;
    }
    this.stop();
    return true;
  }

  private async confirmDiscard(): Promise<boolean> {
    if (!this.dirty()) {
      return true;
    }
    return this.confirmations.ask({
      title: 'Discard changes?',
      message: `Your changes to ${baseName(this.path() ?? '')} are not saved.`,
      confirmLabel: 'Discard changes',
      tone: 'danger',
    });
  }
}
