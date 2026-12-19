import { Component, input, output } from '@angular/core';
import { Icon } from './icon';

/**
 * Six swatches, a custom hex picker and Reset. An empty value means the
 * colour is inherited, shown by the fallback swatch being selected.
 */
@Component({
  selector: 'app-swatch-picker',
  imports: [Icon],
  template: `
    <div class="swatches" role="radiogroup" [attr.aria-label]="label()">
      @for (swatch of swatches(); track swatch) {
        <button
          type="button"
          role="radio"
          class="swatch"
          [attr.aria-checked]="isCurrent(swatch)"
          [attr.aria-label]="swatch"
          [style.background]="swatch"
          (click)="changed.emit(swatch)"
        >
          @if (isCurrent(swatch)) {
            <app-icon name="check" [size]="12" />
          }
        </button>
      }
      <label
        class="swatch custom"
        [class.chosen]="isCustom()"
        [style.background]="isCustom() ? value() : 'transparent'"
        title="Custom colour"
      >
        <app-icon name="eyedropper" [size]="12" />
        <input
          type="color"
          aria-label="Custom colour"
          [value]="value() || fallback()"
          (input)="changed.emit($any($event.target).value)"
        />
      </label>
      @if (resettable()) {
        <button
          type="button"
          class="button small quiet"
          [disabled]="value() === ''"
          (click)="changed.emit('')"
        >
          Reset
        </button>
      }
    </div>
  `,
  styles: `
    .swatches {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: 8px;
    }
    .swatch {
      position: relative;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 24px;
      height: 24px;
      padding: 0;
      border: none;
      border-radius: 50%;
      color: #ffffff;
      cursor: pointer;
    }
    .swatch[aria-checked='true'],
    .custom.chosen {
      outline: 2px solid var(--color-accent);
      outline-offset: 2px;
    }
    .custom {
      border: 1px dashed var(--color-border-strong);
      color: var(--color-secondary);
    }
    .custom.chosen {
      border-style: solid;
      color: #ffffff;
    }
    .custom input {
      position: absolute;
      inset: 0;
      opacity: 0;
      cursor: pointer;
    }
  `,
})
export class SwatchPicker {
  /** The chosen colour, empty when it is inherited. */
  readonly value = input('');
  readonly swatches = input<string[]>([]);
  /** The colour shown as chosen when the value is empty. */
  readonly fallback = input('#087565');
  readonly resettable = input(true);
  readonly label = input('Colour');
  readonly changed = output<string>();

  protected isCurrent(swatch: string): boolean {
    return (this.value() || this.fallback()).toLowerCase() === swatch.toLowerCase();
  }

  protected isCustom(): boolean {
    const current = this.value().toLowerCase();
    return current !== '' && !this.swatches().some((swatch) => swatch.toLowerCase() === current);
  }
}
