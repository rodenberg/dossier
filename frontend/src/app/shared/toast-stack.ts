import { Component, inject } from '@angular/core';
import { ToastStore, type Toast } from '@core/toast-store';
import { Icon, type IconName } from './icon';

const TONE_ICONS: Record<Toast['tone'], IconName> = {
  information: 'info',
  success: 'passed',
  warning: 'warning',
  error: 'failed',
};

/** The short messages at the bottom of the window, announced to VoiceOver. */
@Component({
  selector: 'app-toast-stack',
  imports: [Icon],
  template: `
    <div aria-live="polite" aria-atomic="false">
      @for (toast of toasts.toasts(); track toast.identifier) {
        <div
          class="toast"
          [attr.data-tone]="toast.tone"
          [attr.role]="toast.tone === 'error' ? 'alert' : 'status'"
        >
          <app-icon class="tone" [name]="toneIcons[toast.tone]" [size]="15" />
          <span class="message">{{ toast.message }}</span>
          @for (action of toast.actions; track action.label) {
            <button
              type="button"
              class="button small"
              (click)="action.run(); toasts.dismiss(toast.identifier)"
            >
              {{ action.label }}
            </button>
          }
          <button
            type="button"
            class="dismiss"
            aria-label="Dismiss"
            (click)="toasts.dismiss(toast.identifier)"
          >
            <app-icon name="close" [size]="12" />
          </button>
        </div>
      }
    </div>
  `,
  styles: `
    :host {
      position: fixed;
      right: 20px;
      bottom: 20px;
      z-index: 300;
    }
    div[aria-live] {
      display: flex;
      flex-direction: column;
      align-items: flex-end;
      gap: 6px;
    }
    .toast {
      display: flex;
      align-items: center;
      gap: 8px;
      max-width: 448px;
      padding: 8px 8px 8px 12px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
      user-select: text;
    }
    .message {
      flex: 1;
      min-width: 0;
      overflow-wrap: anywhere;
    }
    .tone {
      color: var(--color-secondary);
    }
    .toast[data-tone='success'] .tone {
      color: var(--color-success);
    }
    .toast[data-tone='warning'] .tone {
      color: var(--color-warning);
    }
    .toast[data-tone='error'] .tone {
      color: var(--color-danger);
    }
    .dismiss {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 20px;
      height: 20px;
      border: none;
      border-radius: var(--radius-sm);
      background: transparent;
      color: var(--color-subtle);
      cursor: pointer;
    }
    .dismiss:hover {
      background: var(--color-hover);
    }
  `,
})
export class ToastStack {
  protected readonly toasts = inject(ToastStore);
  protected readonly toneIcons = TONE_ICONS;
}
