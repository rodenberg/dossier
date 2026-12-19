import { Component, computed, inject, signal } from '@angular/core';
import { Service as PDFConversion, type Pair } from '@backend/features/pdfconversion';
import type { Activity } from '@backend/shared/journal';
import { Service as Indexing } from '@backend/features/indexing';
import { Service as Intake } from '@backend/features/intake';
import type { Status as IntakeStatus } from '@backend/features/intake';
import { Service as Workspace } from '@backend/features/workspace';
import { Service as Files } from '@backend/features/files';
import { ConfirmationStore } from '@core/confirmation-store';
import { IndexStore } from '@core/index-store';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';

/** Formats a time of day, or a date when it is not today. */
export function formatMoment(value: string | Date | null | undefined): string {
  if (!value) {
    return '';
  }
  const moment = new Date(value);
  if (Number.isNaN(moment.getTime()) || moment.getFullYear() < 2000) {
    return '';
  }
  const today = new Date().toDateString() === moment.toDateString();
  return today
    ? moment.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
    : moment.toLocaleString([], {
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
      });
}

/**
 * The details behind the index state of the footer: the last result with
 * its counts, pending work, failures with Retry, and Re-index. A partial
 * scan is never labelled complete.
 */
@Component({
  selector: 'app-scan-details',
  imports: [Icon],
  template: `
    <div class="veil" (mousedown)="ui.scanDetailsOpen.set(false)"></div>
    <section class="panel" role="dialog" aria-label="Index details">
      <header>
        <h3>{{ index.label() }}</h3>
        <span class="muted">{{ summary() }}</span>
      </header>
      @if (index.status(); as status) {
        @if (status.message) {
          <p class="notice"><app-icon name="warningCircle" [size]="14" /> {{ status.message }}</p>
        }
        <dl>
          <div>
            <dt>Scanned</dt>
            <dd>{{ status.scanned }}</dd>
          </div>
          <div>
            <dt>Added</dt>
            <dd>{{ status.added }}</dd>
          </div>
          <div>
            <dt>Content changed</dt>
            <dd>{{ status.changed }}</dd>
          </div>
          <div>
            <dt>Metadata only</dt>
            <dd>{{ status.metadataOnly }}</dd>
          </div>
          <div>
            <dt>Removed from index</dt>
            <dd>{{ status.removed }}</dd>
          </div>
          <div>
            <dt>Unchanged</dt>
            <dd>{{ status.unchanged }}</dd>
          </div>
          <div>
            <dt>Unavailable</dt>
            <dd>{{ status.unavailable }}</dd>
          </div>
          <div>
            <dt>Failed</dt>
            <dd>{{ status.failed }}</dd>
          </div>
          <div>
            <dt>PDFs pending</dt>
            <dd>{{ status.pdfsPending }}</dd>
          </div>
        </dl>
        @if (status.failures?.length) {
          <ul class="failures">
            @for (failure of status.failures; track failure.path) {
              <li>
                <span class="path">{{ failure.path || 'Dossier root' }}</span>
                <span class="muted">{{ failure.message }}</span>
                <button type="button" class="button small quiet" (click)="reveal(failure.path)">
                  Reveal
                </button>
              </li>
            }
          </ul>
        }
      }
      @if (intake(); as inbox) {
        @if (inbox.blocked > 0 || inbox.waiting > 0) {
          <p class="notice">
            <app-icon name="tray" [size]="14" />
            {{ inboxLine(inbox.waiting, inbox.blocked) }}
          </p>
        }
      }
      @if (publication().state === 'pending' || publication().state === 'paused') {
        <p class="notice">
          <app-icon name="database" [size]="14" />
          {{ publication().message || 'Changes saved locally. Dossier database update pending.' }}
        </p>
        <div class="actions">
          @if (publication().state === 'paused') {
            <button type="button" class="button small" (click)="resolve('keepLocal')">
              Keep this Mac's version
            </button>
            <button type="button" class="button small" (click)="resolve('useFolder')">
              Use the folder's version
            </button>
          } @else {
            <button type="button" class="button small" (click)="publish()">Retry now</button>
          }
        </div>
      }
      @if (failures().length) {
        <h3>PDFs that need attention</h3>
        <ul class="failures">
          @for (pair of failures(); track pair.pdfPath) {
            <li>
              <span class="path" [title]="pair.pdfPath">{{ pair.pdfPath }}</span>
              <span class="muted">{{ pair.message }}</span>
              <button type="button" class="button small" [disabled]="retrying() !== '' || !workspace.writable()" (click)="retry(pair)">
                {{ retrying() === pair.pdfPath ? 'Converting…' : 'Retry' }}
              </button>
            </li>
          }
        </ul>
      }
      @if (activity().length) {
        <details>
          <summary>Recent activity</summary>
          @for (entry of activity(); track $index) {
            <p><span class="muted">{{ moment(entry.at) }}</span> {{ entry.message }}</p>
          }
        </details>
      }
      <footer>
        @if (index.status()?.state === 'scanning') {
          <button type="button" class="button small" (click)="cancel()">Cancel scan</button>
        } @else {
          @if (index.status()?.partial || index.status()?.failed) {
            <button type="button" class="button small" (click)="reindex()">Retry</button>
          }
          <button type="button" class="button small primary" (click)="reindex()">
            <app-icon name="refresh" [size]="12" /> Re-index
          </button>
        }
      </footer>
    </section>
  `,
  styles: `
    .veil {
      position: fixed;
      inset: 0;
      z-index: 60;
    }
    .panel {
      position: fixed;
      left: 10px;
      bottom: 44px;
      z-index: 61;
      display: flex;
      flex-direction: column;
      gap: 10px;
      width: 272px;
      max-height: 70vh;
      padding: 12px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
    }
    header {
      display: flex;
      flex-direction: column;
      gap: 2px;
    }
    h3 {
      margin: 0;
      font-size: var(--text-lg);
    }
    dl {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: 3px 12px;
      margin: 0;
    }
    dl div {
      display: flex;
      justify-content: space-between;
      gap: 6px;
    }
    dt {
      color: var(--color-secondary);
    }
    dd {
      margin: 0;
      font-weight: 600;
    }
    .notice {
      display: flex;
      gap: 6px;
      margin: 0;
      padding: 6px 8px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
      font-size: var(--text-sm);
    }
    .failures {
      display: flex;
      flex-direction: column;
      gap: 5px;
      margin: 0;
      padding: 0;
      list-style: none;
      font-size: var(--text-sm);
    }
    .failures li {
      display: grid;
      grid-template-columns: 1fr auto;
      gap: 0 6px;
      align-items: center;
    }
    .path {
      overflow: hidden;
      font-weight: 600;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .failures .muted {
      grid-column: 1;
    }
    .failures button {
      grid-row: 1 / span 2;
      grid-column: 2;
    }
    details { overflow-wrap:anywhere; font-size:var(--text-sm); }
    summary { cursor:pointer; font-weight:600; }
    .actions,
    footer {
      display: flex;
      flex-wrap: wrap;
      justify-content: flex-end;
      gap: 6px;
    }
  `,
  host: { '(document:keydown.escape)': 'ui.scanDetailsOpen.set(false)' },
})
export class ScanDetails {
  protected readonly ui = inject(UiStore);
  protected readonly index = inject(IndexStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);
  protected readonly publication = computed(() => this.workspace.state().publication);
  /** Inbox files still being written, and ones that cannot be read. */
  protected readonly intake = signal<IntakeStatus | undefined>(undefined);

