import { Component, computed, inject, signal } from '@angular/core';
import { DomSanitizer } from '@angular/platform-browser';
import { Service as Navigation } from '@backend/features/navigation';
import { Service as Search } from '@backend/features/search';
import type { Facets, Filters, Response, Result } from '@backend/features/search';
import { displayPath, parentPath } from '@core/paths';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { Autofocus } from '@shared/autofocus';
import { FileIcon } from '@shared/file-icon';
import { Icon } from '@shared/icon';

const SEARCH_DELAY_MILLISECONDS = 120;
const NO_FILTERS: Filters = {
  projects: [],
  entities: [],
  tags: [],
  personal: '',
  types: [],
  folder: '',
};

type FilterGroup = 'projects' | 'entities' | 'tags' | 'types';

/**
 * Search. The whole field is the target of ⌘K. An empty query shows the
 * recent files; results rank exact titles first, then prefixes, names and
 * paths, then full text. Filters combine with AND across categories and OR
 * within one. Escape closes the panel and the tree is as it was.
 */
@Component({
  selector: 'app-search-panel',
  imports: [Icon, FileIcon, Autofocus],
  host: { '(document:keydown.escape)': 'close($event)' },
  template: `
    <div class="veil" (mousedown)="ui.searchOpen.set(false)"></div>
    <section class="panel" role="dialog" aria-modal="true" aria-label="Search dossier">
      <div class="query">
        <app-icon name="search" [size]="16" />
        <input
          autofocus
          placeholder="Search dossier"
          aria-label="Search dossier"
          role="combobox"
          aria-expanded="true"
          aria-controls="search-results"
          [value]="query()"
          (input)="setQuery($any($event.target).value)"
          (keydown)="onKey($event)"
        />
        <button
          type="button"
          class="button small"
          [class.primary]="filtersOpen()"
          [attr.aria-expanded]="filtersOpen()"
          (click)="toggleFilters()"
        >
          <app-icon name="filter" [size]="12" /> Filters{{
            activeFilters() ? ' (' + activeFilters() + ')' : ''
          }}
        </button>
      </div>

      @if (filtersOpen() && facets(); as available) {
        <div class="filters">
          @for (group of groups; track group.key) {
            @if (available[group.key]?.length) {
              <div class="group" role="group">
                <span class="legend">{{ group.label }}</span>
                <div class="options">
                  @for (option of available[group.key]; track option.id) {
                    <button
                      type="button"
                      class="option"
                      [attr.aria-pressed]="isOn(group.key, option.id)"
                      (click)="toggle(group.key, option.id)"
                    >
                      @if (option.color) {
                        <span class="dot" [style.background]="option.color"></span>
                      }
                      {{ option.label }}
                    </button>
                  }
                </div>
              </div>
            }
          }
          <div class="group" role="group">
            <span class="legend">Personal</span>
            <div class="options">
              <button
                type="button"
                class="option"
                [attr.aria-pressed]="filters().personal === 'yes'"
                (click)="setPersonal('yes')"
              >
                Yes
              </button>
              <button
                type="button"
                class="option"
                [attr.aria-pressed]="filters().personal === 'no'"
                (click)="setPersonal('no')"
              >
                No
              </button>
            </div>
          </div>
          <div class="group" role="group">
            <span class="legend">Folder</span>
            <div class="options">
              <button
                type="button"
                class="option"
                [attr.aria-pressed]="filters().folder !== ''"
                [disabled]="view.currentFolder() === '' && filters().folder === ''"
                (click)="toggleFolder()"
              >
                {{
                  filters().folder
                    ? label(filters().folder)
                    : 'Only in ' + label(view.currentFolder())
                }}
              </button>
            </div>
          </div>
          @if (activeFilters()) {
            <button type="button" class="button small" (click)="clearFilters()">
              Clear filters
            </button>
          }
        </div>
      }

      @if (response()?.partial) {
        <p class="partial">
          <app-icon name="refresh" [size]="12" /> Index coverage is partial. Results may be
          incomplete; file names still work.
        </p>
      }

      <ul id="search-results" class="results scroll" role="listbox">
        @if (heading()) {
          <li class="eyebrow heading">{{ heading() }}</li>
        }
        @for (result of results(); track result.path; let index = $index) {
          <li>
            <div
              class="result"
              role="option"
              [class.active]="index === highlighted()"
              [attr.aria-selected]="index === highlighted()"
              (mouseenter)="highlighted.set(index)"
              (click)="open(result.path)"
            >
              <app-file-icon [type]="result.type" [size]="20" />
              <div class="text">
                <span class="title">{{ result.title }}</span>
                <span class="path"
                  >{{ label(result.parentPath)
                  }}{{ result.projectName ? ' · ' + result.projectName : '' }}</span
                >
                @if (result.excerpt) {
                  <span class="excerpt" [innerHTML]="excerpt(result)"></span>
                }
              </div>
              @if (result.companion; as companion) {
                <button
                  type="button"
                  class="button small"
                  (click)="$event.stopPropagation(); open(companion.path)"
                >
                  <app-file-icon [type]="companion.type" [size]="14" /> Open
                  {{ companion.type.label }}
                </button>
              }
            </div>
          </li>
        } @empty {
          <li class="none">
            @if (loading()) {
              Searching…
            } @else if (query().trim() || activeFilters()) {
              No results.
              @if (activeFilters()) {
                <button type="button" class="button small" (click)="clearFilters()">
                  Clear filters
                </button>
              }
            } @else {
              Type to search titles, file names and note text.
            }
          </li>
        }
      </ul>
    </section>
  `,
  styles: `
    .veil {
      position: fixed;
      inset: 0;
      z-index: 80;
      background: var(--color-backdrop);
    }
    .panel {
      position: fixed;
      top: 9vh;
      left: 50%;
      z-index: 81;
      display: flex;
      flex-direction: column;
      width: min(576px, calc(100vw - 26px));
      max-height: 78vh;
      transform: translateX(-50%);
      border: 1px solid var(--color-border);
      border-radius: var(--radius-modal);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
    }
    .query {
      display: flex;
      flex: none;
      align-items: center;
      gap: 10px;
      padding: 12px 12px;
      border-bottom: 1px solid var(--color-border);
      color: var(--color-secondary);
    }
    .query input {
      flex: 1;
      min-width: 0;
      height: 26px;
      border: none;
      background: transparent;
      color: var(--color-ink-strong);
      font-size: var(--text-lg);
      outline: none;
      user-select: text;
    }
    .filters {
      display: flex;
      flex: none;
      flex-direction: column;
      gap: 8px;
      max-height: 40vh;
      padding: 10px 12px;
      overflow: auto;
      border-bottom: 1px solid var(--color-border);
    }
    .group {
      display: grid;
      flex: none;
      grid-template-columns: 76px minmax(0, 1fr);
      align-items: start;
      gap: 6px;
    }
    .legend {
      padding-top: 4px;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .options {
      display: flex;
      flex-wrap: wrap;
      gap: 5px;
    }
    .option {
      display: inline-flex;
      align-items: center;
      gap: 5px;
      flex: none;
      max-width: 100%;
      height: 22px;
      padding: 0 8px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      border: 1px solid var(--color-border);
      border-radius: 999px;
      background: transparent;
      font-size: var(--text-sm);
      cursor: pointer;
    }
    .option[aria-pressed='true'] {
      border-color: var(--color-accent);
      background: var(--color-selection);
      font-weight: 600;
    }
    .option:disabled {
      opacity: 0.5;
      cursor: default;
    }
    .dot {
      width: 6px;
      height: 6px;
      border-radius: 50%;
    }
    .partial {
      display: flex;
      flex: none;
      gap: 6px;
      align-items: center;
      margin: 0;
      padding: 6px 12px;
      background: var(--color-warning-soft);
      font-size: var(--text-sm);
    }
    .results {
      flex: 1;
      min-height: 0;
      margin: 0;
      padding: 6px;
      list-style: none;
    }
    .heading {
      padding: 5px 8px;
    }
    .result {
      display: flex;
      align-items: center;
      gap: 12px;
      padding: 8px 10px;
      border-radius: var(--radius-md);
      cursor: pointer;
    }
    .result.active {
      background: var(--color-selection);
    }
    .text {
      display: flex;
      flex: 1;
      flex-direction: column;
      min-width: 0;
    }
    .title {
      overflow: hidden;
      color: var(--color-ink-strong);
      font-weight: 600;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .path,
    .excerpt {
      overflow: hidden;
      color: var(--color-secondary);
      font-size: var(--text-sm);
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .none {
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 16px 10px;
      color: var(--color-secondary);
    }
  `,
})
export class SearchPanel {
  protected readonly ui = inject(UiStore);
  protected readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  private readonly sanitizer = inject(DomSanitizer);

