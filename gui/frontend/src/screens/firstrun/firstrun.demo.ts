// ?demo=firstrun: every first-run branch against a fake fss (marker: FSS_FIRSTRUN_DEMO_MARKER_7a1c).
// step=new|choose|off|unreadable|notnow|ready  fail=setup|use|preview|import  files=0|N  slow=1  ask=import
import { setup } from '../../lib/setup.svelte';
import { useLibrarySource } from '../../lib/api/library';
import type { BridgeError, StudiosResult } from '../../lib/api';
import type { ImportSummary, LibrarySettings } from '../../lib/api/setup';
import { readyLibrary } from '../../demo/base';
import { demoSource } from '../library/demo';

export const DEMO_MARKER = 'FSS_FIRSTRUN_DEMO_MARKER_7a1c';

const p = new URLSearchParams(location.search);
const step = p.get('step') ?? 'new';
const fail = p.get('fail') ?? '';
const files = Number(p.get('files') ?? '42');
const pause = () => new Promise((r) => setTimeout(r, p.get('slow') === '1' ? 1800 : 500));

const fssError = (message: string, detail = ''): BridgeError => ({ kind: 'command', code: 'config', message, detail });

function state(over: Partial<LibrarySettings>): LibrarySettings {
  return { ...readyLibrary, databaseExists: false, ...over };
}

const absent = { state: 'absent', value: '' };
let current: LibrarySettings = (() => {
  switch (step) {
    case 'new':
      return state({ exists: false, step: 'new', database: { state: 'absent', path: '' }, delay: { state: 'absent', value: 500 }, output: { state: 'absent', values: ['json'] }, outDir: { ...absent, value: '.' }, databaseFile: '' });
    case 'choose':
    case 'notnow':
      return state({ step: 'choose', database: { state: 'absent', path: '' }, databaseFile: '', notNow: step === 'notnow' });
    case 'off':
      return state({ step: 'choose', database: { state: 'off', path: '' }, databaseFile: '' });
    case 'unreadable': {
      const u = 'unreadable';
      return state({
        step: 'unreadable', unreadable: true, databaseFile: '',
        error: fssError('parsing config /home/ana/.config/fss/config.yaml: yaml: line 4: did not find expected key'),
        delay: { state: u, value: 0 }, output: { state: u, values: [] }, database: { state: u, path: '' }, outDir: { state: u, value: '' }
      });
    }
    default:
      return readyLibrary;
  }
})();
let imported = false;

const summary = (dryRun: boolean): ImportSummary => ({
  dryRun, studios: files, scenes: files * 74, files: files + 1, noFiles: files === 0, output: '',
  skipped: files ? [{ file: '/home/ana/Documents/fss/fss-stashbox-changelog.json', reason: 'no studioUrl in file — cannot tell which studio these scenes belong to' }] : []
});

export const route = { name: 'library' } as const;

export function setup_(): void {
  if (p.get('ask') === 'import') setup.open('import');
  setup.useDriver({
    libraryState: async () => current,
    async setUpLibrary() {
      await pause();
      if (fail === 'setup') throw { kind: 'command', code: 'not_changed', message: 'Your library could not be set up. Nothing was changed.', detail: 'command / error\ncreating config directory: mkdir /home/ana/.config/fss: permission denied' } satisfies BridgeError;
      current = { ...readyLibrary, databaseExists: false };
      return current;
    },
    async useDatabase() {
      await pause();
      if (fail === 'use') throw { kind: 'command', code: 'not_changed', message: 'The database could not be turned on. Your settings file was not changed.', detail: 'command / config\ndb appears 2 times in the settings file; fix that by hand first\nduplicate_key' } satisfies BridgeError;
      current = { ...current, step: 'ready', database: { state: 'default', path: '' }, databaseFile: readyLibrary.databaseFile, notNow: false };
      return current;
    },
    async setNotNow(on) {
      current = { ...current, notNow: on };
    },
    async importPreview() {
      await pause();
      if (fail === 'preview') throw { kind: 'command', code: 'not_changed', message: 'Your studio files could not be read.', detail: 'process\nfss did not give a usable answer.\nexit status 2' } satisfies BridgeError;
      return summary(true);
    },
    async importLibrary() {
      await pause();
      await pause();
      if (fail === 'import') throw { kind: 'command', code: 'not_changed', message: 'The import did not finish. Studios already imported are kept, and importing again is safe.', detail: 'command / error\nopening database: disk I/O error' } satisfies BridgeError;
      imported = true;
      return summary(false);
    },
    openConfigFile: async () => {},
    async chooseFolder() {
      await pause();
      return '/home/ana/Documents/fss';
    },
    async setExportFolder(dir) {
      await pause();
      current = { ...current, outDir: { state: 'set', value: dir }, exportFolder: { ...current.exportFolder, ready: true, value: dir, updatesHeld: false } };
      return current;
    }
  });
  useLibrarySource({
    async listStudios(q) {
      if (current.step !== 'ready') throw { kind: 'command', code: 'not_set_up', message: 'The library is not set up yet.', detail: '' } satisfies BridgeError;
      if (imported || step === 'ready') return demoSource.listStudios(q);
      return { count: 0, total: 0, offset: q.Offset, limit: q.Limit, hasMore: false, studios: [] } satisfies StudiosResult;
    },
    scenes: (q) => demoSource.scenes(q)
  });
}

export { setup_ as setup };
