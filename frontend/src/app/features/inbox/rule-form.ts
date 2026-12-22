import { Component, effect, input, output, signal } from '@angular/core';
import type { Rule } from '@backend/features/intake';

/** Edits one processing rule. */
@Component({
  selector: 'app-rule-form',
  template: `
    @if (draft(); as rule) {
      <label class="label">
        Name
        <input class="field" [value]="rule.name" (input)="set('name', $event)" />
      </label>
      <label class="label">
        File pattern
        <input class="field" [value]="rule.pattern" (input)="set('pattern', $event)" />
      </label>
      <label class="label">
        Processing
        <select class="field" (change)="set('kind', $event)">
          <option value="meeting" [selected]="rule.kind === 'meeting'">Meeting document</option>
          <option value="script" [selected]="rule.kind === 'script'">Run a script</option>
          <option value="instructions" [selected]="rule.kind === 'instructions'">
            Follow instructions (Claude)
          </option>
        </select>
      </label>
      @if (rule.kind === 'meeting') {
        <p class="hint">
          Reads recipients, attendees or participants as people, and links projects whose name,
          alias or ticket appears in tags.
        </p>
      } @else {
        @if (rule.kind === 'instructions') {
          <p class="notice">
            The content of each matching file is sent to Claude through the claude command on this
            Mac.
          </p>
        }
        <label class="label">
          {{ rule.kind === 'script' ? 'Script path' : 'Command (optional, defaults to claude)' }}
          <input class="field" [value]="rule.command" (input)="set('command', $event)" />
        </label>
        <label class="label">
          {{ rule.kind === 'script' ? 'Notes passed to the script (optional)' : 'Instructions' }}
          <textarea
            class="field"
            rows="5"
            [value]="rule.instructions"
            (input)="set('instructions', $event)"
          ></textarea>
        </label>
      }
      <label class="label">
        Destination folder (empty: the folder of the matched project)
        <input class="field" [value]="rule.destination" (input)="set('destination', $event)" />
      </label>
      <label class="check">
        <input type="checkbox" [checked]="rule.enabled" (change)="toggle()" /> Enabled
      </label>
      <div class="actions">
        <button type="button" class="button primary" (click)="saved.emit(rule)">Save rule</button>
        <button type="button" class="button" (click)="cancelled.emit()">Cancel</button>
      </div>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: 10px;
      padding: 14px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
    }
    label.label {
      display: flex;
      flex-direction: column;
      gap: 4px;
    }
    p {
      margin: 0;
    }
    .hint {
      color: var(--color-secondary);
      font-size: var(--text-sm);
    }
    .notice {
      padding: 8px 10px;
      border: 1px solid var(--color-warning);
      border-radius: var(--radius-md);
      background: var(--color-warning-soft);
      font-size: var(--text-sm);
    }
    .actions {
      display: flex;
      gap: 8px;
    }
  `,
})
export class RuleForm {
  readonly rule = input.required<Rule>();
  readonly saved = output<Rule>();
  readonly cancelled = output<void>();
  protected readonly draft = signal<Rule | undefined>(undefined);

  constructor() {
    effect(() => this.draft.set({ ...this.rule() }));
  }

  protected set(
    key: 'name' | 'pattern' | 'kind' | 'command' | 'instructions' | 'destination',
    event: Event,
  ): void {
    const value = (event.target as HTMLInputElement).value;
    this.draft.update((rule) => rule && { ...rule, [key]: value });
  }

  protected toggle(): void {
    this.draft.update((rule) => rule && { ...rule, enabled: !rule.enabled });
  }
}
