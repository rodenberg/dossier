import { Component, inject, signal } from '@angular/core';
import { Service as Logs } from '@backend/features/logs';
import type { Entry } from '@backend/features/logs';
import { ToastStore } from '@core/toast-store';

const CATEGORIES = ['indexing', 'reindex', 'inbox', 'sandbox', 'delete', 'files', 'pdf', 'tickets', 'confluence'];

/** What Dossier did over the last 90 days, newest first. */
@Component({
  selector: 'app-logs-settings',
  template: `
    <div class="row">
      <select class="field" aria-label="Category" (change)="filter($any($event.target).value)">
        <option value="">All</option>
        @for (name of categories; track name) {
          <option [value]="name">{{ name }}</option>
        }
      </select>
      <input
        class="field grow"
        placeholder="Search logs"
        aria-label="Search logs"
        (input)="search($any($event.target).value)"
      />
      <button type="button" class="button" (click)="load()">Refresh</button>
    </div>
    <div class="card">
      @for (entry of entries(); track $index) {
        <div class="entry">
          <span class="hint">{{ moment(entry.at) }} · {{ entry.category }}</span>
          <span>{{ entry.message }}</span>
        </div>
      } @empty {
        <p class="block hint">Nothing logged.</p>
      }
    </div>
    @if (more()) {
      <button type="button" class="button" (click)="load(entries().length)">Show older</button>
    }
  `,
  styleUrl: './settings-card.css',
  styles: `
    .entry {
      display: flex;
      flex-direction: column;
      padding: 6px 14px;
      border-bottom: 1px solid var(--color-border);
      overflow-wrap: anywhere;
      user-select: text;
    }
    .entry:last-child {
      border-bottom: none;
    }
  `,
})
export class LogsSettings {
  private readonly toasts = inject(ToastStore);
  protected readonly categories = CATEGORIES;
  protected readonly entries = signal<Entry[]>([]);
  protected readonly more = signal(false);
  private category = '';
  private query = '';
  private request = 0;

  constructor() {
    void this.load();
  }

  protected filter(category: string): void {
    this.category = category;
    void this.load();
  }

  protected search(query: string): void {
    this.query = query;
    void this.load();
  }

  protected async load(offset = 0): Promise<void> {
    const request = ++this.request;
    try {
      const page = await Logs.List(this.category, this.query, offset);
      if (request !== this.request) return;
      const found = page.entries ?? [];
      this.entries.update((entries) => (offset ? [...entries, ...found] : found));
      this.more.set(page.more);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected moment(at: unknown): string {
    return new Date(at as string).toLocaleString();
  }
}
