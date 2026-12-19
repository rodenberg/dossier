import { Directive, ElementRef, afterNextRender, inject } from '@angular/core';

/**
 * Gives the focus to an element as soon as it shows. The HTML autofocus
 * attribute only works once per page, not in dialogs opened later. In a text
 * field, the caret goes after the text, such as the ">" of the palette.
 */
@Directive({ selector: '[autofocus]' })
export class Autofocus {
  constructor() {
    const element = inject<ElementRef<HTMLElement>>(ElementRef).nativeElement;
    afterNextRender(() => {
      element.focus();
      if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
        const end = element.value.length;
        element.setSelectionRange(end, end);
      }
    });
  }
}
