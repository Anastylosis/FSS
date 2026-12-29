// Dev-only fake backend for ?demo=settings. Loaded through the DEV-only demo registry,
// so none of it reaches the production bundle (marker: FSS_SETTINGS_DEMO_MARKER_5e27).
import type { BridgeError, Status } from '../../lib/api';
import type { FssUpdateResult, LibrarySettings, Settings, SettingsDriver, UpdateCheck } from '../../lib/api/settings';

export const DEMO_MARKER = 'FSS_SETTINGS_DEMO_MARKER_5e27';

// Mirrors how Wails delivers a service error: the bridge's object rides in `cause`.
const err = (message: string, detail = '', kind = 'command'): Error => {
  const cause: BridgeError = { kind, code: '', message, detail };
  return Object.assign(new Error(message), { cause });
};
const wait = (ms = 450) => new Promise((r) => setTimeout(r, ms));

function status(version: string): Status {
  return {
    state: 'ready', os: 'linux', found: true, fssPath: '/home/ana/.local/bin/fss', source: 'setting',
    configuredPath: '/home/ana/.local/bin/fss',
    fss: { version, commit: 'a1b2c3d', date: '2026-11-20', channel: 'release', os: 'linux', arch: 'amd64', formatVersion: 1 },
    formatSupported: true, minFormatVersion: 1, maxFormatVersion: 1, minFssVersion: '1.37.0', error: null,
    needsNewerFss: false, capabilities: { configEdit: true, targetsFrom: true, progress: true, stdinCancel: true, forget: true }
  };
}

const present: LibrarySettings = {
  path: '/home/ana/.config/fss/config.yaml', exists: true, unreadable: false, error: null,
  delay: { state: 'set', value: 750 },
  output: { state: 'set', values: ['json', 'csv'] },
  database: { state: 'default', path: '' },
  outDir: { state: 'set', value: '/home/ana/Documents/fss-library' },
  exportFolder: { ready: true, value: '/home/ana/Documents/fss-library', suggested: '/home/ana/.local/share/fss/export', updatesHeld: false },
  libraryPathHeld: false,
  databaseFile: '/home/ana/.local/share/fss/fss.db', databaseExists: true,
  defaultDatabase: '/home/ana/.local/share/fss/fss.db', step: 'ready', notNow: false
};

