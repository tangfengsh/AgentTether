import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { test } from 'node:test';

const source = new URL('../../harmony/entry/src/main/ets/shared/Routes.ets', import.meta.url);
const ts = createRequire(new URL('../../frontend/package.json', import.meta.url))('typescript');
const routes = readFileSync(source, 'utf8').replace("import { url } from '@kit.ArkTS';",
  'const url = { URL: { parseURL: (value: string) => new URL(value) } };');
const js = ts.transpileModule(routes, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText;
const { parsePairedHubSwitch, readBookmarks, hubDestination, checkedBookmark, loginLabel, hubRouteLabel } = await import('data:text/javascript,' + encodeURIComponent(js));

test('the Harmony directory groups only the pair confirmed for the active login', () => {
  const home = 'https://primary.test', office = 'https://standby.test', id = 'q'.repeat(43);
  const entries = JSON.stringify([{ origin: home, pair: id }, { origin: office, pair: id }]);
  const pair = { home, office, id, node: 'home' };
  assert.deepEqual(hubRouteLabel(home, entries, JSON.stringify(pair)), { peer: office, title: '当前 Hub · 主线路' });
  assert.deepEqual(hubRouteLabel(office, entries, JSON.stringify({ ...pair, node: 'office' })), { peer: home, title: '当前 Hub · 备用线路' });
  for (const invalid of [null, {}, { ...pair, office: home }, { ...pair, id: 'x'.repeat(43) },
    { ...pair, node: 'office' }, { ...pair, office: office + '/#pair=secret' }]) {
    assert.deepEqual(hubRouteLabel(home, entries, JSON.stringify(invalid)), { peer: '', title: '当前 Hub' });
  }
  assert.equal(hubRouteLabel(home, '[]', JSON.stringify(pair)).peer, '');
  assert.equal(hubRouteLabel(home, '[{}]', 'invalid').peer, '');
});

test('the Harmony shell only opens the configured peer and carries the handoff route', () => {
  const id = 'a'.repeat(43);
  const home = 'https://primary.example.test:9001';
  const office = 'https://standby.example.test';
  const path = '/?session=t-sample&hub=stay#hub-pair=' + 'b'.repeat(120);
  const pair = { id, home, office, node: 'home' };
  const status = JSON.stringify(pair);
  assert.deepEqual(parsePairedHubSwitch(office + path, home, id, status), { origin: office, path });
  assert.deepEqual(parsePairedHubSwitch(home + path, office, id, JSON.stringify({ ...pair, node: 'office' })), { origin: home, path });
  for (const target of [home + path, office + '.other.test' + path, 'http://standby.example.test' + path,
    office + '/other' + path, office + '/?hub=stay', office + '/#pair=' + 'b'.repeat(120)]) {
    assert.equal(parsePairedHubSwitch(target, home, id, status), null);
  }
  assert.equal(parsePairedHubSwitch(office + path, home, 'c'.repeat(43), status), null);
  assert.equal(parsePairedHubSwitch(office + path, home, id, JSON.stringify({ ...pair, node: 'office' })), null);
});

test('phone bookmarks keep owners and shared members without carrying login data', () => {
  const owner = 'https://home.test:9001';
  const shared = 'https://office.test';
  const code = 'a'.repeat(43);
  const raw = JSON.stringify([{ origin: owner, name: ' Home ', role: '所有者', scope: code },
    { origin: shared, role: 'Alice', token: code }, { origin: owner }, null, { origin: 'http://test' },
    { origin: shared + '/#pair=' + code }]);
  assert.deepEqual(readBookmarks(raw), [{ origin: owner, name: 'Home', role: '所有者' },
    { origin: shared, name: '', role: 'Alice' }]);
  assert.deepEqual(hubDestination(shared, owner), { origin: shared, code: '' });
  assert.deepEqual(hubDestination(shared + '/#pair=' + code, owner), { origin: shared, code });
  for (const bad of ['https://home.test:9900', 'http://test', 'https://user@office.test', shared + '/?token=foo',
    shared + '/#pair=bad', shared + '/admin']) assert.equal(hubDestination(bad, owner), null);
});

test('login status is scoped to a Hub and offline is distinct from expired', () => {
  const hub = { origin: 'https://work.test', name: 'Work', role: '' };
  const member = checkedBookmark(hub, 'member', 'Alice');
  const owner = checkedBookmark({ ...hub, origin: 'https://home.test' }, 'owner', '');
  assert.equal(loginLabel(checkedBookmark(hub, 'signedOut', '')), '尚未登录');
  const [a, b] = readBookmarks(JSON.stringify([member, owner]));
  assert.equal(loginLabel(a), '已登录 · 共享成员 Alice');
  assert.equal(loginLabel(b), '已登录 · 所有者');
  const offline = checkedBookmark(a, 'offline', '');
  assert.equal(loginLabel(offline), '暂时无法验证登录');
  assert.equal(loginLabel(checkedBookmark(offline, 'signedOut', '')), '登录已失效');
  assert.equal(loginLabel(b), '已登录 · 所有者');
});
