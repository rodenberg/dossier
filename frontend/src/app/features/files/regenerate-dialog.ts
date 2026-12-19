import { Component, inject, signal } from '@angular/core';
import { Service as PDFConversion } from '@backend/features/pdfconversion';
import type { Regeneration } from '@backend/features/pdfconversion';
import { baseName } from '@core/paths';
import { readFailure } from '@core/runtime/failure';
import { ToastStore } from '@core/toast-store';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { WorkspaceStore } from '@core/workspace-store';
import { DialogFrame } from '@shared/dialog-frame';

/**
 * Regenerate the note of a changed PDF, with both texts side by side. The
 * existing text is preserved by default; a note that was edited can only
 * be kept, with the new text saved as a separate copy.
 */
@Component({
  selector: 'app-regenerate-dialog',
  imports: [DialogFrame],
  template: `
    <app-dialog-frame [title]="'Regenerate ' + name" [width]="820" (closed)="close()">
      @if (failure()) {
        <p class="error-text" role="alert">{{ failure() }}</p>
      } @else if (preview(); as found) {
        @if (!found.changed) {
          <p class="muted">The PDF gives the same text as the note. Nothing to do.</p>
        } @else if (found.edited) {
          <p class="muted">
            This note was edited, so it is kept. The new text can be saved as a separate copy.
          </p>
        } @else {
          <p class="muted">
            The note was not edited since it was generated. Keeping it is still the default.
          </p>
        }
        <div class="columns">
          <section>
            <h3>Current note</h3>
            <pre class="scroll">{{ found.current }}</pre>
          </section>
          <section>
            <h3>From the PDF now</h3>
            <pre class="scroll">{{ found.generated }}</pre>
          </section>
        </div>
      } @else {
        <p class="muted">Reading the PDF…</p>
      }
      <ng-container dialog-footer>
        <button type="button" class="button primary" (click)="close()">Keep existing note</button>
        @if (preview()?.changed) {
          <button type="button" class="button" [disabled]="busy()" (click)="regenerate('separate')">
            Save separate copy
          </button>
          @if (!preview()?.edited) {
            <button
              type="button"
              class="button"
              [disabled]="busy()"
              (click)="regenerate('replace')"
            >
              Replace note
            </button>
          }
        }
      </ng-container>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
    }
    .columns {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: 12px;
      min-height: 0;
    }
    section {
      display: flex;
      flex-direction: column;
      gap: 5px;
      min-width: 0;
    }
    h3 {
      margin: 0;
      font-size: var(--text-sm);
      color: var(--color-secondary);
    }
    pre {
      height: 46vh;
      margin: 0;
      padding: 10px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-md);
      background: var(--color-code);
      font-family: var(--font-mono);
      font-size: 11px;
      line-height: 1.6;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      user-select: text;
    }
  `,
})
export class RegenerateDialog {
  private readonly ui = inject(UiStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly view = inject(ViewStore);
  private readonly toasts = inject(ToastStore);
  private readonly pdfPath = this.ui.regeneratePath()!;
  protected readonly name = baseName(this.pdfPath);
  protected readonly preview = signal<Regeneration | undefined>(undefined);
  protected readonly failure = signal('');
  protected readonly busy = signal(false);

  constructor() {
    PDFConversion.PreviewRegeneration(this.pdfPath).then(
      (preview) => this.preview.set(preview),
      (error) => this.failure.set(readFailure(error).message),
    );
  }

  protected close(): void {
    this.ui.regeneratePath.set(undefined);
  }

  protected async regenerate(mode: 'separate' | 'replace'): Promise<void> {
    this.busy.set(true);
    try {
      const result = await PDFConversion.Regenerate(this.workspace.mutation(), this.pdfPath, mode);
      this.close();
      this.toasts.show(result.message, 'success', [
        { label: 'Open', run: () => void this.view.openFile(result.notePath) },
      ]);
    } catch (error) {
      this.failure.set(readFailure(error).message);
    } finally {
      this.busy.set(false);
    }
  }
}
