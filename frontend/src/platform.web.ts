import type { Connection, HubPair, Profile, Provider, Registration } from "./api";
import { peerOrigin, trustedHubPair } from "./hubPair";
import { hubOrigin, isSecret, routeQuery, sessionRoute, validSpaceViewId, type SessionRoute } from "./links";

declare global {
  interface Window {
    AgentTetherHarmony?: { requestNotifications(): void; openAppSettings?(): void; openHubDirectory?(): void; switchPairedHub?(url: string, pairID: string): Promise<boolean> };
    AgentTetherHarmonyVersion?: string;
    AgentTetherShellAppearance?: unknown;
    AgentTetherDesktopVersion?: string;
    AgentTetherVoiceTyping?: boolean;
    AgentTetherDesktopNotifications?: boolean;
    chrome?: { webview?: {
      postMessage(message: unknown): void;
      addEventListener(type: "message", listener: (event: MessageEvent) => void): void;
      removeEventListener(type: "message", listener: (event: MessageEvent) => void): void;
    } };
  }
}

const notificationPreference = "agenttether.notifications.v1";
const browserHubPairKey = "agenttether.hub-pair.v1";
const browserSpaceHint = "agenttether.space-hint.v1";
let selectedBrowserSpace: string | undefined;
export const client = "web" as const;
export function harmonySettings() {
  return typeof window.AgentTetherHarmony?.openAppSettings === "function"
    ? () => window.AgentTetherHarmony?.openAppSettings?.() : undefined;
}
export function harmonyShell() {
  // Both shells inject appearance before the page loads. Harmony's proxy
  // can arrive later, so keep the fallback only outside the desktop shell.
  return !!window.AgentTetherHarmony ||
    (!!window.AgentTetherShellAppearance && !window.AgentTetherDesktopVersion && !window.chrome?.webview);
}
export function canSwitchBrowserHub() {
  return !harmonyShell() || typeof window.AgentTetherHarmony?.switchPairedHub === "function";
}
export const windowsDesktop = new URLSearchParams(window.location.search).get("desktop") === "windows" || !!window.chrome?.webview;

export function rememberDesktopHubPair(kind: "pair" | "ready", pair: HubPair) {
  window.chrome?.webview?.postMessage({ kind, id: pair.id, home: pair.home, office: pair.office });
}

export async function readClientPreference(key: string) {
  return localStorage.getItem(key);
}

export async function writeClientPreference(key: string, value: string) {
  localStorage.setItem(key, value);
  if (key === "agenttether.hubs.v2") window.dispatchEvent(new Event("agenttether-hubs-changed"));
}

export function browserSpace() {
  if (selectedBrowserSpace) return selectedBrowserSpace;
  const space = new URLSearchParams(window.location.search).get("space");
  return validSpaceViewId(space) ? space : undefined;
}

export function updateBrowserSpace(space?: string) {
  selectedBrowserSpace = space;
  try {
    if (space) localStorage.setItem(browserSpaceHint, space);
    else localStorage.removeItem(browserSpaceHint);
  } catch { /* The current page still carries the selection. */ }
  const url = new URL(window.location.href);
  if (space) url.searchParams.set("space", space);
  else url.searchParams.delete("space");
  window.history.replaceState(window.history.state, "", url.href);
}

function browserRoute(route: SessionRoute | null, origin = window.location.origin) {
  const url = new URL(route ? routeQuery(route) : "/", origin);
  if (windowsDesktop) url.searchParams.set("desktop", "windows");
  if (url.origin === window.location.origin && preferCurrentBrowserHub()) url.searchParams.set("hub", "stay");
  const space = browserSpace();
  if (space) url.searchParams.set("space", space);
  return url;
}
export async function readConnection(): Promise<Connection> {
  const origin = hubOrigin(window.location.origin);
  try {
    const pair = trustedHubPair(JSON.parse(localStorage.getItem(browserHubPairKey) ?? "null"));
    if (pair && peerOrigin(pair, origin)) return { origin, hubPair: pair };
  } catch { /* This browser may block durable site settings. */ }
  return { origin };
}
export async function saveConnection(connection: Connection | null) {
  if (connection) return;
  try { localStorage.removeItem(browserHubPairKey); } catch { /* Optional offline launcher. */ }
}

export async function cacheHubPairLauncher(pair: HubPair) {
  if (!peerOrigin(pair, window.location.origin)) return;
  localStorage.setItem(browserHubPairKey, JSON.stringify(pair));
  if ("serviceWorker" in navigator && window.isSecureContext) {
    await navigator.serviceWorker.register("/notification-worker.js");
    const registration = await navigator.serviceWorker.ready;
    registration.active?.postMessage({ type: "agenttether-cache-hub-pair" });
  }
}

export function listenBrowserHandoff(receive: (code: string) => void) {
  const accept = () => {
    const url = new URL(window.location.href);
    const code = new URLSearchParams(url.hash.slice(1)).get("hub-pair") ?? "";
    if (!code) return;
    window.history.replaceState(window.history.state, "", url.pathname + url.search);
    if (/^[A-Za-z0-9_-]{80,2048}$/.test(code)) receive(code);
  };
  window.addEventListener("hashchange", accept);
  accept();
  return () => window.removeEventListener("hashchange", accept);
}

