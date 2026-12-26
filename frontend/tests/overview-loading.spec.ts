import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { defaultSpaceId } from "../src/links";

const sections = { devices: "设备", sessions: "最近会话", approvals: "待审批" } as const;
type Section = keyof typeof sections;

async function dashboard(page: Page, blocked: Set<Section>, live = false, deepLink = false, output = "示例回复") {
  const origin = "https://overview.example.test";
  const calls = { devices: 0, sessions: 0, approvals: 0, summaries: 0, acceptances: 0 };
  const session = { id: "s-" + "c".repeat(43), deviceId: "desktop", projectId: "project", source: "manual",
    reference: "example", title: "示例会话", status: "idle", updatedAt: Date.now(), online: true };
  const replies = {
    devices: [{ id: session.deviceId, name: "示例电脑", platform: "windows", online: true, revoked: false, projects: [] }],
    sessions: [session],
    approvals: [{ id: "approval-example", deviceId: session.deviceId, projectId: session.projectId, sessionId: session.id,
      source: "manual", canApprove: true, remoteDecision: false, expiresAt: Date.now() + 240_000 }],
  };
  await page.clock.install();
  await page.route(origin + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    const endpoint = pathname.slice("/v1/app/".length);
    if (pathname.startsWith("/v1/app/") && Object.hasOwn(sections, endpoint)) {
      const section = endpoint as Section;
      calls[section]++;
      if (blocked.has(section)) return; // Leave this fetch pending until its own deadline aborts it.
      return route.fulfill({ json: replies[section] });
    }
    if (endpoint === "workflow-acceptances") {
      calls.acceptances++;
      return route.fulfill({ json: [] });
    }
    if (endpoint === "sessions/" + session.id) {
      calls.summaries++;
      return route.fulfill({ json: session });
    }
    if (endpoint === "sessions/" + session.id + "/timeline") {
      return route.fulfill({ json: { events: [{ seq: 1, kind: "output", text: output }], through: 1 } });
    }
    if (pathname === "/v1/app/live-ticket") return route.fulfill({ json: { ticket: "test" } });
    if (pathname === "/v1/app/me") return route.fulfill({ json: { client: "web", pushProviders: [], workflowAcceptance: true, persistentLive: live } });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false,
    } });
    if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(deepLink ? origin + "/?session=" + session.id : origin);
  return calls;
}

for (const slow of Object.keys(sections) as Section[]) {
  test(`首页单独重试超时的${sections[slow]}`, async ({ page }) => {
    const blocked = new Set([slow]);
    const calls = await dashboard(page, blocked);
    const tab = (name: string) => page.getByRole("button", { name, exact: true });
    const session = tab("打开会话 示例会话");
    const device = page.getByText("示例电脑", { exact: true });
    const approval = tab("待审批 1");
    const retry = page.getByText(`读取${sections[slow]}超时`, { exact: true });

    await expect.poll(() => calls[slow]).toBe(1);
    if (slow === "sessions") await expect(page.getByText("正在读取会话…", { exact: true })).toBeVisible();
    else await expect(session).toBeVisible();
    if (slow !== "approvals") await expect(approval).toBeVisible();

    // A blocked section neither stalls healthy requests nor overlaps itself.
    await page.clock.fastForward(4100);
    for (const section of Object.keys(sections) as Section[]) {
      if (section !== slow) await expect.poll(() => calls[section]).toBeGreaterThan(1);
    }
    expect(calls[slow]).toBe(1);
    await page.clock.fastForward(56000);
    if (slow !== "sessions") {
      await expect(retry).toHaveCount(0);
      await tab(slow === "devices" ? "设备" : "待审批").click();
    }
    await expect(retry).toBeVisible();
    await expect(page.getByText(/超时，正在重试/)).toHaveCount(0);
    blocked.delete(slow);
    await page.clock.fastForward(60100);
    await page.clock.fastForward(2000);
    await expect(retry).toHaveCount(0);
    if (slow === "devices") await expect(device).toBeVisible();
    await expect(approval).toBeVisible();
    await tab("会话").click();
    await expect(session).toBeVisible();
  });
}

test("最近会话重试状态对应实际请求，立即重试取消原定时器", async ({ page }) => {
  const blocked = new Set<Section>(["sessions"]);
  const calls = await dashboard(page, blocked);
  await expect.poll(() => calls.sessions).toBe(1);
  await page.clock.fastForward(3500);
  await expect(page.getByText(/已等待 [34] 秒/)).toBeVisible();
  await page.clock.fastForward(5000);
  await expect(page.getByText(/最近会话响应较慢/)).toBeVisible();
  await page.clock.fastForward(22000);
  await expect(page.getByText(/仍在读取最近会话/)).toBeVisible();
  await page.clock.fastForward(28500);
  expect(calls.sessions).toBe(1);
  await page.clock.fastForward(1100);
  await expect(page.getByText(/秒后第 1 次重试/)).toBeVisible();
  await page.clock.fastForward(1000);
  await expect.poll(() => calls.sessions).toBe(2);
  await page.clock.fastForward(2500);
  await expect(page.getByText(/第 1 次重试中 · 已用 [23] 秒/)).toBeVisible();
  await page.clock.fastForward(57600);
  await expect(page.getByText(/秒后第 2 次重试/)).toBeVisible();
  blocked.clear();
  await page.getByRole("button", { name: "立即重试" }).click();
  await expect(page.getByRole("button", { name: "打开会话 示例会话" })).toBeVisible();
  await page.clock.fastForward(2000);
  expect(calls.sessions).toBe(3);
  await expect(page.getByText(/读取最近会话超时|次重试/)).toHaveCount(0);
});

