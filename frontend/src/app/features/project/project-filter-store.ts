import { Injectable, computed, effect, inject, signal, untracked } from '@angular/core';
import type { Project } from '@backend/domain';
import { CatalogStore } from '@core/catalog-store';
import { entityAndAbove } from '@core/entity-tree';
import { WorkspaceStore } from '@core/workspace-store';

export type FilterGroup = 'entities' | 'tags' | 'statuses';
type Hidden = Record<FilterGroup, string[]>;

/** The entity filter entry of projects without one. */
export const NO_ENTITY = 'none';

const nothing = (): Hidden => ({ entities: [], tags: [], statuses: [] });

/** What the projects page hides, remembered for each dossier on this Mac. */
@Injectable({ providedIn: 'root' })
export class ProjectFilterStore {
  private readonly catalog = inject(CatalogStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly hidden = signal<Hidden>(nothing());
  private readonly key = computed(() => 'projectFilters:' + this.workspace.state().workspaceId);

  readonly active = computed(() => Object.values(this.hidden()).some((list) => list.length > 0));

  constructor() {
    effect(() => {
      const key = this.key();
      untracked(() => this.hidden.set(read(key)));
    });
  }

  isHidden(group: FilterGroup, value: string): boolean {
    return this.hidden()[group].includes(value);
  }

  toggle(group: FilterGroup, value: string): void {
    const list = this.hidden()[group];
    this.save({
      ...this.hidden(),
      [group]: list.includes(value) ? list.filter((other) => other !== value) : [...list, value],
    });
  }

  clear(): void {
    this.save(nothing());
  }

  /** Hiding an entity hides the ones inside it; any hidden tag hides. */
  shows(project: Project): boolean {
    const entities = project.entity
      ? entityAndAbove(this.catalog.entities(), project.entity.id)
      : [NO_ENTITY];
    return (
      !entities.some((identifier) => this.isHidden('entities', identifier)) &&
      !(project.tags ?? []).some((tag) => this.isHidden('tags', tag.id)) &&
      !this.isHidden('statuses', project.status)
    );
  }

  private save(hidden: Hidden): void {
    this.hidden.set(hidden);
    localStorage.setItem(this.key(), JSON.stringify(hidden));
  }
}

function read(key: string): Hidden {
  try {
    return { ...nothing(), ...JSON.parse(localStorage.getItem(key) ?? '{}') };
  } catch {
    return nothing();
  }
}
