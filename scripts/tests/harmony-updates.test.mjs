// After npm ci in frontend, run node --test scripts/tests/harmony-updates.test.mjs.
// The channel and manifest helpers have no dependencies on a device or SDK.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { test } from 'node:test';

const source = new URL('../../harmony/entry/src/main/ets/shared/AppUpdates.ets', import.meta.url);
const ts = createRequire(new URL('../../frontend/package.json', import.meta.url))('typescript');
const js = ts.transpileModule(readFileSync(source, 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText;
const { UpdateChannel, updateChannel, parseAppRelease, githubRepository, latestGithubUpdate } = await import('data:text/javascript,' + encodeURIComponent(js));

test('only signed internal builds use the paired Hub as the update source', () => {
  assert.equal(updateChannel(false, 'app_gallery'), UpdateChannel.Gallery);
  assert.equal(updateChannel(false, 'internaltesting'), UpdateChannel.Internal);
  for (const distribution of ['none', '', 'enterprise', 'unknown']) {
    assert.equal(updateChannel(false, distribution), UpdateChannel.Local);
  }
  for (const distribution of ['app_gallery', 'internaltesting', 'none']) {
    assert.equal(updateChannel(true, distribution), UpdateChannel.Local);
  }
});

test('internal manifests are limited to the Hub release path', () => {
  const manifest = '/v1/app/harmony-releases/' + 'a'.repeat(43) + '/manifest.json5';
  const release = { versionName: '0.1.9', versionCode: 109, manifest };
  assert.deepEqual(parseAppRelease(JSON.stringify(release)), release);
  for (const other of ['https://example.test' + manifest, '/entry.hap', manifest + '?url=other']) {
    assert.equal(parseAppRelease(JSON.stringify({ ...release, manifest: other })), null);
  }
});

test('a GitHub source can be a public URL or slug, never credentials, an alternate host or a path', () => {
  assert.equal(githubRepository(' Example-1/App.test '), 'Example-1/App.test');
  assert.equal(githubRepository('https://github.com/user/AgentTether/'), 'user/AgentTether');
  for (const bad of ['a/..', 'a/.', 'a/-?key=abc', 'a/b/releases', 'https://github.com.evil.test/a/b',
    'https://user:secret@github.com/example/repo', 'a/b#top', 'a/b%2fc', 'a/b\\c', 'a/b\nc']) {
    assert.equal(githubRepository(bad), '');
  }
});

function githubRelease(version, code) {
  return { tag_name: 'harmony-v' + version, draft: false, prerelease: false, assets: [{
    name: 'AgentTether-harmony-' + version + '-' + code + '.hap', state: 'uploaded', size: 12000,
    browser_download_url: 'https://untrusted.example/other.hap'
  }] };
}

test('only the highest stable Harmony build is offered, from the selected repository', () => {
  const higher = githubRelease('1.0.2', 1002);
  const ignored = [
    { ...higher, draft: true }, { ...higher, prerelease: true }, { ...higher, tag_name: 'v1.0.2' },
    { ...higher, tag_name: 'harmony-v1.0.3' }, githubRelease('1.0.2', 9999999999),
    ...[{ state: 'new' }, { size: 0 }, { name: 'entry-default-unsigned.hap' },
      { name: '../' + higher.assets[0].name }].map(change => ({ ...higher, assets: [{ ...higher.assets[0], ...change }] }))
  ];
  assert.equal(latestGithubUpdate('user/app', JSON.stringify(ignored)), null);
  const body = JSON.stringify([...ignored, githubRelease('1.0.1', 1001), githubRelease('0.9.9', 999)]);
  assert.deepEqual(latestGithubUpdate('user/app', body), {
    versionName: '1.0.1', versionCode: 1001, beta: false, unsigned: false,
    download: 'https://github.com/user/app/releases/download/harmony-v1.0.1/AgentTether-harmony-1.0.1-1001.hap'
  });
  assert.throws(() => latestGithubUpdate('user/../app', body));
  assert.throws(() => latestGithubUpdate('user/app', '{}'));
  assert.throws(() => latestGithubUpdate('user/app', 'bad'));
});

test('the rolling beta offers a higher build with the same app version and ignores other previews', () => {
  const beta = (code) => ({ ...githubRelease('0.1.9', code), tag_name: 'v0.1.0-beta', prerelease: true });
  const next = beta(111);
  next.assets[0].name = next.assets[0].name.replace('.hap', '-unsigned.hap');
  const candidates = [beta(110), next, { ...beta(500), draft: true }, { ...beta(600), tag_name: 'other-beta' },
    { ...beta(700), prerelease: false }, githubRelease('0.1.8', 108)];
  const pick = list => latestGithubUpdate('user/app', JSON.stringify(list));
  assert.deepEqual(pick(candidates), {
    versionName: '0.1.9', versionCode: 111, beta: true, unsigned: true,
    download: 'https://github.com/user/app/releases/download/v0.1.0-beta/AgentTether-harmony-0.1.9-111-unsigned.hap'
  });
  assert.equal(pick([beta(110)]).unsigned, false);
  assert.equal(pick([{ ...githubRelease('0.1.9', 111), assets: next.assets }]), null);
  assert.equal(pick([...candidates, githubRelease('0.2.0', 112)]).beta, false);
});
