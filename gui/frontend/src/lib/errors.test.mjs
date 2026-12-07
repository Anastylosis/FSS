import { test } from 'node:test';
import assert from 'node:assert/strict';
import { errorDetail, errorText, isNotSetUp, toBridgeError } from '../../node_modules/.cache/fss-test/errors.js';

const be = { kind: 'busy', code: 'busy', message: 'A scrape is already running.', detail: '' };

test('an already normalised error comes back unchanged', () => {
  assert.deepEqual(toBridgeError(be), be);
  assert.deepEqual(toBridgeError(toBridgeError(be)), be);
});

test('the Wails shape: the bridge error rides in cause', () => {
  const e = Object.assign(new Error('raw'), { cause: be });
  assert.deepEqual(toBridgeError(e), be);
});

test('missing code and detail are filled in', () => {
  assert.deepEqual(toBridgeError({ kind: 'process', message: 'm' }), { kind: 'process', code: '', message: 'm', detail: '' });
});

test('anything else is internal, with the raw text kept for Details', () => {
  const r = toBridgeError(new Error('TypeError: x is undefined'));
  assert.equal(r.kind, 'internal');
  assert.equal(r.message, 'Something went wrong inside the app.');
  assert.equal(r.detail, 'TypeError: x is undefined');
  assert.equal(toBridgeError(undefined).kind, 'internal');
  assert.equal(toBridgeError('plain').detail, 'plain');
});

test('fss prose never reaches the main text', () => {
  const fss = { kind: 'command', code: 'invalid_args', message: '--db is required (pass --db for the default location)', detail: '' };
  assert.ok(!errorText(fss).includes('--db'));
  assert.ok(errorDetail(fss).includes('--db is required'));
  assert.equal(errorText(be), be.message);
  assert.equal(errorText({ kind: 'command', code: 'not_set_up', message: 'The library is not set up yet.', detail: '' }), 'The library is not set up yet.');
  assert.ok(isNotSetUp({ kind: 'command', code: 'not_set_up', message: '', detail: '' }));
});
