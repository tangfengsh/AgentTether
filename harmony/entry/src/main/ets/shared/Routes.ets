import { url } from '@kit.ArkTS';

export interface PairLink {
  origin: string;
  code: string;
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
