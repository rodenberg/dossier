import { Injectable, signal } from '@angular/core';
import type { IconName } from '@shared/icon';

/** One entry of a menu. */
export interface MenuItem {
  label: string;
  icon?: IconName;
  /** A second line under the label, such as the target path. */
  hint?: string;
  disabled?: boolean;
  /** Draws a divider above the entry. */
  separated?: boolean;
  run: () => void;
}

/** An open menu and where it is anchored. */
export interface OpenMenu {
  items: MenuItem[];
  left: number;
  top: number;
  /** Aligns the right edge of the menu with the anchor. */
  alignEnd: boolean;
  /** The element that gets the focus back when the menu closes. */
  origin: HTMLElement | null;
}

/** Opens one menu at a time: the New menu, a row menu, the file menu. */
@Injectable({ providedIn: 'root' })
export class MenuStore {
  readonly menu = signal<OpenMenu | undefined>(undefined);

  /** Opens a menu under an element. */
  openBelow(anchor: HTMLElement, items: MenuItem[], alignEnd = false): void {
    const bounds = anchor.getBoundingClientRect();
    this.menu.set({
      items,
      left: alignEnd ? bounds.right : bounds.left,
      top: bounds.bottom + 4,
      alignEnd,
      origin: anchor,
    });
  }

  /** Opens a menu at a point, as a context menu does. */
  openAt(left: number, top: number, items: MenuItem[], origin: HTMLElement | null = null): void {
    this.menu.set({ items, left, top, alignEnd: false, origin });
  }

  close(): void {
    const origin = this.menu()?.origin;
    this.menu.set(undefined);
    origin?.focus();
  }
}
