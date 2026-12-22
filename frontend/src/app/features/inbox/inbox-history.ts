import { Component, inject, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { InboxStore } from '@core/inbox-store';
import { InboxDetail } from './inbox-detail';

/** What was recently processed; a row opens its details. */
@Component({
  selector: 'app-inbox-history',
  imports: [DatePipe, InboxDetail],
  template: `
    <ul class="list">
      @for (item of inbox.history(); track item.id) {
        <li>
          <button
            type="button"
            class="line"
            [attr.aria-expanded]="open() === item.id"
            (click)="open.set(open() === item.id ? '' : item.id)"
          >
            <span class="text">
              <span class="name">{{ item.name }}</span>
              <span class="hint">{{ item.processedAt | date: 'medium' }} · {{ item.message }}</span>
            </span>
            <span class="state" [attr.data-state]="item.status">
              {{ item.status === 'review' ? 'sent to review' : item.status }}
            </span>
          </button>
          @if (open() === item.id) {
            <app-inbox-detail [item]="item" />
          }
        </li>
      } @empty {
        <li class="empty">Nothing has been processed yet.</li>
      }
    </ul>
  `,
  styleUrl: './inbox.css',
  styles: `
    button.line {
      border: none;
      background: transparent;
      text-align: left;
      cursor: pointer;
    }
    button.line:hover {
      background: var(--color-hover);
    }
  `,
})
export class InboxHistory {
  protected readonly inbox = inject(InboxStore);
  protected readonly open = signal('');
}
