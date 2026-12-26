import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const script = readFileSync(new URL('../../harmony/entry/src/main/resources/rawfile/harmony-ota.js', import.meta.url), 'utf8');
const origin = 'https://hub.example.test';
const current = '1'.repeat(32), latest = '2'.repeat(32);
const bundle = hash => '/_expo/static/js/web/index-' + hash + '.js';
const html = (hash, version) => '<meta name="agenttether-ota" content="' + version + '"><script data-src="' + bundle(hash) + '"></script>';

function setup({ legacy = false, version = '1', page = current, cache = new Map() } = {}) {
  const reports = [], requests = [], events = {}, timers = new Map();
  let now = 1000000, timer = 0;
  const addEventListener = (name, handler) => {
    assert.ok(!events[name], 'duplicate listener for ' + name);
    events[name] = handler;
  };
  const report = (...args) => reports.push(args);
  const window = { addEventListener, AgentTetherHarmony: legacy ? { reportOta: report } : { reportOtaVersion: report },
    setInterval(handler, delay) { assert.equal(delay, 300000); addEventListener('tick', handler); } };
  window.top = window;
  const document = { addEventListener, hidden: false, scripts: [{ dataset: { src: bundle(page) } }],
    querySelector(s) { return s.startsWith('meta') ? { content: version } : (f.blocked && s.includes(f.blocked)); },
    querySelectorAll(s) { return s === 'textarea,input' ? f.fields : f.media; } };
  const location = { origin, pathname: '/', hash: '', search: '', reload: () => f.reloads++ };
  const sessionStorage = { getItem: k => cache.get(k), setItem: (k, v) => cache.set(k, v), removeItem: k => cache.delete(k) };
  const fetch = async (path, options) => {
    requests.push([path, options.cache, options.redirect]);
    if (!f.response) throw Error('offline');
    return { ok: true, text: async () => f.response };
  };
  const f = {
    window, document, location, events, reports, requests, cache, timers, reloads: 0, fields: [], media: [], blocked: '',
    response: html(latest, '2'),
    async advance(delay = 3000) {
      now += delay;
      for (const [id, t] of [...timers]) {
        if (t.at > now) continue;
        timers.delete(id);
        await t.handler();
      }
    }
  };
  const context = { document, window, location, sessionStorage, fetch, AbortController, URLSearchParams, Date: { now: () => now },
    setTimeout(handler, delay) { timers.set(++timer, { handler, at: now + delay }); return timer; },
    clearTimeout(id) { timers.delete(id); } };
  runInNewContext(script, context);
  runInNewContext(script, context); // Native injection and the Hub bootstrap share one check.
  return f;
}

test('first open, foreground and settings check the current Hub and reload silently at most once', async () => {
  const f = setup();
  f.location.search = '?session=s-abc&space=default&approval=123';
  await f.events.load();
  assert.equal(f.reloads, 1);
  assert.deepEqual(f.requests, [['/', 'no-store', 'error']]);
  assert.deepEqual(f.reports[0], [origin, current, latest, '1', '2']);
  await f.events.visibilitychange();
  await f.events['agenttether-ota-resume']();
  assert.equal(f.requests.length, 1);
  await f.events['agenttether-ota-check']();
  assert.equal(f.requests.length, 2);
  assert.equal(f.reloads, 1);
  const stale = setup({ cache: f.cache });
  await stale.events.load();
  assert.equal(stale.reloads, 0);
  await stale.advance(300000);
  await stale.events.tick();
  assert.equal(stale.reloads, 1);
  const fresh = setup({ cache: f.cache, page: latest, version: '2' });
  fresh.document.scripts = [{ dataset: {}, src: origin + bundle(latest) }];
  await fresh.events.load();
  assert.equal(fresh.reloads, 0);
  assert.equal(fresh.cache.size, 0);
  assert.deepEqual(fresh.reports[0], [origin, latest, latest, '2', '2']);
});

test('drafts, editing, media, uploads and dialogs delay but do not permanently disable OTA', async () => {
  const f = setup();
  f.events.input();
  f.fields = [{ value: 'unsent' }];
  await f.events.load();
  for (const fields of [[{ value: 'unsent' }], [{ files: ['photo'] }]]) {
    f.fields = fields;
    await f.advance();
  }
  f.fields = [{ type: 'hidden', value: 'token' }, { type: 'checkbox', value: 'on' }];
  for (const blocker of ['role=dialog', 'reply-draft-files', 'aria-busy', 'dictation-button', 'textarea:focus', 'contenteditable']) {
    f.blocked = blocker;
    await f.advance();
  }
  f.blocked = '';
  f.media = [{ paused: false }];
  await f.advance();
  assert.equal(f.requests.length, 1);
  assert.equal(f.reloads, 0);
  f.media[0].paused = true;
  f.events.change();
  await f.advance(2999);
  assert.equal(f.reloads, 0);
  await f.advance(1);
  assert.equal(f.requests.length, 2);
  assert.equal(f.reloads, 1);
  assert.equal(f.timers.size, 0);
});

test('never replay login or pairing, and revalidate on foreground and reconnect', async () => {
  const f = setup();
  f.location.hash = '#pair=temporary';
  await f.events.load();
  f.location.hash = '';
  f.location.search = '?secret=login';
  await f.advance();
  f.document.hidden = true;
  f.location.search = '';
  await f.advance();
  assert.equal(f.reloads, 0);
  assert.equal(f.timers.size, 0);
  f.document.hidden = false;
  f.response = '';
  await f.events.visibilitychange();
  assert.deepEqual(f.reports.at(-1), [origin, current, '', '1', '']);
  assert.equal(f.reloads, 0);
  f.response = html(latest, '2');
  await f.events.online();
  assert.equal(f.reloads, 1);
});

test('only simple OTA numbers are displayed, while both scripts and static-only changes update', async () => {
  const f = setup({ version: 'v0.3.145 · 2026-12-25 02:46 UTC' });
  f.response = html(latest, '2026-12-26 00:00 UTC');
  await f.events.load();
  assert.deepEqual(f.reports[0], [origin, current, latest, '', '']);
  assert.equal(f.reloads, 1);
  const css = setup();
  css.response = html(current, '2');
  await css.events.load();
  assert.equal(css.reloads, 1);
  const patch = setup();
  patch.response = html(latest, '1');
  await patch.events.load();
  assert.equal(patch.reloads, 1);
});

test('older shells refresh without triggering their manual update alert', async () => {
  const f = setup({ legacy: true });
  await f.events.load();
  assert.deepEqual(f.reports[0], [origin, current, '']);
  assert.equal(f.reloads, 1);
  f.response = html(current, '1');
  await f.events['agenttether-ota-check']();
  assert.deepEqual(f.reports.at(-1), [origin, current, current]);
});
