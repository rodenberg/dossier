import { Component, inject, signal } from '@angular/core';
import { Service as Files } from '@backend/features/files';
import { displayPath, formatSize } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { WorkspaceStore } from '@core/workspace-store';
import { DialogFrame } from '@shared/dialog-frame';
import { Icon } from '@shared/icon';

/**
 * Files dropped from the Finder are copied, never moved: the originals
 * stay untouched. The total and the target are shown first; a name that
 * already exists is skipped or kept beside the existing one.
 */
@Component({
  selector: 'app-import-dialog',
  imports: [DialogFrame, Icon],
  template: `
    <app-dialog-frame title="Copy into the dossier" [width]="440" (closed)="close()">
      <p>
        {{ plan.totalFiles === 1 ? '1 file' : plan.totalFiles + ' files' }} ({{
          size(plan.totalBytes)
        }}) will be copied to <strong>{{ label(plan.targetFolder) }}</strong>. The originals stay
        where they are.
      </p>
      <ul class="scroll">
        @for (item of plan.items; track item.sourcePath) {
          <li [class.refused]="item.refused">
            <app-icon [name]="item.folder ? 'folder' : 'fileText'" [size]="14" />
            <span class="name">{{ item.name }}</span>
            @if (item.refused) {
              <span class="note">{{ item.refused }}</span>
            } @else if (item.collision) {
              <span class="note">Already exists</span>
            }
          </li>
        }
      </ul>
      @if (!plan.valid) {
        <p class="error-text" role="alert">{{ plan.message }}</p>
      }
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <ng-container dialog-footer>
        <button type="button" class="button quiet" (click)="close()">Cancel</button>
        @if (plan.valid && plan.collisions > 0) {
          <button type="button" class="button" [disabled]="busy()" (click)="commit('skip')">
            Skip existing
          </button>
          <button
            type="button"
            class="button primary"
            [disabled]="busy()"
            (click)="commit('keepBoth')"
          >
            Keep both
          </button>
        } @else {
          <button
            type="button"
            class="button primary"
            [disabled]="busy() || !plan.valid"
            (click)="commit('skip')"
          >
            Copy
          </button>
        }
      </ng-container>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
      overflow-wrap: anywhere;
    }
    ul {
      max-height: 176px;
      margin: 0;
      padding: 0;
      list-style: none;
    }
    li {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 4px 0;
    }
    .name {
      flex: 1;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .note {
      color: var(--color-warning);
      font-size: var(--text-sm);
    }
    .refused .note {
      color: var(--color-danger);
    }
  `,
})
export class ImportDialog {
  private readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly tree = inject(TreeStore);
  private readonly toasts = inject(ToastStore);
  protected readonly plan = this.ui.importPlan()!;
  protected readonly busy = signal(false);
  protected readonly failure = signal('');

  protected label(path: string): string {
    return displayPath(path);
  }

  protected size(bytes: number): string {
    return formatSize(bytes);
  }

  protected close(): void {
    this.ui.importPlan.set(undefined);
  }

  protected async commit(collision: 'skip' | 'keepBoth'): Promise<void> {
    this.busy.set(true);
    try {
      const result = await Files.CommitImport(this.workspace.mutation(), this.plan.id, collision);
      this.close();
      await this.tree.refresh([this.plan.targetFolder]);
      this.toasts.show(result.message, 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
