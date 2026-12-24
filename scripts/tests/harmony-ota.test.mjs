import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const script = readFileSync(new URL('../../harmony/entry/src/main/resources/rawfile/harmony-ota.js', import.meta.url), 'utf8');

test('OTA compares the running bundle with the current Hub without overwriting an active page', async () => {
  const origin = 'https://hub.example.test';
  const running = 'b'.repeat(32);
  const newer = 'c'.repeat(32);
  const events = {};
  const addEventListener = (name, handler) => { events[name] = handler; };
  const reports = [];
  const window = { addEventListener, AgentTetherHarmony: { reportOta: (...args) => reports.push(args) } };
  window.top = window;
  const bundle = hash => '/_expo/static/js/web/index-' + hash + '.js';
  const document = { addEventListener, scripts: [{ dataset: {}, src: origin + bundle(running) }] };
  let response = '<script data-src="' + bundle(newer) + '"></script>';
  const fetch = async (path, options) => {
    assert.equal(path, '/');
    assert.equal(options.cache, 'no-store');
    assert.equal(options.redirect, 'error');
    if (!response) throw Error('offline');
    return { ok: true, text: async () => response };
  };
  runInNewContext(script, { document, window, fetch, location: { origin }, AbortController, setTimeout, clearTimeout });
  await events.load();
  await events.visibilitychange();
  assert.deepEqual(reports, [[origin, running, newer]]);
  document.scripts = [{ dataset: { src: bundle(newer) } }];
  await events['agenttether-ota-check']();
  assert.deepEqual(reports.at(-1), [origin, newer, newer]);
  response = '';
  await events['agenttether-ota-check']();
  assert.deepEqual(reports.at(-1), [origin, newer, '']);
});
