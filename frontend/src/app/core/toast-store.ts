import { Injectable, signal } from '@angular/core';
import { readFailure } from '@core/runtime/failure';

const TOAST_DURATION_MILLISECONDS = 5000;
/** A toast with an action stays longer, to leave time to use it. */
const ACTION_TOAST_DURATION_MILLISECONDS = 12000;

/** A button of a toast, such as "Undo" or "Reveal". */
export interface ToastAction {
  label: string;
  run: () => void;
}

/** A short message shown at the bottom of the window. */
export interface Toast {
  identifier: number;
  message: string;
  tone: 'information' | 'success' | 'warning' | 'error';
  actions: ToastAction[];
}

/** Shows short messages that disappear on their own and are announced. */
@Injectable({ providedIn: 'root' })
export class ToastStore {
  readonly toasts = signal<Toast[]>([]);
  private nextIdentifier = 1;

  show(message: string, tone: Toast['tone'] = 'information', actions: ToastAction[] = []): void {
    const toast: Toast = { identifier: this.nextIdentifier++, message, tone, actions };
    this.toasts.update((toasts) => [...toasts, toast]);
    const duration = actions.length
      ? ACTION_TOAST_DURATION_MILLISECONDS
      : TOAST_DURATION_MILLISECONDS;
    setTimeout(() => this.dismiss(toast.identifier), duration);
  }

  /** Shows the readable message of a failed backend call. */
  showFailure(error: unknown): void {
    this.show(readFailure(error).message, 'error');
  }

  dismiss(identifier: number): void {
    this.toasts.update((toasts) => toasts.filter((toast) => toast.identifier !== identifier));
  }
}
