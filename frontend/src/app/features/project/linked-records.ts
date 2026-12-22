import { Component, OnInit, inject, input, output, signal } from '@angular/core';
import { ApplicationService } from '@backend/app';
import { Service as Catalog } from '@backend/features/catalog';
import type { Linked } from '@backend/features/catalog';
import { ToastStore } from '@core/toast-store';
import { ViewStore } from '@core/view-store';

/** Tickets, meetings, activities and notes tied to a project. */
@Component({
  selector: 'app-linked-records',
  template: `
    <h4>Linked records</h4>
    <ul>
      @for (record of records(); track $index) {
        <li>
          <button type="button" (click)="open(record)">
            <span class="kind">{{ record.kind }}</span>
            <span>{{ record.title }}</span>
            <span class="kind">{{ day(record.when) }}</span>
          </button>
        </li>
      } @empty {
        <li class="kind">Nothing yet. Write &#64;tag in a meeting or note to link it.</li>
      }
    </ul>
  `,
  styles: `
    h4 {
      margin: 16px 0 6px;
    }
    ul {
      max-height: 220px;
      margin: 0;
      padding: 0;
      overflow: auto;
      list-style: none;
    }
    button {
      display: grid;
      grid-template-columns: 70px 1fr auto;
      gap: 8px;
      width: 100%;
      padding: 4px 0;
      border: none;
      background: transparent;
      color: var(--color-ink);
      text-align: left;
      cursor: pointer;
    }
    .kind {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
  `,
})
export class LinkedRecords implements OnInit {
  readonly projectId = input.required<string>();
  readonly opened = output<void>();
  private readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  protected readonly records = signal<Linked[]>([]);

  ngOnInit(): void {
    void Catalog.LinkedRecords(this.projectId()).then(
      (records) => this.records.set(records ?? []),
      (error) => this.toasts.showFailure(error),
    );
  }

  protected day(when: string): string {
    return when ? new Date(when).toLocaleDateString() : '';
  }

  protected open(record: Linked): void {
    if (record.url) {
      void ApplicationService.OpenURL(record.url).catch((error) => this.toasts.showFailure(error));
    } else if (record.path) {
      this.opened.emit();
      void this.view.openFile(record.path);
    }
  }
}
