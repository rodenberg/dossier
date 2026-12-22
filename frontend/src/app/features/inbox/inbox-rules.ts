import { Component, inject, signal } from '@angular/core';
import type { Rule } from '@backend/features/intake';
import { InboxStore } from '@core/inbox-store';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { RuleForm } from './rule-form';

/** What Dossier always does; these are not rules the user can change. */
const BUILT_IN = [
  {
    name: 'Meetings',
    pattern: '∞/inbox/meetings/*.json',
    does: 'Recorded in the database with its people, tags and projects, then moved to the journal.',
  },
  {
    name: 'Activity digests',
    pattern: '∞/inbox/activity/*.md',
    does: 'Each time block is recorded in the database, then the file is moved to the journal.',
  },
];

const KINDS: Record<string, string> = {
  script: 'Script',
  instructions: 'Instructions',
};

/** The processing rules, in the order they are tried. */
@Component({
  selector: 'app-inbox-rules',
  imports: [RuleForm],
  template: `
    <p class="hint">Meetings and activity digests are always processed the same way.</p>
    <ul class="list" aria-label="Built-in rules">
      @for (rule of builtIn; track rule.name) {
        <li class="line">
          <div class="text">
            <span class="name">{{ rule.name }}</span>
            <span class="hint">{{ rule.pattern }}</span>
            <span class="hint">{{ rule.does }}</span>
          </div>
          <span class="state">Built in</span>
        </li>
      }
    </ul>
    <p class="hint">
      For other files in the inbox, the first enabled rule that matches processes the file. These
      rules are stored on this Mac only.
    </p>
    <ul class="list" aria-label="Your rules">
      @for (rule of inbox.rules(); track rule.id) {
        <li class="line">
          <div class="text">
            <span class="name">{{ rule.name }}{{ rule.enabled ? '' : ' (off)' }}</span>
            <span class="hint">{{ rule.pattern }} · {{ kinds[rule.kind] }}</span>
          </div>
          <button type="button" class="button small" (click)="edit(rule)">Edit</button>
          <button
            type="button"
            class="button small danger"
            [disabled]="!workspace.writable()"
            (click)="remove(rule)"
          >
            Delete
          </button>
        </li>
      } @empty {
        <li class="empty">
          No rules of your own. Other files are filed by an exact project match only.
        </li>
      }
    </ul>
    @if (draft(); as current) {
      <app-rule-form [rule]="current" (saved)="save($event)" (cancelled)="draft.set(undefined)" />
    } @else {
      <button type="button" class="button" [disabled]="!workspace.writable()" (click)="add()">
        Add rule
      </button>
    }
  `,
  styleUrl: './inbox.css',
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 10px;
    }
    .list,
    app-rule-form {
      align-self: stretch;
    }
  `,
})
export class InboxRules {
  protected readonly inbox = inject(InboxStore);
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  protected readonly builtIn = BUILT_IN;
  protected readonly kinds = KINDS;
  protected readonly draft = signal<Rule | undefined>(undefined);

  protected add(): void {
    this.draft.set({
      id: '',
      name: '',
      pattern: '',
      kind: 'script',
      command: '',
      instructions: '',
      destination: '',
      enabled: true,
    });
  }

  protected edit(rule: Rule): void {
    this.draft.set({ ...rule });
  }

  protected async remove(rule: Rule): Promise<void> {
    await this.store(this.inbox.rules().filter((other) => other.id !== rule.id));
  }

  protected async save(rule: Rule): Promise<void> {
    const rules = this.inbox.rules();
    const next = rule.id
      ? rules.map((other) => (other.id === rule.id ? rule : other))
      : [...rules, rule];
    if (await this.store(next)) {
      this.draft.set(undefined);
    }
  }

  private async store(rules: Rule[]): Promise<boolean> {
    try {
      await this.inbox.saveRules(rules);
      return true;
    } catch (error) {
      this.toasts.showFailure(error);
      return false;
    }
  }
}
