import { Component, computed, inject, signal } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import type { MovePlan } from '@backend/features/files';
import { displayPath, parentPath } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Autofocus } from '@shared/autofocus';
import { DestinationPicker } from '@shared/destination-picker';
import { DialogFrame } from '@shared/dialog-frame';
import { Icon } from '@shared/icon';

/**
 * Rename, Move to and a drop inside the tree all end here: the destination
 * is previewed with its impact on links and on project membership before
 * anything is renamed. Nothing is ever overwritten; a collision shows both
 * paths.
 */
@Component({
  selector: 'app-move-dialog',
  imports: [DialogFrame, DestinationPicker, Icon, Autofocus],
  template: `
    <app-dialog-frame [title]="draft.rename ? 'Rename' : 'Move'" [width]="460" (closed)="close()">
      <p class="muted source">{{ label(draft.sourcePath) }}</p>
      @if (draft.rename) {
        <div>
          <label class="label" for="new-name">New name</label>
          <input
            id="new-name"
            class="field"
            autofocus
            [value]="name()"
            (input)="rename($any($event.target).value)"
            (keydown.enter)="commit()"
          />
        </div>
      } @else {
        <div>
          <span class="label">Destination</span>
          <app-destination-picker [value]="destination()" (changed)="choose($event)" />
        </div>
      }

      @if (plan(); as preview) {
        @if (preview.blocked) {
          <p class="notice danger" role="alert">
            <app-icon name="warningCircle" [size]="14" /> {{ preview.blocked }}
          </p>
        } @else {
          <p class="result">
            <app-icon name="right" [size]="14" />
            <span
              >It will be at <strong>{{ label(preview.destinationPath) }}</strong></span
            >
          </p>
          @if (preview.inheritance.movesProject) {
            <p class="muted">The project keeps its identifier and its properties.</p>
          }
          @if (preview.needsConfirmation) {
            <div class="notice">
              <app-icon name="info" [size]="14" />
              <div>
                @if (preview.inheritance.replacesInherited) {
                  <span>
                    {{ folders(preview.inheritance.folders) }} will take the properties of
                    <strong>{{ preview.inheritance.targetProject?.displayName }}</strong>
                    ({{ preview.inheritance.targetProject?.company?.name || 'no company'
                    }}{{ preview.inheritance.targetProject?.personal ? ', personal' : '' }})
                    @if (preview.inheritance.sourceProject) {
                      , replacing those of
                      <strong>{{ preview.inheritance.sourceProject.displayName }}</strong> ({{
                        preview.inheritance.sourceProject.company?.name || 'no company'
                      }}{{ preview.inheritance.sourceProject.personal ? ', personal' : '' }})
                    }
                    .
                  </span>
                } @else {
                  <span>
                    {{ folders(preview.inheritance.folders) }} will leave
                    <strong>{{ preview.inheritance.sourceProject?.displayName }}</strong>. Its
                    project properties are removed; everything else in the files is kept.
                  </span>
                }
                <label class="check">
                  <input
                    type="checkbox"
                    [checked]="confirmInheritance()"
                    (change)="confirmInheritance.set($any($event.target).checked)"
                  />
                  Change the project properties of this branch
                </label>
              </div>
            </div>
          }
          @if (preview.partner; as partner) {
            <div class="notice" [class.danger]="partner.collision && movePartner()">
              <app-icon name="fileText" [size]="14" />
              <div>
                <label class="check">
                  <input
                    type="checkbox"
                    [checked]="movePartner()"
                    (change)="movePartner.set($any($event.target).checked)"
                  />
                  Move both: {{ label(partner.sourcePath) }} → {{ label(partner.destinationPath) }}
                </label>
                @if (partner.collision && movePartner()) {
                  <span
                    >"{{ label(partner.destinationPath) }}" already exists. Resolve it first, or
                    move only one.</span
                  >
                }
              </div>
            </div>
          }
          @if (preview.linkCount > 0) {
            <div class="notice">
              <app-icon name="link" [size]="14" />
              <div>
                <label class="check">
                  <input
                    type="checkbox"
                    [checked]="updateLinks()"
                    (change)="updateLinks.set($any($event.target).checked)"
                  />
                  Update {{ preview.linkCount === 1 ? '1 link' : preview.linkCount + ' links' }} in
                  {{
                    preview.linkUpdates?.length === 1
                      ? '1 note'
                      : (preview.linkUpdates?.length ?? 0) + ' notes'
                  }}
                </label>
                <ul>
                  @for (update of preview.linkUpdates; track update.notePath) {
                    <li>{{ label(update.notePath) }}</li>
                  }
                </ul>
              </div>
            </div>
          }
          @if (preview.unresolved?.length) {
            <div class="notice">
              <app-icon name="warningCircle" [size]="14" />
              <div>
                <span>Links in these notes cannot be updated safely and are left as they are:</span>
                <ul>
                  @for (note of preview.unresolved; track note) {
                    <li>{{ label(note) }}</li>
                  }
                </ul>
              </div>
            </div>
          }
        }
      }
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <ng-container dialog-footer>
        <button type="button" class="button quiet" (click)="close()">Cancel</button>
        <button type="button" class="button primary" [disabled]="!canCommit()" (click)="commit()">
          {{ draft.rename ? 'Rename' : 'Move' }}
        </button>
      </ng-container>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
    }
    .source {
      overflow-wrap: anywhere;
    }
    .result {
      display: flex;
      gap: 6px;
      align-items: flex-start;
      overflow-wrap: anywhere;
    }
    .notice {
      display: flex;
      gap: 8px;
      padding: 8px 10px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      font-size: var(--text-sm);
    }
    .notice.danger {
      border-color: var(--color-danger);
      color: var(--color-danger);
    }
    .notice div {
      display: flex;
      flex: 1;
      flex-direction: column;
      gap: 5px;
      min-width: 0;
      overflow-wrap: anywhere;
    }
    .check {
      display: flex;
      gap: 6px;
      align-items: flex-start;
      font-weight: 500;
      cursor: pointer;
    }
    .check input {
      margin-top: 2px;
      accent-color: var(--color-accent);
    }
    ul {
      max-height: 76px;
      margin: 0;
      padding-left: 14px;
      overflow: auto;
      color: var(--color-secondary);
    }
  `,
})
export class MoveDialog {
  private readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly view = inject(ViewStore);
  private readonly tree = inject(TreeStore);
  private readonly toasts = inject(ToastStore);

