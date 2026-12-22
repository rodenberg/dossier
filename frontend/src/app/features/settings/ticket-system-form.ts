import { Component, OnInit, inject, input, signal } from '@angular/core';
import { Service as Tickets } from '@backend/features/tickets';
import type { System } from '@backend/features/tickets';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';

/** The Jira or Linear site of an entity, saved on its own. */
@Component({
  selector: 'app-ticket-system-form',
  template: `
    @if (system(); as current) {
      <label class="label" for="ticket-provider">Ticket system</label>
      <select
        id="ticket-provider"
        class="field"
        (change)="patch({ provider: $any($event.target).value })"
      >
        <option value="" [selected]="!current.provider">None</option>
        <option value="jira" [selected]="current.provider === 'jira'">Jira</option>
        <option value="linear" [selected]="current.provider === 'linear'">Linear</option>
      </select>
      @if (current.provider === 'jira') {
        <input
          class="field"
          aria-label="Jira site"
          placeholder="https://name.atlassian.net"
          [value]="current.baseUrl"
          (input)="patch({ baseUrl: $any($event.target).value })"
        />
        <input
          class="field"
          aria-label="Jira account mail"
          placeholder="Account mail address"
          [value]="current.account"
          (input)="patch({ account: $any($event.target).value })"
        />
      }
      @if (current.provider) {
        <input
          class="field"
          type="password"
          autocomplete="off"
          aria-label="Access token"
          [placeholder]="current.hasToken ? 'Token saved; enter to replace' : 'API token'"
          [value]="token()"
          (input)="token.set($any($event.target).value)"
        />
      }
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <div class="actions">
        <button
          type="button"
          class="button small"
          [disabled]="!workspace.writable()"
          (click)="save()"
        >
          Save ticket system
        </button>
      </div>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: 6px;
    }
    p {
      margin: 0;
    }
    .actions {
      display: flex;
      gap: 6px;
    }
  `,
})
export class TicketSystemForm implements OnInit {
  readonly entityId = input.required<string>();
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  protected readonly system = signal<System | undefined>(undefined);
  protected readonly token = signal('');
  protected readonly failure = signal('');

  ngOnInit(): void {
    void this.load();
  }

  private async load(): Promise<void> {
    this.system.set(await Tickets.System(this.entityId()));
  }

  protected patch(change: Partial<System>): void {
    this.system.update((system) => (system ? { ...system, ...change } : system));
  }

  protected async save(): Promise<void> {
    this.failure.set('');
    try {
      await Tickets.SaveSystem(this.workspace.mutation(), this.system()!, this.token());
      this.token.set('');
      await this.load();
      this.toasts.show('Saved the ticket system', 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }
}