export function demoConfig(flags: Set<string>): { driver: SettingsDriver; auto: string[] } {
  let current = 'v1.31.0';
  let settings: Settings = { version: 1, fssPath: '', checkForUpdates: true, dismissedApp: '', dismissedFss: '', databaseNotNow: false, keepBundledFss: false };
  let lib: LibrarySettings = flags.has('dboff')
    ? { ...present, database: { state: 'off', path: '' }, databaseFile: '', databaseExists: false, step: 'choose', output: { state: 'set', values: ['json'] } }
    : present;
  let hasFile = !flags.has('noconfig');
  const fssLatest = flags.has('uptodate') ? current : 'v1.32.0';

  const check = (): UpdateCheck => {
    if (flags.has('checkfailed')) {
      const f = { error: 'Could not check for a newer version. Check your internet connection and try again.', detail: 'Get "https://api.github.com/repos/Anastylosis/FSS/releases": dial tcp: lookup api.github.com: no such host' };
      return {
        checked: true,
        fss: { current, latest: '', available: false, notesUrl: '', ...f, error: 'Could not check for a newer fss. Check your internet connection and try again.' },
        app: { current: '0.3.0', latest: '', available: false, notesUrl: '', ...f }
      };
    }
    const up = flags.has('uptodate');
    return {
      checked: true,
      fss: { current, latest: fssLatest, available: !up && current !== fssLatest, notesUrl: `https://github.com/Anastylosis/FSS/releases/tag/${fssLatest}`, error: '', detail: '' },
      app: { current: '0.3.0', latest: up ? 'v0.3.0' : 'v0.4.0', available: !up, notesUrl: 'https://github.com/Anastylosis/FSS/releases/tag/gui/v0.4.0', error: '', detail: '' }
    };
  };

  const out = (extra: string) =>
    `fss ${current} (a1b2c3d, 2026-11-20, release)\nUpdate available: ${current} → ${fssLatest}\nhttps://github.com/Anastylosis/FSS/releases/latest\n\n${extra}\n`;

  async function update(): Promise<FssUpdateResult> {
    await wait(700);
    const before = current;
    if (flags.has('failed')) {
      throw err('Could not reach GitHub to look for a new fss. Check your internet connection and try again.', 'Error: checking for updates: Get "https://api.github.com/repos/Anastylosis/FSS/releases": dial tcp: no route to host');
    }
    if (flags.has('package') || flags.has('deb')) {
      const deb = flags.has('deb');
      return {
        outcome: 'package', before, after: before,
        method: deb ? 'deb' : 'homebrew',
        command: deb ? 'sudo apt install /home/ana/.cache/fss/updates/fss_1.32.0_amd64.deb' : 'brew upgrade fss',
        output: out(deb ? 'This copy is installed by deb (/usr/bin/fss); fetching the package for v1.32.0\n  saved /home/ana/.cache/fss/updates/fss_1.32.0_amd64.deb\n\nInstall it with:\n\n  sudo apt install /home/ana/.cache/fss/updates/fss_1.32.0_amd64.deb' : 'Error: this copy is installed by homebrew (/opt/homebrew/Cellar/fss/1.31.0/bin/fss) — update it with:\n\n  brew upgrade fss'),
        status: status(before)
      };
    }
    if (flags.has('current')) return { outcome: 'current', before, after: before, command: '', method: '', output: `fss ${before} (a1b2c3d, 2026-11-20, release)\nYou are running the latest version.\n`, status: status(before) };
    current = fssLatest;
    return { outcome: 'replaced', before, after: current, command: '', method: '', output: out(`Updating /home/ana/.local/bin/fss (release)\n  downloading fss-${current}-linux-amd64.tar.gz\n  verified SHA-256 ed9be2ded6420d35\n  installed ${current}`), status: status(current) };
  }

  const driver: SettingsDriver = {
    startup: async () => status(current),
    getSettings: async () => settings,
    setCheckForUpdates: async (on) => (settings = { ...settings, checkForUpdates: on }),
    setFssPath: async () => status(current),
    chooseFile: async () => null,
    appVersion: async () => '0.3.0',
    librarySettings: async () => {
      if (flags.has('unreadable')) {
        const u = 'unreadable';
        return {
          ...present, unreadable: true, step: 'unreadable', databaseFile: '', databaseExists: false,
          error: { kind: 'command', code: 'config', message: 'parsing config: yaml: line 3: mapping values are not allowed in this context', detail: '' },
          delay: { state: u, value: 0 }, output: { state: u, values: [] }, database: { state: u, path: '' }, outDir: { state: u, value: '' }
        };
      }
      if (!hasFile) {
        return {
          ...present, exists: false, step: 'new', databaseFile: '', databaseExists: false,
          delay: { state: 'absent', value: 500 }, output: { state: 'absent', values: ['json'] },
          database: { state: 'absent', path: '' }, outDir: { state: 'absent', value: '.' }
        };
      }
      return lib;
    },
    setDelay: async (ms) => {
      await wait(300);
      if (flags.has('setfails')) throw Object.assign(new Error('x'), { cause: { kind: 'command', code: 'not_changed', message: 'The setting was not changed.', detail: 'command / config\ndelay appears 2 times in the settings file; fix that by hand first' } });
      return (lib = { ...lib, delay: { state: 'set', value: ms } });
    },
    setOutput: async (formats) => {
      await wait(300);
      return (lib = { ...lib, output: { state: 'set', values: formats } });
    },
    setDatabaseOff: async () => {
      await wait(300);
      if (flags.has('setfails')) throw Object.assign(new Error('x'), { cause: { kind: 'command', code: 'not_changed', message: 'The setting was not changed.', detail: 'command / config\ndb appears 2 times in the settings file; fix that by hand first\nduplicate_key' } });
      return (lib = { ...lib, database: { state: 'off', path: '' }, databaseFile: '', step: 'choose', notNow: true });
    },
    createConfigFile: async () => {
      await wait();
      hasFile = true;
      return { path: present.path, output: '' };
    },
    openConfigFile: async () => {},
    revealConfigFile: async () => {},
    checkForUpdates: async () => {
      await wait();
      return check();
    },
    updateFss: update,
    openExternal: async () => {},
    copyText: async () => true
  };
  const auto = (new URLSearchParams(location.search).get('sauto') ?? '').split(',').filter(Boolean);
  return { driver, auto };
}
