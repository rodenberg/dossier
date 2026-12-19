import { Injectable, inject, signal } from '@angular/core';
import { Service as Intake } from '@backend/features/intake';
import type { ReviewItem } from '@backend/features/intake';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WorkspaceStore } from './workspace-store';

/** The files waiting for a destination. */
@Injectable({ providedIn: 'root' })
export class ReviewStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly items = signal<ReviewItem[]>([]);
  readonly count = signal(0);

  constructor() {
    onRuntimeEvent<{ count: number }>('review:count-changed', () => void this.reload());
  }

  async reload(): Promise<void> {
    if (!this.workspace.open()) {
      this.items.set([]);
      this.count.set(0);
      return;
    }
    const items = (await Intake.ListReview()) ?? [];
    this.items.set(items);
    this.count.set(items.length);
  }
}
