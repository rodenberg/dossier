import { Component, computed, inject, signal } from '@angular/core';
import { Service as Indexing } from '@backend/features/indexing';
import { Service as Sandbox } from '@backend/features/sandbox';
import { Service as Settings } from '@backend/features/settings';
import type { Files } from '@backend/features/settings';
import { Service as Workspace } from '@backend/features/workspace';
import type { RulesPreview } from '@backend/features/workspace';
import { ConfirmationStore } from '@core/confirmation-store';
import { IndexStore } from '@core/index-store';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { formatMoment } from '@features/shell/scan-details';
import { Icon } from '@shared/icon';
import { Toggle } from '@shared/toggle';

/**
 * Files and indexing: ignore patterns, the automation switches and the
 * index. Patterns are saved only after their effect was shown; a switch
 * that would start existing work shows how much first.
 */
@Component({
  selector: 'app-files-settings',
  imports: [Icon, Toggle],
  template: `
    <h3>Hidden files</h3>
    <div class="card block">
      <div>
        <label class="title" for="ignore-patterns">Ignore patterns</label>
        <p class="hint">
          One pattern per line. Changes apply to navigation, search and automation.
        </p>
      </div>
      <textarea
        id="ignore-patterns"
        class="field"
        rows="7"
        spellcheck="false"
        [disabled]="!workspace.writable()"
        [value]="patterns()"
        (input)="patterns.set($any($event.target).value); preview.set(undefined)"
      ></textarea>
      @if (preview(); as found) {
        @for (problem of found.problems; track problem.line) {
          <p class="error-text" role="alert">Line {{ problem.line }}: {{ problem.message }}</p>
        }
        @for (blocked of found.blocked; track blocked) {
          <p class="error-text" role="alert">
            These patterns would hide "{{ blocked }}", which the dossier needs.
          </p>
        }
        @if (found.valid) {
          <div class="notice">
            <app-icon name="info" [size]="14" />
            <div>
              <p>
                {{ found.newlyHidden === 1 ? '1 file' : found.newlyHidden + ' files' }} and
                {{ found.hiddenFolders === 1 ? '1 folder' : found.hiddenFolders + ' folders' }} will
                be hidden.
                @if (found.removed > 0) {
                  Files of the
                  {{
                    found.removed === 1 ? 'removed pattern' : found.removed + ' removed patterns'
                  }}
                  come back after a rescan.
                }
                Nothing is deleted on disk.
              </p>
              @for (example of found.examples; track example) {
                <p class="hint">{{ example }}</p>
              }
            </div>
          </div>
        }
      }
      <div class="row">
        <span class="hint grow"
          ><app-icon name="lock" [size]="12" /> Internal database and metadata files are always
          hidden.</span
        >
        @if (preview()?.valid) {
          <button type="button" class="button primary" [disabled]="busy()" (click)="save()">
            Save patterns
          </button>
        } @else {
          <button
            type="button"
            class="button"
            [disabled]="busy() || !workspace.writable()"
            (click)="review()"
          >
            Review changes
          </button>
        }
      </div>
    </div>

    <h3>Root folder</h3>
    <div class="card block">
      <div>
        <label class="title" for="allowed-root">Allowed at the root</label>
        <p class="hint">
          One file or folder name per line. Anything else at the root is moved to the sandbox, and
          removed to the Trash after 90 days there. The sandbox, projects, inbox and capture folders
          and agents.md are always allowed.
        </p>
      </div>
      <textarea
        id="allowed-root"
        class="field"
        rows="6"
        spellcheck="false"
        [disabled]="!workspace.writable()"
        [value]="allowed()"
        (input)="allowed.set($any($event.target).value)"
      ></textarea>
      <div class="row">
        <span class="grow"></span>
        <button
          type="button"
          class="button"
          [disabled]="!workspace.writable()"
          (click)="saveAllowed()"
        >
          Save list
        </button>
      </div>
    </div>

    <h3>Automation</h3>
    <div class="card">
      <div class="line">
        <span class="title">Create Markdown for PDFs without a matching note</span>
        <app-toggle
          label="Create Markdown for PDFs without a matching note"
          [checked]="files().pdfMarkdown"
          [disabled]="!workspace.writable()"
          (changed)="setAutomation('pdfMarkdown', $event)"
        />
      </div>
      <div class="line">
        <span class="title">Automatically file inbox items with an exact project match</span>
        <app-toggle
          label="Automatically file inbox items with an exact project match"
          [checked]="files().autoFile"
          [disabled]="!workspace.writable()"
          (changed)="setAutomation('autoFile', $event)"
        />
      </div>
    </div>

    <h3>File index</h3>
    <div class="card">
      <div class="line">
        <div class="text">
          <span class="title">{{ scanTitle() }}</span>
          <span class="hint">{{ scanCounts() }}</span>
        </div>
        @if (index.status()?.state === 'scanning') {
          <button type="button" class="button" (click)="cancel()">Cancel</button>
        } @else {
          <button type="button" class="button primary" (click)="reindex()">
            <app-icon name="refresh" [size]="14" /> Re-index
          </button>
          <button
            type="button"
            class="button"
            title="Empty index.db and build it again from your files"
            (click)="rebuild()"
          >
            Rebuild index
          </button>
        }
      </div>
      <div class="line">
        <div class="text">
          <label class="title" for="index-interval">Check for changes every (minutes)</label>
          <span class="hint">
            Reads new and changed files and drops deleted ones. 0 turns the timer off.
          </span>
        </div>
        <input
          id="index-interval"
          class="field interval"
          type="number"
          min="0"
          max="1440"
          [value]="interval()"
          (change)="setInterval($any($event.target).value)"
        />
      </div>
    </div>
    @if (failure()) {
      <p class="error-text" role="alert">{{ failure() }}</p>
    }
  `,
  styleUrl: './settings-card.css',
  styles: `
    .interval {
      width: 90px;
    }
  `,
})
export class FilesSettings {
  protected readonly workspace = inject(WorkspaceStore);
  protected readonly index = inject(IndexStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);

