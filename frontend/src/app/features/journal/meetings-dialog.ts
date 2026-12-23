import { Component, inject, signal } from '@angular/core';
import { Service as Daybook } from '@backend/features/daybook';
import { readFailure } from '@core/runtime/failure';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { DialogFrame } from '@shared/dialog-frame';
import { dayOf, parseTime } from './dates';

/** The meetings of a project, the latest first, each with its notes. */
@Component({
  selector: 'app-meetings-dialog',
  imports: [DialogFrame],
  template: `
    @if (ui.projectMeetings(); as shown) {
      <app-dialog-frame [title]="'Meetings of ' + shown.project" [width]="640" (closed)="close()">
        @for (meeting of shown.meetings; track meeting.id) {
          <details (toggle)="load(meeting.id, $event)">
            <summary>
              <span class="name">{{ meeting.name }}</span>
              <span class="date">{{ date(meeting.started) }}</span>
            </summary>
            <button type="button" class="button small" (click)="openDay(meeting.started)">
              Open in journal
            </button>
            @if (texts().get(meeting.id); as html) {
              <div class="markdown-body" [innerHTML]="html" (click)="stay($event)"></div>
            }
          </details>
        }
      </app-dialog-frame>
    }
  `,
  styles: `
    details {
      flex: none;
      padding: 8px 12px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
    }
    summary {
      cursor: pointer;
    }
    .name {
      font-weight: 600;
    }
    .date {
      margin-left: 8px;
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    button {
      margin-top: 8px;
    }
  `,
})
export class MeetingsDialog {
  protected readonly ui = inject(UiStore);
  private readonly view = inject(ViewStore);
  /** The notes of the meetings opened so far. */
  protected readonly texts = signal<ReadonlyMap<string, string>>(new Map());

  protected date(started: string): string {
    return parseTime(started).toLocaleString(undefined, {
      weekday: 'short',
      month: 'short',
      day: 'numeric',
      year: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
    });
  }

  protected async load(meetingId: string, event: Event): Promise<void> {
    if (!(event.target as HTMLDetailsElement).open || this.texts().has(meetingId)) return;
    const text = await Daybook.MeetingHTML(meetingId).catch(
      (error) => `<p>${readFailure(error).message}</p>`,
    );
    this.texts.update((known) => new Map(known).set(meetingId, text));
  }

  protected openDay(started: string): void {
    this.close();
    this.view.openJournal(dayOf(parseTime(started)));
  }

  /** Links of a meeting text never take the window elsewhere. */
  protected stay(event: Event): void {
    if ((event.target as HTMLElement).closest('a')) event.preventDefault();
  }

  protected close(): void {
    this.ui.projectMeetings.set(undefined);
  }
}
