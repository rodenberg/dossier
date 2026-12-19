import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, inject, signal } from '@angular/core';
import type { Tag } from '@backend/domain';
import { Service as Catalog } from '@backend/features/catalog';
import type { TagImpact } from '@backend/features/catalog';
import { CatalogStore } from '@core/catalog-store';
import { ConfirmationStore } from '@core/confirmation-store';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';
import { SwatchPicker } from '@shared/swatch-picker';

interface Draft {
  id: string;
  label: string;
  color: string;
  revision: number;
  mergeInto: string;
}

/**
 * Tags: a colour and a label. Renaming or merging a tag rewrites the
 * hidden properties of the projects that carry it; hashtags written in
 * ordinary prose are never touched.
 */
@Component({
  selector: 'app-tags-settings',
  imports: [Icon, SwatchPicker, NgTemplateOutlet],
  template: `
    <div class="row">
      <input
        class="field grow"
        placeholder="Search tags"
        aria-label="Search tags"
        [value]="query()"
        (input)="query.set($any($event.target).value)"
      />
      <button
        type="button"
        class="button primary"
        [disabled]="!workspace.writable()"
        (click)="add()"
      >
        <app-icon name="plus" [size]="14" /> Add tag
      </button>
    </div>
    <div class="card">
      <ul class="list">
        @for (tag of visible(); track tag.id) {
          <li>
            <div class="item">
              <span class="dot" [style.background]="tag.color"></span>
              <span class="name">{{ tag.label }}</span>
              <span class="count">{{
                tag.usageCount === 1 ? '1 project' : tag.usageCount + ' projects'
              }}</span>
              <button
                type="button"
                class="button small"
                [attr.aria-expanded]="draft()?.id === tag.id"
                (click)="edit(tag)"
              >
                Edit
              </button>
            </div>
            @if (draft()?.id === tag.id) {
              <ng-container *ngTemplateOutlet="form" />
            }
          </li>
        } @empty {
          <li class="item">
            <span class="hint">{{ query() ? 'No tag matches.' : 'No tags yet.' }}</span>
          </li>
        }
      </ul>
      @if (draft() && draft()!.id === '') {
        <ng-container *ngTemplateOutlet="form" />
      }
    </div>

    <ng-template #form>
      @if (draft(); as current) {
        <div class="form">
          <div>
            <label class="label" for="tag-label">Name</label>
            <input
              id="tag-label"
              class="field"
              [value]="current.label"
              (input)="rename($any($event.target).value)"
            />
          </div>
          <div>
            <span class="label">Color</span>
            <app-swatch-picker
              [value]="current.color"
              [swatches]="swatches"
              fallback="#5B5BD6"
              [resettable]="false"
              (changed)="patch({ color: $event })"
            />
          </div>
          @if (impact(); as found) {
            @if (found.duplicate) {
              <p class="notice">
                <app-icon name="warningCircle" [size]="14" /> A tag called "{{ found.duplicate }}"
                already exists. Merge them instead.
              </p>
            } @else if (found.projects?.length) {
              <p class="hint">
                Used by {{ found.projects!.join(', ') }}. A rename rewrites the properties of
                {{ found.folders === 1 ? '1 folder' : found.folders + ' folders' }}.
                @if (found.files > 0) {
                  {{ found.files }} notes that carry the tag themselves are not changed.
                }
              </p>
            }
          }
          @if (current.id && others().length) {
            <div>
              <label class="label" for="tag-merge">Merge into</label>
              <div class="row">
                <select
                  id="tag-merge"
                  class="field grow"
                  (change)="patch({ mergeInto: $any($event.target).value })"
                >
                  <option value="" [selected]="current.mergeInto === ''">Do not merge</option>
                  @for (other of others(); track other.id) {
                    <option [value]="other.id" [selected]="current.mergeInto === other.id">
                      {{ other.label }}
                    </option>
                  }
                </select>
                <button
                  type="button"
                  class="button"
                  [disabled]="busy() || !current.mergeInto"
                  (click)="merge()"
                >
                  Merge
                </button>
              </div>
            </div>
          }
          @if (failure()) {
            <p class="error-text" role="alert">{{ failure() }}</p>
          }
          <div class="row">
            @if (current.id) {
              <button
                type="button"
                class="button small danger"
                [disabled]="busy()"
                (click)="remove()"
              >
                Delete
              </button>
            }
            <span class="grow"></span>
            <button type="button" class="button quiet" (click)="draft.set(undefined)">
              Cancel
            </button>
            <button
              type="button"
              class="button primary"
              [disabled]="busy() || !current.label.trim() || !!impact()?.duplicate"
              (click)="save()"
            >
              Save
            </button>
          </div>
        </div>
      }
    </ng-template>
  `,
  styleUrl: './settings-card.css',
})
export class TagsSettings {
  protected readonly catalog = inject(CatalogStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);

