import { Component, computed, input } from '@angular/core';
import { samePath } from '@core/paths';

export type FolderGlyphName = 'projects' | 'operations' | 'sandbox' | 'archive';

/**
 * Drawn on an 18 by 18 grid: `body` is tinted and outlined, `lines` are
 * outlined only.
 */
const GLYPHS: Record<FolderGlyphName, { tone: string; body: string; lines: string }> = {
  // A board of three columns of work.
  projects: {
    tone: 'var(--tone-blue)',
    body: 'M4 2.75h10c.97 0 1.75.78 1.75 1.75v9c0 .97-.78 1.75-1.75 1.75H4c-.97 0-1.75-.78-1.75-1.75v-9c0-.97.78-1.75 1.75-1.75z',
    lines: 'M5.75 6v6M9 6v3.5M12.25 6v4.75',
  },
  // A briefcase: the day-to-day business.
  operations: {
    tone: 'var(--tone-teal)',
    body: 'M3.75 5.5h10.5c.83 0 1.5.67 1.5 1.5v6.5c0 .83-.67 1.5-1.5 1.5H3.75c-.83 0-1.5-.67-1.5-1.5V7c0-.83.67-1.5 1.5-1.5z',
    lines: 'M6.5 5.5V4.25c0-.69.56-1.25 1.25-1.25h2.5c.69 0 1.25.56 1.25 1.25V5.5M2.25 9.75h13.5M9 8.75v2',
  },
  // A flask, for things being tried out.
  sandbox: {
    tone: 'var(--color-warning)',
    body: 'M7 2.5v4.2l-3.9 6.6c-.6 1 .14 2.2 1.3 2.2h9.2c1.16 0 1.9-1.2 1.3-2.2L11 6.7V2.5',
    lines: 'M5.75 2.5h6.5M5.4 11.25h7.2',
  },
  // A lidded box put away.
  archive: {
    tone: 'var(--tone-purple)',
    body: 'M2.25 3h13.5v3.25H2.25zM3.5 6.25h11v7.5c0 .69-.56 1.25-1.25 1.25h-8.5c-.69 0-1.25-.56-1.25-1.25z',
    lines: 'M7 9.25h4',
  },
};

/**
 * The glyph a folder at the root of the dossier has of its own, if any. The
 * projects folder is the configured one; the others go by name.
 */
export function folderGlyph(path: string, projectsFolder: string): FolderGlyphName | undefined {
  if (!path || path.includes('/')) return undefined;
  if (samePath(path, projectsFolder)) return 'projects';
  return (['operations', 'sandbox', 'archive'] as const).find((name) => samePath(path, name));
}

/** The coloured icon of a standard folder. */
@Component({
  selector: 'app-folder-glyph',
  template: `
    <svg
      viewBox="0 0 18 18"
      [attr.width]="size()"
      [attr.height]="size()"
      fill="none"
      stroke="currentColor"
      stroke-width="1.4"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path [attr.d]="glyph().body" fill="currentColor" fill-opacity="0.18" />
      <path [attr.d]="glyph().lines" />
    </svg>
  `,
  host: { 'aria-hidden': 'true', '[style.color]': 'glyph().tone' },
  styles: `
    :host {
      display: inline-flex;
      flex: none;
    }
  `,
})
export class FolderGlyph {
  readonly name = input.required<FolderGlyphName>();
  readonly size = input(16);
  protected readonly glyph = computed(() => GLYPHS[this.name()]);
}
