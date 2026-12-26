import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";

const home = "https://primary.example.test";
const office = "https://standby.example.test";
const pair = { id: "a".repeat(43), home, office, node: "home", browserReady: true };
const password = "Hub 密码或管理员令牌";

async function open(page: Page, outcomes: string[], shell = false, paired = false, hash = "") {
  const calls = { reads: 0, logins: 0, pairs: 0 };
  await page.addInitScript(({ shell, paired, pair }) => {
    if (shell) window.AgentTetherHarmony = { requestNotifications() {} };
    if (paired) localStorage.setItem("agenttether.hub-pair.v1", JSON.stringify(pair));
  }, { shell, paired, pair });
  await page.route("**/*", (route) => {
    const { pathname, origin } = new URL(route.request().url());
    if (pathname === "/v1/app/me") {
      calls.reads++;
      const outcome = origin === home ? outcomes.shift() : "ok";
      if (outcome === "timeout") return;
      if (outcome === "offline") return route.abort("internetdisconnected");
      if (outcome === "502") return route.fulfill({ status: 502, body: "Bad Gateway" });
      if (outcome === "mobile401" || outcome === "401") return route.fulfill({
        status: 401, headers: outcome === "mobile401" ? { "X-AgentTether-Mobile-Web": "1" } : {},
        json: { error: "sign in required" },
      });
      return route.fulfill({ json: { client: "mobile-web", pushProviders: [], persistentLive: false } });
    }
    if (pathname === "/v1/app/hub-pair/status") return route.fulfill({
      headers: { "Access-Control-Allow-Origin": home },
      json: { ...pair, node: origin === home ? "home" : "office", lastSyncAt: Date.now() },
    });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: "default", name: "默认空间" }], selectedId: "default", editable: false,
    } });
    if (pathname === "/v1/app/login") calls.logins++;
    if (pathname === "/v1/app/pair") calls.pairs++;
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(home + "/" + hash);
  return calls;
}

async function reconnecting(page: Page) {
  await expect(page.getByText(/正在重新连接 Hub/)).toBeVisible({ timeout: 9000 });
  await expect(page.getByLabel(password)).toHaveCount(0);
  await expect(page.getByText("登录控制台")).toHaveCount(0);
  await expect(page.getByText("扫码登录")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "重试连接" })).toBeVisible();
}

for (const failure of ["timeout", "502", "offline"]) {
  test("恢复登录期间隐藏表单并自动恢复 " + failure, async ({ page }) => {
    const calls = await open(page, [failure], failure === "timeout", failure !== "502");
    await reconnecting(page);
    await expect(page.getByRole("heading", { name: "最近会话" })).toBeVisible();
    expect(calls).toEqual({ reads: 2, logins: 0, pairs: 0 });
  });
}

test("确认手机登录失效后只提示扫码", async ({ page }) => {
  await open(page, ["502", "mobile401"]);
  await reconnecting(page);
  await page.getByRole("button", { name: "重试连接" }).click();
  await expect(page.getByText("扫码登录")).toBeVisible();
  await expect(page.getByLabel(password)).toHaveCount(0);
});

test("鸿蒙入口不会因 401 缺少入口标记而展示密码", async ({ page }) => {
  await open(page, ["401"], true);
  await expect(page.getByText("扫码登录")).toBeVisible();
  await expect(page.getByLabel(password)).toHaveCount(0);
});

test("鸿蒙未登录 Hub 仍可切换和查看 OTA，不发起登录", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 800 });
  await page.addInitScript(() => {
    window.AgentTetherHarmony = {
      requestNotifications() {},
      openHubDirectory() { document.title = "Hub directory"; },
      openAppSettings() { document.title = "OTA"; },
    };
  });
  const calls = await open(page, ["mobile401"]);
  await expect(page.getByText(home, { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "App 版本与更新" }).click();
  await expect(page).toHaveTitle("OTA");
  await page.getByRole("button", { name: "切换 Hub" }).click();
  await expect(page).toHaveTitle("Hub directory");
  await expect(page.getByLabel(password)).toHaveCount(0);
  expect(calls).toEqual({ reads: 1, logins: 0, pairs: 0 });
});

test("私有管理端收到 401 后仍可用密码登录", async ({ page }) => {
  await open(page, ["401"]);
  await expect(page.getByLabel(password)).toBeVisible();
});

test("扫码成功后只重试资料读取，不重复使用配对码", async ({ page }) => {
  const calls = await open(page, ["mobile401", "502"], true, false, "#pair=" + "b".repeat(43));
  await page.getByRole("button", { name: "确认登录" }).click();
  await reconnecting(page);
  await expect(page.getByRole("heading", { name: "最近会话" })).toBeVisible();
  expect(calls).toEqual({ reads: 3, logins: 0, pairs: 1 });
});