  protected readonly draft = this.ui.move()!;
  protected readonly name = signal(this.draft.sourceName);
  protected readonly destination = signal<string | undefined>(
    this.draft.rename ? parentPath(this.draft.sourcePath) : this.draft.destinationFolder,
  );
  protected readonly plan = signal<MovePlan | undefined>(undefined);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  protected readonly updateLinks = signal(true);
  protected readonly movePartner = signal(true);
  protected readonly confirmInheritance = signal(false);
  private planRequest = 0;
  private timer: ReturnType<typeof setTimeout> | undefined;

  protected readonly canCommit = computed(() => {
    const plan = this.plan();
    if (!plan || plan.blocked || this.busy()) {
      return false;
    }
    if (plan.needsConfirmation && !this.confirmInheritance()) {
      return false;
    }
    return !(plan.partner?.collision && this.movePartner());
  });

  constructor() {
    if (this.destination() !== undefined && !this.draft.rename) {
      void this.preview();
    }
  }

  protected label(path: string): string {
    return displayPath(path);
  }

  protected folders(count: number): string {
    return count === 1 ? '1 folder' : count + ' folders';
  }

  protected choose(folder: string): void {
    this.destination.set(folder);
    void this.preview();
  }

  protected rename(value: string): void {
    this.name.set(value);
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.preview(), 200);
  }

  /** Asks the backend for the impact; a stale answer is dropped. */
  private async preview(): Promise<void> {
    const destination = this.destination();
    if (destination === undefined || !this.name().trim()) {
      this.plan.set(undefined);
      return;
    }
    const request = ++this.planRequest;
    this.failure.set('');
    try {
      const plan = await Files.PlanMove({
        sourcePath: this.draft.sourcePath,
        destinationFolder: destination,
        newName: this.name().trim(),
      });
      if (request === this.planRequest) {
        this.plan.set(plan);
        this.confirmInheritance.set(false);
      }
    } catch (error) {
      if (request === this.planRequest) {
        this.plan.set(undefined);
        this.failure.set(readFailure(error).message);
      }
    }
  }

  protected close(): void {
    this.ui.move.set(undefined);
  }

  protected async commit(): Promise<void> {
    const plan = this.plan();
    if (!plan || !this.canCommit()) {
      return;
    }
    this.busy.set(true);
    try {
      const result = await Files.CommitMove(this.workspace.mutation(), plan.id, {
        updateLinks: this.updateLinks(),
        movePartner: this.movePartner(),
        confirmInheritance: this.confirmInheritance(),
      });
      this.close();
      await this.tree.refresh([parentPath(plan.sourcePath), parentPath(result.path)]);
      // The moved item is selected again where it landed.
      if (plan.folder) {
        await this.view.openFolder(result.path);
      } else {
        await this.view.openFile(result.path);
      }
      const unresolved = result.unresolved?.length ?? 0;
      this.toasts.show(
        result.message +
          (unresolved
            ? `. ${unresolved} ${unresolved === 1 ? 'note has' : 'notes have'} links that were not updated`
            : ''),
        unresolved ? 'warning' : 'success',
        [{ label: 'Undo', run: () => void this.undo(result.operationId, plan.folder) }],
      );
    } catch (error) {
      const failure = readFailure(error);
      this.failure.set(failure.message);
      if (failure.kind === 'PLAN_EXPIRED') {
        // The preview is taken again on the current state of the disk.
        void this.preview();
      }
    } finally {
      this.busy.set(false);
    }
  }

  private async undo(operationId: string, folder: boolean): Promise<void> {
    try {
      const result = await Files.Undo(this.workspace.mutation(), operationId);
      await this.tree.refresh();
      if (folder) {
        await this.view.openFolder(result.path);
      } else {
        await this.view.openFile(result.path);
      }
      this.toasts.show(result.message, result.skipped?.length ? 'warning' : 'success');
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
