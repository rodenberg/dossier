import { Component, computed, effect, inject, signal, viewChild } from '@angular/core';
import { Service as Catalog } from '@backend/features/catalog';
import type { NameCheck } from '@backend/features/catalog';
import { ConfirmationStore } from '@core/confirmation-store';
import { displayPath } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { TicketSync } from '@core/ticket-sync';
import { ToastStore } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { DialogFrame } from '@shared/dialog-frame';
import { ProjectForm } from './project-form';

const CHECK_DELAY_MILLISECONDS = 150;

/**
 * New project. It always targets the configured projects folder, whatever
 * is selected in the tree, and shows the final path as the name is typed.
 * The name is never turned into a slug. Typing only the name is enough
 * when the defaults fit.
 */
@Component({
  selector: 'app-new-project-dialog',
  imports: [DialogFrame, ProjectForm],
  template: `
    <app-dialog-frame title="New project" [width]="520" (closed)="close()">
      <app-project-form #form [nameProblem]="nameProblem()" />
      <div class="preview">
        <p class="path">
          @for (segment of segments(); track $index; let last = $last) {
            <span [class.strong]="$index === segments().length - 2">{{ segment }}</span>
            @if (!last) {
              <span class="separator">/</span>
            }
          }
        </p>
        @if (form.name().trim()) {
          <p class="muted">The first page will start with "{{ form.name().trim() }}".</p>
        }
      </div>
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <ng-container dialog-footer>
        <button type="button" class="button quiet" (click)="close()">Cancel</button>
        <button
          type="button"
          class="button primary"
          [disabled]="busy() || !check()?.valid"
          (click)="create()"
        >
          Create project
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
    }
    .preview {
      display: flex;
      flex-direction: column;
      gap: 5px;
      padding-top: var(--space-4);
      border-top: 1px solid var(--color-border);
    }
    .path {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
      color: var(--color-secondary);
      overflow-wrap: anywhere;
    }
    .strong {
      color: var(--color-ink-strong);
      font-weight: 600;
    }
    .separator {
      color: var(--color-subtle);
    }
  `,
})
export class NewProjectDialog {
  private readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly view = inject(ViewStore);
  private readonly tree = inject(TreeStore);
  private readonly toasts = inject(ToastStore);
  private readonly tickets = inject(TicketSync);
  private readonly confirmations = inject(ConfirmationStore);
  private readonly form = viewChild.required<ProjectForm>('form');

  protected readonly check = signal<NameCheck | undefined>(undefined);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  private timer: ReturnType<typeof setTimeout> | undefined;

  /** The problem shows once something was typed. */
  protected readonly nameProblem = computed(() => {
    const check = this.check();
    return check && !check.valid && this.form().name().trim() !== '' ? check.message : '';
  });

  protected readonly segments = computed(() => {
    const check = this.check();
    const path =
      check?.homepagePath ||
      (check?.folderPath
        ? check.folderPath + '/…/index.md'
        : this.workspace.state().paths.projects + '/…/index.md');
    return displayPath(path).split(' / ');
  });

  constructor() {
    // The final path follows the name as it is typed.
    effect(() => {
      const name = this.form().name();
      clearTimeout(this.timer);
      this.timer = setTimeout(() => {
        void Catalog.CheckProjectName(name).then((check) => {
          if (this.form().name() === name) {
            this.check.set(check);
          }
        });
      }, CHECK_DELAY_MILLISECONDS);
    });
  }

  /** A clean form closes at once; a dirty one asks before it is discarded. */
  protected async close(): Promise<void> {
    if (this.form().dirty() && !this.busy()) {
      const discard = await this.confirmations.ask({
        title: 'Discard this project?',
        message: 'What you typed will be lost.',
        confirmLabel: 'Discard',
        tone: 'danger',
      });
      if (!discard) {
        return;
      }
    }
    this.ui.newProjectOpen.set(false);
  }

  /** Double submission is prevented; the values stay on failure. */
  protected async create(): Promise<void> {
    if (this.busy()) {
      return;
    }
    this.busy.set(true);
    this.failure.set('');
    try {
      const input = this.form().value();
      const created = await Catalog.CreateProject(this.workspace.mutation(), input);
      if (input.ticket) {
        await this.tickets.sync(created.project.id);
      }
      this.ui.newProjectOpen.set(false);
      await this.tree.refresh([this.workspace.state().paths.projects]);
      // The new project is expanded, selected and its page shown.
      await this.view.openFolder(created.folderPath);
      this.toasts.show('Created project ' + created.project.displayName, 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
