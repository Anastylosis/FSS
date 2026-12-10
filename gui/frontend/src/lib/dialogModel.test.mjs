import test from 'node:test';
import assert from 'node:assert/strict';
import { blocksEscape, closeAction, ignoresRepeat } from '../../node_modules/.cache/fss-test/dialogModel.js';

test('a busy dialog comes back after an unexpected close', () => {
  assert.equal(closeAction({ open: true, dismissible: false, nativeOpen: false }), 'reopen');
});

test('a close the parent asked for, or one that did not happen, is ignored', () => {
  assert.equal(closeAction({ open: false, dismissible: false, nativeOpen: false }), 'ignore');
  assert.equal(closeAction({ open: true, dismissible: false, nativeOpen: true }), 'ignore');
});

test('a dismissible dialog reports an unexpected close to its parent', () => {
  assert.equal(closeAction({ open: true, dismissible: true, nativeOpen: false }), 'notify');
});

test('Escape is swallowed only while the dialog must be answered', () => {
  assert.equal(blocksEscape('Escape', false), true);
  assert.equal(blocksEscape('Escape', true), false);
  assert.equal(blocksEscape('Enter', false), false);
});

test('a held Enter or Space is ignored on a button, a single press is not', () => {
  assert.equal(ignoresRepeat('Enter', true, true), true);
  assert.equal(ignoresRepeat(' ', true, true), true);
  assert.equal(ignoresRepeat('Enter', false, true), false);
  assert.equal(ignoresRepeat('Enter', true, false), false);
  assert.equal(ignoresRepeat('a', true, true), false);
});
