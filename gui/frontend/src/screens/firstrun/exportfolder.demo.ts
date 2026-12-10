// ?demo=exportfolder: the export-folder prompt over a ready library whose out_dir is relative
// (marker: FSS_EXPORTFOLDER_DEMO_MARKER_3e9b).
// db=relative shows the held library path instead.
// at=library|add|settings|import  output=json|none (none: updates are not held)  fail=save  slow=1
import { setup } from '../../lib/setup.svelte';
import { useLibrarySource } from '../../lib/api/library';
import type { BridgeError } from '../../lib/api';
import type { LibrarySettings } from '../../lib/api/setup';
import { readyLibrary } from '../../demo/base';
import { demoSource } from '../library/demo';

export const DEMO_MARKER = 'FSS_EXPORTFOLDER_DEMO_MARKER_3e9b';

const p = new URLSearchParams(location.search);
const at = p.get('at') ?? 'library';
const pause = () => new Promise((r) => setTimeout(r, p.get('slow') === '1' ? 1800 : 400));

let current: LibrarySettings = {
  ...readyLibrary,
  output: { state: 'set', values: p.get('output') === 'none' ? [] : ['json'] },
  outDir: { state: 'set', value: '.' },
  exportFolder: { ready: false, value: '.', suggested: '/home/ana/.local/share/fss/export', updatesHeld: p.get('output') !== 'none' }
};
if (p.get('db') === 'relative') {
  current = {
    ...readyLibrary, database: { state: 'custom', path: 'fss.db' }, databaseFile: 'fss.db', libraryPathHeld: true
  };
}

export const route = at === 'settings' ? ({ name: 'settings' } as const) : at === 'add' ? ({ name: 'add' } as const) : ({ name: 'library' } as const);

export function setup_(): void {
  if (at === 'import') setup.open('import');
  setup.useDriver({
    libraryState: async () => current,
    setUpLibrary: async () => current,
    useDatabase: async () => current,
    setNotNow: async () => {},
    importPreview: async () => ({ dryRun: true, studios: 12, scenes: 900, files: 12, skipped: [], noFiles: false, output: '' }),
    importLibrary: async () => ({ dryRun: false, studios: 12, scenes: 900, files: 12, skipped: [], noFiles: false, output: '' }),
    openConfigFile: async () => {},
    chooseFolder: async () => {
      await pause();
      return '/home/ana/Documents/fss';
    },
    async setExportFolder(dir) {
      await pause();
      if (p.get('fail') === 'save') throw { kind: 'command', code: 'not_changed', message: 'The setting was not changed.', detail: 'command / config\nthe settings file is written in a form that cannot be edited safely\nunsupported_form' } satisfies BridgeError;
      current = { ...current, outDir: { state: 'set', value: dir }, exportFolder: { ready: true, value: dir, suggested: current.exportFolder.suggested, updatesHeld: false } };
      return current;
    }
  });
  useLibrarySource(demoSource);
}

export { setup_ as setup };
