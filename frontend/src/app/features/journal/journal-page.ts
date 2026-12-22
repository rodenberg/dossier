import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { Service as Daybook } from '@backend/features/daybook';
import type { Day } from '@backend/features/daybook';
import { readFailure } from '@core/runtime/failure';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { Icon } from '@shared/icon';
import { dayOf, parseTime, shiftDay } from './dates';

/** The meetings and activity blocks of one day, with the days around it. */
@Component({
  selector: 'app-journal-page',
  imports: [Icon],
  template: `
    <header>
      <h1>{{ title() }}</h1>
      <nav aria-label="Journal days">
        <button type="button" class="button small" aria-label="Previous day" (click)="step(-1)">
          <app-icon name="chevronLeft" />
        </button>
        <input
          type="date"
          aria-label="Journal date"
          [value]="date()"
          [max]="today"
          (change)="open($any($event.target).value)"
        />
        <button
          type="button"
          class="button small"
          aria-label="Next day"
          [disabled]="date() >= today"
          (click)="step(1)"
        >
          <app-icon name="chevronRight" />
        </button>
        <button type="button" class="button small" [disabled]="date() === today" (click)="open('')">
          Today
        </button>
      </nav>
    </header>

    @if (failure()) {
      <p role="alert">{{ failure() }}</p>
    }
    @if (day(); as journal) {
      @if (!journal.meetings?.length && !journal.activities?.length) {
        <p class="muted">Nothing was recorded on this day.</p>
      }
      @if (journal.meetings?.length) {
        <h2>Meetings</h2>
        @for (meeting of journal.meetings; track meeting.id) {
          <article>
            <p class="muted">{{ span(meeting.started, meeting.ended) }}</p>
            <h3>{{ meeting.name }}</h3>
            @if (meeting.projects?.length) {
              <p class="muted">{{ meeting.projects!.join(', ') }}</p>
            }
            @if (meeting.people?.length) {
              <p class="muted">{{ meeting.people!.join(', ') }}</p>
            }
            @if (meeting.actionItems === 'pending') {
              <p class="muted" role="status">Waiting for action items…</p>
            } @else if (meeting.actionItems === 'failed') {
              <p class="muted">Action items could not be read. See the logs in Settings.</p>
            }
            @if (meeting.html) {
              <details>
                <summary>Notes and transcript</summary>
                <div class="markdown-body" [innerHTML]="meeting.html" (click)="stay($event)"></div>
              </details>
            }
          </article>
        }
      }
      @if (journal.activities?.length) {
        <h2>Activities</h2>
        @for (activity of journal.activities; track activity.id) {
          <article>
            <p class="muted">{{ span(activity.started, activity.ended) }}</p>
            <p class="text">{{ activity.summary }}</p>
            @if (activity.workItems) {
              <p class="text muted">{{ activity.workItems }}</p>
            }
          </article>
        }
      }
    }
  `,
  styleUrl: './page.css',
  styles: `
    nav {
      display: flex;
      align-items: center;
      gap: 6px;
      margin-top: 8px;
    }
    article {
      flex: none;
      padding: 10px 12px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
    }
    h3 {
      margin: 2px 0;
      font-size: var(--text-md);
    }
    summary {
      margin-top: 6px;
      cursor: pointer;
    }
    .text {
      white-space: pre-wrap;
    }
  `,
})
export class JournalPage {
  private readonly view = inject(ViewStore);
  private readonly workspace = inject(WorkspaceStore);
  protected readonly today = dayOf(new Date());
  protected readonly date = computed(() => this.view.target()?.path || this.today);
  protected readonly day = signal<Day | undefined>(undefined);
  protected readonly failure = signal('');
  private request = 0;

  protected readonly title = computed(() => {
    const [year, month, day] = this.date().split('-').map(Number);
    return new Date(year, month - 1, day).toLocaleDateString(undefined, {
      weekday: 'long',
      month: 'long',
      day: 'numeric',
      year: 'numeric',
    });
  });

  constructor() {
    effect(() => {
      this.date();
      this.workspace.sequence();
      untracked(() => {
        this.day.set(undefined);
        void this.load();
      });
    });
    onRuntimeEvent('inbox:changed', () => void this.load());
    onRuntimeEvent('todos:changed', () => void this.load());
  }

  protected open(date: string): void {
    this.view.openJournal(date === this.today ? '' : date);
  }

  protected step(days: number): void {
    this.open(shiftDay(this.date(), days));
  }

  protected span(started: string, ended: string): string {
    const time = (value: string) => {
      const parsed = parseTime(value);
      // A missing end is stored as the zero time.
      return !value || parsed.getFullYear() < 1900
        ? ''
        : parsed.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
    };
    return [time(started), time(ended)].filter(Boolean).join(' – ');
  }

  /** Links of a meeting text never take the window elsewhere. */
  protected stay(event: Event): void {
    if ((event.target as HTMLElement).closest('a')) event.preventDefault();
  }

  private async load(): Promise<void> {
    const request = ++this.request;
    try {
      const day = await Daybook.Day(this.date());
      if (request !== this.request) return;
      this.day.set(day);
      this.failure.set('');
    } catch (error) {
      if (request === this.request) this.failure.set(readFailure(error).message);
    }
  }
}
