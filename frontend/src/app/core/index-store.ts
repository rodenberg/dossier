import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Indexing } from '@backend/features/indexing';
import type { Status } from '@backend/features/indexing';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WorkspaceStore } from './workspace-store';

const LABELS: Record<string, string> = {
  upToDate: 'Up to date',
  scanning: 'Scanning',
  paused: 'Paused',
  attention: 'Needs attention',
};

/** The state of the file index, shown in the sidebar footer. */
@Injectable({ providedIn: 'root' })
export class IndexStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly status = signal<Status | undefined>(undefined);
  readonly label = computed(() => {
    const status = this.status();
    if (!status) {
      return '';
    }
    // The dossier database waiting to be published also needs attention.
    if (this.workspace.state().publication.state === 'paused' && status.state !== 'scanning') {
      return LABELS['attention'];
    }
    return LABELS[status.state] ?? status.state;
  });
  readonly tone = computed(() => {
    const status = this.status();
    if (!status) {
      return 'idle';
    }
    if (this.workspace.state().publication.state === 'paused') {
      return 'attention';
    }
    return status.state;
  });

  constructor() {
    onRuntimeEvent('scan:progress', () => void this.reload());
  }

  private request = 0;
  private loadedSequence = -1;

  async reload(): Promise<void> {
    const request = ++this.request;
    const sequence = this.workspace.sequence();
    const switched = this.loadedSequence !== sequence;
    this.loadedSequence = sequence;
    if (switched || !this.workspace.open()) {
      this.status.set(undefined);
      if (!this.workspace.open()) return;
    }
    const status = await Indexing.Status();
    if (request !== this.request || sequence !== this.workspace.sequence()) return;
    this.status.set(status);
  }
}
