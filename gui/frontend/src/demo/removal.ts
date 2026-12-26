// Fake `fss forget` for every demo (loaded only by the DEV-only base), so no demo can reach a real
// library. ?rm=<scenario> picks an outcome: notfound, partial, interrupted, nospace, slow, skipped,
// undofail, gone, otherstore, old (an fss without forget), none (no backup yet).
import type { LastRemoval, RemoveOutcome, RemoveRequest } from '../lib/api';
import type { ForgetResult, ForgetStudio, RestoredStudio, TrashEntry } from '../lib/api';
import type { RemovalDriver } from '../lib/removal.svelte';

export const DEMO_MARKER = 'FSS_REMOVAL_DEMO_MARKER_9c41';

const DB = '/home/ana/.local/share/fss/fss.db';
const ROOT = '/home/ana/.local/share/fss/forgotten';
const store = { kind: 'sqlite', path: DB };

export const scenario = new URLSearchParams(location.search).get('rm') ?? '';

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
const scenesFor = (url: string) => 20 + ([...url].reduce((a, c) => a + c.charCodeAt(0), 0) % 380);
const nameFor = (url: string) => new URL(url).host.replace(/\.example$/, '').replace(/^\w/, (c) => c.toUpperCase());

/** URLs removed in this session; the remove demo hides them from the fake library. */
export const removed = new Set<string>();

const libraryUrls = ['https://northlightstudio.example/studio', 'https://harbourandpine.example/tour', 'https://quietfilms.example/tour'];

interface Trash { entry: TrashEntry; urls: string[] }
const trashes: Trash[] = scenario === 'none' ? [] : [{
  entry: { name: '20261201T091500Z', path: `${ROOT}/20261201T091500Z`, createdAt: '2026-12-01T09:15:00Z', store, all: false, studios: 2, scenes: 311, complete: true },
  urls: ['https://copperworks.example/studio', 'https://willowhouse.example/tour']
}];
for (const t of trashes) t.urls.forEach((u) => removed.add(u));

function totals(list: ForgetStudio[]) {
  const counted = list.filter((s) => s.status !== 'not_found' && s.status !== 'not_removed' && s.status !== 'would_clear_mark' && s.status !== 'mark_cleared');
  return {
    studios: counted.length, scenes: counted.reduce((a, s) => a + s.scenes, 0), priceSnapshots: 0, runs: 0,
    exports: counted.reduce((a, s) => a + (s.exports?.length ?? 0), 0), notFound: list.filter((s) => s.status === 'not_found').length
  };
}

function result(r: RemoveRequest, list: ForgetStudio[], applied: boolean): ForgetResult {
  return {
    mode: 'forget', applied, store, all: r.all, studios: list, totals: totals(list), swept: [],
    database: r.all ? { path: DB, bytes: 734_003_200, freeBytes: scenario === 'nospace' ? 412_000_000 : 48_318_382_080 } : null
  };
}

function studiosOf(r: RemoveRequest, status: string): ForgetStudio[] {
  const urls = r.all ? libraryUrls.filter((u) => !removed.has(u)) : (r.urls ?? []).filter((u) => scenario === 'notfound' || !removed.has(u));
  return urls.map((url) => ({
    input: r.all ? undefined : url, url, name: nameFor(url), status, scenes: scenesFor(url), softDeleted: 0, priceSnapshots: 0, runs: 3,
    exports: r.files ? [`/home/ana/Documents/fss/${new URL(url).host}.json`, `/home/ana/Documents/fss/${new URL(url).host}.csv`] : undefined
  }));
}

const ok = (res: ForgetResult, trashName = ''): RemoveOutcome => ({ result: res, trashName, code: '', reason: '', error: null });
const failed = (res: ForgetResult, code: string, reason: string, message: string, trashName = ''): RemoveOutcome =>
  ({ result: res, trashName, code, reason, error: { kind: 'command', code, message, detail: reason } });

let seq = 0;

async function preview(r: RemoveRequest): Promise<RemoveOutcome> {
  await wait(500);
  return ok(result(r, studiosOf(r, 'would_remove'), false));
}

