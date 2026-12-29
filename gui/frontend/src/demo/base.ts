// Fakes every demo starts from (loaded only by the DEV-only registry): scripted scrapes, a
// library that is already set up, and an optional startup update banner (&banner=app|fss|both,
// or &banner=installed for a second fss).
import { scrape } from '../lib/scrape.svelte';
import { theme } from '../lib/theme.svelte';
import { setup } from '../lib/setup.svelte';
import type { LibrarySettings } from '../lib/api/setup';
import type { InstalledFss } from '../lib/api';
import type { UpdateBanner } from '../lib/api/settings';
import { DemoDriver } from './driver';
import { removal } from '../lib/removal.svelte';
import { fakeRemoval, supported as removalSupported } from './removal';

export const driver = new DemoDriver();

export const readyLibrary: LibrarySettings = {
  path: '/home/ana/.config/fss/config.yaml', exists: true, unreadable: false, error: null,
  delay: { state: 'set', value: 500 }, output: { state: 'set', values: ['json'] },
  database: { state: 'default', path: '' }, outDir: { state: 'set', value: '/home/ana/Documents/fss' },
  exportFolder: { ready: true, value: '/home/ana/Documents/fss', suggested: '/home/ana/.local/share/fss/export', updatesHeld: false },
  libraryPathHeld: false,
  databaseFile: '/home/ana/.local/share/fss/fss.db', databaseExists: true,
  defaultDatabase: '/home/ana/.local/share/fss/fss.db', step: 'ready', notNow: false
};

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
  removal.useDriver(fakeRemoval, removalSupported);
  setup.useDriver({
    libraryState: async () => readyLibrary,
    setUpLibrary: async () => readyLibrary,
    useDatabase: async () => readyLibrary,
    setNotNow: async () => {},
    importPreview: async () => ({ dryRun: true, studios: 0, scenes: 0, files: 0, skipped: [], noFiles: true, output: '' }),
    importLibrary: async () => ({ dryRun: false, studios: 0, scenes: 0, files: 0, skipped: [], noFiles: true, output: '' }),
    openConfigFile: async () => {},
    setExportFolder: async () => readyLibrary,
    chooseFolder: async () => null
  });
}

export function bannerFor(): UpdateBanner | null {
  const b = new URLSearchParams(location.search).get('banner');
  if (!b || b === 'installed') return null;
  return {
    app: b === 'fss' ? null : { latest: 'v0.4.0', notesUrl: 'https://github.com/Anastylosis/FSS/releases/tag/gui/v0.4.0' },
    fss: b === 'app' ? null : { current: 'v1.31.0', latest: 'v1.32.0', notesUrl: 'https://github.com/Anastylosis/FSS/releases/tag/v1.32.0' }
  };
}

export function installedFor(): InstalledFss | null {
  if (params.get('banner') !== 'installed') return null;
  return { path: '/usr/bin/fss', version: 'v1.38.0', bundledPath: '/home/ana/Apps/fss-gui/fss', bundledVersion: 'v1.37.0' };
}
