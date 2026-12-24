import { Component, inject, signal } from '@angular/core';
import { Service as Catalog } from '@backend/features/catalog';
import type { Duplicate } from '@backend/features/catalog';
import { Service as Files } from '@backend/features/files';
import { Service as Workspace } from '@backend/features/workspace';
import type { Backup, PathsPreview } from '@backend/features/workspace';
import { ConfirmationStore } from '@core/confirmation-store';
import { formatSize } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { WorkspaceStore } from '@core/workspace-store';
import { formatMoment } from '@features/shell/scan-details';
import { Icon } from '@shared/icon';
import { Toggle } from '@shared/toggle';

/**
 * General: the dossier folder, the mapped folders and the editor. A path
 * change is previewed first; changing a mapping never moves a folder.
 */
@Component({
  selector: 'app-general-settings',
  imports: [Icon, Toggle],
  template: `
    <h3>Dossier</h3>
    <div class="card">
      <div class="line">
        <div class="text">
          <span class="title">Dossier folder</span>
          <span class="hint">{{ workspace.state().root }}</span>
        </div>
        <button type="button" class="button" (click)="change()">Change…</button>
      </div>
      @if (workspace.state().mode === 'readOnly') {
        <div class="line">
          <span class="hint"
            ><app-icon name="lock" [size]="12" /> {{ workspace.state().readOnlyReason }}</span
          >
        </div>
      }
    </div>

    <h3>Folders</h3>
    <div class="card block">
      <div>
        <label class="label" for="settings-projects">Projects folder</label>
        <input
          id="settings-projects"
          class="field"
          [disabled]="!workspace.writable()"
          [value]="projects()"
          (input)="projects.set($any($event.target).value); review()"
        />
        @if (preview()?.projects?.problem) {
          <p class="error-text">{{ preview()!.projects.problem }}</p>
        }
      </div>
      <div>
        <label class="label" for="settings-inbox">Inbox folder</label>
        <input
          id="settings-inbox"
          class="field"
          [disabled]="!workspace.writable()"
          [value]="inbox()"
          (input)="inbox.set($any($event.target).value); review()"
        />
        @if (preview()?.inbox?.problem) {
          <p class="error-text">{{ preview()!.inbox.problem }}</p>
        }
      </div>
      <div class="row">
        <app-toggle
          label="Central meetings folder"
          [checked]="meetingsOn()"
          [disabled]="!workspace.writable()"
          (changed)="meetingsOn.set($event); review()"
        />
        <span class="grow">Route dated meetings to a central folder, by year and month</span>
      </div>
      @if (meetingsOn()) {
        <div>
          <label class="label" for="settings-meetings">Meetings folder</label>
          <input
            id="settings-meetings"
            class="field"
            [value]="meetings()"
            (input)="meetings.set($any($event.target).value); review()"
          />
          @if (preview()?.meetings?.problem) {
            <p class="error-text">{{ preview()!.meetings.problem }}</p>
          }
        </div>
      }
      <div class="row">
        <span class="hint grow">Changing a mapping never moves existing folders or files.</span>
        <button
          type="button"
          class="button primary"
          [disabled]="!dirty() || busy() || preview()?.valid === false"
          (click)="savePaths()"
        >
          Save folders
        </button>
      </div>
    </div>

    <h3>Editing</h3>
    <div class="card">
      <div class="line">
        <div class="text">
          <span class="title">Default editor</span>
          <span class="hint">Edit externally opens notes in this app.</span>
        </div>
        <select
          class="field editor"
          aria-label="Default editor"
          (change)="setEditor($any($event.target).value)"
        >
          <option value="system" [selected]="editor() === 'system'">System</option>
          <option value="obsidian" [selected]="editor() === 'obsidian'">Obsidian</option>
        </select>
      </div>
    </div>

    @if (duplicates().length) {
      <h3>Copied projects</h3>
      <div class="card">
        @for (duplicate of duplicates(); track duplicate.folderPath) {
          <div class="line">
            <div class="text">
              <span class="title">{{ duplicate.folderPath }}</span>
              <span class="hint"
                >Carries the identifier of "{{ duplicate.projectName }}" at
                {{ duplicate.originalPath }}</span
              >
            </div>
            <button
              type="button"
              class="button small"
              (click)="resolveDuplicate(duplicate, 'relink')"
            >
              Relink
            </button>
            <button
              type="button"
              class="button small"
              (click)="resolveDuplicate(duplicate, 'assignNew')"
            >
              Assign new ID
            </button>
          </div>
        }
      </div>
    }

    <h3>Dossier database</h3>
    <div class="card">
      <div class="line">
        <div class="text">
          <span class="title">dossier.db on this Mac</span>
          <span class="hint">{{ publicationLine() }}</span>
          <span class="hint">
            Note text is indexed into {{ workspace.state().databaseName }} in the dossier folder.
          </span>
        </div>
        <button
          type="button"
          class="button small"
          [disabled]="!workspace.writable()"
          (click)="publish()"
        >
          Back up now
        </button>
      </div>
      @for (backup of backups(); track backup.name) {
        <div class="line">
          <div class="text">
            <span class="title">{{ backup.name }}</span>
            <span class="hint">{{ moment(backup.createdAt) }} · {{ size(backup.sizeBytes) }}</span>
          </div>
          <button
            type="button"
            class="button small"
            [disabled]="!workspace.writable()"
            (click)="restore(backup)"
          >
            Restore
          </button>
        </div>
      }
    </div>
    @if (failure()) {
      <p class="error-text" role="alert">{{ failure() }}</p>
    }
  `,
  styleUrl: './settings-card.css',
  styles: `
    .editor {
      width: 128px;
    }
  `,
})
export class GeneralSettings {
  protected readonly workspace = inject(WorkspaceStore);
  private readonly ui = inject(UiStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);

