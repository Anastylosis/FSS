import test from 'node:test';
import assert from 'node:assert/strict';
import { downloadHint, installCommands } from '../../node_modules/.cache/fss-test/installHelp.js';

test('each system gets only commands that work there', () => {
  assert.deepEqual(installCommands('darwin').map((c) => c.command), ['brew install anastylosis/tap/fss']);
  assert.deepEqual(installCommands('linux').map((c) => c.command), ['yay -S fss', 'brew install anastylosis/tap/fss']);
  assert.deepEqual(installCommands('windows'), []);
  assert.deepEqual(installCommands(''), []);
});

test('every system has a download hint', () => {
  for (const os of ['windows', 'darwin', 'linux', '']) assert.ok(downloadHint(os));
  assert.match(downloadHint('windows'), /fss\.exe/);
});