  protected readonly query = signal('');
  protected readonly filters = signal<Filters>(NO_FILTERS);
  protected readonly filtersOpen = signal(false);
  protected readonly facets = signal<Facets | undefined>(undefined);
  protected readonly response = signal<Response | undefined>(undefined);
  protected readonly recents = signal<Result[]>([]);
  protected readonly loading = signal(false);
  protected readonly highlighted = signal(0);
  protected readonly groups: { key: FilterGroup; label: string }[] = [
    { key: 'projects', label: 'Project' },
    { key: 'entities', label: 'Entity' },
    { key: 'tags', label: 'Tag' },
    { key: 'types', label: 'File type' },
  ];
  private timer: ReturnType<typeof setTimeout> | undefined;
  private request = 0;

  protected readonly activeFilters = computed(() => {
    const filters = this.filters();
    return (
      (filters.projects?.length ?? 0) +
      (filters.entities?.length ?? 0) +
      (filters.tags?.length ?? 0) +
      (filters.types?.length ?? 0) +
      (filters.personal ? 1 : 0) +
      (filters.folder ? 1 : 0)
    );
  });

  /** An empty search shows the recent files. */
  protected readonly showsRecents = computed(
    () => this.query().trim() === '' && this.activeFilters() === 0,
  );
  protected readonly results = computed(() =>
    this.showsRecents() ? this.recents() : (this.response()?.results ?? []),
  );
  protected readonly heading = computed(() => {
    if (this.showsRecents()) {
      return this.recents().length ? 'Recent' : '';
    }
    const total = this.response()?.total ?? 0;
    return total > this.results().length ? `Showing ${this.results().length} of ${total}` : '';
  });

