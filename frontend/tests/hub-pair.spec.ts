import { expect, test, type Page, type Route } from "@playwright/test";

test("Harmony settings hand off the primary login through the shell", async ({ page }, info) => {
  const home = process.env.AGENTTETHER_UI_PAIR_HOME;
  const office = process.env.AGENTTETHER_UI_PAIR_OFFICE;
  const code = process.env.AGENTTETHER_UI_PAIR_HARMONY_CODE;
  test.skip(!home || !office || !code, "requires the isolated Hub pair fixture");
  if (!home || !office || !code) throw new Error("Missing Harmony pairing fixture");

  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => { window.AgentTetherHarmony = { requestNotifications() {} }; });
  await page.goto(`${home}/#pair=${code}`);
  await page.getByRole("button", { name: "确认登录", exact: true }).click();
  const settings = page.getByRole("button", { name: "设置", exact: true });
  await settings.click();
  const profile = await (await page.request.get(home + "/v1/app/me")).json();
  expect(profile.hubPair.browserReady).toBeFalsy();
  const switchHub = page.getByRole("button", { name: "切换到备用 Hub", exact: true });
  await expect(page.getByRole("button", { name: "配对另一台 Hub", exact: true })).toHaveCount(0);
  await page.screenshot({ path: info.outputPath("harmony-switch-settings.png") });
  await switchHub.click();
  await expect(page.getByText(office, { exact: true })).toBeVisible();
  await expect(page.getByText(/复制地址，点「切换 Hub」/)).toBeVisible();
  expect(new URL(page.url()).origin).toBe(home);
  await page.getByRole("button", { name: "关闭", exact: true }).last().click();

  // Chromium substitutes for ArkWeb. Record the native call and simulate loading its verified target.
  await page.exposeFunction("openVerifiedHub", (target: string, pairID: string) => {
    const address = new URL(target);
    expect(pairID).toBe(profile.hubPair.id);
    expect(address.origin).toBe(office);
    expect(address.searchParams.get("hub")).toBe("stay");
    expect(address.hash).toMatch(/^#hub-pair=[\w-]+$/);
  });
  await page.evaluate(() => {
    window.AgentTetherHarmony!.switchPairedHub = async (target, pairID) => {
      await (window as unknown as { openVerifiedHub(target: string, pairID: string): Promise<void> }).openVerifiedHub(target, pairID);
      window.location.assign(target);
      return true;
    };
  });
  await switchHub.click();
  await expect(page.getByText("备用 Hub", { exact: true })).toBeVisible();
  expect((await (await page.request.get(office + "/v1/app/me")).json()).replyScope).toBe(profile.replyScope);
  await page.screenshot({ path: info.outputPath("harmony-standby-signed-in.png") });
});

