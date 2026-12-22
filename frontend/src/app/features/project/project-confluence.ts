import { Component, inject, input, signal } from '@angular/core';
import { Service as Confluence } from '@backend/features/confluence';
import type { Pulled } from '@backend/features/confluence';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';

/** Pulls the pages of a project's Confluence space. */
@Component({
  selector: 'app-project-confluence',
  template: `
    <h4>Confluence space {{ space() }}</h4>
    @if (result(); as pulled) {
      <p class="muted">
        {{ pulled.created }} new, {{ pulled.updated }} updated, {{ pulled.unchanged }} unchanged, in
        {{ pulled.folder }}.
      </p>
      @if (pulled.conflicts?.length) {
        <p class="error-text">
          Left alone, because they changed both here and in Confluence:
          {{ pulled.conflicts!.join(', ') }}
        </p>
      }
    }
    <button
      type="button"
      class="button small"
      [disabled]="busy() || !workspace.writable()"
      (click)="pull()"
    >
      {{ busy() ? 'Pulling…' : 'Pull pages' }}
    </button>
  `,
  styles: `
    h4 {
      margin: 16px 0 6px;
    }
    p {
      margin: 0 0 6px;
    }
  `,
})
export class ProjectConfluence {
  readonly projectId = input.required<string>();
  readonly space = input.required<string>();
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  protected readonly result = signal<Pulled | undefined>(undefined);
  protected readonly busy = signal(false);

  protected async pull(): Promise<void> {
    this.busy.set(true);
    try {
      this.result.set(await Confluence.Pull(this.workspace.mutation(), this.projectId()));
    } catch (error) {
      this.toasts.showFailure(error);
    }
    this.busy.set(false);
  }
}