test("慢请求可提前终止后立即重试，旧定时器不再触发", async ({ page }) => {
  const blocked = new Set<Section>(["sessions"]);
  const calls = await dashboard(page, blocked);
  await expect.poll(() => calls.sessions).toBe(1);
  await page.clock.fastForward(31000);
  blocked.clear();
  await page.getByRole("button", { name: "立即重试" }).click();
  await expect(page.getByRole("button", { name: "打开会话 示例会话" })).toBeVisible();
  expect(calls.sessions).toBe(2);
  await expect(page.getByText(/次重试|仍在读取最近会话/)).toHaveCount(0);
});

test("刷新超时保留内容，详情停止列表和验收请求，返回立即刷新", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const blocked = new Set<Section>();
  const calls = await dashboard(page, blocked);
  const session = page.getByRole("button", { name: "打开会话 示例会话", exact: true });
  await expect(session).toBeVisible();
  blocked.add("sessions");
  await page.clock.fastForward(4100);
  await expect.poll(() => calls.sessions).toBeGreaterThan(1);
  await page.clock.fastForward(60100);
  await expect(session).toBeVisible();
  await expect(page.getByText(/正在重试/)).toHaveCount(0);
  await page.clock.fastForward(1000);
  await expect.poll(() => calls.sessions).toBeGreaterThan(2);
  await session.click();
  await expect(page.getByText("示例回复", { exact: true })).toBeVisible();
  await expect.poll(() => calls.summaries).toBeGreaterThan(0);
  const before = { ...calls };
  await page.clock.fastForward(30000);
  await expect.poll(() => calls.summaries).toBeGreaterThan(before.summaries);
  expect(calls.sessions).toBe(before.sessions);
  expect(calls.acceptances).toBe(before.acceptances);
  await expect(page.getByText(/正在重试/)).toHaveCount(0);
  blocked.clear();
  await page.getByRole("button", { name: "返回会话", exact: true }).click();
  await expect(session).toBeVisible();
  await expect.poll(() => calls.sessions).toBeGreaterThan(before.sessions);
  await expect.poll(() => calls.acceptances).toBeGreaterThan(before.acceptances);
});

test("手机直达详情只读取当前会话，合并连续推送", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  let notify: (() => void) | undefined;
  await page.routeWebSocket("wss://overview.example.test/v1/app/live", (socket) => {
    socket.onMessage((payload) => {
      if (!JSON.parse(payload.toString()).app) return;
      socket.send(JSON.stringify({ type: "ready", overview: true }));
      notify = () => socket.send(JSON.stringify({ type: "overview", changed: ["sessions", "acceptances"] }));
    });
  });
  const calls = await dashboard(page, new Set(["sessions"]), true, true);
  await expect.poll(() => !!notify).toBeTruthy();
  await expect(page.getByText("示例回复", { exact: true })).toBeVisible();
  await page.clock.fastForward(1500);
  const before = calls.summaries;
  notify?.();
  notify?.();
  await expect.poll(() => calls.summaries).toBe(before + 1);
  expect(calls.sessions).toBe(0);
  expect(calls.acceptances).toBe(0);
  await expect(page.getByRole("button", { name: "设置", exact: true })).toHaveCount(0);
});

test("鸿蒙安装包走应用设置，图片在当前会话预览", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => {
    Object.assign(window, { AgentTetherHarmony: { openAppSettings() { document.title = "打开更新"; } } });
  });
  const reportRequests: string[] = [];
  page.on("request", (request) => {
    if (request.url().includes("/local-report")) reportRequests.push(request.url());
  });
  await dashboard(page, new Set(), false, true,
    "[安装包](/work/build/test.hap)\n\n| 页面 | 预览 |\n|---|---|\n| 会话 | ![详情页](/work/preview.png) |");
  await page.getByRole("button", { name: "检查 App 更新" }).click();
  await expect(page).toHaveTitle("打开更新");
  expect(reportRequests).toHaveLength(0);
  await page.getByRole("button", { name: "详情页" }).click();
  await expect(page.getByRole("button", { name: "关闭预览" })).toBeVisible();
  await expect.poll(() => reportRequests.length).toBeGreaterThan(0);
  expect(reportRequests.every((url) => new URL(url).searchParams.get("localFile") === "/work/preview.png")).toBeTruthy();
});