test("Windows desktop paired at standby uses the primary and keeps its public login when it fails over", async ({ page, browser }) => {
  const home = process.env.AGENTTETHER_UI_PAIR_HOME;
  const office = process.env.AGENTTETHER_UI_PAIR_OFFICE;
  const management = process.env.AGENTTETHER_UI_PAIR_DESKTOP;
  const token = process.env.AGENTTETHER_UI_PAIR_DESKTOP_TOKEN;
  test.skip(!home || !office || !management || !token, "requires an isolated Hub pair fixture");
  if (!home || !office || !management || !token) throw new Error("Missing desktop pairing fixture");

  await page.addInitScript(() => {
    window.AgentTetherDesktopVersion = "0.1.1";
    window.AgentTetherShellAppearance = { system: "light", preference: "system" };
    const bridge = new EventTarget();
    Reflect.set(bridge, "postMessage", ({ kind }: { kind: string }) => {
      if (kind !== "desktop-update-state" && kind !== "desktop-check-update") return;
      const available = kind === "desktop-check-update";
      bridge.dispatchEvent(new MessageEvent("message", {
        data: { kind: "desktop-update", status: available ? "available" : "current", latest: available ? "0.1.2" : "0.1.1" },
      }));
    });
    Reflect.set(window.chrome ??= {}, "webview", bridge);
  });

  const issuer = await browser.newContext({ locale: "zh-CN", ignoreHTTPSErrors: true });
  const console = await issuer.newPage();
  await console.goto(management);
  await console.getByLabel("Hub 密码或管理员令牌").fill(token);
  await console.getByRole("button", { name: "登录", exact: true }).click();
  await console.getByRole("button", { name: "设置", exact: true }).click();
  await console.getByRole("button", { name: "配对桌面版", exact: true }).click();
  await console.getByRole("button", { name: "生成配对链接", exact: true }).click();
  const field = console.getByLabel("桌面配对链接");
  const publicGrant = await field.inputValue();
  expect(new URL(publicGrant).origin).toBe(office);
  await console.getByRole("button", { name: "管理地址", exact: true }).click();
  await expect(field).toHaveCount(0);
  await console.getByRole("button", { name: "生成配对链接", exact: true }).click();
  const grant = await field.inputValue();
  expect(new URL(grant).origin).toBe(management);
  const publicPage = await browser.newPage({ locale: "zh-CN", ignoreHTTPSErrors: true });
  await publicPage.goto(office + "/?desktop=windows&hub=stay");
  const input = publicPage.getByTestId("desktop-pair-link");
  await input.fill(grant);
  await publicPage.getByRole("button", { name: "使用链接" }).click();
  await expect(publicPage.getByText(/地址不匹配/)).toContainText(office);
  await input.fill(publicGrant);
  await publicPage.getByRole("button", { name: "使用链接" }).click();
  await publicPage.getByRole("button", { name: "确认登录" }).click();
  await expect(publicPage.getByRole("heading", { name: "最近会话" })).toBeVisible();
  await publicPage.reload();
  await expect(publicPage.getByRole("heading", { name: "最近会话" })).toBeVisible();
  await publicPage.close();
  await issuer.close();
  await page.goto(management + "/?desktop=windows");
  await expect(page.getByTestId("desktop-pair-link")).toBeVisible();
  await page.getByTestId("desktop-pair-link").fill(grant);
  await page.getByRole("button", { name: "使用链接", exact: true }).click();
  await page.getByRole("button", { name: "确认登录", exact: true }).click();
  await expect(page.getByText("主 Hub", { exact: true })).toBeVisible();
  const profile = await (await page.request.get(home + "/v1/app/me")).json();
  expect(profile.client).toBe("mobile-web");
  const backup = await (await page.request.get(office + "/v1/app/me")).json();
  expect(backup.replyScope).toBe(profile.replyScope);
  await test.step("Keep the healthy primary open for a session whose Worker uses standby", async () => {
    const title = "另一台 Hub 的 Worker 会话";
    const overviewURL = (url: URL) => url.origin === home && url.pathname === "/v1/app/devices" && url.searchParams.get("view") === "overview";
    const recentURL = (url: URL) => url.origin === home && url.pathname === "/v1/app/sessions" && url.searchParams.get("excludeManaged") === "1" && url.searchParams.get("limit") === "11";
    await page.route(overviewURL, (route) => route.fulfill({ json: [{
      id: "peer-worker", name: "Peer Worker", platform: "windows", online: false, peerOnline: true, revoked: false, projects: [],
    }] }));
    await page.route(recentURL, (route) => route.fulfill({ json: [{
      id: "t-peer-worker-test", deviceId: "peer-worker", projectId: "_default_workspace", source: "managed",
      reference: "peer-worker-test", title, agent: "codex", status: "queued", online: false, updatedAt: Date.now(),
    }, {
      id: "s-peer-reply", deviceId: "peer-worker", projectId: "_default_workspace", source: "manual",
      reference: "peer-reply", title: "跨 Hub 回复", agent: "codex", status: "running", online: false, canReply: true, updatedAt: Date.now(),
    }] }));
    try {
      await page.reload();
      await page.getByRole("button", { name: "打开会话 " + title, exact: true }).click();
      await expect(page).toHaveURL(/session=t-peer-worker-test/);
      await expect(page.getByText(/Codex · 另一台 Hub 在线/).first()).toBeVisible();
      await expect(page.getByTestId("session-run-bar")).toBeVisible();
      await page.getByRole("button", { name: "打开会话 跨 Hub 回复", exact: true }).click();
      const hint = page.getByTestId("reply-queue-hint");
      await expect(hint).toHaveText("· 另一台 Hub 在线，回复可排队");
      await expect(page.getByTestId("session-run-bar")).toHaveCount(0);
      await expect(page.getByTestId("reply-box")).toBeVisible();
      expect((await hint.boundingBox())!.y).toBeLessThan((await page.getByTestId("session-timeline").boundingBox())!.y);
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(hint).toHaveText("另一台 Hub 在线，回复可排队");
      await expect(page.getByTestId("session-run-bar")).toHaveCount(0);
      await page.setViewportSize({ width: 1240, height: 820 });
      await expect(page.waitForURL((url) => url.origin === office, { timeout: 3000 })).rejects.toThrow(/Timeout/);
    } finally {
      await page.unroute(overviewURL);
      await page.unroute(recentURL);
    }
    await page.goto(home + "/?desktop=windows");
  });

  let primaryChecks = 0;
  const primaryStatus = home + "/v1/app/hub-pair/status";
  const observeRecovery = async (route: Route) => {
    const response = await route.fetch();
    if (response.ok() && route.request().headers().origin === office) primaryChecks++;
    return route.fulfill({ response });
  };
  expect((await page.request.post(home + "/__test/offline")).status()).toBe(204);
  try {
    await expect(page.getByText("备用 Hub", { exact: true })).toBeVisible({ timeout: 12_000 });
    expect(new URL(page.url()).searchParams.has("hub")).toBe(false);
    await page.route(primaryStatus, observeRecovery);
  } finally {
    expect((await page.request.post(home + "/__test/online")).status()).toBe(204);
  }
  await expect(page.getByText("主 Hub", { exact: true })).toBeVisible({ timeout: 12_000 });
  expect(primaryChecks).toBeGreaterThanOrEqual(2);
  await page.unroute(primaryStatus, observeRecovery);

  await page.goto(office + "/?desktop=windows&hub=stay");
  const settings = page.getByRole("button", { name: "设置", exact: true });
  await settings.click();
  const desktop = page.getByRole("button", { name: "桌面版", exact: true });
  await expect(desktop).toContainText("v0.1.1");
  await desktop.click();
  await expect(page.getByText("当前版本 v0.1.1", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "检查桌面版更新", exact: true }).click();
  await expect(page.getByText("最新版本 v0.1.2", { exact: true })).toBeVisible();
  await desktop.click();
  await expect(page.getByRole("button", { name: "配对另一台 Hub", exact: true })).toHaveCount(0);
  const switchToPrimary = page.getByRole("button", { name: "切换到主 Hub", exact: true });
  expect((await page.request.post(home + "/__test/offline")).status()).toBe(204);
  try {
    await switchToPrimary.click();
    await expect(page.getByText("主 Hub 暂时无法连接，仍使用备用 Hub", { exact: true })).toBeVisible();
    expect(new URL(page.url()).origin).toBe(office);
  } finally {
    expect((await page.request.post(home + "/__test/online")).status()).toBe(204);
  }
  await switchToPrimary.click();
  await expect(page.getByText("主 Hub", { exact: true })).toBeVisible();
});

