import type { Approval, Device, Session } from "./api";
import type { SavedHub } from "./hubDirectory";

export type HubSnapshot = {
  hub: SavedHub;
  devices: Device[];
  sessions: Session[];
  approvals: Approval[];
  checked: number;
  elapsed?: number;
  origin?: string;
  error?: string;
};
export type FeedRow = { hub: SavedHub; device: string; sessionId: string; session?: Session; approval?: Approval; key: string };

export function hubList(current: SavedHub, saved: SavedHub[]) {
  // Login scopes are distinct even for two users on the same Hub. A paired
  // primary and standby share a scope and must only be queried once.
  const seen = new Set<string>();
  const all = [current, ...saved];
  const loggedIn = new Set(all.filter((h) => h.scope).map((h) => h.origin));
  return all.filter((h) => {
    if (!h.scope && loggedIn.has(h.origin)) return false;
    const key = h.scope || h.origin;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

export function feedRows(sources: HubSnapshot[]) {
  const result: FeedRow[] = [];
  const seen = new Set<string>();
  for (const source of sources) {
    if (source.error) continue;
    const { hub, sessions, devices, approvals } = source;
    const bySession = new Map(sessions.map((s) => [s.id, s]));
    const pending = new Set(approvals.map((a) => a.sessionId));
    function add(sessionId: string, deviceId: string, approval?: Approval) {
      const device = devices.find((d) => d.id === deviceId);
      const key = JSON.stringify([hub.scope || hub.origin, sessionId, approval?.id]);
      if (device?.revoked || seen.has(key)) return;
      seen.add(key);
      result.push({ hub, sessionId, device: device?.name ?? deviceId, approval, session: bySession.get(sessionId), key });
    }
    for (const a of approvals) add(a.sessionId, a.deviceId, a);
    for (const s of sessions) if (!pending.has(s.id)) add(s.id, s.deviceId);
  }
  const rank = (r: FeedRow) => (r.approval ? 0 : r.session?.status === "running" ? 1 : 2);
  return result.sort((a, b) => rank(a) - rank(b) || (b.session?.updatedAt ?? 0) - (a.session?.updatedAt ?? 0));
}
