import { Injectable, signal } from '@angular/core';

/** A question asked before an action that needs a decision. */
export interface Confirmation {
  title: string;
  message: string;
  /** Extra lines shown under the message, such as affected paths. */
  details?: string[];
  confirmLabel: string;
  tone: 'primary' | 'danger';
  /** A second way forward, offered beside the main action. */
  alternativeLabel?: string;
  resolve: (choice: 'confirmed' | 'alternative' | 'cancelled') => void;
}

/** Asks the user to confirm an action through the confirmation dialog. */
@Injectable({ providedIn: 'root' })
export class ConfirmationStore {
  readonly pending = signal<Confirmation | undefined>(undefined);

  async ask(options: Omit<Confirmation, 'resolve' | 'alternativeLabel'>): Promise<boolean> {
    return (await this.choose(options)) === 'confirmed';
  }

  choose(
    options: Omit<Confirmation, 'resolve'>,
  ): Promise<'confirmed' | 'alternative' | 'cancelled'> {
    return new Promise((resolve) => this.pending.set({ ...options, resolve }));
  }

  settle(choice: 'confirmed' | 'alternative' | 'cancelled'): void {
    this.pending()?.resolve(choice);
    this.pending.set(undefined);
  }
}
