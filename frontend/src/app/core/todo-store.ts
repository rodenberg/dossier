import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Todos } from '@backend/features/todos';
import type { Todo } from '@backend/domain';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WorkspaceStore } from './workspace-store';

/** The action items of meetings. */
@Injectable({ providedIn: 'root' })
export class TodoStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly items = signal<Todo[]>([]);
  /** Open items added since the list was last shown. */
  readonly newCount = computed(() => this.items().filter((todo) => todo.new).length);
  private request = 0;
  private loadedSequence = -1;

  constructor() {
    onRuntimeEvent('todos:changed', () => void this.reload());
  }

  async reload(): Promise<void> {
    const request = ++this.request;
    const sequence = this.workspace.sequence();
    if (this.loadedSequence !== sequence || !this.workspace.open()) {
      this.loadedSequence = sequence;
      this.items.set([]);
      if (!this.workspace.open()) return;
    }
    const items = (await Todos.List()) ?? [];
    if (request !== this.request || sequence !== this.workspace.sequence()) return;
    this.items.set(items);
  }

  async setStatus(todoId: string, status: 'open' | 'done' | 'ignored'): Promise<void> {
    await Todos.SetStatus(this.workspace.mutation(), todoId, status);
    await this.reload();
  }

  async ignoreAll(todoIds: string[]): Promise<void> {
    await Todos.IgnoreAll(this.workspace.mutation(), todoIds);
    await this.reload();
  }

  async markSeen(): Promise<void> {
    await Todos.MarkSeen(this.workspace.mutation());
    await this.reload();
  }
}
