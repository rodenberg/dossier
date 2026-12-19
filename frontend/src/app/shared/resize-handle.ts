import { Component, input, output, signal } from '@angular/core';

/** Which way a handle resizes. */
export type ResizeAxis = 'horizontal' | 'vertical';

/**
 * An invisible strip along a panel edge that shows a grip on hover and
 * reports drags in pixels. Double click asks to restore the default size.
 */
@Component({
  selector: 'app-resize-handle',
  template: '<span class="grip"></span>',
  host: {
    role: 'separator',
    '[attr.aria-orientation]': "axis() === 'horizontal' ? 'vertical' : 'horizontal'",
    '[attr.aria-label]': 'label()',
    '[class.horizontal]': "axis() === 'horizontal'",
    '[class.dragging]': 'dragging()',
    '(pointerdown)': 'start($event)',
    '(dblclick)': 'reset.emit()',
  },
  styleUrl: './resize-handle.css',
})
export class ResizeHandle {
  readonly axis = input<ResizeAxis>('horizontal');
  readonly label = input('Resize');
  readonly moved = output<number>();
  readonly reset = output<void>();
  protected readonly dragging = signal(false);

  protected start(event: PointerEvent): void {
    const handle = event.currentTarget as HTMLElement;
    event.preventDefault();
    handle.setPointerCapture(event.pointerId);
    this.dragging.set(true);
    const horizontal = this.axis() === 'horizontal';
    let previous = horizontal ? event.clientX : event.clientY;

    const move = (moveEvent: PointerEvent) => {
      const current = horizontal ? moveEvent.clientX : moveEvent.clientY;
      if (current !== previous) {
        this.moved.emit(current - previous);
        previous = current;
      }
    };
    const stop = () => {
      this.dragging.set(false);
      handle.removeEventListener('pointermove', move);
      handle.removeEventListener('pointerup', stop);
      handle.removeEventListener('pointercancel', stop);
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', stop);
    handle.addEventListener('pointercancel', stop);
  }
}
