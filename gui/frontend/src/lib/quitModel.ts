// The words of the quit guard. No runtime imports, so `npm test` loads it in Node.

export interface Activity {
  scraping: boolean;
  removing: boolean;
  undoing: boolean;
  importing: boolean;
  updatingFss: boolean;
}

export const TRASH_DAYS_TEXT = '30 days';

/** What is running, as a list of noun phrases in a fixed order. */
export function runningList(a: Activity): string[] {
  const out: string[] = [];
  if (a.scraping) out.push('an update of your studios');
  if (a.removing) out.push('a removal');
  if (a.undoing) out.push('an undo');
  if (a.importing) out.push('an import of your studio files');
  if (a.updatingFss) out.push('an update of fss');
  return out;
}

export function joinWords(items: string[]): string {
  if (items.length <= 1) return items[0] ?? '';
  return `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`;
}

/** The dialog's paragraphs, in plain words. */
export function quitParagraphs(a: Activity): string[] {
  const p = [`FSS is still working on ${joinWords(runningList(a))}. Quitting now stops it.`];
  if (a.removing || a.undoing) {
    p.push('Anything already removed can be undone from Settings, under Danger zone, for 30 days.');
  }
  if (a.importing) p.push('Studios already imported are kept, and importing again later is safe.');
  if (a.scraping) p.push('Studios already saved stay saved. You can stop the update first and quit when it has ended.');
  return p;
}
