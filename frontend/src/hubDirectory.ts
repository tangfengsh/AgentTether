import { Platform } from "react-native";
import { apiFor, APIError, type Connection, type Profile } from "./api";
import { migrateNotificationPreference, readClientPreference, writeClientPreference } from "./platform";
import { hubOrigin, isSecret } from "./links";
import { loadPairedNativeHub, peerOrigin, trustedHubPair } from "./hubPair";
import { hubList } from "./feedRows";

export type SavedHub = { origin: string; name?: string; scope?: string; pair?: string; role?: string };

// Browsers have one login per origin. Native clients can keep multiple
// accounts, including different users on opposite nodes of the same pair.
export function directoryEntries(origin: string, profile: Profile, saved: SavedHub[]) {
  const pair = trustedHubPair(profile.hubPair);
  const peer = pair && peerOrigin(pair, origin);
  const current = saved.find(h => profile.replyScope ? h.scope === profile.replyScope : h.origin === origin);
  const role = profile.member?.Name ?? "所有者";
  const others = saved.filter((h) => {
    if (h.origin === origin) return Platform.OS !== "web" && !!h.scope;
    if (h.origin !== peer) return true;
    // A standby address can also hold a separate shared login. Compare
    // identity before folding the route, even in a desktop WebView.
    if (h.scope) return h.scope !== profile.replyScope;
    return !!h.role && h.role !== role;
  });
  return hubList({ ...current, origin, scope: profile.replyScope, role }, others);
}

const indexKey = "agenttether.hubs.v2";
const slot = (scope: string) => "agenttether.login." + scope;
export async function hubs(): Promise<SavedHub[]> {
  const value = JSON.parse((await readClientPreference(indexKey)) || "[]");
  if (!Array.isArray(value)) throw Error("Hub 列表不可用");
  return value.filter((h) => {
    try {
      return hubOrigin(h.origin) === h.origin && (!h.scope || isSecret(h.scope));
    } catch {
      return false;
    }
  });
}
let tail = Promise.resolve();
export function changeHubs(change: (items: SavedHub[]) => Promise<SavedHub[]>) {
  const result = tail.then(async () => {
    const items = await change(await hubs());
    await writeClientPreference(indexKey, JSON.stringify(items));
  });
  tail = result.catch(() => {});
  return result;
}
export async function rememberHub(connection: Connection, profile: Profile) {
  const scope = profile.replyScope;
  const pair = trustedHubPair(profile.hubPair);
  if (!scope || !isSecret(scope)) return;
  await changeHubs(async (items) => {
    const origin = connection.origin;
    // A second native invitation on the same server must not discard an
    // existing owner login. The two nodes of one login share a reply scope.
    const i = items.findIndex((h) => h.scope === scope || (Platform.OS === "web" && h.origin === origin));
    const item = { ...items[i], origin, scope, pair: pair?.id, role: profile.member?.Name ?? "所有者" };
    if (Platform.OS !== "web" && connection.token) {
      if (!items.length && !profile.member) await migrateNotificationPreference(scope);
      await writeClientPreference(slot(scope), JSON.stringify({ ...connection, hubPair: pair }));
    }
    if (i < 0) items.push(item);
    else items[i] = item;
    return items;
  });
}
export async function forgetHub(origin: string, scope?: string) {
  await changeHubs(async (items) => {
    const found = items.find((h) => (scope ? h.scope === scope : h.origin === origin));
    if (Platform.OS !== "web" && found?.scope) await writeClientPreference(slot(found.scope), "");
    return items.filter((h) => h !== found);
  });
}
export async function connectSavedHub(hub: SavedHub, signal: AbortSignal) {
  const login = await storedLogin(hub);
  const selected = login.hubPair ? await loadPairedNativeHub(login, signal, true) :
    { connection: login, profile: await apiFor(login).me(signal) };
  if (selected.profile.replyScope !== hub.scope) throw new APIError(401, "请重新连接");
  return selected;
}

export async function storedLogin(h: SavedHub): Promise<Connection> {
  if (Platform.OS === "web" || !h.scope) throw Error("请重新配对");
  const v = JSON.parse((await readClientPreference(slot(h.scope))) || "null");
  if (!v || v.origin !== h.origin || !isSecret(v.token)) throw Error("请重新配对");
  return { origin: hubOrigin(v.origin), token: v.token, hubPair: trustedHubPair(v.hubPair), storageOrigin: v.storageOrigin };
}
