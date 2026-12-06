import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, existsSync } from 'node:fs';
import {
  applyEvent, countsOf, decisionsOf, finalize, flagsFor, fractionOf, fromLine, groupErrors,
  mapTarget, newRun, normalizeUrl, durationWords, formatDuration, studioName
} from '../../node_modules/.cache/fss-test/scrapeModel.js';

const golden = readFileSync(new URL('../../../testdata/golden/scrape.json.golden', import.meta.url), 'utf8')
  .trim().split('\n').map(fromLine);

const T = (over, error = null) => fromLine({
  type: 'target', ok: !error,
  result: {
    url: 'https://a.example/x', siteId: 'a', mode: 'incremental', status: 'saved', scenesSaved: 10,
    coverage: { stored: 8, seen: 8, dropped: 0, fresh: 10 }, complete: true, stoppedEarly: false,
    failures: { transport: 0, parse: 0, absent: 0, unknown: 0 }, written: [], elapsedSeconds: 3, ...over
  },
  error
});
const run1 = (over, error, mode = 'incremental') => {
  const r = newRun([{ url: 'https://a.example/x' }], mode);
  applyEvent(r, T(over, error));
  return r;
};

test('golden: saved target and summary', () => {
  const run = newRun([{ url: 'https://example.com/golden-scrape' }]);
  assert.equal(run.targets[0].state, 'running');
  for (const ev of golden) applyEvent(run, ev);
  finalize(run, { outcome: 'success', summary: run.summary });
  assert.equal(run.targets[0].state, 'done');
  assert.equal(run.summary.saved, 1);
  assert.deepEqual(countsOf(run), { added: 1, rechecked: 0, removed: 0, total: 1 });
  assert.deepEqual(groupErrors(run), []);
});

test('status mapping', () => {
  const m = (status, extra, err) => mapTarget({ url: 'u', status, ...extra }, err);
  assert.deepEqual(m('saved'), { state: 'done', incomplete: false });
  assert.deepEqual(m('partial'), { state: 'done', incomplete: true });
  assert.equal(m('interrupted').state, 'interrupted');
  assert.equal(m('skipped').state, 'skipped');
  assert.deepEqual(m('refused', { refusalReason: 'coverage_collapse' }), { state: 'refused', incomplete: false, refusal: 'coverage_collapse' });
  assert.equal(m('refused', {}, { reason: 'zero_scenes' }).refusal, 'zero_scenes');
  assert.equal(m('refused', {}).refusal, 'other');
  assert.equal(m('failed', {}, { code: 'transport' }).failure, 'transport');
  assert.equal(m('failed', {}, { code: 'parse' }).failure, 'parse');
  assert.equal(m('failed', {}, { code: 'unsupported_url' }).failure, 'unsupported');
  assert.equal(m('failed', {}, { code: 'error' }).failure, 'unknown');
  assert.equal(m('failed', { failures: { transport: 1, parse: 2, absent: 0, unknown: 0 } }, { code: 'error' }).failure, 'parse');
  assert.equal(m('weird').failure, 'unknown');
});

test('coverage collapse on full is a decision', () => {
  const run = run1(
    { status: 'refused', refusalReason: 'coverage_collapse', mode: 'full', scenesSaved: 0, complete: true, elapsedSeconds: 240, coverage: { stored: 400, seen: 9, dropped: 391, fresh: 9 } },
    { code: 'refused', message: 'declined', reason: 'coverage_collapse' }, 'full');
  assert.equal(run.targets[0].state, 'refused');
  const d = decisionsOf(run);
  assert.equal(d.length, 1);
  assert.deepEqual({ ...d[0] }, { url: 'https://a.example/x', name: 'a.example/x', reason: 'coverage_collapse', mode: 'full', stored: 400, seen: 9, elapsedSeconds: 240 });
  assert.deepEqual(countsOf(run), { added: 0, rechecked: 0, removed: 0, total: 0 });
  assert.equal(groupErrors(run)[0].kind, 'refused');
});

