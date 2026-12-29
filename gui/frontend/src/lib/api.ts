// The one place screens import backend calls from; generated code stays behind it.
import { Browser, Clipboard, Dialogs, Events } from '@wailsio/runtime';
import * as bridge from '../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';
import * as eventNames from '../../bindings/events';
import { toBridgeError as toShape } from './errors';
import { webUrl } from './links';
import type * as fss from '../../bindings/github.com/Anastylosis/FSS/gui/internal/fssrunner/models';

export type {
  BridgeError,
  FssInfo,
  InstalledFss,
  LastRemoval,
  RemoveOutcome,
  RemoveRequest,
  ScrapeEvent,
  ScrapeFinished,
  ScrapeOptions,
  Settings,
  Status
} from '../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';
export type * from '../../bindings/github.com/Anastylosis/FSS/gui/internal/fssrunner/models';

export type StartupState = 'ready' | 'fss_not_found' | 'fss_too_old' | 'fss_too_new' | 'fss_failed';

export const RELEASES_URL = 'https://github.com/Anastylosis/FSS/releases';
/** Always an fss release: the app's own releases are never marked Latest. */
export const FSS_LATEST_URL = 'https://github.com/Anastylosis/FSS/releases/latest';

// Mirrors the kinds in internal/bridge/errors.go.
export type ErrorKind =
  | 'command' | 'process' | 'not_found' | 'busy' | 'timeout' | 'canceled' | 'settings' | 'internal';

export { errorDetail, errorText, isNotSetUp } from './errors';

/** Normalises any rejection to the bridge's error shape; idempotent on one already normalised. */
export const toBridgeError = (e: unknown): bridge.BridgeError => toShape(e);

export function isErrorKind(e: unknown, kind: ErrorKind): boolean {
  return toBridgeError(e).kind === kind;
}

async function call<T>(p: PromiseLike<T>): Promise<T> {
  try {
    return await p;
  } catch (e) {
    throw toBridgeError(e);
  }
}

export const startup = () => call(bridge.Service.Startup());
export const setFssPath = (path: string) => call(bridge.Service.SetFssPath(path));
/** An fss installed beside the bundled one in use; an empty path means there is nothing to offer. */
export const installedFss = () => call(bridge.Service.InstalledFss());
export const keepBundledFss = () => call(bridge.Service.KeepBundledFss());
export const getSettings = () => call(bridge.Service.GetSettings());
export const setCheckForUpdates = (on: boolean) => call(bridge.Service.SetCheckForUpdates(on));
export const listStudios = (q: fss.StudiosQuery) => call(bridge.Service.ListStudios(q));
export const scenes = (q: fss.ScenesQuery) => call(bridge.Service.Scenes(q));
export const check = (url: string) => call(bridge.Service.Check(url));
export const creators = () => call(bridge.Service.Creators());
export const configPath = () => call(bridge.Service.ConfigPath());
export const doctor = () => call(bridge.Service.Doctor());
/** `fss forget`: the dry run, the apply, the undo by trash folder name, and the newest backup. */
export const removePreview = (r: bridge.RemoveRequest) => call(bridge.Service.RemovePreview(r));
export const removeStudios = (r: bridge.RemoveRequest) => call(bridge.Service.Remove(r));
export const undoRemove = (trashName: string) => call(bridge.Service.UndoRemove(trashName));
export const lastRemoval = () => call(bridge.Service.LastRemoval());
/** Asks GitHub for the latest release: only on a user action or the startup update check. */
export const version = () => call(bridge.Service.Version());

/** Opens the system file picker; null when the user cancels. */
export async function chooseFile(title: string): Promise<string | null> {
  const picked = await Dialogs.OpenFile({
    Title: title,
    CanChooseFiles: true,
    CanChooseDirectories: false,
    AllowsOtherFiletypes: true
  });
  return typeof picked === 'string' && picked ? picked : null;
}

/** Opens the system folder picker; null when the user cancels. */
export async function chooseFolder(title: string): Promise<string | null> {
  const picked = await Dialogs.OpenFile({
    Title: title,
    CanChooseFiles: false,
    CanChooseDirectories: true,
    CanCreateDirectories: true
  });
  return typeof picked === 'string' && picked ? picked : null;
}

/** Opens an http or https address in the browser; anything else is refused here, because
 *  Wails passes most other schemes to the system. */
export async function openExternal(url: string): Promise<void> {
  const safe = webUrl(url);
  if (!safe) throw toBridgeError(new Error('Only web addresses can be opened.'));
  await Browser.OpenURL(safe);
}

/** Copies text; true when it worked. */
export async function copyText(text: string): Promise<boolean> {
  try {
    await Clipboard.SetText(text);
    return true;
  } catch {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      return false;
    }
  }
}

export interface ScrapeHandlers {
  onEvent: (e: bridge.ScrapeEvent) => void;
  onFinished: (f: bridge.ScrapeFinished) => void;
}

interface RunState {
  pending: bridge.ScrapeEvent[];
  finished?: bridge.ScrapeFinished;
  handlers?: ScrapeHandlers;
}

const runs = new Map<string, RunState>();
const MAX_UNWATCHED_RUNS = 4;
let listening = false;

function runState(id: string): RunState {
  let r = runs.get(id);
  if (!r) {
    r = { pending: [] };
    runs.set(id, r);
    // Maps iterate in insertion order, so this drops the oldest runs.
    for (const old of runs.keys()) {
      if (runs.size <= MAX_UNWATCHED_RUNS) break;
      if (!runs.get(old)?.handlers) runs.delete(old);
    }
  }
  return r;
}

function listen() {
  if (listening) return;
  listening = true;
  Events.On(eventNames.ScrapeEvent, (ev) => {
    const r = runState(ev.data.runId);
    if (r.handlers) r.handlers.onEvent(ev.data);
    else r.pending.push(ev.data);
  });
  Events.On(eventNames.ScrapeFinished, (ev) => {
    const r = runState(ev.data.runId);
    if (r.handlers) r.handlers.onFinished(ev.data);
    else r.finished = ev.data;
  });
}

/** Starts a run; follow it with watchScrape(runId, ...), which also replays what arrived early. */
export function startScrape(options: Partial<bridge.ScrapeOptions>): Promise<string> {
  listen();
  const full: bridge.ScrapeOptions = { targets: [], flags: [], ...options };
  return call(bridge.Service.StartScrape(full));
}

/** The user said yes to closing the window while work runs. */
export const confirmQuit = () => call(bridge.Service.ConfirmQuit());

// Mirrors EventCloseSeen in internal/bridge/quit.go.
const CLOSE_SEEN_EVENT = 'app:close-seen';

/** The window was asked to close while something runs; it stays open until confirmQuit. */
export function onCloseRequested(f: (a: bridge.Activity) => void): () => void {
  return Events.On(eventNames.AppCloseRequested, (ev) => {
    // Tells the backend this page is alive, so it does not fall back to a native dialog.
    void Events.Emit(CLOSE_SEEN_EVENT).catch(() => {});
    f(ev.data);
  });
}

export const stopScrape = () => call(bridge.Service.StopScrape());

/** Delivers a run's events in order, then its finished event. Returns an unsubscribe function. */
export function watchScrape(runId: string, handlers: ScrapeHandlers): () => void {
  listen();
  const r = runState(runId);
  for (const e of r.pending) handlers.onEvent(e);
  r.pending = [];
  r.handlers = handlers;
  if (r.finished) {
    const f = r.finished;
    r.finished = undefined;
    handlers.onFinished(f);
  }
  return () => {
    runs.delete(runId);
  };
}
