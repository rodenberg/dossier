import { Component, OnInit, inject, input, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { ApplicationService } from '@backend/app';
import { Service as Tickets } from '@backend/features/tickets';
import type { Details } from '@backend/features/tickets';
import { TicketSync } from '@core/ticket-sync';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';

/** The ticket of a project, as last read into its _.md. */
@Component({
  selector: 'app-project-ticket',
  imports: [DatePipe],
  template: `
    <h4>Ticket {{ ticket() }}</h4>
    @if (details()?.key) {
      <p>{{ details()!.title }}</p>
      <p class="muted">
        {{ details()!.status }} · {{ details()!.assignee || 'Unassigned' }} · read
        {{ details()!.synced | date: 'medium' }}
      </p>
    } @else {
      <p class="muted">Its details have not been read.</p>
    }
    <div>
      <button
        type="button"
        class="button small"
        [disabled]="busy() || !workspace.writable()"
        (click)="refresh()"
      >
        {{ busy() ? 'Reading…' : 'Refresh ticket' }}
      </button>
      @if (details()?.url) {
        <button type="button" class="button small" (click)="open()">Open ticket</button>
      }
    </div>
  `,
  styles: `
    h4 {
      margin: 16px 0 6px;
    }
    p {
      margin: 0 0 6px;
    }
    div {
      display: flex;
      gap: 6px;
    }
  `,
})
export class ProjectTicket implements OnInit {
  readonly projectId = input.required<string>();
  readonly ticket = input.required<string>();
  protected readonly workspace = inject(WorkspaceStore);
  private readonly tickets = inject(TicketSync);
  private readonly toasts = inject(ToastStore);
  protected readonly details = signal<Details | undefined>(undefined);
  protected readonly busy = signal(false);

  ngOnInit(): void {
    void this.load();
  }

  private async load(): Promise<void> {
    try {
      this.details.set(await Tickets.Details(this.projectId()));
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  protected async refresh(): Promise<void> {
    this.busy.set(true);
    await this.tickets.sync(this.projectId());
    await this.load();
    this.busy.set(false);
  }

  protected open(): void {
    void ApplicationService.OpenURL(this.details()!.url).catch((error) =>
      this.toasts.showFailure(error),
    );
  }
}
