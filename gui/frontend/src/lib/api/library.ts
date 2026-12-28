// Data access for the Library and Scenes screens, behind a seam the dev demo can swap.
import * as real from '../api';
import { isNotSetUp } from '../api';
import { isDemo, loadDemo } from '../../demo/registry';
import type { ScenesQuery, ScenesResult, StudiosQuery, StudiosResult, BridgeError } from '../api';

export interface LibrarySource {
  listStudios(q: StudiosQuery): Promise<StudiosResult>;
  scenes(q: ScenesQuery): Promise<ScenesResult>;
}

const realSource: LibrarySource = { listStudios: real.listStudios, scenes: real.scenes };
let current: LibrarySource = realSource;

export const librarySource: LibrarySource = {
  listStudios: (q) => current.listStudios(q),
  scenes: (q) => current.scenes(q)
};

export type DemoModule = typeof import('../../screens/library/library.demo');

/** Swaps the data source; the dev demo uses it. */
export function useLibrarySource(s: LibrarySource | null) {
  current = s ?? realSource;
}

let demo: Promise<DemoModule | null> | undefined;

/** Resolves once the right source is installed; the module only in the library demo. */
export function ensureSource(): Promise<DemoModule | null> {
  demo ??= isDemo('library') ? loadDemo().then((m) => m as unknown as DemoModule) : Promise.resolve(null);
  return demo;
}

/** No database is configured yet: the library is "not set up", which is not a failure. */
export function isEmptyStore(e: BridgeError): boolean {
  return isNotSetUp(e);
}

/** A studio with no stored scenes makes `scenes` fail with a lookup error; it means "nothing yet". */
export function isNoScenes(e: BridgeError): boolean {
  return e.kind === 'command' && e.message.toLowerCase().includes('no scenes matched');
}
