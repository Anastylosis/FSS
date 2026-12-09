// Dev-only fake backend for ?demo=library, loaded through the DEV-only demo registry
// so none of it reaches the production bundle (marker: FSS_DEMO_LIBRARY_4b7e).
import type { BridgeError, Scene, ScenesQuery, ScenesResult, Studio, StudiosQuery, StudiosResult } from '../../lib/api';
import type { LibrarySource } from '../../lib/api/library';

export const DEMO_MARKER = 'FSS_DEMO_LIBRARY_4b7e';
export { default as Controls } from './DemoControls.svelte';

export type Mode = 'normal' | 'empty' | 'nodb' | 'error' | 'hang';

const params = new URLSearchParams(location.search);
const modeParam = params.get('lib');

export const demoState = {
  mode: (['normal', 'empty', 'nodb', 'error', 'hang'] as const).find((m) => m === modeParam) ?? 'normal',
  slow: params.get('slow') === '1'
};

/** Starting points for captures: a search to run, the stale dialog, a scene to open. */
export const initial = {
  search: params.get('q') ?? '',
  confirm: params.get('confirm') === '1',
  open: Number(params.get('open') ?? '0') || 0,
  hideControls: params.get('controls') === '0'
};

if (params.get('bar') === '0') {
  const css = document.createElement('style');
  css.textContent = '[aria-label="Demo controls"]{display:none!important}*{animation:none!important;transition:none!important}';
  document.head.append(css);
}

const FIRST = ['Northlight', 'Harbour', 'Quiet', 'Copper', 'Willow', 'Saltmarsh', 'Brightwater', 'Kestrel', 'Lantern', 'Orchard', 'Marlow', 'Fernhill', 'Cobalt', 'Juniper', 'Tidewater', 'Amber', 'Ridgeway', 'Silverbirch', 'Meadow', 'Granite', 'Larkspur', 'Foxglove', 'Hollow', 'Stonebridge', 'Windmill', 'Clover', 'Driftwood', 'Elm', 'Bramble', 'Pebble', 'Sunday', 'Velvet', 'Morning', 'Evergreen', 'Lowtide', 'Harvest', 'Paper', 'Static', 'Plain', 'Winter'];
const SECOND = ['Studio', '& Pine', 'Films', 'Pictures', 'Works', 'House', 'Collective', 'Lane', 'Media', 'Productions', 'Yard', 'Archive', 'Club', 'Room', 'Row', 'Editions', 'Workshop', 'Co.', 'Station', 'Label', 'Atelier', 'Press', 'Guild', 'Field', 'Commons', 'Partners', 'Limited', 'Garden', 'Pavilion', 'Mill', 'Quarter', 'Series', 'Union'];
const SITES = ['kestrel', 'lumen', 'tidewater', 'copperfield', 'birchline', 'northstar'];
const PERFORMERS = ['Mara Quill', 'Jonas Fell', 'Ines Harlow', 'Theo Marsh', 'Lena Okoye', 'Pavel Brandt', 'Sofia Reyes', 'Noah Ellery', 'Ada Winslow', 'Kit Calloway'];
const TAGS = ['sample', 'daylight', 'behind the scenes', 'short', 'studio tour', 'interview', 'outdoors'];
const CATEGORIES = ['Feature', 'Short', 'Interview', 'Tour'];

const DAY = 86_400_000;
const NOW = Date.now();

const slug = (s: string) => s.toLowerCase().replace(/&/g, 'and').replace(/[^a-z0-9]+/g, '');

const ALL: (Studio & { added: number })[] = Array.from({ length: 1284 }, (_, i) => {
  const a = FIRST[i % FIRST.length];
  const b = SECOND[Math.floor(i / FIRST.length) % SECOND.length];
  const days = (i * 7) % 61;
  const scraped = i % 41 === 0 ? null : new Date(NOW - days * DAY - ((i * 13) % 23) * 3_600_000 - 600_000).toISOString();
  return {
    url: `https://${slug(a + b)}.example/${i % 5 === 0 ? 'studio' : 'tour'}`,
    siteId: SITES[i % SITES.length],
    name: i % 97 === 5 ? undefined : `${a} ${b}`,
    lastScrapedAt: scraped,
    added: i
  };
});

const byUrl = (a: Studio, b: Studio) => (a.url < b.url ? -1 : a.url > b.url ? 1 : 0);

function wait(ms: number, hang = false): Promise<void> {
  return hang ? new Promise(() => {}) : new Promise((r) => setTimeout(r, ms));
}

function fail(e: Partial<BridgeError>): never {
  throw { kind: 'internal', code: '', message: '', detail: '', ...e } satisfies BridgeError;
}

function modeError() {
  if (demoState.mode === 'nodb') {
    fail({ kind: 'command', code: 'not_set_up', message: 'The library is not set up yet.' });
  }
  if (demoState.mode === 'error') {
    fail({ kind: 'process', code: '', message: 'fss did not return a usable answer: exit status 2', detail: 'panic: sample failure for the demo\n\tgoroutine 1 [running]:\n\tmain.main()' });
  }
}

