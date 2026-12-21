export type SessionRoute = { hubScope?: string; sessionId: string; approvalId?: string };
export type PairLink = { origin: string; code: string };

const id = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/;
const secret = /^[A-Za-z0-9_-]{43}$/;

export const defaultSpaceId = "default";
export const allSpacesId = "all";

export function validSpaceId(value: string | null | undefined): value is string {
  return value === defaultSpaceId || (typeof value === "string" && value.startsWith("space-") && id.test(value));
}

export function validSpaceViewId(value: string | null | undefined): value is string {
  return value === allSpacesId || validSpaceId(value);
}

export function hubOrigin(raw: string): string {
  const url = new URL(raw.trim());
  if (url.protocol !== "https:" || !url.hostname || url.username || url.password || url.pathname !== "/" || url.search || url.hash) {
    throw new Error("Hub 地址必须是 HTTPS 地址，且不能包含路径或凭据");
  }
  return url.origin;
}

export function isSecret(raw: string): boolean {
  return secret.test(raw);
}

export function pairURL(link: PairLink): string {
  return `agenttether://link?h=${encodeURIComponent(hubOrigin(link.origin))}&c=${encodeURIComponent(link.code)}`;
}

export function webPairURL(link: PairLink): string {
  if (!isSecret(link.code)) throw new Error("二维码缺少有效的连接码");
  const url = new URL("/", hubOrigin(link.origin));
  url.hash = "pair=" + encodeURIComponent(link.code);
  return url.href;
}

export function desktopPairCode(raw: string, origin: string): string | null {
  try {
    const url = new URL(raw.trim());
    if (url.protocol !== "https:" || url.origin !== origin || url.username || url.password || url.pathname !== "/" || url.search) return null;
    const codes = new URLSearchParams(url.hash.slice(1)).getAll("pair");
    const [code] = codes;
    return codes.length === 1 && code && isSecret(code) ? code : null;
  } catch {
    return null;
  }
}

export function parsePairURL(raw: string): PairLink {
  const url = new URL(raw.trim());
  if (url.protocol !== "agenttether:" || url.hostname !== "link" || url.port || url.username || url.password ||
    url.hash || (url.pathname && url.pathname !== "/")) {
    throw new Error("请使用 AgentTether 连接二维码");
  }
  const origin = url.searchParams.get("h") ?? "";
  const code = url.searchParams.get("c") ?? "";
  if (!isSecret(code) || url.searchParams.getAll("h").length !== 1 || url.searchParams.getAll("c").length !== 1) {
    throw new Error("二维码缺少有效的连接码");
  }
  return { origin: hubOrigin(origin), code };
}

export function sessionRoute(data: unknown): SessionRoute | null {
  if (typeof data !== "object" || data === null || !("sessionId" in data)) return null;
  const s = data.sessionId;
  if (typeof s !== "string" || !((s.startsWith("t-") || s.startsWith("w-")) && id.test(s.slice(2)) || s.startsWith("s-") && secret.test(s.slice(2)))) {
    return null;
  }
  const approval = "approvalId" in data ? data.approvalId : undefined;
  const hubScope = "hubScope" in data ? data.hubScope : undefined;
  if (hubScope !== undefined && (typeof hubScope !== "string" || !isSecret(hubScope))) return null;
  return { sessionId: s, ...(hubScope ? {hubScope} : {}), ...(typeof approval === "string" && id.test(approval) ? { approvalId: approval } : {}) };
}

export function routeQuery(route: SessionRoute): string {
  const query = new URLSearchParams({ session: route.sessionId });
  if (route.approvalId) query.set("approval", route.approvalId);
  return `?${query.toString()}`;
}
