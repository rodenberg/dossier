import { Component, input, output } from '@angular/core';

/** An on and off switch with a label for assistive technology. */
@Component({
  selector: 'app-toggle',
  template: `
    <button
      type="button"
      role="switch"
      [attr.aria-checked]="checked()"
      [attr.aria-label]="label()"
      [disabled]="disabled()"
      (click)="changed.emit(!checked())"
    >
      <span class="knob"></span>
    </button>
  `,
  styles: `
    button {
      position: relative;
      width: 34px;
      height: 20px;
      padding: 0;
      border: none;
      border-radius: 999px;
      background: var(--color-border-strong);
      cursor: pointer;
      transition: background var(--duration-fast) ease;
    }
    button[aria-checked='true'] {
      background: var(--color-accent);
    }
    .knob {
      position: absolute;
      top: 2px;
      left: 2px;
      width: 16px;
      height: 16px;
      border-radius: 50%;
      background: #ffffff;
      transition: transform var(--duration-fast) ease;
    }
    button[aria-checked='true'] .knob {
      transform: translateX(18px);
    }
    button:disabled {
      opacity: 0.5;
      cursor: default;
    }
  `,
})
export class Toggle {
  readonly checked = input(false);
  readonly label = input.required<string>();
  readonly disabled = input(false);
  readonly changed = output<boolean>();
}
