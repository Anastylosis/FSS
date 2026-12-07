import type { Studio, StudiosQuery, StudiosResult } from '../../lib/api';

const PAGE = 500;

type List = (q: StudiosQuery) => Promise<StudiosResult>;

/**
 * Studios whose last update is older than `cutoff` (ms), or that never had one.
 * fss sorts never-updated studios last in both directions, so after the oldest-first scan crosses the cutoff
 * the tail is read backwards for them. Only due studios and the pages around them are ever fetched.
 * Returns null when `alive()` turns false.
 */
export async function findDue(list: List, cutoff: number, alive: () => boolean): Promise<Studio[] | null> {
  const due = new Map<string, Studio>();
  const base: StudiosQuery = { DB: '', Filter: '', Sort: 'scraped', Asc: true, Limit: PAGE, Offset: 0 };
  let offset = 0;
  let total = 0;
  let crossed = false;

  while (!crossed) {
    const r = await list({ ...base, Offset: offset });
    if (!alive()) return null;
    total = r.total ?? r.count;
    const rows = r.studios ?? [];
    let seen = 0;
    for (const s of rows) {
      if (s.lastScrapedAt && Date.parse(s.lastScrapedAt) >= cutoff) {
        crossed = true;
        break;
      }
      due.set(s.url, s);
      seen++;
    }
    offset += seen;
    if (rows.length === 0 || (!crossed && offset >= total)) break;
  }
  if (!crossed) return [...due.values()];

  let end = total;
  while (end > offset) {
    const start = Math.max(offset, end - PAGE);
    const r = await list({ ...base, Offset: start, Limit: end - start });
    if (!alive()) return null;
    const rows = r.studios ?? [];
    let hitDated = false;
    for (let i = rows.length - 1; i >= 0; i--) {
      if (rows[i].lastScrapedAt) {
        hitDated = true;
        break;
      }
      due.set(rows[i].url, rows[i]);
    }
    if (hitDated || rows.length === 0) break;
    end = start;
  }
  return [...due.values()];
}
