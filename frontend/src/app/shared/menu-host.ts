import { Component, ElementRef, effect, inject, viewChild } from '@angular/core';
import { MenuStore, type MenuItem } from '@core/menu-store';
import { Icon } from './icon';

const EDGE_MARGIN = 8;

/** Draws the menu of the menu store and handles its keyboard. */
@Component({
  selector: 'app-menu-host',
  imports: [Icon],
  template: `
    @if (menus.menu(); as menu) {
      <div
        class="veil"
        (mousedown)="menus.close()"
        (contextmenu)="$event.preventDefault(); menus.close()"
      ></div>
      <div
        #panel
        class="menu"
        role="menu"
        tabindex="-1"
        [style.left.px]="menu.left"
        [style.top.px]="menu.top"
        [class.end]="menu.alignEnd"
        (keydown)="onKey($event)"
      >
        @for (item of menu.items; track $index) {
          @if (item.separated) {
            <div class="divider" role="separator"></div>
          }
          <button type="button" role="menuitem" [disabled]="item.disabled" (click)="run(item)">
            @if (item.icon) {
              <app-icon [name]="item.icon" [size]="14" />
            }
            <span class="text">
              <span>{{ item.label }}</span>
              @if (item.hint) {
                <span class="hint">{{ item.hint }}</span>
              }
            </span>
          </button>
        }
      </div>
    }
  `,
  styles: `
    .veil {
      position: fixed;
      inset: 0;
      z-index: 200;
    }
    .menu {
      position: fixed;
      z-index: 201;
      display: flex;
      flex-direction: column;
      min-width: 160px;
      max-width: 288px;
      padding: 5px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-lg);
      background: var(--color-raised);
      box-shadow: var(--shadow-overlay);
    }
    .menu.end {
      transform: translateX(-100%);
    }
    button {
      display: flex;
      align-items: center;
      gap: 8px;
      min-height: 28px;
      padding: 5px 8px;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-ink);
      text-align: left;
      cursor: pointer;
    }
    button:hover:not(:disabled),
    button:focus-visible {
      background: var(--color-hover);
    }
    button:disabled {
      opacity: 0.45;
      cursor: default;
    }
    .text {
      display: flex;
      flex-direction: column;
      min-width: 0;
    }
    .hint {
      overflow: hidden;
      color: var(--color-subtle);
      font-size: var(--text-sm);
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .divider {
      height: 1px;
      margin: 5px 3px;
      background: var(--color-border);
    }
    app-icon {
      color: var(--color-secondary);
    }
  `,
  host: { '(document:keydown.escape)': 'onEscape($event)' },
})
export class MenuHost {
  protected readonly menus = inject(MenuStore);
  private readonly panel = viewChild<ElementRef<HTMLElement>>('panel');

  constructor() {
    effect(() => {
      const panel = this.panel()?.nativeElement;
      if (!panel) {
        return;
      }
      // Keep the menu inside the window, then focus its first entry.
      const bounds = panel.getBoundingClientRect();
      if (bounds.bottom > window.innerHeight - EDGE_MARGIN) {
        panel.style.top = `${Math.max(EDGE_MARGIN, window.innerHeight - EDGE_MARGIN - bounds.height)}px`;
      }
      if (bounds.right > window.innerWidth - EDGE_MARGIN) {
        panel.style.left = `${window.innerWidth - EDGE_MARGIN - bounds.width}px`;
        panel.classList.remove('end');
      }
      panel.querySelector<HTMLButtonElement>('button:not(:disabled)')?.focus();
    });
  }

  protected run(item: MenuItem): void {
    this.menus.close();
    item.run();
  }

  protected onEscape(event: Event): void {
    if (this.menus.menu()) {
      event.preventDefault();
      event.stopPropagation();
      this.menus.close();
    }
  }

  protected onKey(event: KeyboardEvent): void {
    const panel = this.panel()?.nativeElement;
    if (!panel || (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && event.key !== 'Tab')) {
      return;
    }
    event.preventDefault();
    const buttons = [...panel.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')];
    const current = buttons.indexOf(document.activeElement as HTMLButtonElement);
    const step = event.key === 'ArrowUp' || (event.key === 'Tab' && event.shiftKey) ? -1 : 1;
    buttons[(current + step + buttons.length) % buttons.length]?.focus();
  }
}
