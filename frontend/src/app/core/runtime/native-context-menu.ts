/**
 * Hides the menu of the web view, with its "Reload" entry, which Wails always
 * shows in development builds. It stays on text fields and selected text, for
 * copy and paste. The menus of the application are not concerned.
 */
export function hideNativeContextMenu(target: Document = document): void {
  target.addEventListener('contextmenu', (event) => {
    if (!offersTextActions(event.target)) {
      event.preventDefault();
    }
  });
}

function offersTextActions(element: EventTarget | null): boolean {
  if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
    return !element.disabled;
  }
  if (element instanceof HTMLElement && element.isContentEditable) {
    return true;
  }
  // A selection elsewhere on the page does not count.
  const selection = window.getSelection();
  return (
    element instanceof Node &&
    !!selection &&
    !selection.isCollapsed &&
    selection.containsNode(element, true)
  );
}
