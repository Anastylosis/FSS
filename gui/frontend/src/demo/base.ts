// Fakes every demo starts from (loaded only by the DEV-only registry): scripted scrapes and an
// optional startup update banner (&banner=app|fss|both).
import { scrape } from '../lib/scrape.svelte';
import { theme } from '../lib/theme.svelte';
import type { UpdateBanner } from '../lib/api/settings';
import { DemoDriver } from './driver';

export const driver = new DemoDriver();

const params = new URLSearchParams(location.search);

/** Capture helpers for every demo: theme=light|dark, static (no motion), bar=0 (no demo bars),
 *  click=Label|Label (press those buttons in turn once the page settles). */
function captureHelpers() {
  const t = params.get('theme');
  if (t === 'dark' || t === 'light') theme.set(t);
  const css: string[] = [];
  if (params.has('static')) css.push('*{animation:none!important;transition:none!important}');
  if (params.get('bar') === '0') css.push('[aria-label="Demo controls"],[aria-label="Library demo controls"],[aria-label="Add studio demo"]{display:none!important}');
  if (css.length) document.head.append(Object.assign(document.createElement('style'), { textContent: css.join('') }));
  const clicks = (params.get('click') ?? '').split('|').filter(Boolean);
  const press = (i: number) => {
    if (i >= clicks.length) return;
    const b = [...document.querySelectorAll('button')].find((x) => x.textContent?.trim() === clicks[i] && !x.disabled);
    if (b) {
      b.click();
      setTimeout(() => press(i + 1), 2500);
    } else setTimeout(() => press(i), 200);
  };
  setTimeout(() => press(0), 600);
}

export function install() {
  captureHelpers();
  scrape.useDriver(driver);
}

export function bannerFor(): UpdateBanner | null {
  const b = new URLSearchParams(location.search).get('banner');
  if (!b) return null;
  return {
    app: b === 'fss' ? null : { latest: 'v0.4.0', notesUrl: 'https://github.com/Anastylosis/FSS/releases/tag/gui/v0.4.0' },
    fss: b === 'app' ? null : { current: 'v1.31.0', latest: 'v1.32.0', notesUrl: 'https://github.com/Anastylosis/FSS/releases/tag/v1.32.0' }
  };
}