test("已配对浏览器启动时连续读取失败可切换到已同步备用端", async ({ page }) => {
  await open(page, ["502", "502", "502"], false, true);
  await reconnecting(page);
  await expect(page).toHaveURL(office + "/?hub=stay", { timeout: 8000 });
  await expect(page.getByRole("heading", { name: "最近会话" })).toBeVisible();
});

test("Windows 打开会话时状态正常但登录信息连续失败，仍带原会话切到备用", async ({ page }) => {
  const session = "s-" + "m".repeat(43);
  const calls = await open(page, Array(8).fill("502"), false, true,
    "?desktop=windows&session=" + session + "&space=default");
  await expect(page).toHaveURL((url) => url.origin === office, { timeout: 7000 });
  const target = new URL(page.url());
  expect(target.searchParams.get("session")).toBe(session);
  expect(target.searchParams.get("desktop")).toBe("windows");
  expect(target.searchParams.get("space")).toBe("default");
  expect(target.searchParams.get("hub")).toBe("stay");
  expect(calls.reads).toBeGreaterThanOrEqual(2);
});

async function partialOutage(page: Page, fail: "sessions" | "timeline", mobile: boolean, mode: "recover" | "stale" | "forbidden" | "persistent" = "persistent") {
  const id = "s-" + "x".repeat(43);
  const session = { id, reference: "example", deviceId: "worker", projectId: "project", source: "manual",
    title: "原对话", agent: "codex", status: "idle", online: false, canReply: true, textReplyOnly: true, updatedAt: Date.now() };
  let failures = 0;
  if (mobile) {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.addInitScript(() => { window.AgentTetherHarmony = { requestNotifications() {} }; });
  }
  await page.route("**/*", (route) => {
    const { pathname, origin } = new URL(route.request().url());
    const hubPair = { ...pair, node: origin === home ? "home" : "office", lastSyncAt: Date.now() - (mode === "stale" ? 120_000 : 0) };
    if (pathname === "/v1/app/me") return route.fulfill({ json: { client: "mobile-web", pushProviders: [], hubPair } });
    if (pathname === "/v1/app/hub-pair/status") return route.fulfill({
      headers: { "Access-Control-Allow-Origin": home }, json: hubPair,
    });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: "default", name: "默认空间" }], selectedId: "default", editable: false,
    } });
    if (origin === home && pathname.endsWith("/" + fail) && (mode !== "recover" || failures < 1)) {
      failures++;
      if (mode === "forbidden") return route.fulfill({ status: 403 });
      return fail === "sessions" ? route.abort("connectionreset") : route.fulfill({ status: 503 });
    }
    if (pathname === "/v1/app/sessions") return route.fulfill({ json: [session] });
    if (pathname === "/v1/app/sessions/" + id) return route.fulfill({ json: session });
    if (pathname.endsWith("/timeline")) return route.fulfill({ json: { through: 1, events: [
      { seq: 1, kind: "output", text: "成功读取对话", createdAt: Date.now() },
    ] } });
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(home + "/?space=default&session=" + id + (mobile ? "" : "&desktop=windows"));
  return { id, failures: () => failures };
}

for (const api of ["sessions", "timeline"] as const) {
  test("Windows 状态探测正常但会话持续失败时保留原会话切换 " + api, async ({ page }) => {
    const run = await partialOutage(page, api, false);
    await expect(page).toHaveURL((url) => url.origin === office, { timeout: 8000 });
    const url = new URL(page.url());
    expect(run.failures()).toBeGreaterThanOrEqual(2);
    expect(url.searchParams.get("session")).toBe(run.id);
    expect(url.searchParams.get("hub")).toBe("stay");
    await expect(page.getByText("成功读取对话", { exact: true })).toBeVisible();
  });
}

test("消息读取重试一次后恢复，不切走原会话", async ({ page }) => {
  const run = await partialOutage(page, "timeline", false, "recover");
  await expect(page.getByText("成功读取对话", { exact: true })).toBeVisible();
  expect(run.failures()).toBe(1);
  await expect(page.waitForURL((url) => url.origin === office, { timeout: 3000 })).rejects.toThrow(/Timeout/);
});

test("鸿蒙只读不到消息时也能在原会话直接找到备用入口", async ({ page }) => {
  await partialOutage(page, "timeline", true);
  await page.getByRole("button", { name: "切换到备用线路", exact: true }).click({ timeout: 4500 });
  await expect(page.getByRole("dialog").getByText(office, { exact: true })).toBeVisible();
});

