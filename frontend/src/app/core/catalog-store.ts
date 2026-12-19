import { Injectable, computed, inject, signal } from '@angular/core';
import type { Company, Project, Tag } from '@backend/domain';
import { Service as Catalog } from '@backend/features/catalog';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WorkspaceStore } from './workspace-store';

/** Companies, tags and projects of the open dossier. */
@Injectable({ providedIn: 'root' })
export class CatalogStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly companies = signal<Company[]>([]);
  readonly tags = signal<Tag[]>([]);
  readonly projects = signal<Project[]>([]);
  readonly swatches = signal<string[]>([]);
  /** Companies offered in pickers: archived ones are left out. */
  readonly activeCompanies = computed(() =>
    this.companies().filter((company) => !company.archived),
  );
  readonly defaultCompany = computed(() => this.companies().find((company) => company.isDefault));

  constructor() {
    onRuntimeEvent('catalog:changed', () => void this.reload());
    void Catalog.Swatches().then((swatches) => this.swatches.set(swatches ?? []));
  }

  async reload(): Promise<void> {
    if (!this.workspace.open()) {
      this.companies.set([]);
      this.tags.set([]);
      this.projects.set([]);
      return;
    }
    const [companies, tags, projects] = await Promise.all([
      Catalog.ListCompanies(),
      Catalog.ListTags(),
      Catalog.ListProjects(),
    ]);
    this.companies.set(companies ?? []);
    this.tags.set(tags ?? []);
    this.projects.set(projects ?? []);
  }

  project(identifier: string): Project | undefined {
    return this.projects().find((project) => project.id === identifier);
  }
}
