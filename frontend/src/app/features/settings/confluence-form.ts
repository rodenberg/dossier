import { Component, OnInit, inject, input, signal } from '@angular/core';
import { Service as Confluence } from '@backend/features/confluence';
import type { System } from '@backend/features/confluence';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';

/** The Confluence site of an entity, saved on its own. */
@Component({
  selector: 'app-confluence-form',
  template: `
    @if (system(); as current) {
      <label class="label" for="confluence-site">Confluence</label>
      <input
        id="confluence-site"
        class="field"
        placeholder="https://name.atlassian.net (empty for none)"
        [value]="current.baseUrl"
        (input)="patch({ baseUrl: $any($event.target).value })"
      />
      @if (current.baseUrl) {
        <input
          class="field"
          aria-label="Confluence account mail"
          placeholder="Account mail address"
          [value]="current.account"
          (input)="patch({ account: $any($event.target).value })"
        />
        <input
          class="field"
          type="password"
          autocomplete="off"
          aria-label="Confluence API token"
          [placeholder]="current.hasToken ? 'Token saved; enter to replace' : 'API token'"
          [value]="token()"
          (input)="token.set($any($event.target).value)"
        />
      }
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      }
      <div>
        <button
          type="button"
          class="button small"
          [disabled]="!workspace.writable()"
          (click)="save()"
        >
          Save Confluence
        </button>
      </div>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: 6px;
    }
    p {
      margin: 0;
    }
  `,
})
export class ConfluenceForm implements OnInit {
  readonly entityId = input.required<string>();
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  protected readonly system = signal<System | undefined>(undefined);
  protected readonly token = signal('');
  protected readonly failure = signal('');

  ngOnInit(): void {
    void this.load();
  }

  private async load(): Promise<void> {
    this.system.set(await Confluence.System(this.entityId()));
  }

  protected patch(change: Partial<System>): void {
    this.system.update((system) => (system ? { ...system, ...change } : system));
  }

  protected async save(): Promise<void> {
    this.failure.set('');
    try {
      await Confluence.SaveSystem(this.workspace.mutation(), this.system()!, this.token());
      this.token.set('');
      await this.load();
      this.toasts.show('Saved Confluence', 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }
}
