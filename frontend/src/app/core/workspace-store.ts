import { Injectable, computed, signal } from '@angular/core';
import type { Mutation } from '@backend/domain';
import { Service as Workspace } from '@backend/features/workspace';
import type { SetupRequest, State } from '@backend/features/workspace';
import { onRuntimeEvent } from '@core/runtime/runtime-events';

const NO_DOSSIER: State = {
  open: false,
  workspaceId: '',
  sequence: 0,
  root: '',
  name: '',
  mode: '',
  readOnlyReason: '',
  paths: { projects: '', inbox: '', meetings: '' },
  databaseName: '',
  publication: { state: 'none', message: '', generation: 0, publishedAt: '', sizeBytes: 0 },
  lastRoot: '',
  lastRootAvailable: false,
};

/** A new idempotency key, so a repeated request is not run twice. */
function newKey(): string {
  return crypto.randomUUID();
}

/**
 * The dossier that is open. Every mutation takes its envelope from here:
 * the workspace identifier refuses a request made for a previous dossier.
 */
@Injectable({ providedIn: 'root' })
export class WorkspaceStore {
  readonly state = signal<State>(NO_DOSSIER);
  /** False until the first answer of the backend. */
  readonly ready = signal(false);
  readonly open = computed(() => this.state().open);
  readonly writable = computed(() => this.state().open && this.state().mode === 'readWrite');
  readonly sequence = computed(() => this.state().sequence);

  constructor() {
    onRuntimeEvent('workspace:changed', () => void this.refresh());
    onRuntimeEvent('publication:changed', () => void this.refresh());
  }

  /** Reopens the last dossier at launch. */
  async start(): Promise<void> {
    try {
      this.state.set(await Workspace.Reopen());
    } finally {
      this.ready.set(true);
    }
  }

  async refresh(): Promise<void> {
    this.state.set(await Workspace.State());
  }

  mutation(expectedRevision = 0): Mutation {
    return { workspaceId: this.state().workspaceId, expectedRevision, idempotencyKey: newKey() };
  }

  async openFolder(path: string): Promise<void> {
    this.state.set(await Workspace.Open(path));
  }

  async openReadOnly(path: string): Promise<void> {
    this.state.set(await Workspace.OpenReadOnly(path));
  }

  async setUp(request: SetupRequest): Promise<void> {
    this.state.set(await Workspace.Initialize(request));
  }

  async close(): Promise<void> {
    this.state.set(await Workspace.Close());
  }
}