  protected readonly failures = signal<Pair[]>([]);
  protected readonly retrying = signal('');
  protected readonly activity = signal<Activity[]>([]);
  protected readonly moment = formatMoment;

  private async refresh(): Promise<void> {
    const sequence = this.workspace.sequence();
    try {
      const [status, failures, activity] = await Promise.all([Intake.Status(), PDFConversion.Failures(), Indexing.Activity()]);
      if (this.workspace.sequence() !== sequence) return;
      this.intake.set(status);
      this.failures.set(failures ?? []);
      this.activity.set(activity ?? []);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async retry(pair: Pair): Promise<void> {
    if (this.retrying()) return;
    this.retrying.set(pair.pdfPath);
    try {
      const result = await PDFConversion.Convert(this.workspace.mutation(), pair.pdfPath);
      this.toasts.show(result.message, result.partial ? 'warning' : result.created ? 'success' : 'information');
    } catch (error) {
      this.toasts.showFailure(error);
    } finally {
      this.retrying.set('');
      void this.refresh();
      void this.index.reload();
    }
  }

  constructor() {
    void this.refresh();
    void this.index.reload();
  }

  protected inboxLine(waiting: number, blocked: number): string {
    const parts: string[] = [];
    if (waiting > 0) {
      parts.push(
        waiting === 1
          ? '1 inbox file is still arriving'
          : `${waiting} inbox files are still arriving`,
      );
    }
    if (blocked > 0) {
      parts.push(
        blocked === 1
          ? '1 inbox file is online-only or unreadable and waits'
          : `${blocked} inbox files are online-only or unreadable and wait`,
      );
    }
    return parts.join('. ') + '.';
  }

  protected readonly summary = computed(() => {
    const status = this.index.status();
    if (!status) {
      return '';
    }
    if (status.state === 'scanning') {
      return `${status.scanned} files checked so far`;
    }
    const ended = formatMoment(status.endedAt);
    if (!ended) {
      return 'No scan has finished yet';
    }
    return status.partial
      ? `Last scan stopped at ${ended}, incomplete`
      : `Last scan completed at ${ended}`;
  });

  protected async reindex(): Promise<void> {
    try {
      await Indexing.StartScan();
      await this.index.reload();
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async cancel(): Promise<void> {
    await Indexing.CancelScan();
    await this.index.reload();
  }

  protected reveal(path: string): void {
    void Files.Reveal(path).catch((error) => this.toasts.showFailure(error));
  }

  protected async publish(): Promise<void> {
    try {
      await Workspace.PublishSnapshot();
      await this.workspace.refresh();
    } catch (error) {
      this.toasts.showFailure(error);
      await this.workspace.refresh();
    }
  }

  protected async resolve(choice: 'keepLocal' | 'useFolder'): Promise<void> {
    const keep = choice === 'keepLocal';
    const confirmed = await this.confirmations.ask({
      title: keep ? "Keep this Mac's version?" : "Use the folder's version?",
      message: keep
        ? 'The dossier database in the folder is replaced by the one on this Mac. The folder version is kept as a local backup.'
        : 'This Mac takes the dossier database from the folder. Its own version is kept as a local backup.',
      confirmLabel: keep ? "Keep this Mac's version" : "Use the folder's version",
      tone: 'primary',
    });
    if (!confirmed) {
      return;
    }
    try {
      await Workspace.ResolvePublication(this.workspace.mutation(), choice);
      await this.workspace.refresh();
      this.toasts.show('The dossier database is up to date', 'success');
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
