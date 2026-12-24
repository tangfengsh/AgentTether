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
const { parsePairedHubSwitch, readBookmarks, hubDestination } = await import('data:text/javascript,' + encodeURIComponent(js));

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