export function preferCurrentBrowserHub() {
  return new URLSearchParams(window.location.search).get("hub") === "stay";
}

function hubPairURL(origin: string, route: SessionRoute | null, code?: string, stay = false) {
  const url = browserRoute(route, hubOrigin(origin));
  if (!url.searchParams.has("space")) {
    try {
      const hint = localStorage.getItem(browserSpaceHint);
      if (validSpaceViewId(hint)) url.searchParams.set("space", hint);
    } catch { /* Login and the replica are tried as usual. */ }
  }
  if (code) url.hash = new URLSearchParams({ "hub-pair": code }).toString();
  if (stay) url.searchParams.set("hub", "stay");
  return url.href;
}

export function navigateHubPair(origin: string, route: SessionRoute | null, code?: string, stay = false) {
  const target = hubPairURL(origin, route, code, stay);
  if (code) window.location.assign(target);
  else window.location.replace(target);
}

export async function switchBrowserHub(origin: string, route: SessionRoute | null, code: string, pairID: string) {
  if (!harmonyShell()) {
    navigateHubPair(origin, route, code, true);
    return true;
  }
  return await window.AgentTetherHarmony?.switchPairedHub?.(hubPairURL(origin, route, code, true), pairID) === true;
}

function readWebPair(): string | null {
  const url = new URL(window.location.href);
  const fragment = new URLSearchParams(url.hash.slice(1));
  const pending = fragment.get("pair") ?? "";
  if (!pending) return null;
  url.hash = "";
  window.history.replaceState(window.history.state, "", url.pathname + url.search);
  return isSecret(pending) ? pending : null;
}

export function listenWebPair(receive: (code: string) => void) {
  const accept = () => {
    const code = readWebPair();
    if (code) receive(code);
  };
  window.addEventListener("hashchange", accept);
  accept();
  return () => window.removeEventListener("hashchange", accept);
}

export function initialRoute(): SessionRoute | null {
  const params = new URLSearchParams(window.location.search);
  return sessionRoute({ sessionId: params.get("session"), approvalId: params.get("approval") });
}

export function prepareRoute() {
  const route = initialRoute();
  if (route && !window.history.state?.agenttetherSession) {
    // A notification or a shared URL can open the detail directly.
    window.history.replaceState(null, "", browserRoute(null));
    window.history.pushState({ agenttetherSession: true }, "", browserRoute(route));
  }
}

export function openRoute(route: SessionRoute) {
  const url = browserRoute(route);
  if (window.history.state?.agenttetherSession) {
    window.history.replaceState(window.history.state, "", url);
    return;
  }
  window.history.pushState({ agenttetherSession: true }, "", url);
}

export function closeRoute(): boolean {
  if (window.history.state?.agenttetherSession) {
    window.history.back();
    return false;
  }
  replaceRoute(null);
  return true;
}

export function replaceRoute(route: SessionRoute | null) {
  window.history.replaceState(null, "", browserRoute(route));
}

export function listenRoutes(receive: (route: SessionRoute | null) => void) {
  const update = () => receive(initialRoute());
  window.addEventListener("popstate", update);
  return () => window.removeEventListener("popstate", update);
}

export async function copyText(text: string) {
  await navigator.clipboard.writeText(text);
}

export function suppressHomeSwipe() {
  const root = document.documentElement;
  root.setAttribute("data-agenttether-home", "");
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent) ||
    (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
  const suppressEdgeSwipe = (event: TouchEvent) => {
    if (!event.cancelable || event.touches.length !== 1) return;
    if (event.target instanceof Element &&
      event.target.closest("button, a, input, textarea, select, [role=button], [contenteditable=true]")) return;
    const touch = event.touches.item(0);
    if (!touch) return;
    const x = touch.clientX;
    const edge = 18;
    // On iOS, Safari may start navigation before dispatching any touchmove.
    if (x < edge || x > root.clientWidth - edge) event.preventDefault();
  };
  if (ios) document.addEventListener("touchstart", suppressEdgeSwipe, { passive: false });
  return () => {
    root.removeAttribute("data-agenttether-home");
    if (ios) document.removeEventListener("touchstart", suppressEdgeSwipe);
  };
}

export function listenPairLinks(_receive: (url: string) => void) { return () => {}; }

export function listenNotifications(receive: (route: SessionRoute) => void) {
  const serviceWorker = navigator.serviceWorker;
  const desktop = windowsDesktop ? window.chrome?.webview : undefined;
  const deliver = (event: MessageEvent) => {
    if (event.data?.type !== "agenttether-notification") return;
    const route = sessionRoute(event.data.data);
    if (route) receive(route);
  };
  const openDesktop = (event: MessageEvent) => {
    if (event.data?.kind !== "desktop-notification-open") return;
    const route = sessionRoute(event.data);
    if (route) receive(route);
  };
  serviceWorker?.addEventListener("message", deliver);
  desktop?.addEventListener("message", openDesktop);
  return () => {
    serviceWorker?.removeEventListener("message", deliver);
    desktop?.removeEventListener("message", openDesktop);
  };
}