  protected readonly projects = signal(this.workspace.state().paths.projects);
  protected readonly inbox = signal(this.workspace.state().paths.inbox);
  protected readonly meetings = signal(this.workspace.state().paths.meetings || 'meetings');
  protected readonly meetingsOn = signal(this.workspace.state().paths.meetings !== '');
  protected readonly preview = signal<PathsPreview | undefined>(undefined);
  protected readonly dirty = signal(false);
  protected readonly busy = signal(false);
  protected readonly failure = signal('');
  protected readonly editor = signal('system');
  protected readonly duplicates = signal<Duplicate[]>([]);
  protected readonly backups = signal<Backup[]>([]);
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor() {
    void Files.Editor().then((editor) => this.editor.set(editor));
    void Catalog.Duplicates().then((duplicates) => this.duplicates.set(duplicates ?? []));
    void Workspace.ListBackups().then((backups) => this.backups.set(backups ?? []));
  }

  protected moment(value: unknown): string {
    return formatMoment(value as string);
  }

  protected size(bytes: number): string {
    return formatSize(bytes);
  }

  protected publicationLine(): string {
    const publication = this.workspace.state().publication;
    if (publication.state === 'current') {
      return (
        'Up to date' +
        (this.moment(publication.publishedAt)
          ? ', backed up at ' + this.moment(publication.publishedAt)
          : '')
      );
    }
    if (publication.state === 'none') {
      return 'Not written from this Mac';
    }
    return publication.message || 'Changes saved. Backup of the dossier database pending.';
  }

  private paths() {
    return {
      projects: this.projects().trim(),
      inbox: this.inbox().trim(),
      meetings: this.meetingsOn() ? this.meetings().trim() : '',
    };
  }

  /** A path change is previewed before it can be saved. */
  protected review(): void {
    this.dirty.set(true);
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      void Workspace.PreviewPaths(this.paths()).then((preview) => this.preview.set(preview));
    }, 200);
  }

  protected async savePaths(): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    try {
      await Workspace.UpdatePaths(this.workspace.mutation(), this.paths());
      await this.workspace.refresh();
      this.dirty.set(false);
      this.toasts.show('Folders saved. Nothing was moved.', 'success');
    } catch (error) {
      // The last saved values come back.
      this.failure.set(readFailure(error).message);
      const saved = this.workspace.state().paths;
      this.projects.set(saved.projects);
      this.inbox.set(saved.inbox);
      this.meetingsOn.set(saved.meetings !== '');
    } finally {
      this.busy.set(false);
    }
  }

  /** The same preview as first launch; the current dossier stays open until the new one does. */
  protected change(): void {
    this.ui.settingsSection.set(undefined);
    this.ui.chooserOpen.set(true);
  }

  protected setEditor(editor: string): void {
    const previous = this.editor();
    this.editor.set(editor);
    void Files.SetEditor(editor).catch((error) => {
      this.editor.set(previous);
      this.toasts.showFailure(error);
    });
  }

  protected async resolveDuplicate(
    duplicate: Duplicate,
    choice: 'relink' | 'assignNew',
  ): Promise<void> {
    try {
      await Catalog.ResolveDuplicate(this.workspace.mutation(), duplicate.folderPath, choice);
      this.duplicates.set((await Catalog.Duplicates()) ?? []);
      this.toasts.show(
        choice === 'relink'
          ? 'The project now points at this folder.'
          : 'This folder is now a project of its own.',
        'success',
      );
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async publish(): Promise<void> {
    try {
      await Workspace.PublishSnapshot();
      this.toasts.show('The dossier database is up to date.', 'success');
    } catch (error) {
      this.toasts.showFailure(error);
    }
    await this.workspace.refresh();
    this.backups.set((await Workspace.ListBackups()) ?? []);
  }

  protected async restore(backup: Backup): Promise<void> {
    const confirmed = await this.confirmations.ask({
      title: 'Restore this backup?',
      message:
        'Entities, tags and projects go back to this backup. The current catalog is kept as another backup first. Files in the dossier are not touched.',
      confirmLabel: 'Restore',
      tone: 'primary',
    });
    if (!confirmed) {
      return;
    }
    try {
      await Workspace.RestoreBackup(this.workspace.mutation(), backup.name);
      await this.workspace.refresh();
      this.toasts.show('The backup was restored.', 'success');
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
