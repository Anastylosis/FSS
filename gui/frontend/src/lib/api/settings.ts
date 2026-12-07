// Backend calls for the Settings screen and the startup update check. Screens use the
// SettingsDriver interface so the dev demo can swap in a fake without touching bindings.
import * as bridge from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';
import { chooseFile, copyText, openExternal, toBridgeError } from '../api';

export type {
  AppUpdate,
  ConfigCreated,
  FssUpdate,
  FssUpdateResult,
  LibrarySettings,
  Settings,
  Status,
  UpdateCheck
} from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';

export const APP_RELEASES_URL = 'https://github.com/Anastylosis/FSS/releases';
export const REPO_URL = 'https://github.com/Anastylosis/FSS';

export interface SettingsDriver {
  startup(): Promise<bridge.Status>;
  getSettings(): Promise<bridge.Settings>;
  setCheckForUpdates(on: boolean): Promise<bridge.Settings>;
  setFssPath(path: string): Promise<bridge.Status>;
  chooseFile(title: string): Promise<string | null>;
  appVersion(): Promise<string>;
  librarySettings(): Promise<bridge.LibrarySettings>;
  createConfigFile(): Promise<bridge.ConfigCreated>;
  openConfigFile(): Promise<void>;
  revealConfigFile(): Promise<void>;
  /** Each writes one key with `fss config set` and returns the file as fss reads it back. */
  setDelay(ms: number): Promise<bridge.LibrarySettings>;
  setOutput(formats: string[]): Promise<bridge.LibrarySettings>;
  setDatabaseOff(): Promise<bridge.LibrarySettings>;
  /** The only network request the screen makes, and only on a click. */
  checkForUpdates(): Promise<bridge.UpdateCheck>;
  updateFss(): Promise<bridge.FssUpdateResult>;
  openExternal(url: string): Promise<void>;
  copyText(text: string): Promise<boolean>;
}

async function call<T>(p: PromiseLike<T>): Promise<T> {
  try {
    return await p;
  } catch (e) {
    throw toBridgeError(e);
  }
}

export const realDriver: SettingsDriver = {
  startup: () => call(bridge.Service.Startup()),
  getSettings: () => call(bridge.Service.GetSettings()),
  setCheckForUpdates: (on) => call(bridge.Service.SetCheckForUpdates(on)),
  setFssPath: (path) => call(bridge.Service.SetFssPath(path)),
  chooseFile,
  appVersion: () => call(bridge.Service.AppVersion()),
  librarySettings: () => call(bridge.Service.LibrarySettings()),
  createConfigFile: () => call(bridge.Service.CreateConfigFile()),
  openConfigFile: () => call(bridge.Service.OpenConfigFile()),
  revealConfigFile: () => call(bridge.Service.RevealConfigFile()),
  setDelay: (ms) => call(bridge.Service.SetDelay(ms)),
  setOutput: (formats) => call(bridge.Service.SetOutput(formats)),
  setDatabaseOff: () => call(bridge.Service.SetDatabaseOff()),
  checkForUpdates: () => call(bridge.Service.CheckForUpdates()),
  updateFss: () => call(bridge.Service.UpdateFss()),
  openExternal: async (url) => {
    await openExternal(url);
  },
  copyText
};

export interface UpdateBanner {
  app: { latest: string; notesUrl: string } | null;
  fss: { current: string; latest: string; notesUrl: string } | null;
}

/**
 * The startup check (D9). Call it once after the window is up. It respects the
 * "check on startup" setting inside the backend, fails silently, leaves out versions
 * whose banner was dismissed, and returns what a banner needs, or null when there is
 * nothing to show.
 */
export async function checkForUpdatesOnStartup(): Promise<UpdateBanner | null> {
  try {
    const [r, s] = await Promise.all([bridge.Service.CheckForUpdatesOnStartup(), bridge.Service.GetSettings()]);
    if (!r.checked) return null;
    const banner: UpdateBanner = {
      app: r.app.available && r.app.latest !== s.dismissedApp ? { latest: r.app.latest, notesUrl: r.app.notesUrl } : null,
      fss: r.fss.available && r.fss.latest !== s.dismissedFss ? { current: r.fss.current, latest: r.fss.latest, notesUrl: r.fss.notesUrl } : null
    };
    return banner.app || banner.fss ? banner : null;
  } catch {
    return null;
  }
}

/** Keeps the banner away until a release newer than these. */
export const dismissUpdates = (app: string, fss: string) => call(bridge.Service.DismissUpdates(app, fss));
