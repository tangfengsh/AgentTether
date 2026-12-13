// The installed signature selects the update authority. A paired Hub cannot
// override the distribution channel of a public or locally built client.
export enum UpdateChannel {
  Gallery,
  Internal,
  Local
}

export function updateChannel(debug: boolean, distribution: string): UpdateChannel {
  if (debug) return UpdateChannel.Local;
  if (distribution === 'app_gallery') return UpdateChannel.Gallery;
  if (distribution === 'internaltesting') return UpdateChannel.Internal;
  return UpdateChannel.Local;
}

export interface AppRelease {
  versionCode: number;
  versionName: string;
  manifest: string;
}

export function appUpdateRequest(id: number): string {
  return `(() => {
    const check = async () => {
      let body = '';
      let status = 0;
      try {
        const response = await fetch('/v1/app/harmony-releases/latest', {
          credentials: 'same-origin', cache: 'no-store', redirect: 'error'
        });
        if (response.status === 200) body = await response.text();
        status = response.status;
      } catch (_) {}
      window.AgentTetherHarmony.receiveAppUpdate(${id}, status, body);
    };
    check().catch(() => {});
  })()`;
}

export function parseAppRelease(body: string): AppRelease | null {
  if (typeof body !== 'string' || body.length > 2048) {
    return null;
  }
  try {
    const release = JSON.parse(body) as AppRelease;
    if (release && Number.isSafeInteger(release.versionCode) && release.versionCode > 0 &&
      typeof release.versionName === 'string' && release.versionName.length <= 64 &&
      /^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.+-]+)?$/.test(release.versionName) &&
      typeof release.manifest === 'string' &&
      /^\/v1\/app\/harmony-releases\/[A-Za-z0-9_-]{43}\/manifest\.json5$/.test(release.manifest)) {
      return release;
    }
  } catch (_) {}
  return null;
}

// A fork may supply its public owner/repository here before building.
// An empty default makes GitHub requests opt-in for local builds.
export const DEFAULT_GITHUB_REPOSITORY: string = 'tangfengsh/AgentTether';

export function githubRepository(value: string): string {
  const slug = value.trim().replace(/^https:\/\/github\.com\//i, '').replace(/\/$/, '');
  if (!/^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?\/[a-zA-Z0-9_.-]{1,100}$/.test(slug)) return '';
  if (slug.endsWith('/.') || slug.endsWith('/..') || slug.split('/')[0].includes('--')) return '';
  return slug;
}

interface GithubAsset {
  name: string;
  state: string;
  size: number;
}

interface GithubRelease {
  draft: boolean;
  prerelease: boolean;
  tag_name: string;
  assets: GithubAsset[];
}

export const GITHUB_BETA_TAG = 'v0.1.0-beta';

export interface GithubUpdate {
  beta: boolean;
  unsigned: boolean;
  versionCode: number;
  versionName: string;
  download: string;
}

// Hub tags and App tags advance independently. Never follow a response-provided URL.
export function latestGithubUpdate(repository: string, body: string): GithubUpdate | null {
  if (!repository || githubRepository(repository) !== repository || body.length > 2097152) {
    throw new Error('Invalid GitHub release source');
  }
  const releases = JSON.parse(body) as GithubRelease[];
  if (!Array.isArray(releases)) throw new Error('Invalid release list');
  let latest: GithubUpdate | null = null;
  for (const release of releases) {
    if (!release || release.draft !== false || !Array.isArray(release.assets)) continue;
    // Ordinary previews and Hub-only builds are never update candidates.
    const beta = release.prerelease === true && release.tag_name === GITHUB_BETA_TAG;
    if (release.prerelease !== false && !beta) continue;
    for (const asset of release.assets) {
      if (!asset || asset.state !== 'uploaded' || !Number.isSafeInteger(asset.size) || asset.size <= 0 ||
        typeof asset.name !== 'string') continue;
      const match = /^AgentTether-harmony-([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})-([1-9][0-9]{0,9})(-unsigned)?\.hap$/.exec(asset.name);
      if (!match || (!beta && (release.tag_name !== 'harmony-v' + match[1] || !!match[3]))) continue;
      const code = Number(match[2]);
      if (code > 2147483647 || (latest && code <= latest.versionCode)) continue;
      latest = {
        versionName: match[1], versionCode: code, beta: beta, unsigned: !!match[3],
        download: `https://github.com/${repository}/releases/download/${release.tag_name}/${asset.name}`
      };
    }
  }
  return latest;
}