  protected readonly query = signal('');
  protected readonly draft = signal<Draft | undefined>(undefined);
  protected readonly impact = signal<TagImpact | undefined>(undefined);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  protected readonly swatches = ['#5B5BD6', '#087565', '#9B59B6', '#C0443A', '#C8851B', '#526774'];
  private timer: ReturnType<typeof setTimeout> | undefined;

  protected readonly visible = computed(() => {
    const needle = this.query().trim().toLocaleLowerCase();
    return this.catalog
      .tags()
      .filter(
        (tag) =>
          needle === '' ||
          tag.label.toLocaleLowerCase().includes(needle) ||
          tag.key.includes(needle),
      );
  });
  protected readonly others = computed(() =>
    this.catalog.tags().filter((tag) => tag.id !== this.draft()?.id),
  );

  constructor() {
    void this.catalog.reload();
  }

  protected add(): void {
    this.failure.set('');
    this.impact.set(undefined);
    this.draft.set({ id: '', label: '', color: this.swatches[0], revision: 0, mergeInto: '' });
  }

  protected edit(tag: Tag): void {
    this.failure.set('');
    this.impact.set(undefined);
    if (this.draft()?.id === tag.id) {
      this.draft.set(undefined);
      return;
    }
    this.draft.set({
      id: tag.id,
      label: tag.label,
      color: tag.color,
      revision: tag.revision,
      mergeInto: '',
    });
    this.check();
  }

  protected patch(change: Partial<Draft>): void {
    this.draft.update((draft) => (draft ? { ...draft, ...change } : draft));
  }

  protected rename(label: string): void {
    this.patch({ label });
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.check(), 200);
  }

  /** Checks for a normalized duplicate and previews the affected projects. */
  private check(): void {
    const draft = this.draft();
    if (!draft) {
      return;
    }
    void Catalog.PreviewTag({ id: draft.id, label: draft.label, color: draft.color }).then(
      (impact) => {
        if (this.draft()?.id === draft.id) {
          this.impact.set(impact);
        }
      },
    );
  }

  protected async save(): Promise<void> {
    const draft = this.draft();
    if (!draft) {
      return;
    }
    this.busy.set(true);
    this.failure.set('');
    try {
      await Catalog.SaveTag(this.workspace.mutation(draft.revision), {
        id: draft.id,
        label: draft.label,
        color: draft.color,
      });
      this.draft.set(undefined);
      await this.catalog.reload();
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async merge(): Promise<void> {
    const draft = this.draft();
    const target = this.catalog.tags().find((tag) => tag.id === draft?.mergeInto);
    if (!draft || !target) {
      return;
    }
    const impact = await Catalog.PreviewMerge(draft.id, target.id);
    const confirmed = await this.confirmations.ask({
      title: `Merge "${draft.label}" into "${target.label}"?`,
      message: `"${draft.label}" is retired. ${impact.projects?.length === 1 ? '1 project keeps' : (impact.projects?.length ?? 0) + ' projects keep'} "${target.label}" instead, across ${impact.folders === 1 ? '1 folder' : impact.folders + ' folders'}.`,
      details: impact.projects ?? [],
      confirmLabel: 'Merge',
      tone: 'primary',
    });
    if (!confirmed) {
      return;
    }
    this.busy.set(true);
    try {
      await Catalog.MergeTags(this.workspace.mutation(), draft.id, target.id);
      this.draft.set(undefined);
      await this.catalog.reload();
      this.toasts.show(`Merged into ${target.label}`, 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async remove(): Promise<void> {
    const draft = this.draft();
    if (!draft) {
      return;
    }
    const impact = this.impact();
    const confirmed = await this.confirmations.ask({
      title: `Delete "${draft.label}"?`,
      message: impact?.projects?.length
        ? 'It is removed from these projects and their folders.'
        : 'No project uses this tag.',
      details: impact?.projects ?? [],
      confirmLabel: 'Delete',
      tone: 'danger',
    });
    if (!confirmed) {
      return;
    }
    this.busy.set(true);
    try {
      await Catalog.DeleteTag(this.workspace.mutation(), draft.id);
      this.draft.set(undefined);
      await this.catalog.reload();
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
