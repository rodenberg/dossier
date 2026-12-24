import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import type { Project } from '@backend/domain';
import { Service as Catalog } from '@backend/features/catalog';
import { CatalogStore } from '@core/catalog-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { ProjectTile } from '@shared/project-tile';
import { ProjectFilters } from './project-filters';
import { ProjectFilterStore } from './project-filter-store';

/** How many projects show before "Show all". */
const RECENT = 20;

/** The page of the projects folder: the projects changed last, first. */
@Component({
  selector: 'app-project-overview',
  imports: [ProjectTile, ProjectFilters],
  template: `
    @if (ui.projectFiltersOpen()) {
      <app-project-filters />
    }
    <div class="heading">
      <h2>Recent projects</h2>
      @if (filters.active()) {
        <span class="muted">{{ hidden() }} hidden by filters</span>
        <button type="button" class="button small" (click)="filters.clear()">Show all</button>
      }
    </div>
    <ul>
      @for (project of listed(); track project.id) {
        <li>
          <button type="button" class="row" (click)="view.openFolder(project.rootPath)">
            <app-project-tile
              [initial]="project.initial"
              [color]="project.color"
              [iconAddress]="project.iconAddress"
              [size]="24"
            />
            <span class="name">{{ project.displayName }}</span>
            @for (tag of project.tags; track tag.id) {
              <span class="tag" [style.border-color]="tag.color">{{ tag.label }}</span>
            }
            <span class="muted detail">{{ project.entity?.name }}</span>
            <span class="muted detail">{{ project.status }}</span>
            <span class="muted date">{{ changed(project) }}</span>
          </button>
        </li>
      } @empty {
        <li class="muted empty">
          {{ catalog.projects().length ? 'Every project is hidden.' : 'No projects yet.' }}
        </li>
      }
    </ul>
    @if (matching().length > listed().length) {
      <button type="button" class="button small" (click)="everything.set(true)">
        Show all {{ matching().length }}
      </button>
    }
  `,
  styles: `
    :host {
      display: block;
      max-width: 900px;
      margin: 0 auto;
      padding: 24px 26px 60px;
    }
    .heading {
      display: flex;
      align-items: center;
      gap: 10px;
      margin-bottom: 8px;
    }
    h2 {
      flex: 1;
      margin: 0;
      color: var(--color-ink-strong);
      font-size: 16px;
      font-weight: 600;
    }
    ul {
      margin: 0 0 12px;
      padding: 0;
      list-style: none;
    }
    li {
      border-bottom: 1px solid var(--color-border);
    }
    .row {
      display: flex;
      align-items: center;
      gap: 10px;
      width: 100%;
      padding: 9px 6px;
      border: none;
      background: none;
      color: inherit;
      text-align: left;
      cursor: pointer;
    }
    .row:hover {
      background: var(--color-hover);
    }
    .name {
      flex: 1;
      min-width: 0;
      overflow: hidden;
      color: var(--color-ink-strong);
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .tag {
      padding: 0 7px;
      border: 1px solid;
      border-radius: 9px;
      font-size: var(--text-sm);
    }
    .detail,
    .date {
      font-size: var(--text-sm);
      white-space: nowrap;
    }
    .date {
      min-width: 84px;
      text-align: right;
    }
    .empty {
      padding: 14px 6px;
    }
  `,
})
export class ProjectOverview {
  protected readonly catalog = inject(CatalogStore);
  protected readonly filters = inject(ProjectFilterStore);
  protected readonly ui = inject(UiStore);
  protected readonly view = inject(ViewStore);
  private readonly workspace = inject(WorkspaceStore);

  private readonly activity = signal<Partial<Record<string, string>>>({});
  protected readonly everything = signal(false);
  private readonly attached = computed(() =>
    this.catalog.projects().filter((project) => project.rootPath !== ''),
  );
  protected readonly matching = computed(() =>
    this.attached()
      .filter((project) => this.filters.shows(project))
      .sort(
        (first, second) =>
          this.time(second) - this.time(first) ||
          first.displayName.localeCompare(second.displayName),
      ),
  );
  protected readonly listed = computed(() =>
    this.everything() ? this.matching() : this.matching().slice(0, RECENT),
  );
  protected readonly hidden = computed(() => this.attached().length - this.matching().length);

  constructor() {
    void this.catalog.reload();
    effect(() => {
      this.catalog.projects();
      this.workspace.sequence();
      untracked(() => void this.loadActivity());
    });
  }

  private async loadActivity(): Promise<void> {
    this.activity.set((await Catalog.ProjectActivity()) ?? {});
  }

  private time(project: Project): number {
    return Date.parse(this.activity()[project.id] ?? '') || 0;
  }

  protected changed(project: Project): string {
    const time = this.time(project);
    return time
      ? new Date(time).toLocaleDateString(undefined, {
          year: 'numeric',
          month: 'short',
          day: 'numeric',
        })
      : '';
  }
}
