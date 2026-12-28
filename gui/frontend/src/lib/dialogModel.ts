// What a dialog does when the native <dialog> reports that it closed. No runtime imports,
// so `npm test` loads it in Node.

export type CloseAction = 'ignore' | 'notify' | 'reopen';

/** `open` is the parent's wish, `nativeOpen` what the element says. A close the parent asked
 *  for is ignored; an unexpected one is reported when the dialog may be dismissed and undone
 *  when it must be answered. */
export function closeAction(s: { open: boolean; dismissible: boolean; nativeOpen: boolean }): CloseAction {
  if (!s.open || s.nativeOpen) return 'ignore';
  return s.dismissible ? 'notify' : 'reopen';
}

/** Escape must not reach the native dialog when the dialog must be answered. */
export const blocksEscape = (key: string, dismissible: boolean): boolean => key === 'Escape' && !dismissible;

/** A held Enter or Space repeats; on a dialog button that would press it again and again, so
 *  a held key could dismiss a result nobody has read. */
export const ignoresRepeat = (key: string, repeat: boolean, onButton: boolean): boolean =>
  repeat && onButton && (key === 'Enter' || key === ' ');
