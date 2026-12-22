import { Component, inject } from '@angular/core';
import { DatePipe, DecimalPipe } from '@angular/common';
import { InboxStore } from '@core/inbox-store';
import { ToastStore } from '@core/toast-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';

/** The files in the inbox at this moment. */
@Component({
  selector: 'app-inbox-now',
  imports: [DatePipe, DecimalPipe],
  template: `
    @if (inbox.contents()?.blocked) {
      <p class="hint">{{ inbox.contents()?.blocked }} file(s) cannot be read yet.</p>
    }
    <ul class="list">
      @for (file of inbox.contents()?.files; track file.path) {
        <li class="line">
          <div class="text">
            <span class="name">{{ file.name }}</span>
            <span class="hint">
              {{ file.path }} · {{ file.size / 1024 | number: '1.0-1' }} KB ·
              {{ file.modified | date: 'medium' }}
              @if (file.rule) {
                · rule “{{ file.rule }}”
              }
            </span>
            @if (file.reason) {
              <span class="hint">{{ file.reason }}</span>
            }
          </div>
          <span class="state" [attr.data-state]="file.state">
            {{ file.state === 'review' ? 'needs review' : file.state }}
          </span>
          @if (file.reviewId) {
            <button type="button" class="button small" (click)="view.openReview()">Review</button>
            <button
              type="button"
              class="button small"
              [disabled]="!workspace.writable()"
              (click)="again(file.reviewId)"
            >
              Process again
            </button>
          }
        </li>
      } @empty {
        <li class="empty">The inbox is empty.</li>
      }
    </ul>
  `,
  styleUrl: './inbox.css',
})
export class InboxNow {
  protected readonly inbox = inject(InboxStore);
  protected readonly view = inject(ViewStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);

  protected async again(itemId: string): Promise<void> {
    try {
      await this.inbox.reprocess(itemId);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
