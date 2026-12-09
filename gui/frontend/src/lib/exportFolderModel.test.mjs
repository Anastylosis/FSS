import test from 'node:test';
import assert from 'node:assert/strict';
import { folderNeeded, heldWhat, updatesHeld } from '../../node_modules/.cache/fss-test/exportFolderModel.js';

const st = (over = {}, ef = {}) => ({
  exists: true, unreadable: false,
  exportFolder: { ready: false, value: '.', suggested: '/d/export', updatesHeld: true, ...ef },
  ...over
});

test('a relative or missing folder asks, an absolute one does not', () => {
  assert.equal(folderNeeded(st()), true);
  assert.equal(folderNeeded(st({}, { ready: true, value: '/o' })), false);
});

test('nothing to ask about without a readable config or state', () => {
  assert.equal(folderNeeded(null), false);
  assert.equal(folderNeeded(st({ exists: false })), false);
  assert.equal(folderNeeded(st({ unreadable: true })), false);
});

test('updates are held only when they would write files there', () => {
  assert.equal(updatesHeld(st()), true);
  assert.equal(updatesHeld(st({}, { updatesHeld: false })), false);
  assert.equal(updatesHeld(st({}, { ready: true, updatesHeld: false })), false);
  assert.match(heldWhat(st()), /^Updates, importing/);
  assert.match(heldWhat(st({}, { updatesHeld: false })), /^Importing/);
});
