import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, inject, signal } from '@angular/core';
import type { Entity } from '@backend/domain';
import { Service as Catalog } from '@backend/features/catalog';
import { CatalogStore } from '@core/catalog-store';
import { ConfirmationStore } from '@core/confirmation-store';
import { entityAndAbove, entityTree, indented } from '@core/entity-tree';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';
import { IconUpload } from '@shared/icon-upload';
import { ProjectTile } from '@shared/project-tile';
import { SwatchPicker } from '@shared/swatch-picker';
import { ConfluenceForm } from './confluence-form';
import { TicketSystemForm } from './ticket-system-form';

interface Draft {
  id: string;
  name: string;
  orgKey: string;
  color: string;
  iconId: string;
  iconAddress: string;
  isDefault: boolean;
  parentId: string;
  revision: number;
  archived: boolean;
  usageCount: number;
}

/**
 * Entities: a tree. PPFA, CX and Personal are ordinary records. The
 * key is a stable slug for links; renaming an entity never renames an org
 * note. The default applies to future projects only.
 */
@Component({
  selector: 'app-entities-settings',
  imports: [
    TicketSystemForm,
    ConfluenceForm,
    Icon,
    IconUpload,
    ProjectTile,
    SwatchPicker,
    NgTemplateOutlet,
  ],
  template: `
    <div class="row">
      <input
        class="field grow"
        placeholder="Search entities"
        aria-label="Search entities"
        [value]="query()"
        (input)="query.set($any($event.target).value)"
      />
      <button
        type="button"
        class="button primary"
        [disabled]="!workspace.writable()"
        (click)="add()"
      >
        <app-icon name="plus" [size]="14" /> Add entity
      </button>
    </div>
    <div class="card">
      <ul class="list">
        @for (node of visible(); track node.entity.id) {
          @let entity = node.entity;
          <li>
            <div class="item" [style.padding-left.px]="14 + node.depth * 24">
              <app-project-tile
                [initial]="entity.name.charAt(0).toUpperCase()"
                [color]="entity.color"
                [iconAddress]="entity.iconAddress"
                [size]="22"
              />
              <span class="name">{{ entity.name }}</span>
              @if (entity.isDefault) {
                <span class="badge">Default</span>
              }
              @if (entity.archived) {
                <span class="count">Archived</span>
              }
              <span class="count">{{
                entity.usageCount === 1 ? '1 project' : entity.usageCount + ' projects'
              }}</span>
              <button
                type="button"
                class="button small"
                [attr.aria-expanded]="draft()?.id === entity.id"
                (click)="edit(entity)"
              >
                Edit
              </button>
            </div>
            @if (draft()?.id === entity.id) {
              <ng-container *ngTemplateOutlet="form" />
            }
          </li>
        } @empty {
          <li class="item">
            <span class="hint">{{
              query() ? 'No entity matches.' : 'No entities yet. Projects can stay unassigned.'
            }}</span>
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
          <div class="two">
            <div>
              <label class="label" for="entity-name">Name</label>
              <input
                id="entity-name"
                class="field"
                [value]="current.name"
                (input)="patch({ name: $any($event.target).value })"
              />
            </div>
            <div>
              <label class="label" for="entity-key">Key for links</label>
              <input
                id="entity-key"
                class="field"
                placeholder="from the name"
                [value]="current.orgKey"
                (input)="patch({ orgKey: $any($event.target).value })"
              />
            </div>
          </div>
          <div>
            <label class="label" for="entity-parent">Inside</label>
            <select
              id="entity-parent"
              class="field"
              (change)="patch({ parentId: $any($event.target).value })"
            >
              <option value="" [selected]="!current.parentId">Nothing (top level)</option>
              @for (node of parents(); track node.entity.id) {
                <option [value]="node.entity.id" [selected]="node.entity.id === current.parentId">
                  {{ indented(node) }}
                </option>
              }
            </select>
            @if (current.parentId) {
              <p class="hint">Without a ticket system of its own, it uses the one above it.</p>
            }
          </div>
          <div>
            <span class="label">Color</span>
            <app-swatch-picker
              [value]="current.color"
              [swatches]="catalog.swatches()"
              [resettable]="false"
              (changed)="patch({ color: $event })"
            />
          </div>
          <app-icon-upload
            [address]="current.iconAddress"
            (changed)="patch({ iconId: $event.id, iconAddress: $event.address })"
          />
          <label class="check">
            <input
              type="checkbox"
              [checked]="current.isDefault"
              [disabled]="current.archived"
              (change)="patch({ isDefault: $any($event.target).checked })"
            />
            Default for new projects
          </label>
          @if (current.id) {
            <app-ticket-system-form [entityId]="current.id" />
            <app-confluence-form [entityId]="current.id" />
          }
          @if (failure()) {
            <p class="error-text" role="alert">{{ failure() }}</p>
          }
          <div class="row">
            @if (current.id) {
              <button
                type="button"
                class="button small"
                [disabled]="busy()"
                (click)="archive(current)"
              >
                {{ current.archived ? 'Restore' : 'Archive' }}
              </button>
              <button
                type="button"
                class="button small danger"
                [disabled]="busy()"
                (click)="remove(current)"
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
              [disabled]="busy() || !current.name.trim()"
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
export class EntitiesSettings {
  protected readonly catalog = inject(CatalogStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  private readonly confirmations = inject(ConfirmationStore);

  protected readonly query = signal('');
  protected readonly draft = signal<Draft | undefined>(undefined);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);
  protected readonly visible = computed(() => {
    const needle = this.query().trim().toLocaleLowerCase();
    return entityTree(this.catalog.entities()).filter(
      (node) => needle === '' || node.entity.name.toLocaleLowerCase().includes(needle),
    );
  });
  protected readonly indented = indented;
  /** An entity cannot go inside itself or anything below it. */
  protected readonly parents = computed(() => {
    const identifier = this.draft()?.id;
    const entities = this.catalog.entities();
    return entityTree(entities).filter(
      (node) => !identifier || !entityAndAbove(entities, node.entity.id).includes(identifier),
    );
  });

  constructor() {
    void this.catalog.reload();
  }

  protected add(): void {
    this.failure.set('');
    this.draft.set({
      id: '',
      name: '',
      orgKey: '',
      color: this.catalog.swatches()[0] ?? '#087565',
      iconId: '',
      iconAddress: '',
      isDefault: false,
      parentId: '',
      revision: 0,
      archived: false,
      usageCount: 0,
    });
  }

  protected edit(entity: Entity): void {
    this.failure.set('');
    this.draft.set(this.draft()?.id === entity.id ? undefined : { ...entity });
  }

  protected patch(change: Partial<Draft>): void {
    this.draft.update((draft) => (draft ? { ...draft, ...change } : draft));
  }

  protected async save(): Promise<void> {
    const draft = this.draft();
    if (!draft) {
      return;
    }
    this.busy.set(true);
    this.failure.set('');
    try {
      await Catalog.SaveEntity(this.workspace.mutation(draft.revision), {
        id: draft.id,
        name: draft.name,
        orgKey: draft.orgKey,
        color: draft.color,
        iconId: draft.iconId,
        isDefault: draft.isDefault,
        parentId: draft.parentId,
      });
      this.draft.set(undefined);
      await this.catalog.reload();
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }

  protected async archive(draft: Draft): Promise<void> {
    try {
      await Catalog.ArchiveEntity(this.workspace.mutation(), draft.id, !draft.archived);
      this.draft.set(undefined);
      await this.catalog.reload();
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }

  /** An entity with projects is archived or its projects are reassigned first. */
  protected async remove(draft: Draft): Promise<void> {
    let reassignTo = '';
    if (draft.usageCount > 0) {
      const choice = await this.confirmations.choose({
        title: `"${draft.name}" still has projects`,
        message: `${draft.usageCount === 1 ? '1 project belongs' : draft.usageCount + ' projects belong'} to this entity. Archive it to keep them as they are, or delete it and leave them unassigned.`,
        confirmLabel: 'Delete and unassign',
        alternativeLabel: 'Archive instead',
        tone: 'danger',
      });
      if (choice === 'cancelled') {
        return;
      }
      if (choice === 'alternative') {
        await this.archive({ ...draft, archived: false });
        return;
      }
      reassignTo = 'unassigned';
    } else if (
      !(await this.confirmations.ask({
        title: `Delete "${draft.name}"?`,
        message: 'No project uses this entity.',
        confirmLabel: 'Delete',
        tone: 'danger',
      }))
    ) {
      return;
    }
    this.busy.set(true);
    try {
      await Catalog.DeleteEntity(this.workspace.mutation(), draft.id, reassignTo);
      this.draft.set(undefined);
      await this.catalog.reload();
      this.toasts.show('Deleted ' + draft.name, 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
