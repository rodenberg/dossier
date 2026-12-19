import {
  Component,
  ElementRef,
  OnDestroy,
  afterNextRender,
  inject,
  input,
  output,
} from '@angular/core';
import { IconButton } from './icon-button';

const FOCUSABLE =
  'button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

/**
 * A modal panel over a dimmed backdrop. Focus is trapped inside it and goes
 * back to where it was when the dialog closes. Escape and the close button
 * close it; a click on the backdrop does not, so a stray click loses
 * nothing. The content and the footer are projected.
 */
@Component({
  selector: 'app-dialog-frame',
  imports: [IconButton],
  host: {
    '(document:keydown.escape)': 'closeOnEscape($event)',
    '(keydown.tab)': 'trap($event)',
    '(keydown.shift.tab)': 'trap($event)',
  },
  template: `
    <div class="backdrop"></div>
    <div class="window-handle"></div>
    <section
      class="panel"
      role="dialog"
      aria-modal="true"
      [attr.aria-label]="title()"
      [style.width.px]="width()"
    >
      <header>
        <h2>{{ title() }}</h2>
        <app-icon-button icon="close" label="Close" (pressed)="closed.emit()" />
      </header>
      <div class="content scroll"><ng-content /></div>
      <footer><ng-content select="[dialog-footer]" /></footer>
    </section>
  `,
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: 100;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
    }
    .backdrop {
      position: absolute;
      inset: 0;
      background: var(--color-backdrop);
      animation: fade-in var(--duration-fast) ease-out;
    }
    /* The backdrop covers the title bar: this strip keeps moving the window. */
    .window-handle {
      position: absolute;
      inset: 0 0 auto;
      height: var(--title-bar-height);
      --wails-draggable: drag;
    }
    .panel {
      position: relative;
      display: flex;
      flex-direction: column;
      max-width: 100%;
      max-height: 100%;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-modal);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
      animation: rise var(--duration-fast) ease-out;
    }
    header {
      display: flex;
      flex: none;
      align-items: center;
      justify-content: space-between;
      padding: 16px 16px 6px 20px;
    }
    h2 {
      margin: 0;
      color: var(--color-ink-strong);
      font-size: 16px;
      font-weight: 700;
    }
    .content {
      display: flex;
      flex: 1;
      flex-direction: column;
      gap: var(--space-4);
      min-height: 0;
      padding: 10px 20px 16px;
    }
    /* The action row stays visible on short windows. */
    footer {
      display: flex;
      flex: none;
      align-items: center;
      justify-content: flex-end;
      gap: var(--space-3);
      padding: 12px 20px;
      border-top: 1px solid var(--color-border);
    }
    footer:empty {
      display: none;
    }
    @keyframes fade-in {
      from {
        opacity: 0;
      }
    }
    @keyframes rise {
      from {
        opacity: 0;
        transform: translateY(8px);
      }
    }
  `,
})
export class DialogFrame implements OnDestroy {
  readonly title = input.required<string>();
  readonly width = input(440);
  readonly closed = output<void>();

  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly opener = document.activeElement as HTMLElement | null;

  constructor() {
    afterNextRender(() => {
      const root = this.host.nativeElement;
      if (!root.contains(document.activeElement)) {
        root
          .querySelector<HTMLElement>('.content ' + FOCUSABLE.split(', ').join(', .content '))
          ?.focus();
      }
    });
  }

  ngOnDestroy(): void {
    // Focus goes back to what opened the dialog.
    if (this.opener?.isConnected) {
      this.opener.focus();
    }
  }

  /** Escape already handled, by a menu over the dialog, leaves it open. */
  protected closeOnEscape(event: Event): void {
    if (!event.defaultPrevented) {
      event.preventDefault();
      this.closed.emit();
    }
  }

  /** Keeps Tab inside the dialog. */
  protected trap(event: Event): void {
    const keyboard = event as KeyboardEvent;
    const focusable = [...this.host.nativeElement.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
      (element) => element.offsetParent !== null,
    );
    if (focusable.length === 0) {
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (keyboard.shiftKey && document.activeElement === first) {
      keyboard.preventDefault();
      last.focus();
    } else if (!keyboard.shiftKey && document.activeElement === last) {
      keyboard.preventDefault();
      first.focus();
    }
  }
}
