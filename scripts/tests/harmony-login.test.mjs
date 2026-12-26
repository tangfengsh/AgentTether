import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const script = readFileSync(new URL('../../harmony/entry/src/main/resources/rawfile/harmony-login.js', import.meta.url), 'utf8');

test('Harmony checks the current Hub and ignores stale login responses', async () => {
  const origin = 'https://hub.example.test';
  const events = {};
  const addEventListener = (name, handler) => { events[name] = handler; };
  const reports = [];
  const window = { addEventListener, AgentTetherHarmony: { reportLogin: (...args) => reports.push(args) } };
  window.top = window;
  let resolve;
  let response = new Promise(done => { resolve = done; });
  const fetch = (path, options) => {
    assert.equal(path, '/v1/app/me');
    assert.equal(options.credentials, 'same-origin');
    assert.equal(options.cache, 'no-store');
    assert.equal(options.redirect, 'error');
    return response;
  };
  runInNewContext(script, { document: { addEventListener }, window, fetch, location: { origin },
    AbortController, setTimeout, clearTimeout });
  const first = events.load();
  response = { ok: true, json: async () => ({ client: 'mobile-web', member: { Name: 'Alice' } }) };
  await events['agenttether-hubs-changed']();
  resolve({ status: 401 });
  await first;
  assert.deepEqual(reports, [[origin, 'member', 'Alice']]);
  response = { status: 503 };
  events.visibilitychange(); await new Promise(done => setImmediate(done));
  assert.deepEqual(reports.at(-1), [origin, 'offline', '']);
  response = { status: 401 };
  events.visibilitychange(); await new Promise(done => setImmediate(done));
  assert.deepEqual(reports.at(-1), [origin, 'signedOut', '']);
  response = { ok: true, json: async () => ({ client: 'mobile-web' }) };
  events.visibilitychange(); await new Promise(done => setImmediate(done));
  assert.deepEqual(reports.at(-1), [origin, 'owner', '']);
});

test('only a confirmed standalone member retires the old paired launcher', async () => {
  const deleted = [];
  const caches = {
    has: async key => key === 'agenttether-hub-pair-launcher-v1',
    open: async key => ({ delete: path => deleted.push([key, path]) }),
  };
  const events = {};
  const addEventListener = (name, handler) => { events[name] = handler; };
  const window = { addEventListener, caches };
  window.top = window;
  const profile = { client: 'mobile-web', member: { Name: 'Alice' }, memberWorkspace: true, hubPair: { id: 'pair' } };
  const fetch = async () => ({ ok: true, json: async () => profile });
  runInNewContext(script, { document: { addEventListener }, window, fetch, caches,
    location: { origin: 'https://hub.example.test' }, AbortController, setTimeout, clearTimeout });
  await events.load();
  await new Promise(done => setImmediate(done));
  assert.deepEqual(deleted, []);
  profile.hubPair = null;
  await events['agenttether-hubs-changed']();
  await new Promise(done => setImmediate(done));
  assert.deepEqual(deleted, [['agenttether-hub-pair-launcher-v1', '/']]);
});
