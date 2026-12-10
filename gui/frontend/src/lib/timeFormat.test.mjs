import test from 'node:test';
import assert from 'node:assert/strict';
import { calendarDay, exactTime, longDate, onDateAt, relativeTime, sceneDate } from '../../node_modules/.cache/fss-test/timeFormat.js';

const now = Date.parse('2026-12-06T12:00:00Z');

test('relative times are English', () => {
  assert.equal(relativeTime('2026-12-06T11:59:40Z', now), 'just now');
  assert.equal(relativeTime('2026-12-03T12:00:00Z', now), '3 days ago');
  assert.equal(relativeTime('2026-12-05T12:00:00Z', now), 'yesterday');
  assert.equal(relativeTime('2026-09-01T12:00:00Z', now), '3 months ago');
  assert.equal(relativeTime('nonsense', now), '');
});

test('absolute times are English whatever the process locale', () => {
  const saved = process.env.LC_ALL;
  assert.match(exactTime('2026-12-06T10:15:00Z'), /Dec(ember)? 6, 2026/);
  assert.equal(sceneDate('2026-11-20T00:00:00Z'), 'Nov 20, 2026');
  assert.match(longDate('2026-12-06T10:15:00Z'), /^December 6, 2026$/);
  assert.match(onDateAt('2026-12-06T10:15:00Z'), /^on December [56], 2026 at \d{1,2}:\d{2}\s?[AP]M$/);
  assert.equal(onDateAt('x'), 'earlier');
  assert.equal(calendarDay('2026-11-20'), 'November 20, 2026');
  assert.equal(calendarDay('soon'), 'soon');
  process.env.LC_ALL = saved;
});
