import { Component, inject } from '@angular/core';
import { ConfirmationStore } from '@core/confirmation-store';
import { Autofocus } from './autofocus';
import { DialogFrame } from './dialog-frame';

/** Asks the pending confirmation of the confirmation store. */
@Component({
  selector: 'app-confirmation-dialog',
  imports: [DialogFrame, Autofocus],
  template: `
    @if (confirmations.pending(); as pending) {
      <app-dialog-frame
        [title]="pending.title"
        [width]="380"
        (closed)="confirmations.settle('cancelled')"
      >
        <p>{{ pending.message }}</p>
        @if (pending.details?.length) {
          <ul>
            @for (detail of pending.details; track $index) {
              <li>{{ detail }}</li>
            }
          </ul>
        }
        <ng-container dialog-footer>
          <button type="button" class="button quiet" (click)="confirmations.settle('cancelled')">
            Cancel
          </button>
          @if (pending.alternativeLabel) {
            <button type="button" class="button" (click)="confirmations.settle('alternative')">
              {{ pending.alternativeLabel }}
            </button>
          }
          <button
            type="button"
            class="button"
            autofocus
            [class.danger]="pending.tone === 'danger'"
            [class.primary]="pending.tone === 'primary'"
            (click)="confirmations.settle('confirmed')"
          >
            {{ pending.confirmLabel }}
          </button>
        </ng-container>
      </app-dialog-frame>
    }
  `,
  styles: `
    p {
      margin: 0;
      color: var(--color-secondary);
      line-height: 1.5;
    }
    ul {
      margin: 0;
      padding-left: 14px;
      color: var(--color-ink);
      font-size: var(--text-sm);
      user-select: text;
    }
    li {
      margin: 3px 0;
      overflow-wrap: anywhere;
    }
  `,
})
export class ConfirmationDialog {
  protected readonly confirmations = inject(ConfirmationStore);
}
