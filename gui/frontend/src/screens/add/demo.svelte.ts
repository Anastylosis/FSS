// Dev-only fake checker for ?demo=scrape&demo=add (the app shell only unlocks screens for
// demo=scrape, and the second value turns this on). Loaded through a DEV-gated dynamic
// import, so none of it reaches the production bundle (marker: FSS_ADD_DEMO_MARKER_3d8a).
import type { BridgeError, Studio } from '../../lib/api';
import type { Checker } from './checker';
import type { CheckView } from './model';

export const ADD_DEMO_MARKER = 'FSS_ADD_DEMO_MARKER_3d8a';

export const demoState = $state({ slow: false });

export const EXAMPLES: { label: string; url: string }[] = [
  { label: 'Supported', url: 'northlight.example/studio/1' },
  { label: 'Part of a site', url: 'velvetroom.example/videos/new' },
  { label: 'Already added', url: 'quietpines.example' },
  { label: 'Not supported', url: 'sunday.example/models' },
  { label: 'Retired', url: 'oldlamp.example' },
  { label: 'Marketplace', url: 'clipmarket.example' },
  { label: 'fss error', url: 'broken.example' }
];

const norm = (u: string) => (/^[a-z]+:\/\//i.test(u) ? u : `https://${u}`);
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

const quietPines: Studio = { url: 'https://quietpines.example', siteId: 'quietpines', name: 'Quiet Pines', lastScrapedAt: '2026-11-28T09:00:00Z' };

function answer(raw: string): CheckView {
  const url = norm(raw);
  const host = new URL(url).hostname.replace(/^www\./, '');
  const id = host.split('.')[0];
  if (host === 'oldlamp.example') {
    return { url, supported: false, retired: { name: 'Old Lamp Films', date: '2026-11-20', reason: 'the public tour is gone and the catalogue is members-only' } };
  }
  if (['northlight', 'velvetroom', 'quietpines'].includes(id)) {
    const patterns = [`${host}`, `${host}/studio/{id}`, `${host}/performer/{id}/{slug}`];
    const view: CheckView = { url, supported: true, scraper: id, patterns };
    if (id === 'velvetroom') view.warnings = ['looks like a filtered view'];
    return view;
  }
  return { url, supported: false, requestSupportUrl: `https://tracker.example/new?url=${encodeURIComponent(url)}` };
}

export const demoChecker: Checker = {
  async check(raw) {
    const url = norm(raw);
    if (new URL(url).hostname.startsWith('broken.')) {
      await wait(300);
      const e: BridgeError = { kind: 'process', code: 'exit', message: 'fss exited with status 2', detail: 'panic: demo failure\n  at check()' };
      throw e;
    }
    // Slow mode delays northlight only, so a later answer for another address overtakes it.
    await wait(demoState.slow && url.includes('northlight') ? 2500 : 250);
    return answer(raw);
  },
  async tracked(raw) {
    await wait(100);
    return new URL(norm(raw)).hostname === 'quietpines.example' ? quietPines : null;
  },
  async version() {
    return '0.0.0-demo';
  }
};
