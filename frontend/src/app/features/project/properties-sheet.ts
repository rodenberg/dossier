import { Component, inject, signal, viewChild } from '@angular/core';
import type { Project } from '@backend/domain';
import { Service as Catalog } from '@backend/features/catalog';
import type { FolderConflict, PropertiesPreview } from '@backend/features/catalog';
import { ConfirmationStore } from '@core/confirmation-store';
import { CatalogStore } from '@core/catalog-store';
import { displayPath } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { TicketSync } from '@core/ticket-sync';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';
import { IconButton } from '@shared/icon-button';
import { ProjectForm } from './project-form';
import { LinkedRecords } from './linked-records';
import { ProjectConfluence } from './project-confluence';
import { ProjectTicket } from './project-ticket';

/**
 * Project properties, in a 380 pixel sheet on the right. Save first shows
 * the changed fields and how many folders the change reaches; the write
 * happens on the confirmation. Changing the display name leaves the folder
 * path and the first heading alone: Rename folder is a separate command.
 */
@Component({
  selector: 'app-properties-sheet',
  imports: [LinkedRecords, ProjectForm, ProjectTicket, ProjectConfluence, Icon, IconButton],
  host: { '(document:keydown.escape)': 'onEscape($event)' },
  template: `
    <div class="veil" (click)="close()"></div>
    <aside class="sheet" role="dialog" aria-modal="true" aria-label="Project properties">
      <header>
        <h2>Properties</h2>
        <app-icon-button icon="close" label="Close" (pressed)="close()" />
      </header>
      @if (project(); as current) {
        <div class="body scroll">
          @if (!workspace.writable()) {
            <p class="notice">
              <app-icon name="lock" [size]="14" /> This dossier is read-only. Properties cannot be
              changed here.
            </p>
          }
          <dl>
            <dt>Project folder</dt>
            <dd>{{ current.detached ? 'Folder is missing' : label(current.rootPath) }}</dd>
            @if (folderCount() > 0) {
              <dt class="spaced">Applies to</dt>
              <dd>{{ folderCount() === 1 ? '1 folder' : folderCount() + ' folders' }}</dd>
            }
          </dl>
          <div [hidden]="!!preview()">
            <app-project-form #form [existing]="current" />
          </div>
          @if (!preview() && workspace.writable() && !current.detached) {
            <button
              type="button"
              class="button"
              [disabled]="busy() || form.dirty()"
              (click)="homepage(current)"
            >
              Review Dataview homepage…
            </button>
            <p class="muted">
              Use saved properties to update the homepage for Obsidian.
              {{ form.dirty() ? 'Save your edits first.' : '' }}
            </p>
          }
          @if (!preview()) {
            @if (current.ticket && !current.detached) {
              <app-project-ticket [projectId]="current.id" [ticket]="current.ticket" />
            }
            @if (current.confluence && !current.detached) {
              <app-project-confluence [projectId]="current.id" [space]="current.confluence" />
            }
            <app-linked-records [projectId]="current.id" (opened)="close()" />
          }
          @if (preview()) {
            <section class="review">
              <h3>Review changes</h3>
              @if (preview()!.changes?.length) {
                <ul class="changes">
                  @for (change of preview()!.changes; track change.field) {
                    <li>
                      <strong>{{ change.label }}</strong>
                      <span class="from">{{ change.from || 'None' }}</span>
                      <app-icon name="right" [size]="11" />
                      <span>{{ change.to || 'None' }}</span>
                    </li>
                  }
                </ul>
              } @else {
                <p class="muted">
                  No field changes. Saving checks that every folder matches the project.
                </p>
              }
              <p>
                {{
                  preview()!.folderCount === 1
                    ? '1 folder file'
                    : preview()!.folderCount + ' folder files'
                }}
                will be written, out of
                {{
                  preview()!.affectedFolders === 1
                    ? '1 folder'
                    : preview()!.affectedFolders + ' folders'
                }}
                in this project. No note text changes.
              </p>
              @if (nameChanged()) {
                <p class="muted">
                  The folder keeps its name and the page keeps its heading. Use Rename on the folder
                  to change those.
                </p>
              }
              @if (preview()!.rootChanged) {
                <p class="notice">
                  <app-icon name="warningCircle" [size]="14" /> The project file changed on disk.
                  Close and reopen Properties to load it.
                </p>
              }
            </section>
          }
          @if ((preview()?.conflicts ?? conflicts()).length) {
            <section class="conflicts">
              <h3>Folders that need a decision</h3>
              @for (conflict of preview()?.conflicts ?? conflicts(); track conflict.folderPath) {
                <div class="conflict">
                  <strong>{{ label(conflict.folderPath) }}</strong>
                  <span>{{ conflict.message }}</span>
                  @if (conflict.differences?.length) {
                    <span class="muted">Differs in: {{ conflict.differences!.join(', ') }}</span>
                  }
                  @if (conflict.reason !== 'blocked') {
                    <div class="row">
                      <button
                        type="button"
                        class="button small"
                        [disabled]="busy()"
                        (click)="resolve(conflict, 'restoreInherited')"
                      >
                        Restore inherited
                      </button>
                      @if (conflict.reason === 'conflict') {
                        <button
                          type="button"
                          class="button small"
                          [disabled]="busy()"
                          (click)="resolve(conflict, 'applyToProject')"
                        >
                          Apply to project
                        </button>
                      }
                    </div>
                  }
                </div>
              }
              <button type="button" class="button small" [disabled]="busy()" (click)="retry()">
                Retry
              </button>
            </section>
          }
          @if (failure()) {
            <p class="error-text" role="alert">{{ failure() }}</p>
          }
        </div>
        <footer>
          @if (preview()) {
            <button type="button" class="button quiet" (click)="preview.set(undefined)">
              Back
            </button>
            <button
              type="button"
              class="button primary"
              [disabled]="busy() || preview()!.rootChanged"
              (click)="save()"
            >
              Save
            </button>
          } @else {
            <button type="button" class="button quiet" (click)="close()">Cancel</button>
            <button
              type="button"
              class="button primary"
              [disabled]="busy() || !workspace.writable()"
              (click)="review()"
            >
              Save…
            </button>
          }
        </footer>
      } @else {
        <div class="body">
          <p class="muted">{{ failure() || 'Loading…' }}</p>
        </div>
      }
    </aside>
    <div class="visually-hidden" aria-live="polite">{{ announcement() }}</div>
  `,
  styleUrl: './sheet.css',
  styles: `
    h3 {
      margin: 0;
      font-size: var(--text-md);
    }
    dl {
      margin: 0;
    }
    dt {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    dt.spaced {
      margin-top: 8px;
    }
    dd {
      margin: 2px 0 0;
      overflow-wrap: anywhere;
      user-select: text;
    }
    p {
      margin: 0;
    }
    .review,
    .conflicts {
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    .changes {
      display: flex;
      flex-direction: column;
      gap: 5px;
      margin: 0;
      padding: 0;
      list-style: none;
    }
    .changes li {
      display: flex;
      flex-wrap: wrap;
      gap: 5px;
      align-items: center;
      overflow-wrap: anywhere;
    }
    .changes strong {
      flex-basis: 100%;
      font-size: var(--text-sm);
      color: var(--color-secondary);
    }
    .from {
      color: var(--color-subtle);
      text-decoration: line-through;
    }
    .notice {
      display: flex;
      gap: 6px;
      padding: 6px 8px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
      font-size: var(--text-sm);
    }
    .conflict {
      display: flex;
      flex-direction: column;
      gap: 3px;
      padding: 8px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      font-size: var(--text-sm);
      overflow-wrap: anywhere;
    }
    .row {
      display: flex;
      gap: 6px;
      margin-top: 3px;
    }
  `,
})
export class PropertiesSheet {
  private readonly confirmations = inject(ConfirmationStore);
  private readonly ui = inject(UiStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly catalog = inject(CatalogStore);
  private readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  private readonly tickets = inject(TicketSync);
  private readonly form = viewChild<ProjectForm>('form');
  private readonly opener = document.activeElement as HTMLElement | null;

  protected readonly project = signal<Project | undefined>(undefined);
  protected readonly preview = signal<PropertiesPreview | undefined>(undefined);
  protected readonly conflicts = signal<FolderConflict[]>([]);
  /** The number of folders the properties reach. */
  protected readonly folderCount = signal(0);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  protected readonly announcement = signal('');
  protected readonly nameChanged = () =>
    this.preview()?.changes?.some((change) => change.field === 'project') ?? false;
  private pending: ReturnType<ProjectForm['value']> | undefined;

  constructor() {
    void this.load();
  }

  private async load(): Promise<void> {
    const identifier = this.ui.propertiesProjectId();
    if (!identifier) {
      return;
    }
    try {
      this.project.set(await Catalog.Project(identifier));
      this.conflicts.set((await Catalog.Conflicts(identifier)) ?? []);
      this.folderCount.set(await Catalog.FolderCount(identifier));
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }

  protected label(path: string): string {
    return displayPath(path);
  }

  protected onEscape(event: Event): void {
    if (!event.defaultPrevented && !this.confirmations.pending() && !this.busy()) {
      event.preventDefault();
      this.close();
    }
  }

  protected async homepage(project: Project): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    const sequence = this.workspace.sequence();
    try {
      const preview = await Catalog.PreviewHomepage(project.id);
      if (sequence !== this.workspace.sequence()) return;
      if (!preview.changes?.length) {
        this.toasts.show('The homepage already matches the project.');
        return;
      }
      const confirmed = await this.confirmations.ask({
        title: 'Update the homepage for Dataview?',
        message: 'Only ' + preview.path + ' will change. The note body and tags stay in place.',
        details: preview.changes.map(
          (change) =>
            change.field + ' · ' + (change.from || 'Unset') + ' → ' + (change.to || 'Remove'),
        ),
        confirmLabel: 'Update homepage',
        tone: 'primary',
      });
      if (!confirmed || sequence !== this.workspace.sequence()) return;
      await Catalog.UpdateHomepage(
        this.workspace.mutation(preview.revision),
        project.id,
        preview.token,
      );
      void this.view.reloadInPlace(true);
      this.toasts.show('Updated ' + preview.path, 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected close(): void {
    this.ui.propertiesProjectId.set(undefined);
    this.opener?.focus();
  }

  /** Save first previews the changed fields and the propagation scope. */
  protected async review(): Promise<void> {
    const project = this.project();
    const form = this.form();
    if (!project || !form) {
      return;
    }
    this.failure.set('');
    this.busy.set(true);
    try {
      this.pending = form.value();
      this.preview.set(await Catalog.PreviewProperties(project.id, this.pending));
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async save(): Promise<void> {
    const project = this.project();
    if (!project || !this.pending) {
      return;
    }
    this.busy.set(true);
    this.failure.set('');
    try {
      const summary = await Catalog.SaveProperties(
        this.workspace.mutation(project.revision),
        project.id,
        this.pending,
      );
      // A changed ticket is read, or the details of the old one removed.
      if (this.pending.ticket !== project.ticket || this.pending.entityId !== project.entity?.id) {
        await this.tickets.sync(project.id);
      }
      await this.catalog.reload();
      void this.view.reloadInPlace(true);
      const written = summary.created + summary.rewritten;
      const message = `Saved. ${written === 1 ? '1 folder file' : written + ' folder files'} updated.`;
      this.announcement.set(message);
      if (summary.complete) {
        this.toasts.show(message, 'success');
        this.close();
        return;
      }
      // Never reported as success while a folder still differs.
      this.toasts.show('Saved, but some folders need a decision.', 'warning');
      this.preview.set(undefined);
      this.conflicts.set(summary.conflicts ?? []);
      this.project.set(await Catalog.Project(project.id));
      this.form()?.load(this.project());
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async resolve(
    conflict: FolderConflict,
    choice: 'restoreInherited' | 'applyToProject',
  ): Promise<void> {
    const project = this.project();
    if (!project) {
      return;
    }
    this.busy.set(true);
    try {
      const summary = await Catalog.ResolveConflict(
        this.workspace.mutation(),
        conflict.folderPath,
        choice,
      );
      this.conflicts.set(summary.conflicts ?? []);
      await this.catalog.reload();
      this.project.set(await Catalog.Project(project.id));
      this.form()?.load(this.project());
      this.preview.set(undefined);
      void this.view.reloadInPlace();
      this.toasts.show(
        summary.complete
          ? 'Every folder matches the project.'
          : 'Some folders still need a decision.',
        summary.complete ? 'success' : 'warning',
      );
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async retry(): Promise<void> {
    const project = this.project();
    if (!project) {
      return;
    }
    this.busy.set(true);
    try {
      const summary = await Catalog.RetryPropagation(this.workspace.mutation(), project.id);
      this.conflicts.set(summary.conflicts ?? []);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
