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
    state: 'ready', found: true, fssPath: '/home/ana/.local/bin/fss', source: 'setting',
    configuredPath: '/home/ana/.local/bin/fss',
    fss: { version, commit: 'a1b2c3d', date: '2026-11-20', channel: 'release', os: 'linux', arch: 'amd64', formatVersion: 1 },
    formatSupported: true, minFormatVersion: 1, maxFormatVersion: 1, error: null,
    needsNewerFss: false, capabilities: { configEdit: true, targetsFrom: true }
  };
}

const present: LibrarySettings = {
  path: '/home/ana/.config/fss/config.yaml', exists: true, unreadable: false,
  delay: { state: 'set', value: 750 },
  output: { state: 'set', values: ['json', 'csv'] },
  database: { state: 'default', path: '' },
  outDir: { state: 'set', value: '/home/ana/Documents/fss-library' }
};

export function demoConfig(flags: Set<string>): { driver: SettingsDriver; auto: string[] } {
  let current = 'v1.31.0';
  let settings: Settings = { version: 1, fssPath: '', checkForUpdates: true, dismissedApp: '', dismissedFss: '' };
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
        const u = { state: 'unreadable' };
        return { path: present.path, exists: true, unreadable: true, delay: { ...u, value: 0 }, output: { ...u, values: [] }, database: { ...u, path: '' }, outDir: { ...u, value: '' } };
      }
      if (!hasFile) {
        return {
          path: present.path, exists: false, unreadable: false,
          delay: { state: 'absent', value: 0 }, output: { state: 'absent', values: [] },
          database: { state: 'absent', path: '' }, outDir: { state: 'absent', value: '' }
        };
      }
      return present;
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
