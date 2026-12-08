import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  canConfirm, confirmationOf, confirmText, deleteTyped, failureOf, formatBytes, lastRemovalText, removalResultOf,
  removeLock, undoResultOf, SCRAPE_BLOCKED
} from '../../node_modules/.cache/fss-test/removalModel.js';

// The goldens the Go tests check against fss, as the bridge passes them on.
function golden(name) {
  const [line] = readFileSync(new URL(`../../../testdata/golden/${name}`, import.meta.url), 'utf8').split('\n');
  const env = JSON.parse(line.replaceAll('"<TS>"', '"2026-01-02T03:04:05Z"'));
  const trash = env.result.trash ?? '';
  return {
    result: env.result, trashName: trash ? trash.split('/').pop() : '',
    code: env.error?.code ?? '', reason: env.error?.reason ?? '',
    error: env.error ? { kind: 'command', code: env.error.code, message: env.error.message, detail: '' } : null
  };
}

const studio = (url, status, scenes = 5, extra = {}) =>
  ({ url, input: url, name: `Studio ${url.slice(-1)}`, status, scenes, softDeleted: 0, priceSnapshots: 0, runs: 1, ...extra });
const mk = (studios, over = {}) => {
  const counted = studios.filter((s) => s.status !== 'not_found');
  return {
    trashName: '', code: '', reason: '', error: null, ...over,
    result: {
      mode: 'forget', applied: false, studios,
      totals: { studios: counted.length, scenes: counted.reduce((a, s) => a + s.scenes, 0), exports: 0, notFound: studios.length - counted.length },
      ...(over.result ?? {})
    }
  };
};

test('selection to confirmation: the dry run decides what is removed', () => {
  const c = confirmationOf(golden('forget_dry_run.json.golden'), false);
  assert.deepEqual(c.targets, ['https://target.example.com/zzforget']);
  assert.equal(c.studios, 1);
  assert.equal(c.scenes, 2);
  assert.equal(c.notFound, 1);
  assert.equal(c.rows[0].name, 'Zzforget Studio');
  assert.equal(c.rows[0].label, '2 scenes');
  assert.equal(c.rows[1].label, 'Not in your library');
  assert.equal(confirmText(c), 'This removes 1 studio and 2 scenes from your library.');
  assert.ok(canConfirm({ confirmation: c, typed: '', busy: false }));
});

test('nothing to remove when none of the selection is in the library', () => {
  const o = golden('forget_not_found.json.golden');
  assert.equal(failureOf('preview', o, null), null, 'not an error: the rows say it');
  const c = confirmationOf(o, false);
  assert.ok(c.nothing);
  assert.deepEqual(c.targets, []);
  assert.match(confirmText(c), /None of these studios/);
  assert.ok(!canConfirm({ confirmation: c, typed: '', busy: false }));
});

test('clearing an empty library: nothing to confirm, not an error', () => {
  const empty = {
    result: { mode: 'forget', applied: false, all: true, store: { kind: 'sqlite', path: '/d/fss.db' }, studios: [],
      totals: { studios: 0, scenes: 0, exports: 0, notFound: 0 }, database: { path: '/d/fss.db', bytes: 4096, freeBytes: 1e9 } },
    trashName: '', code: 'invalid_args', reason: '', error: { kind: 'command', code: 'invalid_args', message: 'the store holds no studios', detail: '' }
  };
  assert.equal(failureOf('preview', empty, null), null);
  const c = confirmationOf(empty, true);
  assert.ok(c.nothing);
  assert.equal(confirmText(c), 'Your library is already empty. There is nothing to remove.');
  assert.ok(!canConfirm({ confirmation: c, typed: 'DELETE', busy: false }));
  // No database at all is a real failure: fss never opened a store.
  const none = { ...empty, result: { ...empty.result, store: { kind: '', path: '' }, database: null } };
  assert.notEqual(failureOf('preview', none, null), null);
});

test('clearing the library needs DELETE typed', () => {
  const o = mk([studio('https://a.example/1', 'would_remove', 3), studio('https://a.example/2', 'would_remove', 4)],
    { result: { all: true, database: { path: 'x', bytes: 2_500_000, freeBytes: 9_000_000_000 } } });
  const c = confirmationOf(o, true);
  assert.equal(c.copyBytes, 2_500_000);
  assert.equal(formatBytes(c.copyBytes), '2.5 MB');
  assert.equal(confirmText(c), 'This removes every studio in your library: 2 studios and 7 scenes.');
  for (const typed of ['', 'delete', 'DELET', 'DELETE!']) {
    assert.ok(!canConfirm({ confirmation: c, typed, busy: false }), typed);
  }
  assert.ok(deleteTyped(' DELETE '));
  assert.ok(canConfirm({ confirmation: c, typed: 'DELETE', busy: false }));
  assert.ok(!canConfirm({ confirmation: c, typed: 'DELETE', busy: true }));
  assert.ok(!canConfirm({ confirmation: null, typed: 'DELETE', busy: false }));
});

test('remove outcome: removed, not found and failed per studio', () => {
  const confirmed = ['https://a.example/1', 'https://a.example/2', 'https://a.example/3'];
  const o = mk([
    studio(confirmed[0], 'removed'),
    studio(confirmed[1], 'not_found', 0),
    studio(confirmed[2], 'partly_removed', 5, { error: 'file in use' })
  ], { trashName: '20261206T101500Z', code: 'error', error: { kind: 'command', code: 'error', message: 'x', detail: '' } });
  const r = removalResultOf(confirmed, o, false);
  assert.deepEqual(r.rows.map((x) => x.label), ['Removed', 'Not in your library', 'Not fully removed']);
  assert.equal(r.rows[2].note, 'file in use');
  assert.equal(r.headline, 'Removed 1 studio from your library.');
  assert.deepEqual(r.notes, ['1 studio was no longer in your library.', '1 studio could not be removed.']);
  assert.equal(r.trashName, '20261206T101500Z');
  assert.equal(r.tone, 'warning');
  assert.match(failureOf('remove', o, null).text, /Undo/);
});

