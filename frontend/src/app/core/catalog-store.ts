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

  private request = 0;
  private loadedSequence = -1;

  async reload(): Promise<void> {
    const request = ++this.request;
    const sequence = this.workspace.sequence();
    const switched = this.loadedSequence !== sequence;
    this.loadedSequence = sequence;
    if (switched || !this.workspace.open()) {
      this.companies.set([]);
      this.tags.set([]);
      this.projects.set([]);
      if (!this.workspace.open()) return;
    }
    const [companies, tags, projects] = await Promise.all([
      Catalog.ListCompanies(),
      Catalog.ListTags(),
      Catalog.ListProjects(),
    ]);
    if (request !== this.request || sequence !== this.workspace.sequence()) return;
    this.companies.set(companies ?? []);
    this.tags.set(tags ?? []);
    this.projects.set(projects ?? []);
  }

  project(identifier: string): Project | undefined {
    return this.projects().find((project) => project.id === identifier);
  }
}