for (const mode of ["stale", "forbidden"] as const) {
  test("Windows 不会因备用同步过旧或会话无权访问而自动跳转 " + mode, async ({ page }) => {
    const run = await partialOutage(page, "timeline", false, mode);
    await expect.poll(run.failures).toBeGreaterThanOrEqual(2);
    await expect(page.waitForURL((url) => url.origin === office, { timeout: 3100 })).rejects.toThrow(/Timeout/);
    expect(new URL(page.url()).origin).toBe(home);
  });
}

test("Windows 正在输入回复时暂停切换，清空草稿后可继续切换", async ({ page }) => {
  const run = await partialOutage(page, "timeline", false);
  const draft = page.getByTestId("reply-box").getByRole("textbox");
  await draft.fill("未发送的草稿", { timeout: 3000 });
  await expect.poll(run.failures).toBeGreaterThanOrEqual(2);
  await expect(page.waitForURL((url) => url.origin === office, { timeout: 3100 })).rejects.toThrow(/Timeout/);
  await expect(draft).toHaveValue("未发送的草稿");
  await draft.clear();
  await expect(page).toHaveURL((url) => url.origin === office, { timeout: 7000 });
  expect(new URL(page.url()).searchParams.get("session")).toBe(run.id);
});

test("手机恢复登录时可以手动切换到已验证的备用端并保留会话和空间", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const session = "s-" + "c".repeat(43);
  let handoffs = 0;
  page.on("request", (request) => {
    if (request.url().endsWith("/hub-pair/browser-link")) handoffs++;
  });
  await open(page, ["offline", "offline", "offline"], false, true, "?session=" + session + "&space=default");
  await reconnecting(page);
  await page.getByRole("button", { name: "切换到备用线路" }).click();
  await expect(page).toHaveURL((url) => url.origin === office);
  const target = new URL(page.url());
  expect(target.searchParams.get("hub")).toBe("stay");
  expect(target.searchParams.get("session")).toBe(session);
  expect(target.searchParams.get("space")).toBe("default");
  expect(target.hash).toBe("");
  expect(handoffs).toBe(0);
});

