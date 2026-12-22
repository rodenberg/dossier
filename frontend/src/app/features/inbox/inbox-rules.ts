import { Component, inject, signal } from '@angular/core';
import type { Rule } from '@backend/features/intake';
import { InboxStore } from '@core/inbox-store';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { RuleForm } from './rule-form';

const KINDS: Record<string, string> = {
  meeting: 'Meeting document',
  script: 'Script',
  instructions: 'Instructions',
};

/** The processing rules, in the order they are tried. */
@Component({
  selector: 'app-inbox-rules',
  imports: [RuleForm],
  template: `
    <p class="hint">
      The first enabled rule that matches a file processes it. Rules are stored on this Mac only.
    </p>
    <ul class="list">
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
        <li class="empty">No rules yet. Files are filed by an exact project match only.</li>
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
  protected readonly kinds = KINDS;
  protected readonly draft = signal<Rule | undefined>(undefined);

  protected add(): void {
    this.draft.set({
      id: '',
      name: 'Meetings',
      pattern: 'inbox/meetings/*.json',
      kind: 'meeting',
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
