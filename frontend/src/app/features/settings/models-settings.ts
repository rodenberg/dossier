import { Component, inject, signal } from '@angular/core';
import type { Choice, Model } from '@backend/shared/llm';
import { Service as Models } from '@backend/features/models';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';

type Role = 'ask' | 'rules';

interface Job {
  role: Role;
  title: string;
  hint: string;
}

interface State {
  choice: Choice;
  models: Model[];
  problem: string;
}

/** Which provider and model each job asks. */
@Component({
  selector: 'app-models-settings',
  template: `
    @for (job of jobs; track job.role) {
      <h3>{{ job.title }}</h3>
      <div class="card block">
        <p class="hint">{{ job.hint }}</p>
        @if (states()[job.role]; as state) {
          <label class="label" [for]="job.role + '-provider'">Provider</label>
          <select
            class="field"
            [id]="job.role + '-provider'"
            (change)="setProvider(job.role, $any($event.target).value)"
          >
            @if (job.role === 'rules') {
              <option value="" [selected]="!state.choice.provider">Claude command</option>
            } @else {
              <option value="claude" [selected]="state.choice.provider === 'claude'">
                Claude command
              </option>
            }
            <option value="ollama" [selected]="state.choice.provider === 'ollama'">Ollama</option>
            <option value="strata" [selected]="state.choice.provider === 'strata'">Strata</option>
          </select>

          <label class="label" [for]="job.role + '-model'">Model</label>
          @if (local(state.choice.provider)) {
            <select
              class="field"
              [id]="job.role + '-model'"
              (change)="set(job.role, { model: $any($event.target).value })"
            >
              <option value="" disabled [selected]="!state.choice.model">Choose a model</option>
              @for (model of state.models; track model.name) {
                <option [value]="model.name" [selected]="model.name === state.choice.model">
                  {{ model.label }}
                </option>
              }
            </select>
            <label class="label" [for]="job.role + '-address'">Server address on this Mac</label>
            <input
              class="field"
              [id]="job.role + '-address'"
              [placeholder]="
                state.choice.provider === 'strata'
                  ? 'http://127.0.0.1:47831'
                  : 'http://127.0.0.1:11434'
              "
              [value]="state.choice.address"
              (change)="setAddress(job.role, $any($event.target).value)"
            />
          } @else {
            <input
              class="field"
              [id]="job.role + '-model'"
              placeholder="Default, or a name such as sonnet or haiku"
              [value]="state.choice.model"
              (change)="set(job.role, { model: $any($event.target).value })"
            />
          }
          @if (state.problem) {
            <p class="error-text" role="alert">
              {{ state.problem }}
              <button type="button" class="button small" (click)="list(job.role)">Try again</button>
            </p>
          }
        }
      </div>
    }
  `,
  styleUrl: './settings-card.css',
})
export class ModelsSettings {
  private readonly toasts = inject(ToastStore);
  protected readonly jobs: Job[] = [
    {
      role: 'ask',
      title: 'Agent',
      hint: 'Does what you ask from a folder. A local model must be able to use tools. Claude is also offered in the Ask window once named here or for rules; what it reads is sent to Anthropic.',
    },
    {
      role: 'rules',
      title: 'Instructions rules',
      hint: 'Reads inbox files for rules that follow instructions. The Claude command sends them to Claude; Ollama and Strata keep them on this Mac.',
    },
  ];
  protected readonly states = signal<Partial<Record<Role, State>>>({});

  constructor() {
    void this.load();
  }

  private async load(): Promise<void> {
    try {
      const choices = await Models.Choices();
      for (const { role } of this.jobs) {
        this.update(role, { choice: choices[role], models: [], problem: '' });
        void this.list(role);
      }
    } catch (error) {
      this.toasts.showFailure(error);
    }
  }

  private update(role: Role, state: State): void {
    this.states.update((states) => ({ ...states, [role]: state }));
  }

  protected async list(role: Role): Promise<void> {
    const { provider, address } = this.states()[role]!.choice;
    if (!this.local(provider)) return;
    const offer = await Models.List(provider, address);
    const state = this.states()[role]!;
    // The provider was changed while this one answered.
    if (state.choice.provider !== provider || state.choice.address !== address) return;
    const models = offer.models ?? [];
    let choice = state.choice;
    // With none of the listed models chosen, the first one is, and is kept.
    if (models.length && !models.some((model) => model.name === choice.model)) {
      choice = { ...choice, model: models[0].name };
      try {
        await Models.Set(role, choice);
      } catch (error) {
        this.toasts.showFailure(error);
        return;
      }
    }
    this.update(role, { choice, models, problem: offer.problem });
  }

  /** Whether the provider is a server on this Mac, with models to list. */
  protected local(provider: string): boolean {
    return provider === 'ollama' || provider === 'strata';
  }

  protected setProvider(role: Role, provider: string): void {
    void this.set(role, { provider, model: '', address: '' }, true);
  }

  protected setAddress(role: Role, address: string): void {
    void this.set(role, { address: address.trim(), model: '' }, true);
  }

  protected async set(role: Role, change: Partial<Choice>, relist = false): Promise<void> {
    const state = this.states()[role]!;
    const choice = { ...state.choice, ...change };
    try {
      await Models.Set(role, choice);
    } catch (error) {
      this.toasts.show(readFailure(error).message, 'error');
      await this.load();
      return;
    }
    this.update(role, { ...state, choice, ...(relist ? { models: [], problem: '' } : {}) });
    if (relist) await this.list(role);
  }
}
