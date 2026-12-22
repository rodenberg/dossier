import { Injectable, inject, signal } from '@angular/core';
import { Service as Ask } from '@backend/features/ask';
import type { Setup } from '@backend/features/ask';
import { readFailure } from '@core/runtime/failure';
import { WorkspaceStore } from './workspace-store';

/** One question with its answer, or with why there is none. */
export interface Exchange {
  question: string;
  answer?: string;
  searches: string[];
  files: string[];
  created: string[];
  failure?: string;
}

/** The conversation with the agent, about one folder at a time. */
@Injectable({ providedIn: 'root' })
export class AskStore {
  private readonly workspace = inject(WorkspaceStore);
  readonly setup = signal<Setup | undefined>(undefined);
  readonly exchanges = signal<Exchange[]>([]);
  readonly busy = signal(false);
  private sequence = -1;
  /** The folder the conversation is about. */
  private folder = '';
  private cancel?: () => void;

  /** Asking from another folder starts a new conversation. */
  open(folder: string): void {
    if (folder !== this.folder) {
      this.folder = folder;
      this.clear();
    }
  }

  /** Reads the models; a conversation about another dossier is dropped. */
  async load(): Promise<void> {
    const sequence = this.workspace.sequence();
    if (sequence !== this.sequence) {
      this.sequence = sequence;
      this.clear();
      this.setup.set(undefined);
    }
    const setup = await Ask.Setup();
    if (sequence !== this.workspace.sequence()) return;
    // Only a model of this Mac is chosen unasked.
    const first = setup.models?.find((model) => !model.name.startsWith('claude-command:'))?.name;
    if (!setup.model && first) {
      // With nothing chosen, the first model is, and is kept.
      await Ask.SetModel(first);
      if (sequence !== this.workspace.sequence()) return;
      setup.model = first;
    }
    this.setup.set(setup);
  }

  async choose(model: string): Promise<void> {
    await Ask.SetModel(model);
    await this.load();
  }

  async ask(question: string): Promise<void> {
    const earlier = this.exchanges()
      .filter((exchange) => exchange.answer)
      .flatMap((exchange) => [
        { role: 'user', text: exchange.question },
        { role: 'assistant', text: exchange.answer! },
      ]);
    const asked: Exchange = { question, searches: [], files: [], created: [] };
    this.exchanges.update((all) => [...all, asked]);
    this.busy.set(true);
    const request = Ask.Ask(question, earlier, this.folder);
    const cancel = () => void request.cancel();
    this.cancel = cancel;
    let result: Partial<Exchange>;
    try {
      const answer = await request;
      result = {
        answer: answer.text,
        searches: answer.searches ?? [],
        files: answer.files ?? [],
        created: answer.created ?? [],
      };
    } catch (error) {
      result = { failure: readFailure(error).message };
    }
    // Stopped or cleared meanwhile.
    if (this.cancel !== cancel) return;
    this.cancel = undefined;
    this.busy.set(false);
    this.exchanges.update((all) =>
      all.map((exchange) => (exchange === asked ? { ...asked, ...result } : exchange)),
    );
  }

  stop(): void {
    this.cancel?.();
    this.cancel = undefined;
    this.busy.set(false);
    this.exchanges.update((all) =>
      all.map((exchange) =>
        exchange.answer || exchange.failure ? exchange : { ...exchange, failure: 'Stopped.' },
      ),
    );
  }

  clear(): void {
    this.stop();
    this.exchanges.set([]);
  }
}
