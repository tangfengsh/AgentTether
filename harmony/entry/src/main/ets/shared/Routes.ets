import { url } from '@kit.ArkTS';

export interface PairLink {
  origin: string;
  code: string;
}

export interface HubSwitch {
  origin: string;
  path: string;
}

interface HubPairStatus {
  id: string;
  home: string;
  office: string;
  node: string;
}

const task = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/;
const secret = /^[A-Za-z0-9_-]{43}$/;

export function hubOrigin(value: string): string {
  try {
    const parsed = url.URL.parseURL(value.trim());
    if (parsed.protocol !== 'https:' || !parsed.hostname || parsed.username || parsed.password ||
      parsed.pathname !== '/' || parsed.search || parsed.hash) {
      return '';
    }
    return parsed.origin;
  } catch (_) {
    return '';
  }
}

export function trustedNavigation(value: string, origin: string): boolean {
  if (!origin) {
    return false;
  }
  try {
    const parsed = url.URL.parseURL(value);
    return parsed.protocol === 'https:' && parsed.origin === origin && !parsed.username && !parsed.password;
  } catch (_) {
    return false;
  }
}

export function parsePairedHubSwitch(value: string, current: string, id: string, status: string): HubSwitch | null {
  if (!secret.test(id) || value.length > 4096) return null;
  try {
    const pair = JSON.parse(status) as HubPairStatus;
    if (pair.id !== id || hubOrigin(pair.home) !== pair.home || hubOrigin(pair.office) !== pair.office ||
      pair.home === pair.office) return null;
    const peer = pair.node === 'home' && pair.home === current ? pair.office :
      pair.node === 'office' && pair.office === current ? pair.home : '';
    const target = url.URL.parseURL(value);
    if (!trustedNavigation(value, peer) || target.pathname !== '/' || !/^#hub-pair=[A-Za-z0-9_-]{80,2048}$/.test(target.hash)) {
      return null;
    }
    return { origin: peer, path: target.pathname + target.search + target.hash };
  } catch (_) {
    return null;
  }
}

export function parsePair(value: string): PairLink | null {
  try {
    const parsed = url.URL.parseURL(value.trim());
    if (parsed.protocol === 'https:') {
      const prefix = '#pair=';
      if (parsed.username || parsed.password || parsed.pathname !== '/' || parsed.search ||
        !parsed.hash.startsWith(prefix)) {
        return null;
      }
      const origin = hubOrigin(parsed.origin);
      const code = parsed.hash.slice(prefix.length);
      return origin && secret.test(code) ? { origin, code } : null;
    }
    if (parsed.protocol !== 'agenttether:' || parsed.hostname !== 'link' || parsed.username || parsed.password ||
      parsed.port || parsed.hash || (parsed.pathname && parsed.pathname !== '/')) {
      return null;
    }
    const origin = hubOrigin(parsed.searchParams.get('h') ?? '');
    const code = parsed.searchParams.get('c') ?? '';
    if (!origin || !secret.test(code) || parsed.searchParams.getAll('h').length !== 1 ||
      parsed.searchParams.getAll('c').length !== 1) {
      return null;
    }
    return { origin, code };
  } catch (_) {
    return null;
  }
}

export function notificationPath(session: string, approval: string): string {
  if (!(((session.startsWith('t-') || session.startsWith('w-')) && task.test(session.slice(2))) ||
    (session.startsWith('s-') && secret.test(session.slice(2))))) {
    return '';
  }
  return '/?session=' + encodeURIComponent(session) +
    (task.test(approval) ? '&approval=' + encodeURIComponent(approval) : '');
}

export interface HubBookmark {
  origin: string;
  name: string;
  role: string;
}

// Only retain display data. Cookies, pairing secrets and reply scopes belong to the site.
export function readBookmarks(raw: string): HubBookmark[] {
  const result: HubBookmark[] = [];
  try {
    const items = JSON.parse(raw) as HubBookmark[];
    if (!Array.isArray(items)) return result;
    for (const item of items) {
      if (!item || typeof item.origin !== 'string' || !item.origin || hubOrigin(item.origin) !== item.origin ||
        result.some((h: HubBookmark) => h.origin === item.origin)) continue;
      const name = typeof item.name === 'string' ? item.name.trim().slice(0, 64) : '';
      const role = typeof item.role === 'string' ? item.role.trim().slice(0, 64) : '';
      result.push({ origin: item.origin, name, role });
    }
  } catch (_) {}
  return result;
}

export function hubDestination(value: string, current: string): PairLink | null {
  const origin = hubOrigin(value);
  const link: PairLink | null = origin ? { origin, code: '' } : parsePair(value);
  if (!link) return null;
  // Cookies are not isolated by port.
  if (current && current !== link.origin &&
    url.URL.parseURL(current).hostname === url.URL.parseURL(link.origin).hostname) return null;
  return link;
}