test('remove outcome from the apply golden', () => {
  const o = golden('forget_apply.json.golden');
  const r = removalResultOf(['https://target.example.com/zzforget'], o, false);
  assert.equal(r.headline, 'Removed 1 studio from your library.');
  assert.deepEqual(r.notes, []);
  assert.equal(r.trashName, '20260102T030405Z');
  assert.equal(failureOf('remove', o, null), null);
});

test('clearing shows the real outcome when the library changed after confirming', () => {
  const o = mk([studio('https://a.example/1', 'removed'), studio('https://a.example/9', 'removed')],
    { trashName: 't', result: { all: true, database: { path: 'x', bytes: 1, freeBytes: 1, copy: 'c', reclaimError: 'busy' } } });
  const r = removalResultOf(['https://a.example/1', 'https://a.example/2'], o, true);
  assert.equal(r.removed, 2);
  assert.equal(r.notFound, 1);
  assert.equal(r.extra, 1);
  assert.ok(r.notes.some((n) => n.includes('added after you confirmed')));
  assert.ok(r.notes.some((n) => n.includes('could not be made smaller')));
});

test('undo outcome: restored, skipped with fss reason, failed', () => {
  const o = golden('forget_restore_skipped.json.golden');
  const u = undoResultOf(o);
  assert.equal(u.skipped, 1);
  assert.equal(u.rows[0].label, 'Skipped');
  assert.equal(u.rows[0].note, o.result.restore.studios[0].reason);
  assert.equal(u.headline, 'Nothing was brought back.');
  assert.equal(failureOf('undo', o, null), null, 'a skip is a normal outcome');

  const mixed = { ...golden('forget_restore.json.golden') };
  mixed.result = { ...mixed.result, restore: { ...mixed.result.restore, studios: [
    { url: 'u1', name: 'One', status: 'restored', scenes: 2, runs: 1 },
    { url: 'u2', name: 'Two', status: 'skipped', scenes: 0, runs: 0, reason: 'already in the store' },
    { url: 'u3', name: 'Three', status: 'failed', scenes: 0, runs: 0, error: 'database is locked' }
  ] } };
  const m = undoResultOf(mixed);
  assert.deepEqual(m.rows.map((r) => r.label), ['Back in your library', 'Skipped', 'Could not be brought back']);
  assert.equal(m.headline, 'Brought back 1 studio.');
  assert.deepEqual(m.notes, ['1 studio was skipped. The reason is shown next to it.', '1 studio could not be brought back.']);
});

test('refusals are explained by code and reason, not message text', () => {
  const refused = golden('forget_all_refused.json.golden');
  assert.match(failureOf('remove', refused, null).title, /Nothing was removed/);
  const space = { ...refused, reason: 'insufficient_space', error: { ...refused.error, message: 'whatever fss says' } };
  space.result = { ...refused.result, database: { path: 'x', bytes: 2_000_000_000, freeBytes: 500_000_000 } };
  const m = failureOf('remove', space, null);
  assert.equal(m.title, 'Not enough disk space');
  assert.match(m.text, /2\.0 GB.*500 MB is free/);
  assert.doesNotMatch(m.text, /whatever/);
  const other = { ...refused, reason: 'other_store' };
  assert.match(failureOf('undo', other, null).title, /another library/);
  const interrupted = { ...refused, code: 'interrupted', reason: '' };
  assert.match(failureOf('remove', interrupted, null).text, /Undo/);
});

test('an undo whose backup is gone, and runs with no answer at all', () => {
  const o = { result: { mode: 'restore', applied: true, studios: [], totals: { studios: 0, scenes: 0, exports: 0, notFound: 0 }, restore: { available: [], studios: [] } },
    trashName: '', code: 'invalid_args', reason: '', error: { kind: 'command', code: 'invalid_args', message: 'no trash folder', detail: '' } };
  assert.equal(failureOf('undo', o, null, '20261206T101500Z').title, 'This can no longer be undone');
  const killed = { kind: 'timeout', code: 'timeout', message: 'fss took too long to answer.', detail: '' };
  assert.equal(failureOf('remove', null, killed).title, 'The removal did not finish');
  const busy = { kind: 'busy', code: 'busy', message: 'An update is running. Try again when it has finished.', detail: '' };
  assert.equal(failureOf('remove', null, busy).text, busy.message);
});

test('the scrape-running lockout, both ways', () => {
  assert.equal(removeLock({ supported: true, scrapeActive: false, removalBusy: false }), '');
  assert.match(removeLock({ supported: true, scrapeActive: true, removalBusy: false }), /update is running/);
  assert.match(removeLock({ supported: true, scrapeActive: false, removalBusy: true }), /being removed/);
  assert.match(removeLock({ supported: false, scrapeActive: false, removalBusy: false }), /cannot remove studios/);
  assert.match(SCRAPE_BLOCKED, /Updates can start when that has finished/);
});

test('the Danger zone line about the newest backup', () => {
  const t = { name: 'n', createdAt: '', all: false, studios: 3, scenes: 120, complete: true };
  assert.equal(lastRemovalText(t, 3, 'on 6 December'), 'Removed on 6 December: 3 studios (120 scenes).');
  assert.match(lastRemovalText(t, 1, 'x'), /1 studio can be brought back/);
  assert.match(lastRemovalText({ ...t, all: true }, 0, 'x'), /whole library.*back in your library/);
});
