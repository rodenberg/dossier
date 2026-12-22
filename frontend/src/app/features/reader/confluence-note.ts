import { Component, effect, inject, input, signal, untracked } from '@angular/core';
import { Service as Confluence } from '@backend/features/confluence';
import type { Note } from '@backend/features/confluence';
import type { Preview } from '@backend/features/navigation';
import { ConfirmationStore } from '@core/confirmation-store';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';

/** The band above a note pulled from Confluence, with its way back. */
@Component({
  selector: 'app-confluence-note',
  template: `
    @if (note()?.pulled) {
      <div class="band" role="note">
        @if (!note()!.editable) {
          <span>From Confluence. Read-only there: it has formatting Markdown cannot keep.</span>
        } @else if (note()!.edited) {
          <span>From Confluence, with changes of yours.</span>
          <button
            type="button"
            class="button small"
            [disabled]="busy() || !workspace.writable()"
            (click)="push()"
          >
            {{ busy() ? 'Updating…' : 'Update in Confluence' }}
          </button>
        } @else {
          <span>From Confluence.</span>
        }
      </div>
    }
  `,
  styles: `
    .band {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 6px 16px 6px 26px;
      border-bottom: 1px solid var(--color-border);
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    span {
      flex: 1;
    }
  `,
})
export class ConfluenceNote {
  readonly preview = input.required<Preview>();
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);
  protected readonly note = signal<Note | undefined>(undefined);
  protected readonly busy = signal(false);

  constructor() {
    effect(() => {
      const preview = this.preview();
      untracked(() => void this.load(preview.path));
    });
  }

  private async load(path: string): Promise<void> {
    const note = await Confluence.Note(path).catch(() => undefined);
    if (this.preview().path === path) {
      this.note.set(note);
    }
  }

  protected async push(): Promise<void> {
    const path = this.preview().path;
    const confirmed = await this.confirmations.ask({
      title: 'Update the page in Confluence?',
      message: 'Everyone who reads the page will see the text of this note.',
      confirmLabel: 'Update',
      tone: 'primary',
    });
    if (!confirmed) {
      return;
    }
    this.busy.set(true);
    try {
      await Confluence.Push(this.workspace.mutation(), path);
      this.toasts.show('Updated the page in Confluence', 'success');
      await this.load(path);
    } catch (error) {
      this.toasts.showFailure(error);
    }
    this.busy.set(false);
  }
}
