import { Component, ElementRef, inject, signal, viewChild } from '@angular/core';
import { Service as Agents } from '@backend/features/agents';
import type { Document } from '@backend/features/agents';
import { Service as Navigation } from '@backend/features/navigation';
import type { Preview } from '@backend/features/navigation';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { WorkspaceStore } from '@core/workspace-store';
import { MarkdownPage } from '@features/reader/markdown-page';

interface Tool {
  label: string;
  before: string;
  after: string;
}

/** agents.md of the dossier folder: read it, or edit its Markdown. */
@Component({
  selector: 'app-agents-settings',
  imports: [MarkdownPage],
  template: `
    @if (editing()) {
      <div class="row">
        @for (tool of tools; track tool.label) {
          <button type="button" class="button small" (click)="apply(tool)">{{ tool.label }}</button>
        }
        <span class="grow"></span>
        <button type="button" class="button quiet" (click)="editing.set(false)">Cancel</button>
        <button type="button" class="button primary" [disabled]="busy()" (click)="save()">
          Save
        </button>
      </div>
      <textarea
        #editor
        class="field editor"
        aria-label="agents.md"
        spellcheck="false"
        [value]="draft()"
        (input)="draft.set(editor.value)"
        (keydown.meta.s)="$event.preventDefault(); save()"
        (keydown.escape)="$event.preventDefault()"
      ></textarea>
    } @else {
      <div class="row">
        <span class="hint grow">{{ document()?.path }}</span>
        <button type="button" class="button" (click)="load()">Reload</button>
        <button
          type="button"
          class="button primary"
          [disabled]="!workspace.writable() || !document()"
          (click)="edit()"
        >
          Edit
        </button>
      </div>
      <div class="card view scroll">
        @if (preview(); as found) {
          <app-markdown-page [preview]="found" />
        }
      </div>
    }
    @if (failure()) {
      <p class="error-text" role="alert">{{ failure() }}</p>
    }
  `,
  styleUrl: './settings-card.css',
  styles: `
    /* The whole height of the window, less the section header and buttons. */
    .editor,
    .view {
      height: max(420px, calc(100vh - 240px));
    }
    .editor {
      font-family: var(--font-mono, ui-monospace, monospace);
      resize: vertical;
    }
    .view {
      overflow: auto;
    }
  `,
})
export class AgentsSettings {
  protected readonly workspace = inject(WorkspaceStore);
  private readonly toasts = inject(ToastStore);
  private readonly editor = viewChild<ElementRef<HTMLTextAreaElement>>('editor');

  protected readonly document = signal<Document | undefined>(undefined);
  protected readonly preview = signal<Preview | undefined>(undefined);
  protected readonly editing = signal(false);
  protected readonly draft = signal('');
  protected readonly busy = signal(false);
  protected readonly failure = signal('');

  protected readonly tools: Tool[] = [
    { label: 'Heading', before: '## ', after: '' },
    { label: 'Bold', before: '**', after: '**' },
    { label: 'Italic', before: '_', after: '_' },
    { label: 'List', before: '- ', after: '' },
    { label: 'Code', before: '`', after: '`' },
    { label: 'Link', before: '[', after: '](url)' },
  ];

  constructor() {
    void this.load();
  }

  protected async load(): Promise<void> {
    this.failure.set('');
    try {
      const document = await Agents.Open();
      this.document.set(document);
      this.preview.set(document.hash ? await Navigation.ReadPreview(document.path) : undefined);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    }
  }

  protected edit(): void {
    this.draft.set(this.document()!.content);
    this.editing.set(true);
  }

  /** Wraps the selection in the marks of a tool. */
  protected apply(tool: Tool): void {
    const field = this.editor()?.nativeElement;
    if (!field) return;
    const { selectionStart: start, selectionEnd: end, value } = field;
    field.setRangeText(tool.before + value.slice(start, end) + tool.after, start, end, 'end');
    field.focus();
    this.draft.set(field.value);
  }

  protected async save(): Promise<void> {
    this.busy.set(true);
    this.failure.set('');
    try {
      await Agents.Save(this.workspace.mutation(), this.draft(), this.document()!.hash);
      this.editing.set(false);
      await this.load();
      this.toasts.show('Saved agents.md', 'success');
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
