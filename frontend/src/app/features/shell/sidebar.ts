import { Component, inject } from '@angular/core';
import { Actions } from '@core/actions';
import { InboxStore } from '@core/inbox-store';
import { TodoStore } from '@core/todo-store';
import { IndexStore } from '@core/index-store';
import { MenuStore } from '@core/menu-store';
import { ReviewStore } from '@core/review-store';
import { TreeStore } from '@core/tree-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { FolderTree } from '@features/tree/folder-tree';
import { Icon } from '@shared/icon';
import { IconButton } from '@shared/icon-button';

/** The badge shows at most this number, then "99+". */
const BADGE_CAP = 99;

/**
 * The sidebar: search and the review entry stay above a tree that scrolls
 * on its own; Settings and the state of the index stay pinned below.
 */
@Component({
  selector: 'app-sidebar',
  imports: [Icon, IconButton, FolderTree],
  template: `
    <button
      type="button"
      class="search"
      (click)="ui.searchOpen.set(true)"
      aria-label="Search dossier"
    >
      <app-icon name="search" [size]="15" />
      <span>Search dossier</span>
      <kbd>⌘</kbd><kbd>K</kbd>
    </button>

    <button
      type="button"
      class="review inbox"
      [class.active]="view.target()?.kind === 'inbox'"
      [attr.aria-label]="inbox.pending() ? 'Inbox, ' + inbox.pending() + ' to process' : 'Inbox'"
      (click)="view.openInbox()"
    >
      <app-icon name="tray" [size]="16" />
      <span>Inbox</span>
      @if (inbox.pending()) {
        <span class="badge" [class.busy]="inbox.processing()" aria-hidden="true">
          {{ cap(inbox.pending()) }}
        </span>
      }
    </button>

    <button
      type="button"
      class="review inbox"
      [class.active]="view.target()?.kind === 'journal'"
      (click)="view.openJournal()"
    >
      <app-icon name="dossier" [size]="16" />
      <span>Journal</span>
    </button>

    <button
      type="button"
      class="review inbox"
      [class.active]="view.target()?.kind === 'todo'"
      [attr.aria-label]="todos.newCount() ? 'Todo, ' + todos.newCount() + ' new' : 'Todo'"
      (click)="view.openTodo()"
    >
      <app-icon name="passed" [size]="16" />
      <span>Todo</span>
      @if (todos.newCount()) {
        <span class="badge" aria-hidden="true">{{ cap(todos.newCount()) }}</span>
      }
    </button>

    @if (review.count() > 0) {
      <button
        type="button"
        class="review"
        [class.active]="view.target()?.kind === 'review'"
        [attr.aria-label]="
          'Needs review, ' + review.count() + (review.count() === 1 ? ' file' : ' files')
        "
        (click)="view.openReview()"
      >
        <app-icon name="tray" [size]="16" />
        <span>Needs review</span>
        <span class="badge" aria-hidden="true">{{ badge() }}</span>
      </button>
    }

    <div class="heading" (contextmenu)="openHeaderMenu($event)">
      <span class="eyebrow">Folders</span>
      <app-icon-button icon="plus" label="New note or folder" (pressed)="openNewMenu($event)" />
    </div>

    <app-folder-tree />

    <footer>
      <button type="button" class="footer-button" (click)="ui.settingsSection.set('general')">
        <app-icon name="settings" [size]="15" />
        <span>Settings</span>
      </button>
      <button
        type="button"
        class="footer-button state"
        [attr.data-tone]="index.tone()"
        [attr.aria-label]="'Index: ' + index.label() + '. Show details'"
        (click)="ui.scanDetailsOpen.set(!ui.scanDetailsOpen())"
      >
        <span class="dot" aria-hidden="true"></span>
        <span>{{ index.label() }}</span>
      </button>
    </footer>
    <div class="visually-hidden" aria-live="polite">
      {{ review.count() === 0 ? 'No files need review' : review.count() + ' files need review' }}
    </div>
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: 6px;
      height: 100%;
      min-height: 0;
      padding: 0 10px 0;
    }
    .search {
      display: flex;
      flex: none;
      align-items: center;
      gap: 8px;
      height: 28px;
      padding: 0 6px 0 10px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-field);
      color: var(--color-subtle);
      text-align: left;
      cursor: text;
    }
    .search span {
      flex: 1;
    }
    .search:hover {
      border-color: var(--color-border-strong);
    }
    kbd {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-width: 16px;
      height: 16px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-sm);
      color: var(--color-subtle);
      font-family: var(--font-sans);
      font-size: 10px;
    }
    .review {
      display: flex;
      flex: none;
      align-items: center;
      gap: 10px;
      height: 36px;
      padding: 0 8px 0 10px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-accent);
      font-size: var(--text-md);
      font-weight: 600;
      text-align: left;
      cursor: pointer;
    }
    .inbox {
      color: var(--color-ink);
    }
    .badge.busy {
      animation: pulse 1.2s ease-in-out infinite;
    }
    .review span:nth-of-type(1) {
      flex: 1;
    }
    .review:hover {
      background: var(--color-hover);
    }
    .review.active {
      background: var(--color-selection);
    }
    .badge {
      min-width: 20px;
      height: 18px;
      padding: 0 6px;
      border-radius: 999px;
      background: var(--color-accent);
      color: var(--color-on-accent);
      font-size: var(--text-sm);
      font-weight: 700;
      line-height: 18px;
      text-align: center;
    }
    .heading {
      display: flex;
      flex: none;
      align-items: center;
      justify-content: space-between;
      height: 28px;
      margin-top: 6px;
      padding-left: 8px;
    }
    footer {
      display: flex;
      flex: none;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      padding: 6px 0 8px;
      border-top: 1px solid var(--color-border);
    }
    .footer-button {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      height: 28px;
      padding: 0 8px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-ink);
      font-weight: 600;
      cursor: pointer;
    }
    .footer-button:hover {
      background: var(--color-hover);
    }
    .state {
      color: var(--color-secondary);
      font-weight: 400;
    }
    .dot {
      width: 6px;
      height: 6px;
      border-radius: 50%;
      background: var(--color-success);
    }
    .state[data-tone='scanning'] .dot {
      background: var(--tone-blue);
      animation: pulse 1.2s ease-in-out infinite;
    }
    .state[data-tone='paused'] .dot {
      background: var(--color-subtle);
    }
    .state[data-tone='attention'] .dot {
      background: var(--color-warning);
      border-radius: 2px;
    }
    @keyframes pulse {
      50% {
        opacity: 0.35;
      }
    }
  `,
})
export class Sidebar {
  protected readonly ui = inject(UiStore);
  protected readonly view = inject(ViewStore);
  protected readonly review = inject(ReviewStore);
  protected readonly inbox = inject(InboxStore);
  protected readonly todos = inject(TodoStore);
  protected readonly index = inject(IndexStore);
  private readonly tree = inject(TreeStore);
  private readonly menus = inject(MenuStore);
  private readonly actions = inject(Actions);
  private readonly workspace = inject(WorkspaceStore);

  /** Capped at 99+; the exact count is in the accessible name. */
  protected badge(): string {
    return this.cap(this.review.count());
  }

  protected cap(count: number): string {
    return count > BADGE_CAP ? BADGE_CAP + '+' : String(count);
  }

  protected openNewMenu(event: MouseEvent): void {
    this.menus.openBelow(
      event.currentTarget as HTMLElement,
      this.actions.newItems(this.view.currentFolder()),
      true,
    );
  }

  /** Collapse all lives in the context menu of the header. */
  protected openHeaderMenu(event: MouseEvent): void {
    event.preventDefault();
    this.menus.openAt(event.clientX, event.clientY, [
      { label: 'Collapse all', icon: 'chevronUp', run: () => this.tree.collapseAll() },
      { label: 'Refresh', icon: 'refresh', run: () => void this.tree.refresh() },
    ]);
  }
}
