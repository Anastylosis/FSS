import { check, listStudios, startup, type Studio } from '../../lib/api';
import { sameStudio, type CheckView } from './model';

/** The seam between the screen and fss; the dev demo swaps it. */
export interface Checker {
  check(url: string): Promise<CheckView>;
  /** The tracked studio at this address, or null; a missing database is not an error. */
  tracked(url: string): Promise<Studio | null>;
  version(): Promise<string>;
}

const real: Checker = {
  check: (url) => check(url),
  async tracked(url) {
    try {
      const r = await listStudios({ DB: '', Filter: url, Sort: '', Asc: false, Limit: 20, Offset: 0 });
      return (r.studios ?? []).find((s) => sameStudio(s.url, url)) ?? null;
    } catch {
      return null;
    }
  },
  async version() {
    try {
      return (await startup()).fss?.version ?? '';
    } catch {
      return '';
    }
  }
};

let current: Checker = real;
export const checker = () => current;
export const useChecker = (c: Checker | null) => (current = c ?? real);
