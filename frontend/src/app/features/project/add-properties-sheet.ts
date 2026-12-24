import { Component, afterNextRender, inject, signal, viewChild } from '@angular/core';
import { Service as Catalog } from '@backend/features/catalog';
import { CatalogStore } from '@core/catalog-store';
import { baseName, displayPath } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { TicketSync } from '@core/ticket-sync';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { IconButton } from '@shared/icon-button';
import { ProjectForm } from './project-form';

/** The first tags and properties of a folder that has none. */
@Component({
  selector: 'app-add-properties-sheet',
  imports: [ProjectForm, IconButton],
  host: { '(document:keydown.escape)': 'onEscape($event)' },
  template: `
    <div class="veil" (click)="close()"></div>
    <aside class="sheet" role="dialog" aria-modal="true" aria-label="Add tags and properties">
      <header>
        <h2>Tags & properties</h2>
        <app-icon-button icon="close" label="Close" (pressed)="close()" />
      </header>
      <div class="body scroll">
        <p>
          {{ label }} has none yet. Saving writes a <code>_.md</code> file to
          {{ draft.folders === 1 ? 'this folder' : 'all ' + draft.folders + ' folders here' }} and
          makes it a project.
        </p>
        <app-project-form #form />
        @if (failure()) {
          <p class="error-text" role="alert">{{ failure() }}</p>
        }
      </div>
      <footer>
        <button type="button" class="button quiet" (click)="close()">Cancel</button>
        <button
          type="button"
          class="button primary"
          [disabled]="busy() || !workspace.writable()"
          (click)="save()"
        >
          Save
        </button>
      </footer>
    </aside>
  `,
  styleUrl: './sheet.css',
  styles: `
    p {
      margin: 0;
      overflow-wrap: anywhere;
    }
  `,
})
export class AddPropertiesSheet {
  private readonly ui = inject(UiStore);
  private readonly catalog = inject(CatalogStore);
  private readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  private readonly tickets = inject(TicketSync);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly form = viewChild.required<ProjectForm>('form');

  protected readonly draft = this.ui.newProperties()!;
  protected readonly label = displayPath(this.draft.folder);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);

  constructor() {
    afterNextRender(() => this.form().name.set(baseName(this.draft.folder)));
  }

  protected onEscape(event: Event): void {
    if (!event.defaultPrevented && !this.busy()) {
      event.preventDefault();
      this.close();
    }
  }

  protected close(): void {
    this.ui.newProperties.set(undefined);
  }

  protected async save(): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    try {
      const input = this.form().value();
      const summary = await Catalog.AddProperties(
        this.workspace.mutation(),
        this.draft.folder,
        input,
      );
      await this.catalog.reload();
      if (input.ticket) {
        const added = this.catalog
          .projects()
          .find((project) => project.rootPath === this.draft.folder);
        if (added) await this.tickets.sync(added.id);
      }
      void this.view.reloadInPlace(true);
      this.close();
      if (summary.complete) {
        this.toasts.show('Saved the properties of ' + this.label, 'success');
      } else {
        this.toasts.show('Saved, but some folders need a decision. Open Properties.', 'warning');
      }
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