export function activeState() { return document.visibilityState === "visible"; }
export function listenActivity(receive: (active: boolean) => void) {
  const change = () => receive(activeState());
  const viewport = window.visualViewport;
  // WebKit can keep the layout viewport tall when the keyboard shrinks
  // the visual viewport. Keep the composer within what the user can see.
  const resize = () => {
    if (viewport && viewport.scale === 1) {
      document.documentElement.style.setProperty("--agenttether-viewport-height", `${viewport.height}px`);
    } else {
      document.documentElement.style.removeProperty("--agenttether-viewport-height");
    }
  };
  resize();
  document.addEventListener("visibilitychange", change);
  viewport?.addEventListener("resize", resize);
  return () => {
    document.removeEventListener("visibilitychange", change);
    viewport?.removeEventListener("resize", resize);
    document.documentElement.style.removeProperty("--agenttether-viewport-height");
  };
}

export function supportedProvider(profile: Profile): Provider | null {
  if (windowsDesktop) return null;
  if (harmonyShell()) {
    return profile.pushProviders.includes("harmony") && window.AgentTetherHarmony ? "harmony" : null;
  }
  return profile.pushProviders.includes("web") && profile.webPushKey && browserPushAvailable() ? "web" : null;
}

function browserPushAvailable() {
  return window.isSecureContext && "Notification" in window && "PushManager" in window && "serviceWorker" in navigator;
}

export function notificationUnavailable(profile: Profile) {
  if (windowsDesktop) return "升级桌面版后可开启系统通知";
  if (harmonyShell()) {
    if (!profile.pushProviders.includes("harmony")) return "Hub 尚未启用鸿蒙通知";
    return "鸿蒙 App 的通知接口暂不可用";
  }
  if (!profile.pushProviders.includes("web") || !profile.webPushKey) return "Hub 尚未启用浏览器推送";
  return "当前浏览器环境不支持 Web Push";
}

function harmonyRegistration(): Promise<Registration> {
  return new Promise((resolve, reject) => {
    const cleanup = () => {
      window.removeEventListener("agenttether-harmony-push", complete);
      clearTimeout(timer);
    };
    const complete = (event: Event) => {
      cleanup();
      const value = (event as CustomEvent<{ token?: string; error?: string }>).detail;
      if (typeof value?.token === "string" && value.token) resolve({ provider: "harmony", address: value.token });
      else reject(new Error(value?.error || "鸿蒙推送授权失败"));
    };
    const timer = setTimeout(() => { cleanup(); reject(new Error("等待鸿蒙通知授权超时")); }, 30_000);
    window.addEventListener("agenttether-harmony-push", complete);
    try { window.AgentTetherHarmony?.requestNotifications(); }
    catch { cleanup(); reject(new Error("无法打开鸿蒙通知授权")); }
  });
}

function applicationServerKey(encoded: string): ArrayBuffer {
  const raw = atob(encoded.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - encoded.length % 4) % 4));
  const decoded = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) decoded[i] = raw.charCodeAt(i);
  return decoded.buffer;
}

export async function notificationRegistration(profile: Profile): Promise<Registration> {
  if (supportedProvider(profile) === "harmony") return harmonyRegistration();
  if (!profile.webPushKey || supportedProvider(profile) !== "web") throw new Error("当前浏览器或 Hub 未启用 Web Push");
  const permission = await Notification.requestPermission();
  if (permission !== "granted") throw new Error("通知权限未开启，请在浏览器设置中允许");
  await navigator.serviceWorker.register("/notification-worker.js");
  const worker = await navigator.serviceWorker.ready;
  const key = applicationServerKey(profile.webPushKey);
  let subscription = await worker.pushManager.getSubscription();
  if (subscription && new Uint8Array(subscription.options.applicationServerKey ?? new ArrayBuffer(0)).join() !== new Uint8Array(key).join()) {
    await subscription.unsubscribe();
    subscription = null;
  }
  subscription ??= await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  const data = subscription.toJSON();
  if (!data.endpoint || !data.keys?.p256dh || !data.keys.auth) throw new Error("浏览器返回的推送订阅无效");
  return { provider: "web", address: data.endpoint, key: data.keys.p256dh, auth: data.keys.auth };
}

export async function migrateNotificationPreference(_scope: string) {}

export async function readNotificationPreference(_scope?: string) {
  try { return localStorage.getItem(notificationPreference) === "1"; } catch { return false; }
}

export async function saveNotificationPreference(enabled: boolean, _scope?: string) {
  try {
    if (enabled) localStorage.setItem(notificationPreference, "1");
    else localStorage.removeItem(notificationPreference);
  } catch { /* Storage may be restricted in a private session. */ }
}
