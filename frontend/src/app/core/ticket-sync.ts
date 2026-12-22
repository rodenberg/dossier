import { Injectable, inject } from '@angular/core';
import { Service as Tickets } from '@backend/features/tickets';
import { ToastStore } from './toast-store';
import { WorkspaceStore } from './workspace-store';

/** Reads the ticket a project names into its _.md. */
@Injectable({ providedIn: 'root' })
export class TicketSync {
  private readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);

  /** A ticket that cannot be read is reported; the project stays saved. */
  async sync(projectId: string): Promise<void> {
    try {
      await Tickets.Sync(this.workspace.mutation(), projectId);
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }
}
