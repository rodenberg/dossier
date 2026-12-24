import { Component, computed, input } from '@angular/core';

const LIGHT_TEXT = '#ffffff';
const DARK_TEXT = '#10231f';
/** The relative luminance above which a tile takes dark text. */
const LUMINANCE_THRESHOLD = 0.55;

/** Picks white or dark text for a swatch so the initial stays readable. */
export function readableTextColor(hex: string): string {
  const match = /^#([0-9a-f]{6})$/i.exec(hex);
  if (!match) {
    return LIGHT_TEXT;
  }
  const value = parseInt(match[1], 16);
  const channels = [(value >> 16) & 255, (value >> 8) & 255, value & 255].map((channel) => {
    const scaled = channel / 255;
    return scaled <= 0.03928 ? scaled / 12.92 : ((scaled + 0.055) / 1.055) ** 2.4;
  });
  const luminance = 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
  return luminance > LUMINANCE_THRESHOLD ? DARK_TEXT : LIGHT_TEXT;
}

/**
 * The tile of a project or an entity: its uploaded image when it has one,
 * a coloured initial otherwise. The image wins over the initial.
 */
@Component({
  selector: 'app-project-tile',
  template: `
    @if (iconAddress()) {
      <img [src]="iconAddress()" alt="" />
    } @else {
      <span>{{ initial() }}</span>
    }
  `,
  host: {
    '[style.width.px]': 'size()',
    '[style.height.px]': 'size()',
    '[style.background]': 'iconAddress() ? "transparent" : color()',
    '[style.color]': 'textColor()',
    '[style.font-size.px]': 'size() * 0.52',
    '[style.border-radius.px]': 'size() * 0.24',
    'aria-hidden': 'true',
  },
  styles: `
    :host {
      display: inline-flex;
      flex: none;
      align-items: center;
      justify-content: center;
      overflow: hidden;
      font-weight: 700;
      line-height: 1;
    }
    img {
      width: 100%;
      height: 100%;
      object-fit: cover;
    }
  `,
})
export class ProjectTile {
  readonly initial = input('?');
  readonly color = input('#087565');
  readonly iconAddress = input('');
  readonly size = input(18);
  protected readonly textColor = computed(() => readableTextColor(this.color()));
}
