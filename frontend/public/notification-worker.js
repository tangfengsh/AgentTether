const taskID = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/;
const sessionKey = /^s-[A-Za-z0-9_-]{43}$/;
function parseRoute(message) {
  const id = message?.sessionId;
  if (typeof id !== "string" || !(sessionKey.test(id) || (id.startsWith("t-") && taskID.test(id.slice(2))))) return null;
  const approval = message?.approvalId;
  return { sessionId: id, ...(typeof approval === "string" && taskID.test(approval) ? { approvalId: approval } : {}) };
}

self.addEventListener("push", (event) => {
  let payload;
  try { payload = event.data?.json(); } catch { return; }
  const route = parseRoute(payload?.data);
  if (!route) return;
  event.waitUntil(self.registration.showNotification("AgentTether", {
    body: typeof payload.body === "string" ? payload.body.slice(0, 120) : "会话有新进展",
    icon: "/icon.svg",
    data: route,
    tag: route.approvalId ?? route.sessionId,
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const route = parseRoute(event.notification.data);
  if (!route) return;
  event.waitUntil((async () => {
    const url = new URL("/", self.location.origin);
    url.searchParams.set("session", route.sessionId);
    if (route.approvalId) url.searchParams.set("approval", route.approvalId);
    const windows = await clients.matchAll({ type: "window", includeUncontrolled: true });
    const match = windows.find((client) => new URL(client.url).origin === url.origin && new URL(client.url).pathname === "/");
    if (match) {
      try {
        match.postMessage({ type: "agenttether-notification", data: route });
        await match.focus().catch(() => {});
        return;
      } catch { /* Open the route if the window closed during delivery. */ }
    }
    await clients.openWindow(url.href);
  })());
});

const launcherCache = "agenttether-hub-pair-launcher-v1";
const launcherKey = new URL("/", self.location.origin).href;
const staticLauncherAsset = (url) => url.origin === self.location.origin && (
  url.pathname.startsWith("/_expo/static/") ||
  ["/app.css", "/appearance.js", "/icon.svg", "/manifest.webmanifest"].includes(url.pathname)
);

self.addEventListener("message", (event) => {
  if (event.data?.type !== "agenttether-cache-hub-pair") return;
  event.waitUntil((async () => {
    const response = await fetch(launcherKey, { credentials: "omit", cache: "reload" });
    if (!response.ok) return;
    const html = await response.clone().text();
    const urls = new Set();
    for (const match of html.matchAll(/(?:src|href)="([^"#]+)"/g)) {
      const url = new URL(match[1], launcherKey);
      if (staticLauncherAsset(url)) urls.add(url.href);
    }
    if (![...urls].some((url) => url.includes("/_expo/static/") && url.endsWith(".js"))) return;
    const cache = await caches.open(launcherCache);
    // The Expo bundle is content-addressed. Updating the offline launcher
    // must not download it again every time a paired client reconnects.
    const refresh = [];
    for (const url of urls) {
      const immutable = new URL(url).pathname.startsWith("/_expo/static/");
      if (immutable && await cache.match(url)) continue;
      // On first pairing the browser just loaded this content hash. Reuse
      // its HTTP cache when filling the separate offline launcher cache.
      refresh.push(new Request(url, { credentials: "omit", cache: immutable ? "force-cache" : "reload" }));
    }
    await cache.addAll(refresh);
    await cache.put(launcherKey, response);
    for (const request of await cache.keys()) {
      if (request.url !== launcherKey && !urls.has(request.url)) await cache.delete(request);
    }
    await clients.claim();
  })().catch(() => {}));
});

self.addEventListener("fetch", (event) => {
  if (event.request.method !== "GET") return;
  const url = new URL(event.request.url);
  if (url.origin !== self.location.origin) return;
  const navigation = event.request.mode === "navigate" && url.pathname === "/";
  if (!navigation && !staticLauncherAsset(url)) return;
  event.respondWith((async () => {
    const cached = await caches.match(navigation ? launcherKey : event.request, { cacheName: launcherCache });
    if (!cached) return fetch(event.request);
    if (!navigation) return cached;
    const request = new AbortController();
    const timeout = setTimeout(() => request.abort(), 2600);
    try {
      const response = await fetch(event.request, { signal: request.signal });
      return response.ok ? response : cached;
    } catch { return cached; }
    finally { clearTimeout(timeout); }
  })());
});