test("鸿蒙主 Hub 断线时仅提供已验证的地址和原生切换入口", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.context().grantPermissions(["clipboard-write", "clipboard-read"], { origin: home });
  await page.addInitScript(() => {
    window.AgentTetherShellAppearance = { system: "light" };
    window.AgentTetherHarmony = {
      requestNotifications() {},
      openAppSettings() { document.body.dataset.settings = "open"; },
      async switchPairedHub() { document.body.dataset.unexpectedSwitch = "yes"; return false; },
    };
  });
  await open(page, ["offline", "offline", "offline"], false, true);
  await reconnecting(page);
  await page.getByRole("button", { name: "切换到备用线路" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText(office, { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "复制地址" }).click();
  await expect(dialog.getByRole("button", { name: "已复制" })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(office);
  await dialog.getByRole("button", { name: "App 更新与切换 Hub" }).click();
  await expect(page.locator("body")).toHaveAttribute("data-settings", "open");
  await expect(page.locator("body")).not.toHaveAttribute("data-unexpected-switch", "yes");
  expect(new URL(page.url()).origin).toBe(home);
});

test("手机已登录但空间加载失败时仍有切换入口，登录转交失败不泄露凭据", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  let grants = 0;
  await page.route("**/*", (route) => {
    const { origin, pathname } = new URL(route.request().url());
    if (pathname === "/v1/app/me") return route.fulfill({ json: {
      client: "mobile-web", pushProviders: [], hubPair: { ...pair, browserReady: false },
    } });
    if (pathname === "/v1/app/spaces") return route.abort("internetdisconnected");
    if (pathname === "/v1/app/hub-pair/status") return route.fulfill({
      headers: { "Access-Control-Allow-Origin": home }, json: { ...pair, node: origin === home ? "home" : "office" },
    });
    if (pathname === "/v1/app/hub-pair/browser-link") {
      grants++;
      return route.fulfill({ status: 503, body: "Not available" });
    }
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(home);
  await page.getByRole("button", { name: "切换到备用线路" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText(/可能需要重新扫码/)).toBeVisible();
  expect(new URL(page.url()).origin).toBe(home);
  await dialog.getByRole("button", { name: "切换到备用线路" }).click();
  await expect(page).toHaveURL((url) => url.origin === office && url.hash === "");
  expect(grants).toBe(1);
});

async function disconnectedDesktop(page: Page, automatic: boolean) {
  const calls = { handoffs: 0, probes: 0 };
  await page.addInitScript(() => {
    Object.defineProperty(window, "AgentTetherDesktopVersion", { value: "0.1.3" });
    window.AgentTetherShellAppearance = { system: "light", preference: "system" };
    Object.defineProperty(window.chrome ??= {}, "webview", {
      value: { postMessage() {}, addEventListener() {}, removeEventListener() {} },
    });
  });
  await page.route("**/*", (route) => {
    const { origin, pathname } = new URL(route.request().url());
    const primary = origin === home;
    const profile = { ...pair, node: primary ? "home" : "office" };
    if (pathname === "/v1/app/me") return route.fulfill({ json: {
      client: "mobile-web", pushProviders: [], persistentLive: primary, hubPair: profile,
    } });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: "default", name: "默认空间" }], selectedId: "default", editable: false,
    } });
    if (pathname === "/v1/app/hub-pair/status") {
      // In the manual test leave the probe pending so it cannot win the race.
      if (primary) return automatic ? route.abort("internetdisconnected") : undefined;
      calls.probes++;
      return route.fulfill({ headers: { "Access-Control-Allow-Origin": home }, json: {
        ...profile, lastSyncAt: Date.now() - 3_600_000,
      } });
    }
    if (pathname === "/v1/app/hub-pair/browser-link") calls.handoffs++;
    if (primary && ["/v1/app/live-ticket", "/v1/app/sessions", "/v1/app/hub-pair/browser-link"].includes(pathname)) {
      return route.abort("internetdisconnected");
    }
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(home + "/?desktop=windows&space=default");
  return calls;
}

test("Windows 手动切换拒绝配对 ID 不匹配的备用端", async ({ page }) => {
  const calls = await disconnectedDesktop(page, false);
  await page.route(office + "/v1/app/hub-pair/status", (route) => route.fulfill({
    headers: { "Access-Control-Allow-Origin": home }, json: { ...pair, id: "b".repeat(43), node: "office" },
  }));
  await page.getByRole("button", { name: "切换到备用线路", exact: true }).click();
  await expect(page.getByText(/备用线路 暂时无法连接/)).toBeVisible();
  expect(new URL(page.url()).origin).toBe(home);
  expect(calls.handoffs).toBe(0);
});

for (const automatic of [true, false]) {
  test("Windows 桌面断网后" + (automatic ? "自动" : "连续快速失败可手动") + "切到已配对备用端", async ({ page }) => {
    const calls = await disconnectedDesktop(page, automatic);
    if (!automatic) await page.getByRole("button", { name: "切换到备用线路", exact: true }).click({ timeout: 4000 });
    await expect(page).toHaveURL((url) => url.origin === office, { timeout: 7000 });
    const url = new URL(page.url());
    expect(url.searchParams.get("desktop")).toBe("windows");
    expect(url.searchParams.get("space")).toBe("default");
    expect(url.searchParams.get("hub")).toBe(automatic ? null : "stay");
    expect(url.hash).toBe("");
    expect(calls.handoffs).toBe(0);
    expect(calls.probes).toBeGreaterThan(0);
    await expect(page.getByRole("heading", { name: "最近会话" })).toBeVisible();
  });
}

test("Windows 公网入口支持粘贴同源链接且不显示密码", async ({ page }) => {
  const calls = await open(page, ["mobile401"], false, true, "?desktop=windows");
  const input = page.getByTestId("desktop-pair-link");
  await expect(page.getByText(/公网地址/)).toBeVisible();
  await expect(page.getByText("使用 Hub 密码")).toHaveCount(0);
  const use = page.getByRole("button", { name: "使用链接" });
  const link = "/#pair=" + "b".repeat(43);
  await input.fill(office + link);
  await use.click();
  await expect(page.getByText(`链接无效或地址不匹配。请在「配对桌面版」选择 ${home}，重新生成链接。`)).toBeVisible();
  expect(calls.pairs).toBe(0);
  await input.fill(home + link);
  await use.click();
  await page.getByRole("button", { name: "确认登录" }).click();
  await expect(page.getByRole("heading", { name: "最近会话" })).toBeVisible();
  expect(calls.pairs).toBe(1);
});

test("Windows 管理入口有主备缓存时仍可配对或使用密码", async ({ page }) => {
  await open(page, ["401"], false, true, "?desktop=windows");
  await expect(page.getByTestId("desktop-pair-link")).toBeVisible();
  await page.getByRole("button", { name: "使用 Hub 密码" }).click();
  await expect(page.getByLabel(password)).toBeVisible();
});
