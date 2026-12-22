import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { DomSanitizer } from '@angular/platform-browser';
import { Service as Files } from '@backend/features/files';
import { Service as Intake } from '@backend/features/intake';
import type { FilingPreview, ReviewDetail, ReviewItem, Suggestion } from '@backend/features/intake';
import { displayPath } from '@core/paths';
import { ConfirmationStore } from '@core/confirmation-store';
import { ReviewStore } from '@core/review-store';
import { ToastStore } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { PdfViewer } from '@features/reader/pdf-viewer';
import { DestinationPicker } from '@shared/destination-picker';
import { FileIcon } from '@shared/file-icon';
import { Icon } from '@shared/icon';
import { ProjectTile } from '@shared/project-tile';

/**
 * The review workspace: the files that could not be filed without a
 * decision, oldest first. Selecting one shows its content, the clues found
 * in it and up to three suggested destinations. One destination choice and
 * one move files it. A correction never becomes a routing rule.
 */
@Component({
  selector: 'app-review-workspace',
  imports: [Icon, FileIcon, ProjectTile, DestinationPicker, PdfViewer],
  template: `
    <header class="heading">
      <h1>Needs review</h1>
      <p class="muted">
        {{
          review.count() === 0
            ? 'Nothing is waiting'
            : review.count() === 1
              ? '1 file needs a destination'
              : review.count() + ' files need a destination'
        }}
      </p>
    </header>
    @if (review.items().length === 0) {
      <div class="empty">
        <app-icon name="passed" [size]="29" />
        <h2>Everything is filed</h2>
        <button type="button" class="button primary" (click)="view.returnToLastNote()">
          Return to last note
        </button>
      </div>
    } @else {
      <div class="columns">
        <ul
          class="items scroll"
          role="listbox"
          aria-label="Files to review"
          aria-multiselectable="true"
        >
          @for (item of review.items(); track item.id) {
            <li>
              <button
                type="button"
                role="option"
                class="item"
                [class.selected]="item.id === selectedId()"
                [attr.aria-selected]="item.id === selectedId()"
                (click)="select(item)"
              >
                <input
                  type="checkbox"
                  [attr.aria-label]="'Select ' + item.name"
                  [checked]="checked().has(item.id)"
                  (click)="$event.stopPropagation()"
                  (change)="toggleChecked(item.id)"
                />
                <app-file-icon [type]="item.type" [size]="21" />
                <span class="text">
                  <span class="name">{{ item.name }}</span>
                  <span class="reason">{{ item.reason }}</span>
                </span>
              </button>
            </li>
          }
        </ul>

        <section class="detail">
          @if (detail(); as current) {
            <div class="scroll body">
              <h2 class="eyebrow">{{ previewLabel(current) }}</h2>
              <div class="preview" [class.media]="current.previewKind === 'pdf'">
                @switch (current.previewKind) {
                  @case ('markdown') {
                    <div class="markdown-body compact" [innerHTML]="html(current)"></div>
                  }
                  @case ('text') {
                    <pre>{{ current.text }}</pre>
                  }
                  @case ('pdf') {
                    <app-pdf-viewer [address]="current.address" />
                  }
                  @case ('image') {
                    <img [src]="current.address" [alt]="current.item.name" />
                  }
                  @case ('audio') {
                    <audio controls preload="metadata" [src]="current.address"></audio>
                  }
                  @case ('video') {
                    <video controls preload="metadata" [src]="current.address"></video>
                  }
                  @default {
                    <p class="muted">This file is not previewed here.</p>
                    <button
                      type="button"
                      class="button small"
                      (click)="openExternally(current.item.path)"
                    >
                      Open externally
                    </button>
                  }
                }
              </div>

              <h2 class="eyebrow">Why this needs review</h2>
              <p class="reason-box">
                <app-icon name="warningCircle" [size]="15" /> {{ current.item.reason }}
              </p>

              @if (current.clues?.length) {
                <h2 class="eyebrow">Found in the file</h2>
                <dl class="clues">
                  @for (clue of current.clues; track $index) {
                    <div>
                      <dt>{{ clue.label }}</dt>
                      <dd>{{ clue.value }}</dd>
                    </div>
                  }
                </dl>
              }

              @if (current.suggestions?.length) {
                <h2 class="eyebrow">Suggested</h2>
                <div class="suggestions" role="radiogroup" aria-label="Suggested destinations">
                  @for (suggestion of current.suggestions; track suggestion.folderPath) {
                    <button
                      type="button"
                      role="radio"
                      class="suggestion"
                      [attr.aria-checked]="destination() === suggestion.folderPath"
                      (click)="choose(suggestion.folderPath)"
                    >
                      <span class="radio" aria-hidden="true"></span>
                      <app-project-tile
                        [initial]="suggestion.initial"
                        [color]="suggestion.color"
                        [iconAddress]="suggestion.iconAddress"
                        [size]="21"
                      />
                      <span class="suggestion-name">
                        <strong>{{ suggestion.projectName }}</strong>
                        @if (suggestion.subfolder) {
                          <span class="muted"> / {{ suggestion.subfolder }}</span>
                        }
                      </span>
                      @if (suggestion.company) {
                        <span class="chip"
                          ><app-icon name="buildings" [size]="12" /> {{ suggestion.company }}</span
                        >
                      }
                      @if (suggestion.personal) {
                        <span class="chip"><app-icon name="user" [size]="12" /> Personal</span>
                      }
                    </button>
                  }
                </div>
              }

              <h2 class="eyebrow">Destination</h2>
              <app-destination-picker
                [value]="destination()"
                [allowRoot]="false"
                placeholder="Choose a project or folder"
                (changed)="choose($event)"
              />
              @if (destination() !== undefined && workspace.writable()) {
                @if (newFolderOpen()) {
                  <div class="new-folder">
                    <input
                      #folderName
                      class="field"
                      placeholder="Folder name"
                      aria-label="New folder name"
                      (keydown.enter)="createFolder(folderName.value)"
                      (keydown.escape)="$event.stopPropagation(); newFolderOpen.set(false)"
                    />
                    <button
                      type="button"
                      class="button small"
                      (click)="createFolder(folderName.value)"
                    >
                      Create
                    </button>
                    <button
                      type="button"
                      class="button small quiet"
                      (click)="newFolderOpen.set(false)"
                    >
                      Cancel
                    </button>
                  </div>
                } @else {
                  <button
                    type="button"
                    class="button small quiet add-folder"
                    (click)="newFolderOpen.set(true)"
                  >
                    <app-icon name="folderPlus" [size]="12" /> New folder in
                    {{ label(destination()!) }}
                  </button>
                }
              }
              @if (filing(); as preview) {
                @if (preview.valid) {
                  <p class="muted">
                    The file will keep its current name. It will be saved as
                    <strong>{{ label(preview.finalPath) }}</strong>
                  </p>
                } @else {
                  <p class="error-text" role="alert">{{ preview.message }}</p>
                  @if (preview.collision) {
                    <label class="check">
                      <input
                        type="checkbox"
                        [checked]="keepBoth()"
                        (change)="keepBoth.set($any($event.target).checked)"
                      />
                      Keep both as {{ label(preview.finalPath) }}
                    </label>
                  }
                }
              }
            </div>
            <footer>
              <button type="button" class="button" (click)="skip()">Skip</button>
              <span class="spacer"></span>
              @if (checked().size > 1) {
                <button
                  type="button"
                  class="button"
                  [disabled]="!workspace.writable() || destination() === undefined || busy()"
                  (click)="move(true)"
                >
                  Move selected ({{ checked().size }})
                </button>
              }
              <button
                type="button"
                class="button primary"
                [disabled]="!canMove() || busy()"
                (click)="move(false)"
              >
                <app-icon name="right" [size]="14" /> Move file
              </button>
            </footer>
          }
        </section>
      </div>
    }
    <div class="visually-hidden" aria-live="polite">{{ announcement() }}</div>
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      height: 100%;
      min-height: 0;
      overflow: hidden;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-paper);
    }
    .heading {
      flex: none;
      padding: 20px 26px 14px;
      border-bottom: 1px solid var(--color-border);
    }
    h1 {
      margin: 0;
      font-size: 21px;
    }
    .heading p {
      margin: 3px 0 0;
      font-size: var(--text-lg);
    }
    .empty {
      display: flex;
      flex: 1;
      flex-direction: column;
      align-items: center;
      justify-content: center;
      gap: 12px;
      color: var(--color-success);
    }
    .empty h2 {
      margin: 0;
      color: var(--color-ink-strong);
    }
    .columns {
      display: grid;
      flex: 1;
      grid-template-columns: minmax(192px, 288px) 1fr;
      min-height: 0;
    }
    .items {
      display: flex;
      flex-direction: column;
      gap: 6px;
      margin: 0;
      padding: 12px;
      border-right: 1px solid var(--color-border);
      list-style: none;
    }
    .item {
      position: relative;
      display: flex;
      align-items: center;
      gap: 10px;
      width: 100%;
      padding: 12px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-raised);
      text-align: left;
      cursor: pointer;
    }
    .item.selected {
      border-color: transparent;
      background: var(--color-selection);
      box-shadow: inset 3px 0 0 var(--color-accent);
    }
    .item input {
      accent-color: var(--color-accent);
    }
    .text {
      display: flex;
      flex-direction: column;
      min-width: 0;
    }
    .name {
      overflow: hidden;
      font-weight: 600;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .reason {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .detail {
      display: flex;
      flex-direction: column;
      min-width: 0;
      min-height: 0;
    }
    .body {
      display: flex;
      flex: 1;
      flex-direction: column;
      gap: 8px;
      min-height: 0;
      padding: 16px 22px;
    }
    .body h2 {
      margin: 8px 0 0;
    }
    .body p {
      margin: 0;
      overflow-wrap: anywhere;
    }
    .preview {
      max-height: 240px;
      padding: 14px 18px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-raised);
    }
    .preview.media {
      display: flex;
      height: 288px;
      max-height: none;
      padding: 0;
    }
    .preview img,
    .preview video {
      max-width: 100%;
      max-height: 208px;
    }
    .preview pre {
      margin: 0;
      font-family: var(--font-mono);
      font-size: 11px;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      user-select: text;
    }
    .reason-box {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 10px 12px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
    }
    .reason-box app-icon {
      color: var(--color-warning);
    }
    .clues {
      display: grid;
      gap: 3px;
      margin: 0;
      font-size: var(--text-sm);
    }
    .clues div {
      display: grid;
      grid-template-columns: 96px 1fr;
      gap: 6px;
    }
    .clues dt {
      color: var(--color-secondary);
    }
    .clues dd {
      margin: 0;
      overflow-wrap: anywhere;
      user-select: text;
    }
    .suggestions {
      overflow: hidden;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
    }
    .suggestion {
      display: flex;
      align-items: center;
      gap: 10px;
      width: 100%;
      padding: 10px 12px;
      border: none;
      border-bottom: 1px solid var(--color-border);
      background: var(--color-raised);
      text-align: left;
      cursor: pointer;
    }
    .suggestion:last-child {
      border-bottom: none;
    }
    .suggestion:hover {
      background: var(--color-hover);
    }
    .suggestion-name {
      flex: 1;
      min-width: 0;
    }
    .radio {
      width: 14px;
      height: 14px;
      border: 2px solid var(--color-border-strong);
      border-radius: 50%;
    }
    .suggestion[aria-checked='true'] .radio {
      border: 5px solid var(--color-accent);
    }
    .check {
      display: flex;
      gap: 6px;
      align-items: center;
      cursor: pointer;
    }
    .new-folder {
      display: flex;
      gap: 6px;
    }
    .add-folder {
      align-self: flex-start;
    }
    footer {
      display: flex;
      flex: none;
      align-items: center;
      gap: 10px;
      padding: 12px 22px;
      border-top: 1px solid var(--color-border);
    }
    .spacer {
      flex: 1;
    }
  `,
})
export class ReviewWorkspace {
  protected readonly review = inject(ReviewStore);
  protected readonly view = inject(ViewStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly confirmations = inject(ConfirmationStore);
  private readonly toasts = inject(ToastStore);
  private readonly tree = inject(TreeStore);
  private readonly ui = inject(UiStore);
  private readonly sanitizer = inject(DomSanitizer);

  protected readonly selectedId = signal('');
  protected readonly checked = signal(new Set<string>());
  protected readonly detail = signal<ReviewDetail | undefined>(undefined);
  protected readonly destination = signal<string | undefined>(undefined);
  protected readonly filing = signal<FilingPreview | undefined>(undefined);
  protected readonly keepBoth = signal(false);
  protected readonly newFolderOpen = signal(false);
  protected readonly busy = signal(false);
  protected readonly announcement = signal('');
  private detailRequest = 0;

  protected readonly canMove = computed(() => {
    const preview = this.filing();
    return Boolean(
      this.workspace.writable() &&
      this.destination() !== undefined &&
      preview &&
      (preview.valid || (preview.collision && this.keepBoth())),
    );
  });

  constructor() {
    void this.review.reload();
    // Keep a valid selection as the queue changes.
    effect(() => {
      const items = this.review.items();
      untracked(() => {
        const present = new Set(items.map((item) => item.id));
        this.checked.update((checked) => new Set([...checked].filter((id) => present.has(id))));
        if (items.length === 0) {
          this.detailRequest++;
          this.selectedId.set('');
          this.detail.set(undefined);
          return;
        }
        if (!items.some((item) => item.id === this.selectedId())) {
          this.select(items[0]);
        }
      });
    });
  }

  protected label(path: string): string {
    return displayPath(path);
  }

  protected previewLabel(detail: ReviewDetail): string {
    return detail.item.type.label + ' preview';
  }

  /** The backend renders an unfiled note without resolving any link. */
  protected html(detail: ReviewDetail) {
    return this.sanitizer.bypassSecurityTrustHtml(detail.html);
  }

  protected select(item: ReviewItem): void {
    this.detail.set(undefined);
    this.selectedId.set(item.id);
    this.destination.set(undefined);
    this.filing.set(undefined);
    this.keepBoth.set(false);
    const request = ++this.detailRequest;
    void Intake.Inspect(item.id).then(
      (detail) => {
        if (request !== this.detailRequest) {
          return;
        }
        this.detail.set(detail);
        // The first suggestion is offered as the destination.
        const first: Suggestion | undefined = detail.suggestions?.[0];
        if (first) {
          this.choose(first.folderPath);
        }
      },
      (error) => this.toasts.showFailure(error),
    );
  }

  protected toggleChecked(identifier: string): void {
    this.checked.update((checked) => {
      const next = new Set(checked);
      if (!next.delete(identifier)) {
        next.add(identifier);
      }
      return next;
    });
  }

  protected choose(folder: string): void {
    this.filing.set(undefined);
    this.destination.set(folder);
    this.keepBoth.set(false);
    const identifier = this.selectedId();
    void Intake.PreviewFiling(identifier, folder)
      .then((preview) => {
        if (this.selectedId() === identifier && this.destination() === folder) {
          this.filing.set(preview);
        }
      })
      .catch((error) => this.toasts.showFailure(error));
  }

  /** Creates a folder in the chosen destination and files there instead. */
  protected async createFolder(name: string): Promise<void> {
    const parent = this.destination();
    if (parent === undefined || !name.trim()) {
      return;
    }
    try {
      const created = await Files.CreateFolder(this.workspace.mutation(), parent, name.trim());
      this.newFolderOpen.set(false);
      void this.tree.refresh([parent]);
      this.choose(created.path);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  /** Skip moves to the next item; the file stays in the queue. */
  protected skip(): void {
    const items = this.review.items();
    const index = items.findIndex((item) => item.id === this.selectedId());
    if (items.length > 1) {
      this.select(items[(index + 1) % items.length]);
    }
  }

  protected openExternally(path: string): void {
    void Files.Reveal(path).catch((error) => this.toasts.showFailure(error));
  }

  /** Files the selected item, or every checked one, into the destination. */
  protected async move(all: boolean): Promise<void> {
    const folder = this.destination();
    if (folder === undefined || this.busy()) return;
    const identifiers = all ? [...this.checked()] : [this.selectedId()];
    const sequence = this.workspace.sequence();
    const mutation = this.workspace.mutation();
    this.busy.set(true);
    try {
      const previews = all
        ? ((await Intake.PreviewBatch(identifiers, folder)) ?? [])
        : [this.filing()];
      if (sequence !== this.workspace.sequence() || previews.length !== identifiers.length) return;
      const requests = previews.flatMap((preview, index) => {
        if (!preview || !(preview.valid || (preview.collision && (all || this.keepBoth()))))
          return [];
        return [
          {
            itemId: identifiers[index],
            folderPath: folder,
            collision: preview.collision ? 'keepBoth' : '',
            expectedPath: preview.finalPath,
          },
        ];
      });
      if (!requests.length) {
        this.toasts.show(previews[0]?.message || 'Choose another destination.', 'warning');
        return;
      }
      if (all) {
        const names = new Map(this.review.items().map((item) => [item.id, item.name]));
        const confirmed = await this.confirmations.ask({
          title: 'Review selected files',
          message: 'Numbered names keep both copies. Unavailable files stay in review.',
          details: previews.map(
            (preview, index) =>
              (names.get(identifiers[index]) ?? 'Unavailable') +
              ' → ' +
              (preview?.valid || preview?.collision
                ? preview.finalPath
                : (preview?.message ?? 'Unavailable')),
          ),
          confirmLabel: 'Move ' + requests.length + (requests.length === 1 ? ' file' : ' files'),
          tone: 'primary',
        });
        if (!confirmed || sequence !== this.workspace.sequence()) return;
      }
      const outcomes = (await Intake.FileItems(mutation, requests)) ?? [];
      if (sequence !== this.workspace.sequence()) return;
      const moved = outcomes.filter((outcome) => outcome.moved);
      const failed = outcomes.filter((outcome) => !outcome.moved);
      // Failed items stay selected for a retry.
      this.checked.update((checked) => {
        const next = new Set(checked);
        for (const outcome of moved) next.delete(outcome.itemId);
        for (const outcome of failed) next.add(outcome.itemId);
        return next;
      });
      await this.review.reload();
      if (this.destination() === folder && failed.some((item) => item.itemId === this.selectedId()))
        this.choose(folder);
      void this.tree.refresh([folder]);
      for (const outcome of moved) {
        this.toasts.show(outcome.message, 'success', [
          {
            label: 'Reveal',
            run: () =>
              void Files.Reveal(outcome.finalPath).catch((error) => this.toasts.showFailure(error)),
          },
          { label: 'Undo', run: () => void this.undo(outcome.operationId) },
        ]);
      }
      for (const outcome of failed) {
        this.toasts.show(outcome.message, 'error');
      }
      this.announcement.set(
        `${moved.length} moved, ${identifiers.length - moved.length} not moved`,
      );
    } catch (error) {
      this.toasts.showFailure(error);
    } finally {
      this.busy.set(false);
    }
  }

  private async undo(operationId: string): Promise<void> {
    try {
      const item = await Intake.UndoFiling(this.workspace.mutation(), operationId);
      await this.review.reload();
      this.toasts.show('Returned ' + item.name + ' to Needs review');
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
