import { Component, OnInit, inject, signal } from '@angular/core';
import { AskStore } from '@core/ask-store';
import { Service as Files } from '@backend/features/files';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { DialogFrame } from '@shared/dialog-frame';

/** Asks a model on this Mac to do something, from the folder shown. */
@Component({
  selector: 'app-agent-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame title="Ask an agent" [width]="575" (closed)="close()">
      <header>
        <p class="hint">
          In {{ folder || 'the dossier root' }}. It can read your dossier and create new files; it
          changes nothing else. Check what matters: it can be wrong.
        </p>
        <select class="field" aria-label="Model" [disabled]="ask.busy()" (change)="choose($event)">
          <option value="" disabled [selected]="!ask.setup()?.model">Choose a model</option>
          @for (model of ask.setup()?.models ?? []; track model.name) {
            <option [value]="model.name" [selected]="model.name === ask.setup()?.model">
              {{ model.label }}
            </option>
          }
        </select>
      </header>

      @if (ask.setup()?.problem) {
        <p class="notice" role="alert">
          {{ ask.setup()!.problem }}
          <button type="button" class="button small" (click)="reload()">Try again</button>
        </p>
      }

      <div class="conversation" aria-live="polite">
        @for (exchange of ask.exchanges(); track $index) {
          <p class="question">{{ exchange.question }}</p>
          @if (exchange.answer !== undefined) {
            <div class="answer">{{ exchange.answer }}</div>
            @if (exchange.created.length) {
              <p class="files">
                @for (file of exchange.created; track file) {
                  <span class="made">
                    <button type="button" class="link" (click)="open(file)">{{ file }}</button>
                    <button type="button" class="button small" (click)="reveal(file)">
                      Show in Finder
                    </button>
                  </span>
                }
              </p>
            }
            @if (exchange.files.length) {
              <p class="files">
                @for (file of exchange.files; track file) {
                  <button type="button" class="button small" (click)="open(file)">
                    {{ file }}
                  </button>
                }
              </p>
            }
            <details class="hint">
              <summary>{{ exchange.searches.length }} lookups</summary>
              @for (search of exchange.searches; track $index) {
                <div>{{ search }}</div>
              }
            </details>
          } @else if (exchange.failure) {
            <p class="error-text">{{ exchange.failure }}</p>
          } @else {
            <p class="hint">Working…</p>
          }
        } @empty {
          <p class="empty">For example: Summarise this folder into a report.</p>
        }
      </div>

      <form (submit)="send($event)">
        <textarea
          class="field"
          rows="2"
          aria-label="Request"
          placeholder="Ask the agent to find or write something"
          [value]="question()"
          (input)="question.set($any($event.target).value)"
          (keydown.enter)="send($event)"
        ></textarea>
        @if (ask.busy()) {
          <button type="button" class="button" (click)="ask.stop()">Stop</button>
        } @else {
          <button type="submit" class="button primary" [disabled]="!ready()">Ask</button>
        }
        <button
          type="button"
          class="button quiet"
          [disabled]="!ask.exchanges().length"
          (click)="ask.clear()"
        >
          New chat
        </button>
      </form>
    </app-dialog-frame>
  `,
  styles: `
    header {
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    p {
      margin: 0;
    }
    .hint,
    .empty {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .notice {
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 8px 10px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
    }
    .conversation {
      display: flex;
      flex-direction: column;
      gap: 10px;
      height: 400px;
      max-height: 56vh;
      overflow: auto;
    }
    .question {
      align-self: flex-end;
      max-width: 80%;
      padding: 8px 12px;
      border-radius: var(--radius-lg);
      background: var(--color-selection);
      white-space: pre-wrap;
    }
    .answer {
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      user-select: text;
    }
    .made {
      display: flex;
      align-items: center;
      gap: 8px;
    }
    .link {
      padding: 0;
      border: none;
      background: none;
      color: var(--color-accent);
      text-align: left;
      text-decoration: underline;
      overflow-wrap: anywhere;
      cursor: pointer;
    }
    .files {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
    }
    form {
      display: flex;
      align-items: flex-end;
      gap: 8px;
    }
    textarea {
      flex: 1;
      resize: none;
    }
  `,
})
export class AgentDialog implements OnInit {
  protected readonly ask = inject(AskStore);
  private readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  private readonly ui = inject(UiStore);
  protected readonly folder = this.ui.agentFolder() ?? '';
  protected readonly question = signal('');

  ngOnInit(): void {
    this.ask.open(this.folder);
    this.reload();
  }

  /** A running request carries on and is there on reopening. */
  protected close(): void {
    this.ui.agentFolder.set(undefined);
  }

  protected reload(): void {
    void this.ask.load().catch((error) => this.toasts.showFailure(error));
  }

  protected choose(event: Event): void {
    const model = (event.target as HTMLSelectElement).value;
    void this.ask.choose(model).catch((error) => this.toasts.showFailure(error));
  }

  protected ready(): boolean {
    return Boolean(this.ask.setup()?.model && this.question().trim() && !this.ask.busy());
  }

  protected send(event: Event): void {
    // Shift-Enter starts a new line.
    if (event instanceof KeyboardEvent && event.shiftKey) return;
    event.preventDefault();
    if (!this.ready()) return;
    const question = this.question().trim();
    this.question.set('');
    void this.ask.ask(question);
  }

  protected reveal(file: string): void {
    void Files.Reveal(file).catch((error) => this.toasts.showFailure(error));
  }

  protected open(file: string): void {
    this.close();
    void this.view.openFile(file);
  }
}
