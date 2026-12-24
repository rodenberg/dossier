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

  private request = 0;
  private loadedSequence = -1;

  async reload(): Promise<void> {
    const request = ++this.request;
    const sequence = this.workspace.sequence();
    const switched = this.loadedSequence !== sequence;
    this.loadedSequence = sequence;
    if (switched || !this.workspace.open()) {
      this.items.set([]);
      this.count.set(0);
      if (!this.workspace.open()) return;
    }
    const items = (await Intake.ListReview()) ?? [];
    if (request !== this.request || sequence !== this.workspace.sequence()) return;
    this.items.set(items);
    this.count.set(items.length);
  }
}
