import { Component, input, output } from '@angular/core';
import { Icon, type IconName } from './icon';

/** A square button showing only an icon, labelled for assistive technology. */
@Component({
  selector: 'app-icon-button',
  imports: [Icon],
  template: `
    <button
      type="button"
      [class.active]="active()"
      [disabled]="disabled()"
      [attr.title]="label()"
      [attr.aria-label]="label()"
      [attr.aria-pressed]="active() ? 'true' : null"
      (click)="pressed.emit($event)"
    >
      <app-icon [name]="icon()" [size]="size()" />
    </button>
  `,
  styles: `
    :host {
      display: inline-flex;
    }
    button {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 26px;
      height: 26px;
      padding: 0;
      border: none;
      border-radius: var(--radius-md);
      background: transparent;
      color: var(--color-secondary);
      cursor: pointer;
    }
    button:hover:not(:disabled) {
      background: var(--color-hover);
      color: var(--color-ink-strong);
    }
    button.active {
      background: var(--color-active);
      color: var(--color-ink-strong);
    }
    button:disabled {
      opacity: 0.35;
      cursor: default;
    }
  `,
})
export class IconButton {
  readonly icon = input.required<IconName>();
  readonly label = input.required<string>();
  readonly size = input(15);
  readonly active = input(false);
  readonly disabled = input(false);
  readonly pressed = output<MouseEvent>();
}
