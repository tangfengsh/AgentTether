import { APIError, apiFor, type API } from "./api";
import { connectSavedHub, type SavedHub } from "./hubDirectory";
import { timedRequest } from "./requestTimeout";
import type { HubSnapshot } from "./feedRows";

async function savedClient(hub: SavedHub, signal: AbortSignal) {
  const { connection, profile } = await connectSavedHub(hub, signal);
  if (profile.member && !profile.memberWorkspace) throw new APIError(403, "请重新连接");
  return apiFor(connection, profile.member);
}

// A bad login or slow network on one Hub cannot delay the other Hubs.
export function readHubSnapshot(hub: SavedHub, signal: AbortSignal, current?: API): Promise<HubSnapshot> {
  const start = Date.now();
  return timedRequest(signal, 10500, async (request) => {
    const client = current ?? (await savedClient(hub, request));
    const [page, approvals, devices] = await Promise.all([
      client.history({}, undefined, request, 40),
      client.approvals(undefined, request),
      client.devices(undefined, request),
    ]);
    return {
      hub,
      sessions: page.items,
      approvals,
      devices,
      checked: Date.now(),
      elapsed: Date.now() - start,
      origin: client.origin,
    };
  });
}
