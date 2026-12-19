import { Component, computed, inject, signal } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import { displayPath } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Autofocus } from '@shared/autofocus';
import { DialogFrame } from '@shared/dialog-frame';

/**
 * New note: it shows the target path, takes a title, appends ".md" once
 * and writes a matching first heading. An existing note is never replaced.
 */
@Component({
  selector: 'app-new-note-dialog',
  imports: [DialogFrame, Autofocus],
  template: `
    <app-dialog-frame title="New note" [width]="400" (closed)="close()">
      <div>
        <label class="label" for="note-title">Title</label>
        <input
          id="note-title"
          class="field"
          autofocus
          [class.invalid]="failure()"
          [value]="title()"
          (input)="title.set($any($event.target).value); failure.set('')"
          (keydown.enter)="create()"
        />
      </div>
      <p class="muted path">
        {{ folderLabel() }} / <strong>{{ fileName() }}</strong>
      </p>
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <ng-container dialog-footer>
        <button type="button" class="button quiet" (click)="close()">Cancel</button>
        <button
          type="button"
          class="button primary"
          [disabled]="busy() || !title().trim()"
          (click)="create()"
        >
          Create note
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
    }
    .path {
      overflow-wrap: anywhere;
    }
    strong {
      color: var(--color-ink-strong);
    }
  `,
})
export class NewNoteDialog {
  private readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly view = inject(ViewStore);
  private readonly tree = inject(TreeStore);
  private readonly toasts = inject(ToastStore);

  protected readonly title = signal('');
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  private readonly folder = this.ui.newNoteFolder() ?? '';
  protected readonly folderLabel = computed(() => displayPath(this.folder));
  /** ".md" is appended once, whatever was typed. */
  protected readonly fileName = computed(() => {
    const title = this.title().trim();
    if (title === '') {
      return 'Untitled.md';
    }
    return /\.(md|markdown)$/i.test(title) ? title : title + '.md';
  });

  protected close(): void {
    this.ui.newNoteFolder.set(undefined);
  }

  /** A double submission is ignored; the values stay on failure. */
  protected async create(): Promise<void> {
    if (this.busy() || !this.title().trim()) {
      return;
    }
    this.busy.set(true);
    try {
      const created = await Files.CreateNote(this.workspace.mutation(), this.folder, this.title());
      this.close();
      await this.tree.refresh([this.folder]);
      await this.view.openFile(created.path);
      this.toasts.show('Created ' + created.name, 'success', [
        {
          label: 'Edit externally',
          run: () =>
            void Files.EditExternally(created.path).catch((error) =>
              this.toasts.showFailure(error),
            ),
        },
      ]);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