test("旧鸿蒙外壳中提示使用 App 更新，不让安装包进入报告预览", async ({ page }) => {
  await page.addInitScript(() => { Object.assign(window, { AgentTetherHarmony: {} }); });
  await dashboard(page, new Set(), false, true, "[下载安装包](/work/app.HAP)");
  await expect(page.getByText(/无法在对话中安装/)).toBeVisible();
  await expect(page.locator("a[href*='local-report']")).toHaveCount(0);
});

test("鸿蒙新版从设置打开原生更新和切换 Hub", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => {
    Object.assign(window, { AgentTetherHarmonyVersion: "v0.1.9 #145", AgentTetherHarmony: {
      openHubDirectory() { document.title = "原生 Hub 列表"; },
      openAppSettings() { document.title = "应用设置"; }
    } });
  });
  await dashboard(page, new Set());
  const entry = page.getByText("App 版本与更新", { exact: true });
  await expect(entry).toHaveCount(0);
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "切换到其他 Hub", exact: true }).click();
  await expect(page).toHaveTitle("原生 Hub 列表");
  await expect(page.getByText(/^App 0\.1\.9\s+·\s+OTA [1-9]\d*$/)).toBeVisible();
  await entry.click();
  await expect(page).toHaveTitle("应用设置");
});

test("推送只刷新变化的栏目，空闲时不频繁轮询", async ({ page }) => {
  let notify: (() => void) | undefined;
  await page.routeWebSocket("wss://overview.example.test/v1/app/live", (socket) => {
    socket.onMessage((payload) => {
      if (!JSON.parse(payload.toString()).app) return;
      socket.send(JSON.stringify({ type: "ready", overview: true }));
      notify = () => socket.send(JSON.stringify({ type: "overview", changed: ["sessions"] }));
    });
  });
  const calls = await dashboard(page, new Set(), true);
  await expect.poll(() => !!notify).toBeTruthy();
  await expect(page.getByRole("button", { name: "打开会话 示例会话" })).toBeVisible();
  await page.clock.fastForward(1000);
  const before = { ...calls };
  await page.clock.fastForward(12_000);
  expect(calls).toEqual(before);
  notify?.();
  notify?.();
  await expect.poll(() => calls.sessions).toBe(before.sessions + 1);
  expect(calls.devices).toBe(before.devices);
  expect(calls.approvals).toBe(before.approvals);
});

test("长连接在线但连续读取失败时，只切换到同步正常的备用 Hub", async ({ page }) => {
  const home = "https://overview.example.test";
  const office = "https://standby.example.test";
  const pair = { id: "a".repeat(42) + "A", home, office, browserReady: true };
  let fresh = false;
  let probes = 0;
  let reads = 0;
  await page.routeWebSocket("wss://overview.example.test/v1/app/live", (socket) => {
    socket.onMessage(() => socket.send(JSON.stringify({ type: "ready", overview: true })));
  });
  await page.route(office + "/**", (route) => {
    if (route.request().url().endsWith("/hub-pair/status")) {
      probes++;
      return route.fulfill({ headers: { "Access-Control-Allow-Origin": home },
        json: { ...pair, node: "office", lastSyncAt: Date.now() - (fresh ? 100 : 120_000) } });
    }
    return route.fulfill({ body: "standby" });
  });
  await page.route(home + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === "/v1/app/me") return route.fulfill({ json: {
      client: "mobile-web", hubPair: { ...pair, node: "home" }, persistentLive: true, pushProviders: [],
    } });
    if (pathname === "/v1/app/hub-pair/status") return route.fulfill({ json: { ...pair, node: "home" } });
    if (pathname === "/v1/app/live-ticket") return route.fulfill({ json: { ticket: "test" } });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: defaultSpaceId, name: "" }], selectedId: defaultSpaceId, editable: false,
    } });
    if (pathname === "/v1/app/sessions") { reads++; return route.fulfill({ status: 503, json: { error: "busy" } }); }
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(home);
  await expect.poll(() => reads).toBeGreaterThanOrEqual(2);
  await expect.poll(() => probes).toBeGreaterThan(0);
  await expect(page).toHaveURL(home + "/");
  fresh = true;
  await page.waitForURL((url) => url.origin === office && url.searchParams.get("hub") === "stay", { timeout: 8000 });
});

test("手机收到附件下载后停留在对话，不再报打开报告超时", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await dashboard(page, new Set(), false, true, "[附件](/work/results.pdf)");
  await page.route("**/v1/app/sessions/*/local-report", (route) =>
    route.fulfill({ status: 201, json: { path: "/v1/report-view/test/results.pdf" } }));
  await page.route("**/v1/report-view/test/results.pdf", (route) =>
    route.fulfill({ headers: { "Content-Disposition": "attachment; filename=results.pdf" },
      contentType: "application/pdf", body: "%PDF-1.4" }));
  const [download] = await Promise.all([
    page.waitForEvent("download"), page.getByRole("link", { name: "附件", exact: true }).click(),
  ]);
  expect(download.suggestedFilename()).toBe("results.pdf");
  await page.clock.fastForward(31_000);
  await expect(page.getByRole("link", { name: "附件", exact: true })).toBeVisible();
  await expect(page.getByText(/打开报告超时|正在打开报告/)).toHaveCount(0);
});
