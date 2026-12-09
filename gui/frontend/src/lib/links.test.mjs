import test from 'node:test';
import assert from 'node:assert/strict';
import { isWebUrl, webUrl } from '../../node_modules/.cache/fss-test/links.js';

test('http and https addresses with a host open', () => {
  assert.equal(webUrl('https://www.example.com/a?b=1#c'), 'https://www.example.com/a?b=1#c');
  assert.equal(webUrl('HTTP://Example.com'), 'http://example.com/');
});

test('every other scheme is refused', () => {
  for (const u of [
    'javascript:alert(1)', 'data:text/html,hi', 'file:///etc/passwd', 'ftp://example.com/x', 'mailto:a@b.c',
    'smb://host/share', 'ssh://host', 'vscode://x', 'ms-msdt:/id', 'steam://run/1', 'tel:123', 'blob:https://example.com/x'
  ]) assert.equal(webUrl(u), null, u);
});

test('addresses that do not parse or have no host are refused', () => {
  for (const u of ['', null, undefined, 'example.com/x', '//example.com', 'https://', 'http:///x', 'https:/x', 'https://exa mple.com', ' https://example.com', 'https://example.com/\nx', 'https://a b.c', '/relative']) {
    assert.equal(isWebUrl(u), false, String(u));
  }
});
