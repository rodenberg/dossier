import { Component, computed, input } from '@angular/core';
import type { Type as FileType } from '@backend/shared/filetypes';

/** Outlines of the file icon silhouettes, drawn on an 18 by 18 grid. */
const SILHOUETTES: Record<string, string> = {
  // A page with a folded corner; the mark sits below it.
  page: 'M4.5 9V3.2c0-.4.3-.7.7-.7h5.3l3 3V9M10.5 2.5v3h3',
  lines: 'M4.5 9V3.2c0-.4.3-.7.7-.7h5.3l3 3V9M10.5 2.5v3h3M6.5 7h3',
  grid: 'M3.5 3.5h11v6h-11zM3.5 6.5h11M7.2 3.5v6M10.8 3.5v6',
  braces:
    'M6.5 2.5c-1.4 0-1.6.8-1.6 1.8v.9c0 .8-.5 1.2-1.2 1.3.7.1 1.2.5 1.2 1.3v.4M11.5 2.5c1.4 0 1.6.8 1.6 1.8v.9c0 .8.5 1.2 1.2 1.3-.7.1-1.2.5-1.2 1.3v.4',
  brackets: 'M7 3L4 6l3 3M11 3l3 3-3 3',
  sliders: 'M3.5 4h11M3.5 8h11M6.5 2.6v2.8M11.5 6.6v2.8',
  image: 'M3.5 3.2h11v6.3h-11zM3.5 8l3-2.6 2.4 2 1.7-1.3 3.9 2.6M11.3 5.2h.1',
  vector: 'M4 9l1.6-4.5L10.5 3l3.2 3.2-1.5 4.9M5.6 4.5l3.2 3.2M12 2.2l3.8 3.8',
  wave: 'M3 6.2v1.6M5.4 4.4v5.2M7.8 3v8M10.2 4.8v4.4M12.6 3.8v6.4M15 6.2v1.6',
  film: 'M3.5 3h11v7h-11zM6 3v7M12 3v7M3.5 5.3H6M3.5 7.7H6M12 5.3h2.5M12 7.7h2.5',
  cylinder:
    'M4 4.2c0-.9 2.2-1.7 5-1.7s5 .8 5 1.7v5.1M4 4.2v5.1M4 4.2c0 .9 2.2 1.7 5 1.7s5-.8 5-1.7M4 7c0 .9 2.2 1.6 5 1.6s5-.7 5-1.6',
  terminal: 'M3.5 3h11v7h-11zM5.8 5.2l1.8 1.3-1.8 1.3M9 7.9h3',
  style: 'M9 2.5c2 2.2 3.6 3.9 3.6 5.5A3.6 3.6 0 019 9.6 3.6 3.6 0 015.4 8C5.4 6.4 7 4.7 9 2.5z',
  zipper: 'M4.5 9V3.2c0-.4.3-.7.7-.7h7.6c.4 0 .7.3.7.7V9M9 2.5v1.2M9 4.9v1.2M9 7.3v1.2',
  slide: 'M3.5 3h11v6.2h-11zM9 9.2v1.6M6.5 5.4h5M6.5 7.2h3',
};

/**
 * The icon of a file type: one outline silhouette with a mark of two to
 * four characters, so every extension has a visible identifier, including
 * the ones the app does not recognise. Colour never carries the meaning
 * alone: the mark and the accessible label do.
 */
@Component({
  selector: 'app-file-icon',
  template: `
    <svg
      viewBox="0 0 18 18"
      [attr.width]="size()"
      [attr.height]="size()"
      fill="none"
      stroke="currentColor"
      stroke-width="1.25"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <path [attr.d]="outline()" />
      <text
        x="9"
        y="16.2"
        text-anchor="middle"
        stroke="none"
        fill="currentColor"
        [attr.font-size]="markSize()"
        font-weight="700"
        font-family="-apple-system, 'SF Pro Text', 'Helvetica Neue', Arial, sans-serif"
      >
        {{ type().mark }}
      </text>
    </svg>
  `,
  host: { '[style.color]': 'color()', '[attr.title]': 'type().label' },
  styles: `
    :host {
      display: inline-flex;
      flex: none;
    }
  `,
})
export class FileIcon {
  readonly type = input.required<FileType>();
  readonly size = input(15);
  protected readonly outline = computed(
    () => SILHOUETTES[this.type().glyph] ?? SILHOUETTES['page'],
  );
  protected readonly color = computed(() => `var(--tone-${this.type().tone || 'neutral'})`);
  /** Longer marks are drawn smaller so four characters still fit. */
  protected readonly markSize = computed(() => {
    const length = this.type().mark.length;
    return length >= 4 ? 4.6 : length === 3 ? 5.4 : 6.2;
  });
}
