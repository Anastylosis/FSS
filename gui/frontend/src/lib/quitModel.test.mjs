import test from 'node:test';
import assert from 'node:assert/strict';
import { joinWords, quitParagraphs, runningList } from '../../node_modules/.cache/fss-test/quitModel.js';

const none = { scraping: false, removing: false, undoing: false, importing: false, updatingFss: false };

test('each running thing is named once', () => {
  assert.deepEqual(runningList({ ...none, removing: true, importing: true }), ['a removal', 'an import of your studio files']);
  assert.equal(joinWords(['a', 'b', 'c']), 'a, b and c');
});

test('a removal says that quitting stops it and that Undo is in Settings', () => {
  const p = quitParagraphs({ ...none, removing: true }).join(' ');
  assert.match(p, /still working on a removal/);
  assert.match(p, /Quitting now stops it/);
  assert.match(p, /undone from Settings/);
});

test('an update of studios mentions stopping it first; others do not', () => {
  assert.match(quitParagraphs({ ...none, scraping: true }).join(' '), /stop the update first/);
  assert.doesNotMatch(quitParagraphs({ ...none, updatingFss: true }).join(' '), /stop the update first/);
});
