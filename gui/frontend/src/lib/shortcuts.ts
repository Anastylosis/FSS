export const isMac: boolean =
  typeof navigator !== 'undefined' &&
  /mac|iphone|ipad/i.test(
    (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform ?? navigator.platform ?? ''
  );

/** Label to show next to shortcut hints. */
export const modLabel = isMac ? '⌘' : 'Ctrl';

export function focusSearch(): boolean {
  const el = document.querySelector<HTMLInputElement>('[data-search-input]');
  if (!el) return false;
  el.focus();
  el.select();
  return true;
}

interface Handlers {
  /** Defaults to focusing the first [data-search-input] on the page. */
  search?: () => void;
  /** Called for Esc only when nothing else (a dialog, an input) handled it. */
  escape?: () => void;
}

/** Registers Mod-K and Esc; returns an unregister function. */
export function registerShortcuts(h: Handlers = {}): () => void {
  const onKey = (e: KeyboardEvent) => {
    const mod = isMac ? e.metaKey : e.ctrlKey;
    if (mod && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      (h.search ?? focusSearch)();
    } else if (e.key === 'Escape' && !e.defaultPrevented) {
      h.escape?.();
    }
  };
  window.addEventListener('keydown', onKey);
  return () => window.removeEventListener('keydown', onKey);
}
