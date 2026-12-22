import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import type { Todo } from '@backend/domain';
import { readFailure } from '@core/runtime/failure';
import { TodoStore } from '@core/todo-store';
import { ViewStore } from '@core/view-store';
import { dayOf, parseTime } from './dates';

/** Every action item, to mark done or ignore. */
@Component({
  selector: 'app-todo-page',
  template: `
    <header>
      <h1>Todo</h1>
      <label class="muted">
        <input type="checkbox" [checked]="closed()" (change)="closed.set(!closed())" />
        Show done and ignored
      </label>
    </header>
    @if (failure()) {
      <p role="alert">{{ failure() }}</p>
    }
    @if (!shown().length) {
      <p class="muted">No todos. Action items of new meetings appear here.</p>
    }
    <ul>
      @for (todo of shown(); track todo.id) {
        <li [class.closed]="todo.status !== 'open'">
          <input
            type="checkbox"
            [attr.aria-label]="'Done: ' + todo.title"
            [checked]="todo.status === 'done'"
            (change)="set(todo, todo.status === 'done' ? 'open' : 'done')"
          />
          <div>
            <p class="title">
              {{ todo.title }}
              @if (fresh().has(todo.id)) {
                <span class="new">new</span>
              }
            </p>
            <p class="muted">
              @if (todo.owner) {
                {{ todo.owner }} ·
              }
              @if (todo.meetingId) {
                <button type="button" class="link" (click)="openMeeting(todo)">
                  {{ todo.meetingName }}, {{ date(todo) }}
                </button>
              } @else {
                Meeting no longer recorded
              }
            </p>
          </div>
          <button
            type="button"
            class="button small"
            (click)="set(todo, todo.status === 'ignored' ? 'open' : 'ignored')"
          >
            {{ todo.status === 'ignored' ? 'Restore' : 'Ignore' }}
          </button>
        </li>
      }
    </ul>
  `,
  styleUrl: './page.css',
  styles: `
    header label {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      margin-top: 8px;
    }
    ul {
      margin: 0;
      padding: 0;
      list-style: none;
    }
    li {
      display: flex;
      align-items: flex-start;
      gap: 10px;
      padding: 10px 4px;
      border-bottom: 1px solid var(--color-border);
    }
    li div {
      flex: 1;
      min-width: 0;
    }
    li.closed .title {
      color: var(--color-secondary);
      text-decoration: line-through;
    }
    .new {
      margin-left: 6px;
      color: var(--color-accent);
      font-size: var(--text-sm);
      font-weight: 700;
    }
    .link {
      padding: 0;
      border: none;
      background: none;
      color: var(--color-accent);
      font: inherit;
      cursor: pointer;
    }
  `,
})
export class TodoPage {
  private readonly todos = inject(TodoStore);
  private readonly view = inject(ViewStore);
  protected readonly closed = signal(false);
  protected readonly failure = signal('');
  /** The items that were new when this page first showed them. */
  protected readonly fresh = signal<ReadonlySet<string>>(new Set());
  protected readonly shown = computed(() =>
    this.todos.items().filter((todo) => this.closed() || todo.status === 'open'),
  );

  constructor() {
    effect(() => {
      const added = this.todos.items().filter((todo) => todo.new);
      if (!added.length) return;
      untracked(() => {
        this.fresh.update((known) => new Set([...known, ...added.map((todo) => todo.id)]));
        // A dossier open read-only keeps its badge.
        void this.todos.markSeen().catch(() => undefined);
      });
    });
  }

  protected date(todo: Todo): string {
    return parseTime(todo.meetingStarted).toLocaleDateString(undefined, {
      month: 'short',
      day: 'numeric',
    });
  }

  protected openMeeting(todo: Todo): void {
    this.view.openJournal(dayOf(parseTime(todo.meetingStarted)));
  }

  protected async set(todo: Todo, status: 'open' | 'done' | 'ignored'): Promise<void> {
    try {
      await this.todos.setStatus(todo.id, status);
      this.failure.set('');
    } catch (error) {
      this.failure.set(readFailure(error).message);
      // The checkbox goes back to what is stored.
      await this.todos.reload();
    }
  }
}