test('zero scenes refusal on refresh is a decision; incremental refusal is not', () => {
  const run = run1({ status: 'refused', refusalReason: 'zero_scenes', mode: 'refresh', coverage: { stored: 410, seen: 0, dropped: 410, fresh: 0 } }, { code: 'refused', reason: 'zero_scenes' }, 'refresh');
  assert.equal(decisionsOf(run)[0].reason, 'zero_scenes');
  const inc = run1({ status: 'refused', refusalReason: 'coverage_collapse', mode: 'incremental' }, { code: 'refused' });
  assert.equal(decisionsOf(inc).length, 0);
});

test('failure kinds, grouped and in plain words', () => {
  const run = newRun([1, 2, 3, 4, 5].map((i) => ({ url: `https://s${i}.example/` })));
  const f = (i, code, extra = {}) => applyEvent(run, fromLine({
    type: 'target', ok: false,
    result: { url: `https://s${i}.example/`, mode: 'incremental', status: 'failed', scenesSaved: 0, failures: { transport: 0, parse: 0, absent: 0, unknown: 0 }, ...extra },
    error: { code, message: 'Get "https://x": dial tcp: lookup failed' }
  }));
  f(1, 'transport', { failures: { transport: 3, parse: 0, absent: 0, unknown: 0 } });
  f(2, 'parse');
  f(3, 'error');
  f(4, 'unsupported_url');
  applyEvent(run, fromLine({
    type: 'target', ok: true,
    result: { url: 'https://s5.example/', mode: 'incremental', status: 'partial', scenesSaved: 5, complete: false, coverage: { stored: 5, seen: 5, dropped: 0, fresh: 5 }, failures: { transport: 0, parse: 0, absent: 2, unknown: 1 } }
  }));
  const g = groupErrors(run);
  assert.deepEqual(g.map((x) => x.kind), ['parse', 'transport', 'unknown', 'unsupported', 'absent']);
  const by = Object.fromEntries(g.map((x) => [x.kind, x]));
  assert.equal(by.transport.pages, 3);
  assert.equal(by.transport.title, 'Some pages could not be loaded');
  assert.equal(by.parse.hint, 'Please report it.');
  assert.ok(by.parse.copyable && by.parse.details.includes('code=parse'));
  assert.deepEqual(by.unknown.studios, ['s3.example', 's5.example']);
  assert.equal(by.absent.pages, 2);
  assert.ok(!JSON.stringify(g.map((x) => [x.title, x.hint])).includes('dial tcp'));
  assert.equal(run.targets[4].state, 'done');
  assert.equal(run.targets[4].incomplete, true);
});

test('stop with a kill: running becomes interrupted, queued skipped, done stays done', () => {
  const run = newRun([{ url: 'https://a.example/x' }, { url: 'https://b.example/' }, { url: 'https://c.example/' }]);
  applyEvent(run, T({}));
  assert.equal(run.targets[1].state, 'running');
  finalize(run, { stopped: true, killed: true, outcome: 'killed', summary: null, bridgeMessage: 'killed after the grace period' });
  assert.deepEqual(run.targets.map((t) => t.state), ['done', 'interrupted', 'skipped']);
  assert.equal(run.fatal, null);
  const g = groupErrors(run);
  assert.deepEqual(g.map((x) => x.kind), ['interrupted']);
  assert.deepEqual(g[0].studios, ['b.example']);
});

test('a real interrupted line keeps what it saved', () => {
  const run = newRun([{ url: 'https://a.example/x' }, { url: 'https://b.example/' }]);
  applyEvent(run, T({ status: 'interrupted', scenesSaved: 7, complete: false, coverage: { stored: 5, seen: 5, dropped: 0, fresh: 7 } }, { code: 'interrupted', message: 'interrupted' }));
  applyEvent(run, fromLine({ type: 'target', ok: false, result: { url: 'https://b.example/', status: 'skipped', mode: 'incremental' }, error: null }));
  finalize(run, { stopped: true, outcome: 'interrupted', summary: { targets: 2, saved: 0, failed: 0, refused: 0, skipped: 1, interrupted: true } });
  assert.deepEqual(run.targets.map((t) => t.state), ['interrupted', 'skipped']);
  assert.equal(countsOf(run).added, 2);
});

