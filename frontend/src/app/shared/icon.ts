import { Component, computed, input } from '@angular/core';

/**
 * Code points of the Phosphor icon font, bundled with the application. The
 * comment gives the Phosphor name of each icon. One outline family is used
 * for every control.
 */
const ICON_GLYPHS = {
  plus: '\u{e3d4}', // plus
  minus: '\u{e32a}', // minus
  close: '\u{e4f6}', // x
  check: '\u{e182}', // check
  chevronRight: '\u{e13a}', // caret-right
  chevronDown: '\u{e136}', // caret-down
  chevronLeft: '\u{e138}', // caret-left
  chevronUp: '\u{e13c}', // caret-up
  left: '\u{e058}', // arrow-left
  right: '\u{e06c}', // arrow-right
  more: '\u{e1fe}', // dots-three
  folder: '\u{e24a}', // folder
  folderOpen: '\u{e256}', // folder-open
  folderPlus: '\u{e258}', // folder-plus
  filePlus: '\u{e236}', // file-plus
  fileText: '\u{e23a}', // file-text
  settings: '\u{e272}', // gear-six
  search: '\u{e30c}', // magnifying-glass
  zoomIn: '\u{e310}', // magnifying-glass-plus
  zoomOut: '\u{e30e}', // magnifying-glass-minus
  sparkle: '\u{e6a2}', // sparkle
  filter: '\u{e268}', // funnel-simple
  tray: '\u{e4aa}', // tray
  sliders: '\u{e434}', // sliders-horizontal
  tree: '\u{e67c}', // tree-structure
  buildings: '\u{e102}', // buildings
  tag: '\u{e478}', // tag
  ticket: '\u{e490}', // ticket
  status: '\u{e18c}', // circle-half
  palette: '\u{e6c8}', // palette
  image: '\u{e2ca}', // image
  user: '\u{e4c2}', // user
  eyedropper: '\u{e568}', // eyedropper
  lock: '\u{e2fa}', // lock
  refresh: '\u{e094}', // arrows-clockwise
  undo: '\u{e038}', // arrow-counter-clockwise
  edit: '\u{e3b4}', // pencil-simple
  notePencil: '\u{e34c}', // note-pencil
  copy: '\u{e1ca}', // copy
  save: '\u{e248}', // floppy-disk
  external: '\u{e5de}', // arrow-square-out
  reveal: '\u{e220}', // eye
  sidebar: '\u{ec24}', // sidebar-simple
  link: '\u{e2e2}', // link
  command: '\u{e1c4}', // command
  clock: '\u{e19a}', // clock
  info: '\u{e2ce}', // info
  warning: '\u{e4e0}', // warning
  warningCircle: '\u{e4e2}', // warning-circle
  passed: '\u{e184}', // check-circle
  failed: '\u{e4f8}', // x-circle
  offline: '\u{e1b6}', // cloud-slash
  dossier: '\u{e34e}', // notebook
  sun: '\u{e472}', // sun
  moon: '\u{e330}', // moon
  monitor: '\u{e32e}', // monitor
  database: '\u{e1de}', // database
  archive: '\u{e00c}', // archive
  move: '\u{e08a}', // arrow-u-up-left
  download: '\u{e20c}', // download-simple
  upload: '\u{e4c0}', // upload-simple
  house: '\u{e2c2}', // house
  meetings: '\u{e7b4}', // calendar-dots
} as const;

/** Name of an available icon. */
export type IconName = keyof typeof ICON_GLYPHS;

/** Draws an icon of the Phosphor font; it follows the text color. */
@Component({
  selector: 'app-icon',
  template: '{{ glyph() }}',
  host: { 'aria-hidden': 'true', '[style.font-size.px]': 'size()' },
  styles: `
    :host {
      display: inline-flex;
      flex: none;
      align-items: center;
      justify-content: center;
      font-family: 'Phosphor';
      font-style: normal;
      font-weight: normal;
      line-height: 1;
      speak: never;
      -webkit-font-smoothing: antialiased;
    }
  `,
})
export class Icon {
  readonly name = input.required<IconName>();
  readonly size = input(15);
  protected readonly glyph = computed(() => ICON_GLYPHS[this.name()]);
}
