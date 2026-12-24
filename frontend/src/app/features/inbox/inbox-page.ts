import { Component, inject, signal } from '@angular/core';
import { InboxStore } from '@core/inbox-store';
import { InboxHistory } from './inbox-history';
import { InboxNow } from './inbox-now';
import { InboxRules } from './inbox-rules';

type Tab = 'now' | 'history' | 'rules';

/** The inbox: apart from the folder tree, with its history and rules. */
@Component({
  selector: 'app-inbox-page',
  imports: [InboxNow, InboxHistory, InboxRules],
  template: `
    <header>
      <h1>Inbox</h1>
      <p>Meetings and activity digests dropped into “∞/inbox” are filed in the journal.</p>
      <p>
        @if (inbox.contents()?.folder) {
          Other files dropped into “{{ inbox.contents()?.folder }}” are picked up here.
        } @else {
          No inbox folder is set. Choose one in Settings, under General.
        }
      </p>
      <nav aria-label="Inbox views">
        @for (entry of tabs; track entry.id) {
          <button
            type="button"
            class="button small"
            [class.primary]="tab() === entry.id"
            [attr.aria-pressed]="tab() === entry.id"
            (click)="tab.set(entry.id)"
          >
            {{ entry.label }}
          </button>
        }
      </nav>
    </header>
    @switch (tab()) {
      @case ('now') {
        <app-inbox-now />
      }
      @case ('history') {
        <app-inbox-history />
      }
      @case ('rules') {
        <app-inbox-rules />
      }
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: 14px;
      height: 100%;
      padding: 24px;
      overflow: auto;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-paper);
    }
    h1 {
      margin: 0;
      font-size: var(--text-xl);
    }
    p {
      margin: 4px 0 8px;
      color: var(--color-secondary);
    }
    nav {
      display: flex;
      gap: 6px;
    }
  `,
})
export class InboxPage {
  protected readonly inbox = inject(InboxStore);
  protected readonly tab = signal<Tab>('now');
  protected readonly tabs: { id: Tab; label: string }[] = [
    { id: 'now', label: 'In the inbox' },
    { id: 'history', label: 'Recently processed' },
    { id: 'rules', label: 'Rules' },
  ];

  constructor() {
    void this.inbox.reload();
  }
}