async function listStudios(q: StudiosQuery): Promise<StudiosResult> {
  await wait(demoState.slow ? 1400 : 120, demoState.mode === 'hang' && q.Filter !== '');
  modeError();
  let rows = demoState.mode === 'empty' ? [] : [...ALL];
  const f = q.Filter.trim().toLowerCase();
  if (f) rows = rows.filter((s) => (s.name ?? '').toLowerCase().includes(f) || s.url.toLowerCase().includes(f));
  const dir = q.Asc ? 1 : -1;
  rows.sort((a, b) => {
    if (q.Sort === 'name') {
      if (!a.name !== !b.name) return a.name ? -1 : 1;
      return (a.name ?? '').localeCompare(b.name ?? '') * dir || byUrl(a, b);
    }
    if (q.Sort === 'scraped') {
      if (!a.lastScrapedAt !== !b.lastScrapedAt) return a.lastScrapedAt ? -1 : 1;
      return ((a.lastScrapedAt ?? '') < (b.lastScrapedAt ?? '') ? -1 : (a.lastScrapedAt ?? '') > (b.lastScrapedAt ?? '') ? 1 : 0) * dir || byUrl(a, b);
    }
    return (a.added - b.added) * dir;
  });
  const limit = q.Limit || 50;
  const page = rows.slice(q.Offset, q.Offset + limit).map(({ added: _a, ...s }) => s);
  return { count: page.length, total: rows.length, offset: q.Offset, limit, hasMore: q.Offset + page.length < rows.length, studios: page };
}

// &badlink=1: the two newest scenes carry addresses that must not become links.
const BAD_LINKS = new URLSearchParams(location.search).get('badlink') === '1';

function makeScenes(host: string): Scene[] {
  return Array.from({ length: 342 }, (_, i) => {
    const n = i + 1;
    const date = new Date(Date.UTC(2026, 10, 28) - i * 3 * DAY);
    const regular = 9.99 + (n % 4) * 5;
    const history = n % 3 === 0 ? undefined : [
      { date: new Date(date.getTime() + 2 * DAY).toISOString(), regular, isFree: false, isOnSale: false, currency: 'USD' },
      { date: new Date(date.getTime() + 40 * DAY).toISOString(), regular, discounted: Math.round(regular * 70) / 100, isFree: false, isOnSale: true, discountPercent: 30, currency: 'USD' },
      ...(n % 5 === 0 ? [{ date: new Date(date.getTime() + 90 * DAY).toISOString(), regular, isFree: false, isOnSale: false, currency: 'USD' }] : [])
    ];
    return {
      id: String(1000 + n),
      siteId: 'kestrel',
      studioUrl: `https://${host}/`,
      title: `Sample scene ${n}`,
      url: BAD_LINKS && n <= 2 ? (n === 1 ? 'javascript:alert(document.cookie)' : 'file:///etc/passwd') : `https://${host}/scene/${n}`,
      date: n % 29 === 0 ? undefined : date.toISOString(),
      description: `A short, invented description for sample scene ${n}. It exists only to show how longer text wraps inside the details window without stretching the layout.`,
      performers: [PERFORMERS[n % PERFORMERS.length], ...(n % 4 === 0 ? [PERFORMERS[(n + 3) % PERFORMERS.length]] : [])],
      tags: [TAGS[n % TAGS.length], TAGS[(n + 2) % TAGS.length], ...(n % 6 === 0 ? [TAGS[(n + 4) % TAGS.length]] : [])],
      categories: [CATEGORIES[n % CATEGORIES.length]],
      duration: 480 + ((n * 137) % 3000),
      priceHistory: history,
      lowestPrice: history ? Math.round(regular * 70) / 100 : undefined,
      firstSeenAt: new Date(NOW - (400 - i) * DAY).toISOString(),
      scrapedAt: new Date(NOW - DAY).toISOString()
    } as Scene;
  });
}

const cache = new Map<string, Scene[]>();

async function scenes(q: ScenesQuery): Promise<ScenesResult> {
  await wait(demoState.slow ? 1400 : 120, demoState.mode === 'hang' && q.Title !== '');
  modeError();
  const url = q.Source.FromStudio?.[0] ?? '';
  const host = new URL(url, 'https://x.example').host;
  if (demoState.mode === 'empty' || host.startsWith('nothing')) {
    fail({ kind: 'command', code: 'error', message: `no scenes matched --from-studio ${url}\navailable studios: none` });
  }
  if (!cache.has(host)) cache.set(host, makeScenes(host));
  let rows = [...cache.get(host)!];
  const t = q.Title.trim().toLowerCase();
  if (t) rows = rows.filter((s) => s.title.toLowerCase().includes(t));
  const dir = q.Asc ? 1 : -1;
  const key = (s: Scene) => (q.Sort === 'title' ? s.title : q.Sort === 'added' ? s.firstSeenAt : q.Sort === 'scraped' ? s.scrapedAt : s.date) ?? '';
  rows.sort((a, b) => {
    const ka = key(a), kb = key(b);
    if (!ka !== !kb) return ka ? -1 : 1;
    if (q.Sort === 'title') return a.title.localeCompare(b.title, undefined, { numeric: true }) * dir;
    return (ka < kb ? -1 : ka > kb ? 1 : 0) * dir || (a.id < b.id ? -1 : 1);
  });
  const limit = q.Limit || 50;
  const page = rows.slice(q.Offset, q.Offset + limit);
  return {
    source: { kind: 'db', path: '/demo/fss.db' }, total: rows.length, offset: q.Offset, limit,
    count: page.length, hasMore: q.Offset + page.length < rows.length, scenes: page
  };
}

export const demoSource: LibrarySource = { listStudios, scenes };
