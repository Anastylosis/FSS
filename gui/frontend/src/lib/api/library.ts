// Data access for the Library and Scenes screens, behind a seam the dev demo can swap.
import * as real from '../api';
import { toBridgeError } from '../api';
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

export type DemoModule = typeof import('../../screens/library/demo');

let demo: Promise<DemoModule | null> | undefined;

/** Resolves once the right source is installed; null outside the dev demo. */
export function ensureSource(): Promise<DemoModule | null> {
  demo ??= (async () => {
    if (import.meta.env.DEV && new URLSearchParams(location.search).getAll('demo').includes('library')) {
      const m = await import('../../screens/library/demo');
      current = m.demoSource;
      return m;
    }
    return null;
  })();
  return demo;
}

/** The database is empty or was never created: not a failure, just a library with nothing in it. */
export function isEmptyStore(e: BridgeError): boolean {
  if (e.kind !== 'command') return false;
  const m = e.message.toLowerCase();
  return m.includes('no studios tracked') || m.includes('--db is required') || m.includes('no database');
}

/** A studio with no stored scenes makes `scenes` fail with a lookup error; it means "nothing yet". */
export function isNoScenes(e: BridgeError): boolean {
  return e.kind === 'command' && e.message.toLowerCase().includes('no scenes matched');
}

/** Like toBridgeError, but keeps an error the api layer has already normalised. */
export function asBridgeError(e: unknown): BridgeError {
  if (e && typeof e === 'object' && typeof (e as BridgeError).kind === 'string' && typeof (e as BridgeError).message === 'string') {
    return e as BridgeError;
  }
  return toBridgeError(e);
}