test("paired mobile launcher keeps its login and selected space through public Hub failover", async ({ page }, info) => {
  const home = process.env.AGENTTETHER_UI_PAIR_HOME;
  const office = process.env.AGENTTETHER_UI_PAIR_OFFICE;
  const code = process.env.AGENTTETHER_UI_PAIR_CODE;
  test.skip(!home || !office || !code, "requires the isolated Hub pair fixture");
  if (!home || !office || !code) throw new Error("Missing Hub pair fixture");

  const label = (page: Page, text: string) => page.getByText(text, { exact: true });
  const settings = page.getByRole("button", { name: "设置", exact: true });
  const measure = async (current: string) => {
    const probes = new Map<string, number>();
    const endpoint = "**/v1/app/latency";
    const delayProbe = async (route: Route) => {
      const request = route.request();
      const origin = new URL(request.url()).origin;
      const attempt = (probes.get(origin) ?? 0) + 1;
      probes.set(origin, attempt);
      expect(request.method()).toBe("GET");
      expect(await request.headerValue("cookie")).toBeNull();
      const delay = attempt === 1 || (origin === office && attempt === 2) ? 450 : origin === home ? 200 : 0;
      if (delay) await new Promise<void>((resolve) => setTimeout(resolve, delay));
      await route.continue();
    };
    await page.route(endpoint, delayProbe);
    try {
      expect(new URL(page.url()).origin).toBe(current);
      await settings.click();
      const latency = page.getByRole("button", { name: "测试 Hub 延迟", exact: true });
      await latency.click();
      await expect(page.getByRole("button", { name: "正在测试延迟…", exact: true })).toBeDisabled();
      await expect(page.getByText(home + "/v1/app/latency", { exact: true })).toBeVisible();
      await expect(page.getByText(office + "/v1/app/latency", { exact: true })).toBeVisible();
      const main = page.getByText(/^主 Hub · \d+ ms$/);
      const backup = page.getByText(/^备用 Hub · \d+ ms$/);
      await expect(main).toBeVisible();
      await expect(backup).toBeVisible();
      expect(probes.get(home)).toBe(4);
      expect(probes.get(office)).toBe(4);
      const milliseconds = async (row: typeof main) => Number((await row.innerText()).match(/(\d+) ms$/)?.[1]);
      expect(await milliseconds(backup)).toBeLessThan(await milliseconds(main));
      await page.getByRole("button", { name: "重新测试延迟", exact: true }).click();
      await expect(main).toBeVisible();
      await expect(backup).toBeVisible();
      expect(probes.get(home)).toBe(8);
      expect(probes.get(office)).toBe(8);
      await latency.click();
      await expect(main).toHaveCount(0);
      await latency.click();
      await expect(main).toBeVisible();
      await expect(backup).toBeVisible();
      expect(probes.get(home)).toBe(12);
      expect(probes.get(office)).toBe(12);
      await page.screenshot({ path: info.outputPath(current === home ? "latency-from-primary.png" : "latency-from-standby.png") });
      await page.getByRole("button", { name: "关闭", exact: true }).click();
    } finally {
      await page.unroute(endpoint, delayProbe);
    }
  };
  const cached = (page: Page) => page.evaluate(async () => {
    if (!(await caches.keys()).includes("agenttether-hub-pair-launcher-v1")) return false;
    const cache = await caches.open("agenttether-hub-pair-launcher-v1");
    return !!await cache.match(location.origin + "/") && (await cache.keys()).some((asset) => asset.url.includes("/_expo/static/"));
  });
  await page.goto(`${home}/#pair=${code}`);
  await page.getByRole("button", { name: "确认登录", exact: true }).click();
  await expect(label(page, "主 Hub")).toBeVisible();
  await expect.poll(() => cached(page)).toBe(true);
  const homeProfile = await (await page.request.get(home + "/v1/app/me")).json();
  expect(homeProfile.hubPair.browserReady).toBeFalsy();
  expect((await page.request.get(office + "/v1/app/me")).status()).toBe(401);

  await page.getByRole("button", { name: "设置", exact: true }).click();
  await expect(page.getByRole("button", { name: "配对另一台 Hub", exact: true })).toHaveCount(0);
  const handoff = page.waitForRequest((request) => request.url() === office + "/v1/app/hub-pair/browser");
  await page.getByRole("button", { name: "切换到备用 Hub", exact: true }).click();
  const transfer = (await handoff).postDataJSON();
  await expect(label(page, "备用 Hub")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("hub")).toBe("stay");
  await expect.poll(() => cached(page)).toBe(true);
  const officeProfile = await (await page.request.get(office + "/v1/app/me")).json();
  expect(officeProfile.replyScope).toBe(homeProfile.replyScope);
  expect((await page.request.post(office + "/v1/app/hub-pair/browser", { data: transfer, headers: { Origin: office } })).status()).toBe(401);
  await expect.poll(async () => (await (await page.request.get(home + "/v1/app/me")).json()).hubPair.browserReady).toBe(true);

  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "切换到主 Hub", exact: true }).click();
  await expect(label(page, "主 Hub")).toBeVisible();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "切换到备用 Hub", exact: true }).click();
  await expect(label(page, "备用 Hub")).toBeVisible();
  await test.step("Measure both Hub origins after connecting to standby", () => measure(office));
  await page.goto(office + "/");
  await expect(label(page, "主 Hub")).toBeVisible();
  await test.step("Use the same samples after connecting to primary", () => measure(home));

  await test.step("Hide revoked Workers from the computers page", async () => {
    const overviewURL = (url: URL) => url.pathname === "/v1/app/devices" && url.searchParams.get("view") === "overview";
    // Fetch the fixture before interception so navigation cannot cancel an in-flight route.fetch().
    const overview = await page.request.get(home + "/v1/app/devices?view=overview");
    expect(overview.ok()).toBeTruthy();
    const data = await overview.json();
    const addRevoked = (route: Route) => route.fulfill({ json: { ...data, devices: [...data.devices, {
      id: "revoked-test-worker", name: "Revoked test Worker", platform: "darwin", online: false, revoked: true, projects: [],
    }] } });
    await page.route(overviewURL, addRevoked);
    try {
      await page.reload();
      await page.getByRole("button", { name: "设备", exact: true }).click();
      await expect(label(page, "Pair Home PC")).toBeVisible();
      await expect(label(page, "Revoked test Worker")).toHaveCount(0);
      await page.getByRole("button", { name: "会话", exact: true }).click();
    } finally {
      await page.unroute(overviewURL, addRevoked);
    }
  });

  const switchSpace = page.getByRole("button", { name: "切换空间", exact: true });
  await test.step("Create spaces on the preferred Hub and wait for the backup", async () => {
    for (const [space, device] of [["Pair Home", "Pair Home PC"], ["Pair Office", "Pair Office PC"]]) {
      await switchSpace.click();
      await page.getByRole("button", { name: "新建空间", exact: true }).click();
      await page.getByLabel("空间名称").fill(space!);
      await page.getByRole("checkbox", { name: `${device} · 默认空间`, exact: true }).click();
      await page.getByRole("button", { name: "创建空间", exact: true }).click();
      await expect(switchSpace).toHaveText(new RegExp(space!));
    }
    await expect.poll(async () => {
      const listing = await (await page.request.get(office + "/v1/app/spaces")).json();
      return listing.items.map((space: { name: string }) => space.name);
    }).toEqual(expect.arrayContaining(["Pair Home", "Pair Office"]));
    const officeList = await (await page.request.get(office + "/v1/app/spaces")).json();
    const group = officeList.items.find((space: { name: string }) => space.name === "Pair Home").id;
    const members = await (await page.request.get(office + "/v1/app/devices?space=" + group)).json();
    expect(members.map((device: { name: string }) => device.name)).toEqual(["Pair Home PC"]);
  });

  // The browser must carry a new selection even if the preference write is
  // lost immediately before the preferred Hub disappears.
  await page.route("**/v1/app/space-view", (route) => route.abort());
  await switchSpace.click();
  await page.getByRole("radio", { name: "Pair Home", exact: true }).click();
  await expect(switchSpace).toHaveText(/Pair Home/);
  const selected = new URL(page.url()).searchParams.get("space");
  expect(selected).toMatch(/^space-/);
  expect((await page.request.post(home + "/__test/offline")).status()).toBe(204);
  await expect(label(page, "备用 Hub")).toBeVisible({ timeout: 12_000 });
  await expect(switchSpace).toHaveText(/Pair Home/);
  expect(new URL(page.url()).searchParams.get("space")).toBe(selected);
  await page.getByRole("button", { name: "设备", exact: true }).click();
  await expect(label(page, "Pair Home PC")).toBeVisible();
  await expect(label(page, "Pair Office PC")).toHaveCount(0);
  await page.screenshot({ path: info.outputPath("space-after-failover.png") });
  const cold = await page.context().newPage();
  await cold.goto(home + "/");
  await expect(label(cold, "备用 Hub")).toBeVisible({ timeout: 12_000 });
  await expect(cold.getByRole("button", { name: "切换空间", exact: true })).toHaveText(/Pair Home/);
  expect((await (await cold.request.get(office + "/v1/app/me")).json()).replyScope).toBe(officeProfile.replyScope);

  await test.step("Edit a space on the backup and sync it when the preferred Hub returns", async () => {
    await switchSpace.click();
    await page.getByRole("button", { name: "管理空间", exact: true }).click();
    const card = page.getByRole("dialog").getByText("Pair Home", { exact: true }).locator("..");
    await card.getByRole("button", { name: "重命名空间" }).click();
    await page.getByLabel("空间名称").fill("Pair Shared");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    const defaultCard = page.getByRole("dialog").getByText("默认空间", { exact: true }).locator("..");
    await expect(defaultCard.getByRole("button", { name: "删除空间" })).toHaveCount(0);
    await defaultCard.getByRole("button", { name: "重命名空间" }).click();
    await expect(page.getByLabel("空间名称")).toHaveValue("默认空间");
    await page.getByLabel("空间名称").fill("Pair Default");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByRole("dialog").getByText("Pair Default", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    await expect(switchSpace).toHaveText(/Pair Shared/);
    expect((await page.request.post(home + "/__test/online")).status()).toBe(204);
    await expect.poll(async () => {
      const listing = await (await page.request.get(home + "/v1/app/spaces")).json();
      return listing.items.filter((space: { id: string }) => space.id === "default" || space.id === selected);
    }, { timeout: 10_000 }).toEqual([{ id: "default", name: "Pair Default" }, { id: selected, name: "Pair Shared" }]);
    await page.getByRole("button", { name: "设置", exact: true }).click();
    const switchToPrimary = page.getByRole("button", { name: "切换到主 Hub", exact: true });
    const statusURL = home + "/v1/app/hub-pair/status";
    let attempts = 0;
    const probe = async (route: Route) => {
      if (route.request().headers().origin !== office) return route.fallback();
      attempts++;
      if (attempts === 1) {
        await route.fulfill({ status: 503, headers: { "Access-Control-Allow-Origin": office } });
      } else {
        await new Promise<void>((resolve) => setTimeout(resolve, 3_000));
        await route.continue();
      }
    };
    await page.route(statusURL, probe);
    await switchToPrimary.click();
    await expect(label(page, "正在切换…")).toBeVisible();
    // Allow the injected 3s delay, retry backoff and a cold page load the
    // same time as the reverse failover above.
    await expect(label(page, "主 Hub")).toBeVisible({ timeout: 12_000 });
    await page.unroute(statusURL, probe);
    expect(attempts).toBe(2);
    await expect(switchSpace).toHaveText(/Pair Shared/);
    expect((await (await page.request.get(home + "/v1/app/me")).json()).replyScope).toBe(officeProfile.replyScope);
    await switchSpace.click();
    await page.getByRole("radio", { name: "Pair Default", exact: true }).click();
    await expect(switchSpace).toHaveText(/Pair Default/);
  });
});
