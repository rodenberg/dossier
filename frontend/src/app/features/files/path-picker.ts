import { Component, inject } from '@angular/core';
import { displayPath } from '@core/paths';
import { UiStore } from '@core/ui-store';
import { ViewStore } from '@core/view-store';
import { DialogFrame } from '@shared/dialog-frame';
import { Icon } from '@shared/icon';

/** An ambiguous link opens this picker: the reader never guesses. */
@Component({
  selector: 'app-path-picker',
  imports: [DialogFrame, Icon],
  template: `
    <app-dialog-frame title="Which file?" [width]="440" (closed)="close()">
      <p class="muted">More than one file matches this link.</p>
      <ul>
        @for (candidate of candidates; track candidate) {
          <li>
            <button type="button" (click)="open(candidate)">
              <app-icon name="fileText" [size]="14" /> <span>{{ label(candidate) }}</span>
            </button>
          </li>
        } @empty {
          <li class="muted">No file is available for this link.</li>
        }
      </ul>
    </app-dialog-frame>
  `,
  styles: `
    p {
      margin: 0;
    }
    ul {
      margin: 0;
      padding: 0;
      list-style: none;
    }
    button {
      display: flex;
      align-items: center;
      gap: 8px;
      width: 100%;
      padding: 6px 8px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      text-align: left;
      cursor: pointer;
    }
    button:hover,
    button:focus-visible {
      background: var(--color-hover);
    }
    span {
      overflow-wrap: anywhere;
    }
  `,
})
export class PathPicker {
  private readonly ui = inject(UiStore);
  private readonly view = inject(ViewStore);
  protected readonly candidates = this.ui.ambiguousLink() ?? [];

  protected label(path: string): string {
    return displayPath(path);
  }

  protected close(): void {
    this.ui.ambiguousLink.set(undefined);
  }

  protected open(path: string): void {
    this.close();
    void this.view.openFile(path);
  }
}
