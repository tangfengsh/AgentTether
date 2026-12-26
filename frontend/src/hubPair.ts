import { APIError, apiFor, type Connection, type HubPair, type Profile } from "./api";
import { hubOrigin, isSecret } from "./links";
import { requestHTTPS } from "./transport";
import { probeHubs } from "./hubProbes";

export function trustedHubPair(value?: HubPair): HubPair | undefined {
  if (!value || !isSecret(value.id) || !["home", "office"].includes(value.node)) return undefined;
  try {
    if (hubOrigin(value.home) !== value.home || hubOrigin(value.office) !== value.office || value.home === value.office) return undefined;
    return { id: value.id, home: value.home, office: value.office, node: value.node, browserReady: value.browserReady === true };
  } catch { return undefined; }
}

export function peerOrigin(pair: HubPair, origin: string) {
  return origin === pair.home ? pair.office : origin === pair.office ? pair.home : undefined;
}

function probeSignal(parent?: AbortSignal, timeout = 2200) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (parent?.aborted) abort();
  parent?.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(abort, timeout);
  return { signal: controller.signal, stop: () => { clearTimeout(timer); parent?.removeEventListener("abort", abort); } };
}

async function probeBrowserHub(origin: string, pair: HubPair, signal?: AbortSignal, timeout?: number, requireSync = false) {
  const probe = probeSignal(signal, timeout);
  try {
    const response = await requestHTTPS(origin + "/v1/app/hub-pair/status", {
      signal: probe.signal, credentials: "omit", cache: "no-store", redirect: "error",
    });
    if (!response.ok) return response.status === 408 || response.status === 429 || response.status >= 500 ? "unavailable" : "rejected";
    const data = await response.json();
    if (requireSync && (!Number.isFinite(data.lastSyncAt) || Math.abs(Date.now() - data.lastSyncAt) > 30_000)) return "unavailable";
    const value = trustedHubPair(data);
    return value?.id === pair.id && value.home === pair.home && value.office === pair.office && value[value.node] === origin
      ? "ready" : "rejected";
  } catch { return "unavailable"; }
  finally { probe.stop(); }
}

export async function browserHubReady(origin: string, pair: HubPair, signal?: AbortSignal, timeout?: number, requireSync = false) {
  return await probeBrowserHub(origin, pair, signal, timeout, requireSync) === "ready";
}

export async function waitForBrowserHub(origin: string, pair: HubPair) {
  const first = await probeBrowserHub(origin, pair, undefined, 32_000);
  if (first !== "unavailable") return first === "ready";
  await new Promise<void>((resolve) => setTimeout(resolve, 600));
  return browserHubReady(origin, pair, undefined, 8_000);
}

export async function loadPairedNativeHub(connection: Connection, signal?: AbortSignal, preferCurrent = false): Promise<{ connection: Connection; profile: Profile }> {
  const pair = trustedHubPair(connection.hubPair);
  if (!pair || !connection.token) throw new Error("Hub 配对尚未就绪");
  const origins = new Set(preferCurrent ? [connection.origin, pair.home, pair.office] : [pair.home, pair.office, connection.origin]);
  return probeHubs([...origins], async (origin, pending) => {
    const candidate = { ...connection, origin, storageOrigin: connection.storageOrigin ?? connection.origin };
    const probe = probeSignal(pending);
    try {
      const profile = await apiFor(candidate).me(probe.signal);
      const verified = trustedHubPair(profile.hubPair);
      if (verified?.id !== pair.id || verified.home !== pair.home || verified.office !== pair.office) {
        throw new Error("Hub 与已保存的双 Hub 配对不符");
      }
      return { connection: { ...candidate, hubPair: verified }, profile };
    } finally { probe.stop(); }
  }, errors => {
    // Never erase a login because a stale standby rejected it while the
    // primary is unreachable. Both must agree that it has expired.
    const refused = (error: unknown) => error instanceof APIError && error.status === 401;
    if (errors.every(refused)) return new APIError(401, "登录已过期，请重新连接");
    return errors.find(error => !refused(error)) ?? new Error("两个 Hub 暂时无法连接");
  },signal);
}
