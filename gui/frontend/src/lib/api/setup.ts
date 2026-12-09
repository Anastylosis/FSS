// Backend calls for first run and the database question, behind a seam the dev demo swaps.
import * as bridge from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';
import { chooseFolder, toBridgeError } from '../api';

export type { LibrarySettings } from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/bridge';
export type { ImportSummary } from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/fssrunner/models';
import type { ImportSummary } from '../../../bindings/github.com/Anastylosis/FSS/gui/internal/fssrunner/models';

export interface SetupDriver {
  /** fss's config as fss reads it; an unreadable file is a result, not an error. */
  libraryState(): Promise<bridge.LibrarySettings>;
  /** New user: `fss config init --db`. */
  setUpLibrary(): Promise<bridge.LibrarySettings>;
  /** Existing config: `fss config set db default`. */
  useDatabase(): Promise<bridge.LibrarySettings>;
  setNotNow(on: boolean): Promise<void>;
  /** Counts the studio files `fss import` would bring in; writes nothing. */
  importPreview(): Promise<ImportSummary>;
  importLibrary(): Promise<ImportSummary>;
  openConfigFile(): Promise<void>;
  /** `fss config set out_dir <absolute folder>`, read back. */
  setExportFolder(dir: string): Promise<bridge.LibrarySettings>;
  /** The native folder picker; null when cancelled. */
  chooseFolder(title: string): Promise<string | null>;
}

async function call<T>(p: PromiseLike<T>): Promise<T> {
  try {
    return await p;
  } catch (e) {
    throw toBridgeError(e);
  }
}

export const realSetupDriver: SetupDriver = {
  libraryState: () => call(bridge.Service.LibrarySettings()),
  setUpLibrary: () => call(bridge.Service.SetUpLibrary()),
  useDatabase: () => call(bridge.Service.UseDatabase()),
  setNotNow: async (on) => {
    await call(bridge.Service.SetDatabaseNotNow(on));
  },
  importPreview: () => call(bridge.Service.ImportPreview()),
  importLibrary: () => call(bridge.Service.ImportLibrary()),
  openConfigFile: () => call(bridge.Service.OpenConfigFile()),
  setExportFolder: (dir) => call(bridge.Service.SetExportFolder(dir)),
  chooseFolder
};