  constructor() {
    void Navigation.Recents().then((entries) =>
      this.recents.set(
        (entries ?? []).map((entry) => ({
          path: entry.path,
          name: entry.name,
          title: entry.name,
          parentPath: parentPath(entry.path),
          excerpt: '',
          type: entry.type,
          companion: null,
          projectName: '',
          projectColor: '',
        })),
      ),
    );
  }

  protected label(path: string): string {
    return displayPath(path);
  }

  /** The excerpt is escaped by the backend; only its marks are HTML. */
  protected excerpt(result: Result) {
    return this.sanitizer.bypassSecurityTrustHtml(result.excerpt);
  }

  protected setQuery(value: string): void {
    this.query.set(value);
    this.schedule();
  }

  private schedule(): void {
    clearTimeout(this.timer);
    this.request++;
    this.response.set(undefined);
    this.highlighted.set(0);
    if (this.showsRecents()) {
      this.loading.set(false);
      return;
    }
    this.loading.set(true);
    this.timer = setTimeout(() => void this.run(), SEARCH_DELAY_MILLISECONDS);
  }

  private async run(): Promise<void> {
    const request = this.request;
    try {
      const response = await Search.Search({
        query: this.query(),
        filters: this.filters(),
        limit: 40,
      });
      if (request === this.request) {
        this.response.set(response);
      }
    } catch (error) {
      if (request === this.request) this.toasts.showFailure(error);
    } finally {
      if (request === this.request) {
        this.loading.set(false);
      }
    }
  }

  ngOnDestroy(): void {
    clearTimeout(this.timer);
    this.request++;
  }

  protected toggleFilters(): void {
    this.filtersOpen.update((open) => !open);
    if (!this.facets()) {
      void Search.Facets().then((facets) => this.facets.set(facets));
    }
  }

  protected isOn(group: FilterGroup, identifier: string): boolean {
    return (this.filters()[group] ?? []).includes(identifier);
  }

  protected toggle(group: FilterGroup, identifier: string): void {
    this.filters.update((filters) => {
      const current = filters[group] ?? [];
      const next = current.includes(identifier)
        ? current.filter((value) => value !== identifier)
        : [...current, identifier];
      return { ...filters, [group]: next };
    });
    this.schedule();
  }

  protected setPersonal(value: 'yes' | 'no'): void {
    this.filters.update((filters) => ({
      ...filters,
      personal: filters.personal === value ? '' : value,
    }));
    this.schedule();
  }

  protected toggleFolder(): void {
    this.filters.update((filters) => ({
      ...filters,
      folder: filters.folder ? '' : this.view.currentFolder(),
    }));
    this.schedule();
  }

  /** Every filter is cleared in one action. */
  protected clearFilters(): void {
    this.filters.set(NO_FILTERS);
    this.schedule();
  }

  protected onKey(event: KeyboardEvent): void {
    const results = this.results();
    if (event.key === 'ArrowDown' && results.length) {
      event.preventDefault();
      this.highlighted.update((index) => (index + 1) % results.length);
    } else if (event.key === 'ArrowUp' && results.length) {
      event.preventDefault();
      this.highlighted.update((index) => (index - 1 + results.length) % results.length);
    } else if (event.key === 'Enter' && results[this.highlighted()]) {
      event.preventDefault();
      this.open(results[this.highlighted()].path);
    }
  }

  protected open(path: string): void {
    this.ui.searchOpen.set(false);
    void this.view.openFile(path);
  }

  protected close(event: Event): void {
    event.preventDefault();
    this.ui.searchOpen.set(false);
  }
}
