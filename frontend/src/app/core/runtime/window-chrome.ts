import { Injectable } from '@angular/core';
import { Service as WindowChromeService } from '@backend/features/windowchrome';
import { inDesktopHost } from './desktop-host';

/** Space kept between the native window controls and the title bar content. */
const CONTROLS_GAP_PIXELS = 16;
const RESIZE_DEBOUNCE_MILLISECONDS = 150;

/**
 * Sizes the web title bar from the native window controls: its height puts
 * the macOS traffic lights at its vertical center, and its content starts
 * after them. Full screen hides the controls, so the measure is redone on
 * resize.
 */
@Injectable({ providedIn: 'root' })
export class WindowChrome {
  private resizeTimer: ReturnType<typeof setTimeout> | undefined;

  constructor() {
    if (!inDesktopHost()) {
      return;
    }
    void this.measure();
    window.addEventListener('resize', () => {
      clearTimeout(this.resizeTimer);
      this.resizeTimer = setTimeout(() => void this.measure(), RESIZE_DEBOUNCE_MILLISECONDS);
    });
  }

  private async measure(): Promise<void> {
    const metrics = await WindowChromeService.Metrics();
    const root = document.documentElement.style;
    if (!metrics.available) {
      root.removeProperty('--title-bar-height');
      root.removeProperty('--window-controls-inset');
      return;
    }
    root.setProperty('--title-bar-height', `${Math.round(metrics.controlsCenter * 2)}px`);
    root.setProperty(
      '--window-controls-inset',
      `${Math.round(metrics.controlsTrailingEdge + CONTROLS_GAP_PIXELS)}px`,
    );
  }
}