test('a run that fails before any target (bad config) becomes one failure, not a spinner', () => {
  const run = newRun([{ url: 'https://a.example/x' }]);
  applyEvent(run, fromLine({ type: 'summary', ok: false, result: { targets: 0, saved: 0, failed: 0, refused: 0, skipped: 0, interrupted: false }, error: { code: 'config', message: 'bad yaml' } }));
  finalize(run, { outcome: 'failure', error: { code: 'config', message: 'bad yaml' } });
  assert.equal(run.targets[0].state, 'failed');
  const g = groupErrors(run);
  assert.deepEqual(g.map((x) => x.kind), ['config']);
  assert.equal(g[0].studios.length, 0);
});

test('a crash with no summary fails the open targets as unknown', () => {
  const run = newRun([{ url: 'https://a.example/x' }]);
  finalize(run, { outcome: 'unknown', bridgeMessage: 'no summary line' });
  assert.equal(run.targets[0].failure, 'unknown');
});

test('removed counts only for complete saved full/refresh runs', () => {
  const cov = { stored: 100, seen: 70, dropped: 30, fresh: 72 };
  assert.equal(countsOf(run1({ coverage: cov, mode: 'incremental' })).removed, 0);
  assert.equal(countsOf(run1({ coverage: cov, mode: 'full' }, null, 'full')).removed, 30);
  assert.equal(countsOf(run1({ coverage: cov, mode: 'refresh', status: 'partial', complete: false }, null, 'refresh')).removed, 0);
  const c = countsOf(run1({ coverage: cov, mode: 'full' }, null, 'full'));
  assert.equal(c.added, 2);
  assert.equal(c.rechecked, 70);
});

test('matching: normalised URL, then position; nothing is dropped', () => {
  const run = newRun([{ url: 'b.example/' }, { url: 'https://a.example/x' }]);
  applyEvent(run, T({ url: 'https://a.example/x' }));
  assert.deepEqual(run.targets.map((t) => t.state), ['running', 'done']);
  applyEvent(run, T({ url: 'https://rewritten.example/other' }));
  assert.equal(run.targets[0].state, 'done');
  applyEvent(run, T({ url: 'https://extra.example/' }));
  assert.equal(run.targets.length, 3);
  assert.equal(run.targets[2].state, 'done');
  assert.equal(normalizeUrl('Example.com/Studio/'), 'https://example.com/studio');
});

test('planned progress lines make the bar determinate', () => {
  const run = newRun([{ url: 'https://a.example/x' }, { url: 'https://b.example/' }]);
  assert.equal(fractionOf(run), undefined);
  applyEvent(run, fromLine({ type: 'total', result: { url: 'https://a.example/x', total: 200 } }));
  applyEvent(run, fromLine({ type: 'progress', result: { url: 'https://a.example/x', scenes: 100 } }));
  assert.equal(fractionOf(run), 0.25);
  applyEvent(run, T({}));
  assert.equal(fractionOf(run), 0.5);
  applyEvent(run, fromLine({ type: 'warning', result: { message: 'slow site' } }));
  assert.deepEqual(run.warnings, ['slow site']);
});

test('flags and durations', () => {
  assert.deepEqual(flagsFor({}), []);
  assert.deepEqual(flagsFor({ mode: 'refresh', force: true }), ['--refresh', '--force']);
  assert.deepEqual(flagsFor({ mode: 'full' }), ['--full']);
  assert.equal(formatDuration(65), '1:05');
  assert.equal(formatDuration(3725), '1:02:05');
  assert.equal(durationWords(240), 'about 4 minutes');
  assert.equal(durationWords(20), '20 seconds');
  assert.equal(studioName('https://www.example.com/studios/42/'), 'example.com/studios/42');
});

const real = process.env.FSS_REAL_RUN_JSON;
test('real run through the bridge (unsupported URL)', { skip: !real || !existsSync(real) }, () => {
  const { events, finished } = JSON.parse(readFileSync(real, 'utf8'));
  const run = newRun([{ url: 'https://example.invalid/x' }]);
  for (const e of events) applyEvent(run, e.event);
  finalize(run, {
    stopped: finished.result.stopped, killed: finished.result.killed, outcome: finished.result.outcome,
    summary: finished.result.summary, error: finished.result.error, bridgeMessage: finished.error?.message
  });
  assert.equal(run.targets[0].state, 'failed');
  assert.equal(run.targets[0].failure, 'unsupported');
  assert.deepEqual(groupErrors(run).map((g) => g.kind), ['unsupported']);
  assert.equal(finished.result.exitCode, 1);
});
