import { Injectable, computed, inject, signal } from '@angular/core';
import { Service as Intake } from '@backend/features/intake';
import type { Inbox, ProcessedItem, Rule } from '@backend/features/intake';
import { onRuntimeEvent } from '@core/runtime/runtime-events';
import { WorkspaceStore } from './workspace-store';

/** What the inbox holds, what left it and the rules that process it. */
@Injectable({ providedIn: 'root' })
export class InboxStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly contents = signal<Inbox | undefined>(undefined);
  readonly history = signal<ProcessedItem[]>([]);
  readonly rules = signal<Rule[]>([]);
  private request = 0;

  /** Files not processed yet; those waiting for review are counted apart. */
  readonly pending = computed(
    () =>
      (this.contents()?.files?.filter((file) => file.state !== 'review').length ?? 0) +
      (this.contents()?.blocked ?? 0),
  );
  readonly processing = computed(
    () => this.contents()?.files?.some((file) => file.state === 'processing') ?? false,
  );

  constructor() {
    onRuntimeEvent('inbox:changed', () => void this.reload());
  }

  async reload(): Promise<void> {
    const request = ++this.request;
    const sequence = this.workspace.sequence();
    if (!this.workspace.open()) {
      this.contents.set(undefined);
      this.history.set([]);
      this.rules.set([]);
      return;
    }
    const [contents, history, rules] = await Promise.all([
      Intake.Contents(),
      Intake.History(),
      Intake.Rules(),
    ]);
    if (request !== this.request || sequence !== this.workspace.sequence()) return;
    this.contents.set(contents);
    this.history.set(history ?? []);
    this.rules.set(rules ?? []);
  }

  async saveRules(rules: Rule[]): Promise<void> {
    await Intake.SaveRules(this.workspace.mutation(), rules);
    await this.reload();
  }

  async reprocess(itemId: string): Promise<void> {
    await Intake.Reprocess(this.workspace.mutation(), itemId);
    await this.reload();
  }
}
