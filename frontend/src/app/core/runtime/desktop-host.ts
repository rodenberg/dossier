/**
 * Reports whether the page runs inside the Wails window. Under a plain
 * `ng serve` in a browser the backend is absent, and runtime calls must be
 * skipped.
 */
export function inDesktopHost(): boolean {
  // The bundled runtime always defines window._wails, so only the native
  // bridge tells the window apart from a browser.
  const host = window as unknown as {
    chrome?: { webview?: { postMessage?: unknown } };
    webkit?: { messageHandlers?: { external?: { postMessage?: unknown } } };
  };
  return Boolean(
    host.chrome?.webview?.postMessage || host.webkit?.messageHandlers?.external?.postMessage,
  );
}

/** Reports whether the operating system is macOS. */
export function onMacOS(): boolean {
  return /Macintosh|Mac OS X/.test(navigator.userAgent);
}

/** Reports whether the operating system is Windows. */
export function onWindows(): boolean {
  return /Windows/.test(navigator.userAgent);
}
