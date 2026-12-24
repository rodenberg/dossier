import { Component, computed, inject } from '@angular/core';
import { CatalogStore } from '@core/catalog-store';
import { entityAndAbove, entityTree } from '@core/entity-tree';
import { NO_ENTITY, ProjectFilterStore, type FilterGroup } from './project-filter-store';

interface Option {
  value: string;
  label: string;
  depth: number;
  /** Hidden along with an entity above it. */
  covered?: boolean;
}

/** A checkbox per entity, tag and status; unchecking hides its projects. */
@Component({
  selector: 'app-project-filters',
  template: `
    @for (group of groups(); track group.key) {
      <fieldset>
        <legend>{{ group.title }}</legend>
        @for (option of group.options; track option.value) {
          <label [style.padding-left.px]="option.depth * 16">
            <input
              type="checkbox"
              [checked]="!option.covered && !filters.isHidden(group.key, option.value)"
              [disabled]="option.covered"
              (change)="filters.toggle(group.key, option.value)"
            />
            {{ option.label }}
          </label>
        }
      </fieldset>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-wrap: wrap;
      align-items: flex-start;
      gap: 12px;
      margin-bottom: 20px;
    }
    fieldset {
      flex: 1 1 180px;
      max-height: 220px;
      margin: 0;
      padding: 8px 12px 10px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
    }
    legend {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    label {
      display: flex;
      align-items: center;
      gap: 7px;
      padding-block: 3px;
    }
  `,
})
export class ProjectFilters {
  private readonly catalog = inject(CatalogStore);
  protected readonly filters = inject(ProjectFilterStore);

  protected readonly groups = computed(() => {
    const statuses = [...new Set(this.catalog.projects().map((project) => project.status))];
    const groups: { key: FilterGroup; title: string; options: Option[] }[] = [
      {
        key: 'entities',
        title: 'Entities',
        options: [
          ...entityTree(this.catalog.entities()).map((node) => ({
            value: node.entity.id,
            label: node.entity.name,
            depth: node.depth,
            covered: entityAndAbove(this.catalog.entities(), node.entity.parentId).some((above) =>
              this.filters.isHidden('entities', above),
            ),
          })),
          { value: NO_ENTITY, label: 'No entity', depth: 0 },
        ],
      },
      {
        key: 'tags',
        title: 'Tags',
        options: this.catalog.tags().map((tag) => ({ value: tag.id, label: tag.label, depth: 0 })),
      },
      {
        key: 'statuses',
        title: 'Status',
        options: statuses
          .filter((status) => status !== '')
          .sort()
          .map((status) => ({ value: status, label: status, depth: 0 })),
      },
    ];
    return groups.filter((group) => group.options.length > 0);
  });
}