async function remove(r: RemoveRequest): Promise<RemoveOutcome> {
  await wait(scenario === 'slow' ? 6000 : 1200);
  if (scenario === 'nospace' && r.all) {
    return failed(result(r, studiosOf(r, 'would_remove'), true), 'refused', 'insufficient_space', 'copying the database needs about 700.0 MiB but only 392.9 MiB is free');
  }
  const list = studiosOf(r, 'removed');
  if (scenario === 'notfound' && list.length) Object.assign(list[0], { status: 'not_found', name: undefined, scenes: 0, runs: 0 });
  if (scenario === 'partial' && list.length) Object.assign(list[list.length - 1], { status: 'partly_removed', error: 'remove /home/ana/Documents/fss/x.csv: the file is open in another program' });
  if (scenario === 'interrupted') list.slice(1).forEach((s) => (s.status = 'not_removed'));
  const gone = list.filter((s) => s.status === 'removed' || s.status === 'partly_removed');
  const name = `20261206T10${String(15 + seq++).padStart(2, '0')}00Z`;
  const res = result(r, list, true);
  if (gone.length) {
    res.trash = `${ROOT}/${name}`;
    if (r.all) res.database = { ...res.database!, copy: `${ROOT}/${name}/fss.db`, reclaimed: true, bytesAfter: 49_152 };
    trashes.unshift({ entry: { name, path: res.trash, createdAt: new Date().toISOString(), store, all: r.all, studios: gone.length, scenes: gone.reduce((a, s) => a + s.scenes, 0), complete: true }, urls: gone.map((s) => s.url) });
    gone.forEach((s) => removed.add(s.url));
  }
  const trashName = gone.length ? name : '';
  if (scenario === 'interrupted') return failed(res, 'interrupted', '', 'interrupted', trashName);
  if (scenario === 'partial') return failed(res, 'error', '', 'removing https://…: the file is open in another program', trashName);
  if (!gone.length) return failed(res, 'invalid_args', '', 'none of the studios named is in the library');
  return ok(res, trashName);
}

function restoreResult(chosen: string, list: RestoredStudio[]): ForgetResult {
  return {
    mode: 'restore', applied: true, store, studios: [], totals: totals([]), swept: [],
    restore: { root: ROOT, available: trashes.map((t) => t.entry), chosen, studios: list }
  };
}

async function undo(name: string): Promise<RemoveOutcome> {
  await wait(scenario === 'slow' ? 4000 : 1000);
  const t = trashes.find((x) => x.entry.name === name);
  if (!t || scenario === 'gone') return failed(restoreResult('', []), 'invalid_args', '', `no trash folder "${name}"`);
  if (scenario === 'otherstore') return failed(restoreResult('', []), 'refused', 'other_store', 'trash came from another store');
  const list: RestoredStudio[] = t.urls.map((url, i) => {
    const base = { url, name: nameFor(url), scenes: scenesFor(url), runs: 3 };
    if (!removed.has(url) || (scenario === 'skipped' && i === 0)) {
      return { ...base, status: 'skipped', scenes: 0, runs: 0, reason: `already in the store; restore only brings back studios that are absent. To merge the trashed copy, run: fss import --db=${DB} ${t.entry.path}/studios/${new URL(url).host}.json` };
    }
    if (scenario === 'undofail' && i === t.urls.length - 1) return { ...base, status: 'failed', scenes: 0, runs: 0, error: 'database is locked' };
    removed.delete(url);
    return { ...base, status: 'restored' };
  });
  return ok(restoreResult(name, list));
}

async function lastRemoval(): Promise<LastRemoval> {
  await wait(300);
  const t = trashes[0];
  if (!t) return { backup: null, restorable: 0, studios: [], error: null };
  const studios = t.urls.map((url) => ({ url, name: nameFor(url), status: removed.has(url) ? 'would_restore' : 'skipped', scenes: scenesFor(url), runs: 3 }));
  return { backup: t.entry, restorable: studios.filter((s) => s.status === 'would_restore').length, studios, error: null };
}

export const fakeRemoval: RemovalDriver = { preview, remove, undo, lastRemoval };
export const supported = scenario !== 'old';