  protected readonly files = signal<Files>({
    patterns: '',
    pdfMarkdown: true,
    autoFile: true,
  });
  protected readonly patterns = signal('');
  protected readonly preview = signal<RulesPreview | undefined>(undefined);
  protected readonly busy = signal(false);
  protected readonly failure = signal('');

  protected readonly scanTitle = computed(() => {
    const status = this.index.status();
    if (!status) {
      return 'No scan yet';
    }
    if (status.state === 'scanning') {
      return 'Scanning…';
    }
    const ended = formatMoment(status.endedAt);
    if (!ended) {
      return 'No scan has finished yet';
    }
    return status.partial
      ? `Last scan stopped at ${ended}, incomplete`
      : `Last scan completed at ${ended}`;
  });

  protected readonly scanCounts = computed(() => {
    const status = this.index.status();
    if (!status) {
      return '';
    }
    return `${status.scanned.toLocaleString()} files checked / ${status.added} added / ${status.changed} updated / ${status.removed} removed`;
  });

  protected readonly interval = signal(15);
  protected readonly allowed = signal('');

  protected async saveAllowed(): Promise<void> {
    this.failure.set('');
    try {
      await Sandbox.SetAllowed(this.workspace.mutation().workspaceId, this.allowed().split('\n'));
      await this.loadAllowed();
      this.toasts.show('Saved the allowed list', 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }

  private async loadAllowed(): Promise<void> {
    this.allowed.set(((await Sandbox.Allowed()) ?? []).join('\n'));
  }

  protected async setInterval(value: string): Promise<void> {
    this.failure.set('');
    try {
      await Indexing.SetInterval(value.trim() === '' ? -1 : Math.round(Number(value)));
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
    this.interval.set(await Indexing.Interval());
  }

  constructor() {
    void this.loadAllowed();
    void Indexing.Interval().then((minutes) => this.interval.set(minutes));
    void this.load();
    void this.index.reload();
  }

  private async load(): Promise<void> {
    const files = await Settings.Files();
    this.files.set(files);
    this.patterns.set(files.patterns);
  }

  /** Shows the affected counts before the patterns can be saved. */
  protected async review(): Promise<void> {
    this.busy.set(true);
    try {
      this.preview.set(await Workspace.PreviewRules(this.patterns()));
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async save(): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    try {
      await Workspace.UpdateRules(this.workspace.mutation(), this.patterns());
      this.preview.set(undefined);
      await this.load();
      this.toasts.show('Ignore patterns saved. The dossier is being rescanned.', 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  /** Turning a switch on shows the existing work it concerns first. */
  protected async setAutomation(key: 'pdfMarkdown' | 'autoFile', enabled: boolean): Promise<void> {
    try {
      if (enabled) {
        const preview = await Settings.PreviewAutomation(key, true);
        if (preview.backlog > 0 && key === 'pdfMarkdown') {
          const confirmed = await this.confirmations.ask({
            title: 'Create notes for existing PDFs?',
            message: preview.message,
            confirmLabel: 'Turn on',
            tone: 'primary',
          });
          if (!confirmed) {
            return;
          }
        } else if (preview.message) {
          this.toasts.show(preview.message);
        }
      }
      this.files.set(await Settings.SetAutomation(this.workspace.mutation(), key, enabled));
    } catch (error) {
      // The control shows the last saved value again.
      this.toasts.showFailure(error);
      await this.load();
    }
  }

  protected async reindex(): Promise<void> {
    try {
      await Indexing.StartScan();
      await this.index.reload();
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async rebuild(): Promise<void> {
    try {
      await Indexing.Regenerate();
      await this.index.reload();
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async cancel(): Promise<void> {
    await Indexing.CancelScan();
    await this.index.reload();
  }
}
