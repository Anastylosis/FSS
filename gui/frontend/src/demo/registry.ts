// Dev-only demos: ?demo=<name> loads src/**/<name>.demo.ts, which registers itself by
// that file name. Production builds contain none of them: the glob sits behind a
// constant-false DEV check and is dropped before chunking.
import type { Component } from 'svelte';
import type { Route } from '../lib/router.svelte';
import type { InstalledFss, Status } from '../lib/api';
import type { UpdateBanner } from '../lib/api/settings';

export interface DemoEntry {
  /** Installs the fakes this demo needs; runs once, before the shell renders. */
  setup?: () => void | Promise<void>;
  /** Where the demo opens. */
  route?: Route;
  /** Floating controls shown over the app. */
  Overlay?: Component;
  /** A startup update banner to show instead of asking GitHub. */
  updateBanner?: UpdateBanner | null;
  /** A second fss to offer. */
  installed?: InstalledFss | null;
  /** An fss that is not usable: the demo shows the setup screen for it. */
  status?: Status;
}

type Loader = () => Promise<DemoEntry>;

const modules: Record<string, Loader> = import.meta.env.DEV ? import.meta.glob<DemoEntry>('../**/*.demo.ts') : {};
const base = import.meta.env.DEV ? () => import('./base') : null;

export const demoName: string | null = import.meta.env.DEV ? new URLSearchParams(location.search).get('demo') : null;

export const isDemo = (name: string): boolean => import.meta.env.DEV && demoName === name;

const entryFor = (name: string) => Object.entries(modules).find(([path]) => path.endsWith(`/${name}.demo.ts`))?.[1];

let loaded: Promise<DemoEntry | null> | undefined;

/** The active demo, set up; null outside dev or when no demo is named. */
export function loadDemo(): Promise<DemoEntry | null> {
  if (!import.meta.env.DEV || !demoName) return Promise.resolve(null);
  loaded ??= (async () => {
    const load = entryFor(demoName);
    if (!load) return null;
    // Every demo starts from fakes, so nothing reaches the real backend.
    const b = await base?.();
    b?.install();
    const entry = await load();
    await entry.setup?.();
    return { ...entry, updateBanner: b?.bannerFor() ?? null, installed: b?.installedFor() ?? null };
  })();
  return loaded;
}
