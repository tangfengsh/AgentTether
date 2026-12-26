import { expect, test, type Page } from "@playwright/test";
import type { TimelineEvent, TimelinePage } from "../src/api";
import { parsePairURL, webPairURL } from "../src/links";
import { browserDictationFixture } from "./dictationFixture";

async function openMobileReview(phone: Page, item: "查看改动" | "查看报告") {
  await phone.getByRole("button", { name: "更多会话操作", exact: true }).tap();
  const menu = phone.getByRole("dialog");
  await expect(menu.getByRole("button", { name: "查看改动", exact: true })).toBeInViewport();
  await expect(menu.getByRole("button", { name: "查看报告", exact: true })).toBeInViewport();
  await menu.getByRole("button", { name: item, exact: true }).tap();
}

test("QR login, worker dispatch, live output, approvals, and notification landing", async ({ page, browser }, info) => {
  const origin = process.env.AGENTTETHER_UI_ORIGIN;
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (process.env.AGENTTETHER_UI_WRITE !== "1" || !origin || !admin) {
    throw new Error("Run against the isolated Go fixture with AGENTTETHER_UI_WRITE=1");
  }
  const failures: string[] = [];
  page.on("pageerror", (error) => failures.push(error.message));
  let subscribedAfter = 0;
  page.on("websocket", (socket) => {
    if (!socket.url().endsWith("/v1/app/live")) return;
    socket.on("framesent", ({ payload }) => {
      const frame = JSON.parse(payload.toString());
      if (frame.sessionId) subscribedAfter = frame.after;
    });
  });

  await test.step("Sign in and read the online worker", async () => {
    await page.route("**/v1/app/me", async (route) => {
      const response = await route.fetch();
      if (!response.ok()) return route.fulfill({ response });
      const profile = await response.json();
      await route.fulfill({ response, json: { ...profile, hubVersion: "0.0.1", latestWorkerVersion: "0.0.2" } });
    });
    await page.goto("/");
    await expect(page.getByText("Hub 管理端", { exact: true })).toBeVisible();
    await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.getByRole("button", { name: "设备", exact: true }).click();
    await expect(page.getByText("Hub 管理端", { exact: true })).toBeVisible();
    await expect(page.getByText("worker", { exact: true })).toBeVisible();
    await expect(page.getByText("在线", { exact: true })).toBeVisible();
    await expect(page.getByText("直连 Hub", { exact: true })).toBeVisible();
    await expect(page.getByText(`Hub v${process.env.AGENTTETHER_UI_RELEASE}`, { exact: true })).toBeVisible();
    await expect(page.getByText(`当前 Worker v${process.env.AGENTTETHER_UI_RELEASE}`, { exact: true })).toBeVisible();
    const latestWorker = `Hub 提供 Worker v${process.env.AGENTTETHER_UI_PUBLISHED_RELEASE}`;
    const versions = page.getByTestId("hub-versions");
    await expect(versions.getByText(latestWorker, { exact: true })).toBeVisible();
    await expect(page.getByText(latestWorker, { exact: true })).toHaveCount(1);
    await expect(page.getByText(/^最新发布 v/)).toHaveCount(0);
    const cookie = (await page.context().cookies()).find((value) => value.name === "__Host-agenttether");
    expect(cookie).toMatchObject({ httpOnly: true, secure: true, sameSite: "Strict" });
    const storage = await page.evaluate(() => ({ local: JSON.stringify(localStorage), session: JSON.stringify(sessionStorage) }));
    expect(storage.local + storage.session).not.toContain(admin);
  });

  await test.step("Explain a stalled Hub refresh and recover without signing in again", async () => {
    const devices = (url: URL) => url.pathname === "/v1/app/devices" && url.searchParams.get("view") === "overview";
    let resume = () => {};
    const hold = new Promise<void>((resolve) => { resume = resolve; });
    await page.route(devices, async (route) => {
      await hold;
      // An aborted fetch may disappear before the route is released.
      await route.continue().catch(() => {});
    });
    try {
      // Ask the Hub to invalidate the live dashboard instead of waiting for
      // the idle fallback poll. Keep the fixture's current space unchanged.
      const saved = await page.request.put("/v1/app/space-view", { headers: { Origin: origin }, data: { spaceId: "default" } });
      expect(saved.status()).toBe(204);
      await expect(page.getByText("正在确认电脑状态", { exact: true }).first()).toBeVisible({ timeout: 18_000 });
      await expect(page.getByText("worker", { exact: true })).toBeVisible();
      await expect(page.getByRole("alert").filter({ hasText: /读取设备/ })).toHaveCount(0);
    } finally {
      resume();
      await page.unroute(devices);
    }
    await expect(page.getByText("设备加载较慢，正在重试…", { exact: true })).toHaveCount(0);
    await expect(page.getByText("在线", { exact: true })).toBeVisible();
  });

  await test.step("Create one-line installation commands for Windows and Mac", async () => {
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    await button("添加电脑").click();
    await button("生成安装命令").click();
    const command = page.getByLabel("安装命令", { exact: true });
    await expect(command).toHaveValue(/^\.\\agenttether-worker-windows-amd64\.exe install -invite 'at-worker-v1\.[A-Za-z0-9_-]+' -observe-agents$/);
    await button("同步这台电脑当前用户的 Agent 会话").click();
    await expect(command).toHaveValue(/ -observe-agents=false$/);
    await button("同步这台电脑当前用户的 Agent 会话").click();
    await button("Mac Apple 芯片").click();
    await expect(command).toHaveValue(/^chmod \+x \.\/agenttether-worker-darwin-arm64 && .* -observe-agents$/);
    await button("关闭").click();
  });

  await test.step("Follow the system and remember each client's appearance", async () => {
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveAttribute("data-appearance", "system");
    await expect(page.getByTestId("app-safe-area")).toHaveCSS("background-color", "rgb(19, 26, 23)");
    await page.getByRole("button", { name: "设置", exact: true }).click();
    await page.getByRole("button", { name: "外观", exact: true }).click();
    await expect(page.getByRole("radio", { name: "跟随系统", exact: true })).toBeChecked();
    await page.getByRole("radio", { name: "浅色", exact: true }).click();
    await expect(page.getByTestId("app-safe-area")).toHaveCSS("background-color", "rgb(244, 246, 242)");
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("data-appearance", "light");
    const other = await browser.newContext({ colorScheme: "dark", ignoreHTTPSErrors: true });
    try {
      const second = await other.newPage();
      await second.goto(origin);
      await expect(second.locator("html")).toHaveAttribute("data-appearance", "system");
      await expect(second.locator("html")).toHaveAttribute("data-theme", "dark");
    } finally {
      await other.close();
    }
    await page.getByRole("button", { name: "设置", exact: true }).click();
    await page.getByRole("button", { name: "外观", exact: true }).click();
    await page.getByRole("radio", { name: "深色", exact: true }).click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await page.screenshot({ path: info.outputPath("appearance-dark.png") });
    await page.getByRole("radio", { name: "跟随系统", exact: true }).click();
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await page.getByRole("button", { name: "关闭", exact: true }).click();
  });

  await test.step("Manage one Worker update policy and request a device update from Settings", async () => {
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    const mode = (name: string) => page.getByRole("radio", { name, exact: true });
    await expect(button("更新设置")).toHaveCount(0);
    await button("设置").click();
    await button("Worker 更新").click();
    await expect(mode("自动更新")).toBeChecked();
    await expect(mode("跟随 Hub")).toHaveCount(0);
    await expect(button("立即更新")).toBeDisabled();
    await mode("手动更新").click();
    await expect(mode("手动更新")).toBeChecked();
    const response = await page.request.get("/v1/app/worker-updates");
    expect(response.ok()).toBe(true);
    const settings = await response.json();
    expect(settings.defaultMode).toBe("manual");
    expect(Object.values(settings.devices)).toContainEqual(expect.objectContaining({ job: expect.objectContaining({ state: "canceled" }) }));
    await page.screenshot({ path: info.outputPath("worker-update-policy.png"), fullPage: true });

    const requested = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith("/updates"));
    await button("立即更新").click();
    const update = await requested;
    expect(update.status()).toBe(202);
    expect(await update.json()).toMatchObject({ version: process.env.AGENTTETHER_UI_PUBLISHED_RELEASE, state: "queued" });
    await expect(page.getByText("等待电脑接收", { exact: true })).toBeVisible();
    await mode("自动更新").click();
    await expect(mode("自动更新")).toBeChecked();
    await button("关闭").click();
  });

  await test.step("Keep the desktop session list beside the open timeline", async () => {
    await page.getByRole("button", { name: "会话", exact: true }).click();
    const row = page.getByRole("button", { name: "打开会话 manual session fixture", exact: true });
    const history = page.getByRole("button", { name: "历史记录", exact: true });
    const back = page.getByRole("button", { name: "返回会话", exact: true });
    const recentResponse = page.waitForResponse((response) => response.ok() && response.url().endsWith("/timeline"));
    await row.click();
    const timelineResponse = await recentResponse;
    const recent = await timelineResponse.json() as TimelinePage;
    expect(recent.events).toHaveLength(50);
    expect(recent.before).toBeDefined();
    await expect(page.getByText("Hub 实时连接", { exact: true })).toBeVisible();
    await expect.poll(() => subscribedAfter).toBe(recent.through);
    await expect(page.getByRole("heading", { name: "manual session fixture", exact: true })).toBeVisible();
    // Exercise the actual operator endpoint, signed Hub/Worker transport and
    // history index. The fixture has a registered project but no terminal opt-in.
    const ownerChecks = await page.evaluate(async url => {
      const session = new URL(url).pathname.replace(/\/timeline$/, "");
      const post = async (input: object) => {
        const res = await fetch(session + "/tools", { method: "POST", headers: {"Content-Type":"application/json"}, body: JSON.stringify(input) });
        return { status: res.status, body: await res.text() };
      };
      const search = await fetch("/v1/app/sessions?q=Timeline%20archive%20012");
      const matches = await search.json();
      const rule = "mute-" + session.split("/").at(-1);
      const setRule = async (mode: string) => {
        const saved = await fetch("/v1/app/notification-rules/" + rule, {
          method:"PUT",headers:{"Content-Type":"application/json"},body:JSON.stringify({mode}),
        });
        if (!saved.ok) throw Error(await saved.text());
        return (await (await fetch("/v1/app/spaces")).json()).notifications?.[rule];
      };
      return {
        history: matches.some((row: {id:string}) => session.endsWith("/"+row.id)),
        file: await post({kind:"file",path:"baseline.txt"}),
        invalid: await post({kind:"file",path:"../baseline.txt"}),
        terminal: await post({kind:"terminal-open",handle:"terminal-fixture"}),
        muted: await setRule("off"),
        unmuted: await setRule("on"),
      };
    }, timelineResponse.url());
    expect(ownerChecks.history).toBe(true);
    expect(ownerChecks.file.status, ownerChecks.file.body).toBe(200);
    expect(JSON.parse(ownerChecks.file.body).text).toBe("initial");
    expect(ownerChecks.invalid.status).toBe(400);
    expect(ownerChecks.terminal.body).toContain("terminal_disabled");
    expect(ownerChecks.muted).toBe("off");
    expect(ownerChecks.unmuted).not.toBe("off");
    // The sidebar clamps to 356 or 290 px, including its divider, page padding and list borders.
    for (const [width, sidebarWidth] of [[1907, 356], [900, 290]] as const) {
      await page.setViewportSize({ width, height: 900 });
      await expect.poll(async () => (await row.boundingBox())?.width).toBe(sidebarWidth - 1 - 32 - 2);
      const [rowBox, historyBox, backBox] = await Promise.all([row.boundingBox(), history.boundingBox(), back.boundingBox()]);
      if (!rowBox || !historyBox || !backBox) throw new Error("Desktop session controls must be visible");
      expect(Math.max(rowBox.x + rowBox.width, historyBox.x + historyBox.width)).toBeLessThan(backBox.x);
    }
    await page.screenshot({ path: info.outputPath("desktop-session-panes.png"), fullPage: true });

    const timeline = page.getByTestId("session-timeline");
    await expect(timeline.getByText("manual session fixture", { exact: true })).toBeInViewport();
    const failure = timeline.getByRole("alert").filter({ hasText: "HTTP 502" });
    await expect(failure.getByText("回合失败", { exact: true })).toBeInViewport();
    await expect(timeline.getByText("Retrying an upstream failure")).toHaveCount(0);
    await expect(timeline.getByText("Timeline archive 050", { exact: true })).toHaveCount(0);
    await expect.poll(() => timeline.evaluate((element) => element.scrollHeight - element.scrollTop - element.clientHeight)).toBeLessThan(4);
    const previousHeight = await timeline.evaluate((element) => element.clientHeight);
    await page.setViewportSize({ width: 900, height: 740 });
    // The previous layout is also at the bottom. Wait for the resize before
    // scrolling up so the resize handler cannot undo the simulated scroll.
    await expect.poll(() => timeline.evaluate((element) => element.clientHeight)).toBeLessThan(previousHeight);
    await expect.poll(() => timeline.evaluate((element) => element.scrollHeight - element.scrollTop - element.clientHeight)).toBeLessThan(4);
    const first = recent.events[0];
    if (!first?.text) throw new Error("The oldest message in the recent fixture is missing");
    const boundary = timeline.getByText(first.text, { exact: true });
    const earlierResponse = page.waitForResponse((response) => response.ok() && response.url().includes("/timeline?before="));
    const autoLoad = page.waitForRequest((request) => request.url().includes("/timeline?before="), { timeout: 1000 }).catch(() => undefined);
    const beforeTop = await boundary.evaluate((element) => {
      const scroll = element.closest<HTMLElement>('[data-testid="session-timeline"]');
      if (!scroll) throw new Error("Timeline scroll container is missing");
      scroll.scrollTop = 0;
      return element.getBoundingClientRect().top;
    });
    if (!await autoLoad) {
      await timeline.getByRole("button", { name: "加载更早消息", exact: true }).evaluate((button: HTMLElement) => button.click());
    }
    const earlier = await (await earlierResponse).json() as TimelinePage;
    expect(earlier.events).toHaveLength(50);
    expect(earlier.events.some((event) => event.seq === first.seq)).toBe(false);
    await expect(timeline.getByText("Timeline archive 050", { exact: true })).toHaveCount(1);
    await expect.poll(async () => Math.abs(await boundary.evaluate((element) => element.getBoundingClientRect().top) - beforeTop)).toBeLessThan(5);

    await page.getByRole("button", { name: "收起会话列表", exact: true }).click();
    await expect(row).toBeHidden();
    await expect(timeline).toBeVisible();
    await expect(back).toBeVisible();
    await page.getByRole("button", { name: "展开会话列表", exact: true }).click();
    await expect(row).toBeVisible();

    await back.click();
    await expect(page.getByRole("heading", { name: "最近会话", exact: true })).toBeVisible();
    await page.setViewportSize({ width: 1240, height: 820 });
  });

  const mobile = await browser.newContext({
    locale: "zh-CN",
    baseURL: origin, ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 },
    deviceScaleFactor: 2, isMobile: true, hasTouch: true, permissions: ["notifications"],
  });
  try {
    const phone = await mobile.newPage();
    const more = phone.getByRole("button", { name: "更多会话操作", exact: true });
    let sockets = 0;
    let readySockets = 0;
    let resumedAfter = 0;
    phone.on("websocket", (socket) => {
      if (!socket.url().endsWith("/v1/app/live")) return;
      sockets++;
      socket.on("framereceived", ({ payload }) => {
        if (JSON.parse(payload.toString()).type === "ready") readySockets++;
      });
      socket.on("framesent", ({ payload }) => {
        const frame = JSON.parse(payload.toString());
        if (sockets === 2 && frame.sessionId) resumedAfter = frame.after;
      });
    });
    phone.on("pageerror", (error) => failures.push(error.message));
    await phone.addInitScript(() => {
      const BrowserSocket = window.WebSocket;
      const live = new Set<WebSocket>();
      class SocketFixture extends BrowserSocket {
        constructor(address: string | URL, protocols?: string | string[]) {
          super(address, protocols);
          if (String(address).includes("/v1/app/live")) {
            live.add(this);
            this.addEventListener("close", () => live.delete(this), { once: true });
          }
        }
      }
      window.WebSocket = SocketFixture;
      Reflect.set(window, "disconnectFixtureTimeline", () => live.forEach((socket) => socket.close()));
    });
    await test.step("Redeem a one-use link and confirm the private Hub origin", async () => {
      // The test browser runs on the Hub host and can reach its loopback fixture.
      const grant = await page.request.post("/v1/app/link-codes", { headers: { Origin: origin } });
      expect(grant.status()).toBe(201);
      const link = await grant.json();
      expect(link.origin).toBe(origin);
      await phone.goto(webPairURL(link));
      await expect(phone.getByText("确认连接 Hub", { exact: true })).toBeVisible();
      await expect.poll(() => new URL(phone.url()).hash).toBe("");
      await phone.getByRole("button", { name: "确认登录", exact: true }).click();
      await expect(phone.getByRole("button", { name: "派活", exact: true })).toBeVisible();
      await expect.poll(() => readySockets).toBe(1);
      expect(sockets).toBe(1);
      const consumed = await mobile.request.post("/v1/app/pair", { headers: { Origin: origin }, data: { code: link.code, client: "web" } });
      expect(consumed.status()).toBe(401);
    });

    await test.step("Measure the current Hub and show why browser push is unavailable", async () => {
      await phone.getByRole("button", { name: "设置", exact: true }).tap();
      const settings = phone.getByRole("dialog");
      await settings.getByRole("button", { name: "测试 Hub 延迟", exact: true }).tap();
      await expect(settings.getByText(origin + "/v1/app/latency", { exact: true })).toBeVisible();
      await expect(settings.getByText(/^当前 Hub · \d+ ms$/)).toBeVisible();
      await settings.getByRole("button", { name: "通知", exact: true }).tap();
      await expect(settings.getByText("Hub 尚未启用浏览器推送", { exact: true })).toBeVisible();
      await phone.screenshot({ path: info.outputPath("mobile-hub-latency.png"), animations: "disabled" });
      await settings.getByRole("button", { name: "关闭", exact: true }).tap();
    });

    let session = "";
    await test.step("Dispatch a task and read the live session", async () => {
      await phone.getByRole("button", { name: "派活", exact: true }).click();
      const send = phone.getByRole("button", { name: "发送任务", exact: true });
      const codex = phone.getByRole("radio", { name: "Codex", exact: true });
      await expect(codex).toBeChecked();
      if (process.env.AGENTTETHER_UI_CLAUDE === "1") {
        const claude = phone.getByRole("radio", { name: "Claude Code", exact: true });
        await claude.click();
        await expect(claude).toBeChecked();
        await codex.click();
        await expect(codex).toBeChecked();
      }
      await phone.getByLabel("任务指令").fill("Exercise the AgentTether browser flow.");
      await expect(send).toBeDisabled();
      await phone.getByRole("button", { name: "选择项目", exact: true }).click();
      const search = phone.getByLabel("搜索项目");
      await search.fill("no-such-project");
      await expect(phone.getByText("没有匹配的项目。", { exact: true })).toBeVisible();
      await search.fill("work");
      await phone.getByRole("button", { name: "Work", exact: true }).click();
      let timelineReady = false;
      const timelineRoute = "**/v1/app/sessions/*/timeline";
      await phone.route(timelineRoute, (request) => timelineReady
        ? request.continue() : request.fulfill({ status: 503, json: { error: "Fixture unavailable" } }));
      await send.click();
      await expect(phone.getByText("最近消息暂未加载，正在重试", { exact: true })).toBeVisible();
      await expect(phone.getByText("Hub 实时连接", { exact: true })).toBeVisible();
      expect(sockets).toBe(1);
      timelineReady = true;
      await phone.getByRole("button", { name: "重新加载消息", exact: true }).tap();
      await expect(phone.getByText("Hub 实时连接", { exact: true })).toBeVisible();
      await expect(phone.getByText("initial output", { exact: true })).toBeVisible();
      await phone.unroute(timelineRoute);
      await mobile.setOffline(true);
      await phone.evaluate(() => Reflect.get(window, "disconnectFixtureTimeline")());
      await expect(phone.getByText("Hub 重连中", { exact: true })).toBeVisible();
      await expect(phone.getByText("initial output", { exact: true })).toHaveCount(1);
      await expect(phone.getByText("电脑离线，回复最多排队 24 小时", { exact: true })).toHaveCount(0);
      await mobile.setOffline(false);
      await expect.poll(() => readySockets).toBe(2);
      await expect.poll(() => resumedAfter).toBeGreaterThan(0);
      await expect(phone.getByText("Hub 实时连接", { exact: true })).toBeVisible();
      await expect(phone.getByText("initial output", { exact: true })).toHaveCount(1);
      expect(sockets).toBe(2);
      session = new URL(phone.url()).searchParams.get("session") ?? "";
      expect(session).toMatch(/^t-task-/);
      await phone.screenshot({ path: info.outputPath("mobile-live.png"), fullPage: true });
    });

    let approval = "";
    await test.step("Read the inbox and route a notification to its exact approval", async () => {
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
      await phone.getByRole("button", { name: /^待审批/ }).click();
      await expect(phone.getByText("待我处理", { exact: true })).toBeVisible();
      expect(sockets).toBe(2);
      await expect(phone.getByText(/test protected operation/)).toBeVisible();
      await expect(phone.getByText("回本机审批", { exact: true })).toBeVisible();
      const inbox = await mobile.request.get("/v1/app/approvals");
      expect(inbox.ok()).toBeTruthy();
      const pending = (await inbox.json()) as { sessionId: string; id: string }[];
      approval = pending.find((value) => value.sessionId === session)?.id ?? "";
      expect(approval).toMatch(/^approval-/);

      // Exercise the real service worker click handler without external push credentials.
      await phone.evaluate(async () => {
        await navigator.serviceWorker.register("/notification-worker.js");
        await navigator.serviceWorker.ready;
      });
      const worker = mobile.serviceWorkers()[0];
      expect(worker).toBeTruthy();
      if (!worker) throw new Error("notification service worker was not activated");
      await worker.evaluate(async (data) => {
        // Native notification delivery needs a provider and an interactive OS.
        // Feed its click data to the actual registered service-worker listener.
        const event = new Event("notificationclick");
        let handled: Promise<unknown> | undefined;
        Object.defineProperties(event, {
          notification: { value: { data, close() {} } },
          waitUntil: { value: (promise: Promise<unknown>) => { handled = promise; } },
        });
        globalThis.dispatchEvent(event);
        await handled;
      }, { sessionId: session, approvalId: approval });
      await expect.poll(() => new URL(phone.url()).searchParams.get("approval")).toBe(approval);
      await expect(phone.getByText(/test protected operation/).first()).toBeVisible();
      await phone.getByRole("button", { name: "批准", exact: true }).click();
      await phone.getByRole("button", { name: "确认批准", exact: true }).click();
      await expect(phone.getByText("first approval accept", { exact: true }).filter({ visible: true })).toBeVisible();
    });

    await test.step("Keep the mobile composer and controls within a short viewport", async () => {
      await phone.setViewportSize({ width: 390, height: 520 });
      const timeline = phone.getByTestId("session-timeline");
      await expect.poll(() => timeline.evaluate((element) => element.clientHeight)).toBeGreaterThanOrEqual(280);
      await expect(phone.getByRole("button", { name: "派活", exact: true })).toHaveCount(0);
      await expect(phone.getByRole("button", { name: "设备", exact: true })).toHaveCount(0);
      await phone.getByRole("textbox", { name: "追加指令", exact: true }).fill("follow-up from the phone");
      const send = phone.getByRole("button", { name: "发送追加指令", exact: true });
      await expect(send).toBeVisible();
      const box = await send.boundingBox();
      expect(box).toBeTruthy();
      if (box) expect(box.y + box.height).toBeLessThanOrEqual(521);
      expect(await phone.locator('meta[name="viewport"]').getAttribute("content")).toContain("viewport-fit=cover");
      await send.click();
      await expect(phone.getByText("follow-up from the phone", { exact: true }).filter({ visible: true })).toBeVisible();
      await phone.getByRole("button", { name: "停止任务", exact: true }).click();
      await phone.getByRole("button", { name: "确认停止", exact: true }).click();
      await expect(phone.getByText("已停止", { exact: true }).last()).toBeVisible();
      const task = await mobile.request.get(`/v1/app/tasks/${session.slice(2)}`);
      expect(await task.json()).toMatchObject({ status: "stopped", projectId: "work" });
      await phone.screenshot({ path: info.outputPath("mobile-stopped.png"), fullPage: true });
      const remove = phone.getByRole("button", { name: "删除会话", exact: true });
      await more.click();
      await remove.click();
      await phone.getByRole("button", { name: "取消", exact: true }).click();
      expect((await mobile.request.get(`/v1/app/sessions/${session}/timeline`)).status()).toBe(200);
      await more.click();
      await remove.click();
      await phone.getByRole("button", { name: "确认删除", exact: true }).click();
      await expect(phone.getByText("会话已删除", { exact: true })).toBeVisible();
      await expect(phone.getByRole("button", { name: "设备", exact: true })).toBeVisible();
      expect((await mobile.request.get(`/v1/app/sessions/${session}/timeline`)).status()).toBe(404);
    });
    expect(failures).toEqual([]);
  } finally {
    await mobile.close();
  }
});

test("the public mobile Web entrance pairs, dispatches, and receives WSS frames", async ({ page, browser }, info) => {
  test.setTimeout(120_000); // This journey covers pairing, media, project creation and Worker reconnects.
  const origin = process.env.AGENTTETHER_UI_MOBILE_ORIGIN;
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  test.skip(!origin, "requires the isolated mobile Web origin");
  if (!origin || !admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw new Error("Run against the isolated Go fixture");

  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "连接手机", exact: true }).click();
  await expect(page.getByText(`连接地址 ${origin}`, { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "内网手机浏览器", exact: true })).toHaveCount(0);
  const generate = page.getByRole("button", { name: "生成登录二维码", exact: true });
  const qr = page.getByLabel("二维码链接");
  await generate.click();
  await expect(qr).toHaveValue(/^agenttether:\/\/link\?/);
  const appLink = parsePairURL(await qr.inputValue());
  expect(appLink.origin).toBe(origin);
  await page.getByRole("button", { name: "外网手机浏览器", exact: true }).click();
  await expect(qr).toHaveCount(0);
  await generate.click();
  await expect(qr).toHaveValue(/^https:\/\/localhost:\d+\/#pair=/);
  const link = new URL(await qr.inputValue());
  expect(link.origin).toBe(origin);

  const mobile = await browser.newContext({
    locale: "zh-CN",
    baseURL: origin, ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 },
    deviceScaleFactor: 2, isMobile: true, hasTouch: true,
    userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Safari/604.1",
  });
  try {
    const phone = await mobile.newPage();
    const more = phone.getByRole("button", { name: "更多会话操作", exact: true });
    const dictation = await browserDictationFixture(phone);
    const frames: string[] = [];
    phone.on("websocket", (socket) => {
      if (new URL(socket.url()).pathname === "/v1/app/live") {
        socket.on("framereceived", ({ payload }) => frames.push(payload.toString()));
      }
    });
    const landing = await phone.goto("/");
    expect(landing?.headers()["accept-ch"]).toContain("Sec-CH-UA-Model");
    expect(landing?.headers()["permissions-policy"]).toContain("microphone=(self)");
    await expect(phone.getByRole("heading", { name: "扫码登录" })).toBeVisible();
    await expect(phone.getByText("手机端", { exact: true })).toBeVisible();
    await expect(phone.getByLabel("Hub 密码或管理员令牌")).toHaveCount(0);
    expect((await mobile.request.get("/v1/app/devices")).status()).toBe(401);
    expect((await mobile.request.get("/v1/app/sessions/t-unavailable/timeline")).status()).toBe(401);
    expect((await mobile.request.get("/v1/app/session-projects")).status()).toBe(401);

    await phone.goto(webPairURL(appLink));
    const confirm = phone.getByRole("button", { name: "确认登录", exact: true });
    await expect(confirm).toBeVisible();
    await expect.poll(() => new URL(phone.url()).hash).toBe("");
    await confirm.click();
    const rows = phone.getByRole("button", { name: /^打开会话 / });
    const existing = phone.getByRole("button", { name: "打开会话 manual session fixture", exact: true });
    const claude = phone.getByRole("button", { name: "打开会话 Claude fixture question", exact: true });
    const archive = phone.getByRole("button", { name: "打开会话 Earlier request 01", exact: true });
    await expect(phone.getByRole("heading", { name: "最近会话" })).toBeVisible();
    await expect.poll(() => frames.some((frame) => JSON.parse(frame).type === "ping"), { timeout: 10_000 }).toBe(true);
    await expect(phone.getByText("手机端", { exact: true })).toBeVisible();
    await expect(rows).toHaveCount(10);
    await expect(archive).toHaveCount(0);
    await expect(existing).toBeVisible();
    await expect(claude.getByText("worker", { exact: true })).toBeVisible();
    await expect(claude.getByText("· Claude Code", { exact: true })).toBeVisible();
    const order = await rows.evaluateAll((buttons) => buttons.map((row) => row.getAttribute("aria-label")));
    expect(order.indexOf("打开会话 Claude fixture question")).toBeLessThan(order.indexOf("打开会话 manual session fixture"));
    await expect(phone.getByRole("button", { name: "查看审批", exact: true })).toBeVisible();
    await phone.screenshot({ path: info.outputPath("mobile-overview.png"), fullPage: true });

    await test.step("Scroll through recent sessions without losing a page when the head refreshes", async () => {
      const list = phone.getByTestId("session-list-scroll");
      await expect(phone.getByText("每台电脑最多 10 条", { exact: true })).toHaveCount(0);
      await list.evaluate((node) => { node.scrollTop = node.scrollHeight; });
      await expect(rows).toHaveCount(20);
      const pastPage = await rows.evaluateAll((buttons) => buttons.map((row) => row.getAttribute("aria-label")));
      expect(new Set(pastPage).size).toBe(20);
      await phone.waitForResponse((response) => {
        const url = new URL(response.url());
        return url.pathname === "/v1/app/sessions" && url.searchParams.get("limit") === "11" && !url.searchParams.has("before");
      });
      await expect(rows).toHaveCount(20);
      await list.evaluate((node) => { node.scrollTop = node.scrollHeight; });
      await expect(rows).toHaveCount(30);
      await phone.screenshot({ path: info.outputPath("mobile-recent-next-page.png") });
      await phone.reload();
      await expect(rows).toHaveCount(10);
    });

    await test.step("Keep mobile settings readable with a short viewport", async () => {
      await phone.setViewportSize({ width: 320, height: 580 });
      await mobile.grantPermissions(["clipboard-read", "clipboard-write"], { origin });
      await phone.getByRole("button", { name: "设置", exact: true }).tap();
      const settings = phone.getByRole("dialog");
      await expect(settings.getByText("当前 Hub", { exact: true })).toBeVisible();
      await settings.getByRole("button", { name: "复制地址", exact: true }).tap();
      await expect(settings.getByRole("button", { name: "已复制", exact: true })).toBeVisible();
      expect(await phone.evaluate(() => navigator.clipboard.readText())).toBe(origin);
      await expect(settings.getByRole("heading", { name: "账号管理", exact: true })).toBeVisible();
      await expect(settings.getByRole("button", { name: "退出登录", exact: true })).toBeInViewport();
      await phone.screenshot({ path: info.outputPath("mobile-settings.png") });
      await settings.getByRole("button", { name: "语言", exact: true }).tap();
      await expect(settings.getByRole("radio", { name: "跟随系统", exact: true })).toBeChecked();
      await settings.getByRole("button", { name: "关闭", exact: true }).tap();
      await phone.setViewportSize({ width: 390, height: 844 });
    });

    await test.step("Keep the space switch beside the session view on a narrow phone", async () => {
      await phone.setViewportSize({ width: 320, height: 640 });
      const switchSpace = phone.getByRole("button", { name: "切换空间", exact: true });
      const projects = phone.getByRole("radio", { name: "按项目", exact: true });
      const longName = "华东现场环境联调和自动化回归验证空间";
      const expectSameRow = async () => {
        const [view, space] = await Promise.all([projects.boundingBox(), switchSpace.boundingBox()]);
        if (!view || !space) throw new Error("Session view and space switch must be visible");
        expect(space.x).toBeGreaterThanOrEqual(view.x + view.width);
        expect(space.x + space.width).toBeLessThanOrEqual(320);
        expect(space.height).toBeGreaterThanOrEqual(44);
        expect(Math.abs(space.y + space.height / 2 - view.y - view.height / 2)).toBeLessThan(2);
      };
      await expect(switchSpace).toHaveText(/^全部/);
      await expectSameRow();
      await switchSpace.tap();
      await phone.getByRole("button", { name: "新建空间", exact: true }).tap();
      await phone.getByLabel("空间名称", { exact: true }).fill(longName);
      await phone.getByRole("button", { name: "创建空间", exact: true }).tap();
      await expect(switchSpace).toHaveText(new RegExp(longName));
      await expectSameRow();
      await phone.getByRole("button", { name: "待审批", exact: true }).tap();
      await expect(phone.getByRole("heading", { name: "待我处理" })).toBeVisible();
      await expect(switchSpace).toBeInViewport();
      await phone.getByRole("button", { name: "设备", exact: true }).tap();
      await expect(phone.getByRole("heading", { name: "工作电脑" })).toBeVisible();
      await switchSpace.tap();
      await expect(phone.getByRole("radio", { name: longName, exact: true })).toBeChecked();
      await phone.getByRole("radio", { name: "默认空间", exact: true }).tap();
      await expect(switchSpace).toHaveText(/默认空间/);
      await expect(rows).toHaveCount(10);
      await phone.setViewportSize({ width: 390, height: 844 });
    });

    await test.step("Switch between projects and recent sessions and collapse project rows", async () => {
      const recent = phone.getByRole("radio", { name: "按最新", exact: true });
      const projects = phone.getByRole("radio", { name: "按项目", exact: true });
      await expect(recent).toBeChecked();
      await projects.click();
      await expect(projects).toBeChecked();
      const workProject = phone.getByRole("button", { name: "Work · worker", exact: true });
      await expect(workProject).toHaveAttribute("aria-expanded", "false");
      await expect(rows).toHaveCount(0);
      await workProject.click();
      await expect(workProject).toHaveAttribute("aria-expanded", "true");
      await expect(rows).toHaveCount(10);
      await expect(existing).toBeVisible();
      await expect(archive).toHaveCount(0);
      await phone.screenshot({ path: info.outputPath("mobile-project-sessions.png"), fullPage: true });
      await phone.getByRole("button", { name: "加载更早的会话", exact: true }).scrollIntoViewIfNeeded();
      await expect(rows).toHaveCount(20);
      await phone.screenshot({ path: info.outputPath("mobile-project-next-page.png") });
      await phone.getByRole("button", { name: "全部收起", exact: true }).click();
      await expect(workProject).toHaveAttribute("aria-expanded", "false");
      await expect(rows).toHaveCount(0);
      await workProject.click();
      await phone.getByRole("button", { name: "查看项目历史", exact: true }).click();
      await expect(phone.getByRole("heading", { name: "Work", exact: true })).toBeVisible();
      await expect(phone.getByRole("button", { name: "切换空间", exact: true })).toBeInViewport();
      await expect(rows).toHaveCount(40);
      await phone.getByRole("button", { name: "加载更早的会话", exact: true }).click();
      await expect(archive).toBeVisible();
      await phone.getByRole("button", { name: "返回项目", exact: true }).click();
      await expect(workProject).toHaveAttribute("aria-expanded", "true");
      await recent.click();
      await expect(rows).toHaveCount(10);
    });

    await test.step("Explain when WorkBuddy cannot receive tasks on this computer", async () => {
      await phone.getByRole("button", { name: "派活", exact: true }).click();
      await expect(phone.getByRole("radio", { name: "WorkBuddy", exact: true })).toHaveCount(0);
      await expect(phone.getByText(/WorkBuddy.*暂不可在这台电脑派活/)).toBeVisible();
      await expect(phone.getByRole("button", { name: "查看 WorkBuddy 会话", exact: true })).toHaveCount(0);
      await phone.getByRole("button", { name: "关闭", exact: true }).click();
    });

    await phone.getByRole("button", { name: "历史记录", exact: true }).click();
    await expect(phone.getByRole("heading", { name: "会话历史" })).toBeVisible();
    const computerPicker = phone.getByRole("button", { name: "筛选电脑", exact: true });
    const agentPicker = phone.getByRole("button", { name: "筛选 Agent", exact: true });
    await computerPicker.click();
    await phone.getByRole("button", { name: "worker", exact: true }).click();
    await agentPicker.click();
    await phone.getByRole("button", { name: "WorkBuddy", exact: true }).click();
    await expect(phone.getByRole("button", { name: "打开会话 WorkBuddy deletion fixture", exact: true })).toBeVisible();
    await agentPicker.click();
    await phone.getByRole("button", { name: "Claude Code", exact: true }).click();
    await expect(rows).toHaveCount(1);
    await expect(claude).toBeVisible();
    const search = phone.getByRole("textbox", { name: "搜索会话" });
    await search.fill("no-such-thread");
    await expect(phone.getByText("没有符合条件的会话。", { exact: true })).toBeVisible();
    await phone.getByRole("button", { name: "清空搜索", exact: true }).click();
    await expect(claude).toBeVisible();
    await claude.click();
    await expect(phone.getByText("Claude fixture response", { exact: true }).filter({ visible: true })).toBeVisible();
    const claudeRunBar = phone.getByTestId("session-run-bar");
    await expect(claudeRunBar.getByText("在 Claude Code 原终端按 Ctrl+C 停止当前回合")).toBeVisible();
    await expect(claudeRunBar.getByRole("button", { name: "停止当前回合", exact: true })).toHaveCount(0);
    const questionHistory = phone.getByTestId("claude-question-history");
    await expect(questionHistory.getByText("选择要处理的范围", { exact: true })).toBeVisible();
    const pendingQuestion = phone.getByTestId("pending-claude-question");
    await expect(pendingQuestion).toBeInViewport();
    await pendingQuestion.getByRole("button", { name: "查看问题", exact: true }).click();
    const questionCard = phone.getByTestId("claude-question-card");
    await expect(questionCard.getByText("仅供查看", { exact: true })).toBeVisible();
    await expect(questionCard).toContainText("这个问题暂时只能在原终端回答");
    await expect(questionCard.getByRole("radio")).toHaveCount(0);
    await expect(questionCard.getByText("同步网页上的选择提示", { exact: true })).toBeVisible();
    await expect(questionCard.getByRole("button", { name: "提交回答", exact: true })).toHaveCount(0);
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-claude-question.png") });
    await phone.getByRole("button", { name: "关闭", exact: true }).click();
    await expect(phone.getByRole("button", { name: "添加附件", exact: true })).toHaveCount(0);
    const crossApproval = phone.getByTestId("cross-session-approval");
    await expect(crossApproval).toBeInViewport();
    await crossApproval.getByRole("button", { name: "查看审批", exact: true }).click();
    await expect.poll(() => new URL(phone.url()).searchParams.get("approval")).toBeTruthy();
    await expect(phone.getByTestId("timeline-controls").getByText("回本机审批")).toBeVisible();
    await phone.getByRole("button", { name: "返回会话", exact: true }).click();
    await expect(agentPicker).toHaveText(/Claude Code/);
    await agentPicker.click();
    await phone.getByRole("button", { name: "Codex", exact: true }).click();
    await expect(rows).toHaveCount(40);
    await expect(archive).toHaveCount(0);
    await phone.screenshot({ path: info.outputPath("mobile-history.png"), fullPage: true });
    await phone.getByRole("button", { name: "加载更早的会话", exact: true }).click();
    await expect(archive).toBeVisible();
    await archive.click();
    await expect(phone.getByRole("heading", { name: "Earlier request 01", exact: true })).toBeVisible();
    await phone.reload();
    await expect(phone.getByRole("heading", { name: "Earlier request 01", exact: true })).toBeVisible();
    await expect(phone.getByText("Earlier output", { exact: true }).filter({ visible: true })).toBeVisible();
    await phone.getByRole("button", { name: "返回会话", exact: true }).click();
    await expect(phone.getByRole("heading", { name: "最近会话" })).toBeVisible();
    await existing.click();
    await expect(phone.getByRole("heading", { name: "manual session fixture", exact: true })).toBeVisible();
    const detailURL = phone.url();
    const root = phone.locator("html");
    const touchCanceled = (clientX: number) => phone.evaluate((x) => {
      const target = document.documentElement;
      const contact = new Touch({ identifier: 1, target, clientX: x, clientY: 200 });
      const touch = new TouchEvent("touchstart", { touches: [contact], bubbles: true, cancelable: true });
      return !target.dispatchEvent(touch);
    }, clientX);
    await expect(root).not.toHaveAttribute("data-agenttether-home", "");
    expect(await touchCanceled(5)).toBe(false);
    await phone.goBack();
    await expect(phone.getByRole("heading", { name: "最近会话", exact: true })).toBeVisible();
    expect(new URL(phone.url()).origin).toBe(origin);
    expect(new URL(phone.url()).searchParams.has("session")).toBe(false);
    await expect(root).toHaveCSS("overscroll-behavior-x", "none");
    expect(await touchCanceled(5)).toBe(true);
    expect(await touchCanceled(190)).toBe(false);
    await phone.goForward();
    await expect(phone.getByRole("heading", { name: "manual session fixture", exact: true })).toBeVisible();
    expect(phone.url()).toBe(detailURL);
    await expect(root).not.toHaveAttribute("data-agenttether-home", "");
    await test.step("Give a long transcript most of the short mobile viewport", async () => {
      const timeline = phone.getByTestId("session-timeline");
      await expect(timeline.getByRole("alert").filter({ hasText: "HTTP 502" })).toBeInViewport();
      await phone.setViewportSize({ width: 390, height: 600 });
      await expect.poll(() => timeline.evaluate((element) => element.clientHeight)).toBeGreaterThanOrEqual(390);
      const metrics = await timeline.evaluate((element) => ({ visible: element.clientHeight, content: element.scrollHeight }));
      expect(metrics.content).toBeGreaterThan(metrics.visible);
      await info.attach("short-mobile-transcript", { body: JSON.stringify(metrics), contentType: "application/json" });
      await phone.screenshot({ path: info.outputPath("mobile-transcript-short.png") });
      await expect.poll(() => timeline.evaluate((element) => element.scrollHeight - element.scrollTop - element.clientHeight)).toBeLessThan(4);
      const input = phone.getByRole("textbox", { name: "给原会话发指令", exact: true });
      await input.tap();
      await expect(input).toBeFocused();
      const initialOffset = await timeline.evaluate((element) => element.scrollTop);
      // The mobile keyboard reduces the available height and the timeline follows the latest turn.
      await phone.setViewportSize({ width: 390, height: 375 });
      await expect.poll(() => timeline.evaluate((element) => element.scrollTop)).toBeGreaterThan(initialOffset);
      await expect(input).toBeFocused();
      await phone.keyboard.insertText("短屏输入");
      await expect(input).toHaveValue("短屏输入");
      await expect(input).toBeFocused();
      await input.fill("");
      await input.blur();
      await phone.setViewportSize({ width: 390, height: 844 });
    });
    await test.step("Show one completion per turn across reply receipts and transcript events", async () => {
      const timelinePath = "**/v1/app/sessions/*/timeline";
      await phone.route(timelinePath, async (route) => {
        const response = await route.fetch();
        const page = await response.json() as TimelinePage;
        const events: Omit<TimelineEvent, "seq" | "createdAt">[] = [
          { kind: "turn_completed", turnId: "completed-turn" },
          ...["reply-a", "reply-b", "reply-c"].map((controlId) => ({
            kind: "reply_finished", replyState: "completed" as const, turnId: "completed-turn", controlId,
          })),
          { kind: "turn_completed", turnId: "completed-turn" },
          { kind: "turn_completed", turnId: "another-turn" },
          { kind: "user_reply", controlId: "reply-d", text: "A message in the loaded timeline" },
          { kind: "reply_finished", replyState: "completed", turnId: "receipt-only-turn", controlId: "reply-d" },
          { kind: "reply_finished", replyState: "completed", turnId: "receipt-only-turn", controlId: "reply-e" },
        ];
        const createdAt = Date.now();
        page.events.push(...events.map((event, index) => ({ ...event, seq: page.through + index + 1, createdAt })));
        await route.fulfill({ response, json: page });
      });
      await phone.reload();
      const timeline = phone.getByTestId("session-timeline");
      await expect(timeline.getByText("A message in the loaded timeline", { exact: true })).toBeVisible();
      await expect(timeline.getByText("回合完成", { exact: true })).toHaveCount(2);
      await expect(timeline.getByText("回合已完成", { exact: true })).toHaveCount(1);
      await phone.unroute(timelinePath);
    });
    const activity = phone.getByRole("button", { name: /工具活动，读取文件、运行命令.*1 项失败/ });
    const read = phone.getByRole("button", { name: "读取文件 · api.ts", exact: true });
    const command = phone.getByText("/bin/zsh -lc cat frontend/src/api.ts", { exact: true });
    await expect(activity).toBeVisible();
    await expect(read).toHaveCount(0);
    await activity.click();
    await expect(read).toBeVisible();
    const searchGroup = phone.getByRole("button", { name: "工具活动，搜索网页 · 1 项", exact: true });
    if (await searchGroup.isVisible()) await searchGroup.click();
    await expect(phone.getByText("搜索网页 · TRAE fixture search", { exact: true })).toBeVisible();
    await expect(command).toHaveCount(0);
    await read.click();
    await expect(command).toBeVisible();
    await read.click();
    await expect(command).toHaveCount(0);
    await phone.screenshot({ path: info.outputPath("mobile-tool-activity.png"), fullPage: true });
    await phone.getByRole("button", { name: "返回会话", exact: true }).click();
    if (process.env.AGENTTETHER_UI_MEDIA === "1") {
      await phone.getByRole("button", { name: /^打开会话 Can you review the attached screenshot\?/ }).click();
      await expect(phone.getByRole("heading", { name: "Can you review the attached screenshot?", exact: true })).toBeVisible();
      await test.step("Inspect a subagent from its original Codex session", async () => {
        const subagents = phone.getByTestId("session-subagents");
        const panel = subagents.getByRole("button", { name: "子智能体 · 1", exact: true });
        await expect(panel).toBeVisible();
        const childId = (await (await mobile.request.get(`/v1/app/sessions/${new URL(phone.url()).searchParams.get("session")}/subagents`)).json())[0].id;
        for (const query of ["view=recent", "agent=codex", "q=fixture-reviewer"]) {
          const result = await mobile.request.get(`/v1/app/sessions?${query}`);
          expect(result.ok()).toBe(true);
          expect((await result.json()).map((item: { id: string }) => item.id)).not.toContain(childId);
        }
        await panel.tap();
        const child = subagents.getByRole("button", { name: "查看子智能体 Fixture reviewer", exact: true });
        await expect(child.getByText("The subagent found two review notes.", { exact: true })).toBeVisible();
        await expect(child.getByText("已完成", { exact: true })).toBeVisible();
        await phone.screenshot({ path: info.outputPath("mobile-codex-subagents.png") });
        await child.tap();
        const details = phone.getByRole("dialog");
        await expect(details.getByText("The subagent found two review notes.", { exact: true })).toBeVisible();
        await expect(details.getByText("Copied parent history fixture", { exact: true })).toHaveCount(0);
        await details.getByRole("button", { name: "关闭", exact: true }).tap();
        await panel.tap();
      });
      await expect(phone.getByText("Cloudflare Tunnel + Access 怎么设置？", { exact: true })).toBeVisible();
      await expect(phone.getByText("&#x20;", { exact: true })).toBeVisible();
      const screenshot = phone.getByRole("button", { name: "查看 图片 1.png", exact: true });
      await expect(screenshot).toBeVisible();
      const image = screenshot.locator("img").first();
      await expect.poll(() => image.evaluate((element: HTMLImageElement) => element.naturalWidth)).toBe(24);
      await screenshot.click();
      await expect(phone.getByRole("button", { name: "保存图片", exact: true })).toBeVisible();
      await phone.getByRole("button", { name: "关闭", exact: true }).click();
      const generatedImage = phone.getByRole("link", { name: "生成的需求图", exact: true });
      await expect.poll(() => generatedImage.locator("img").first()
        .evaluate((element: HTMLImageElement) => element.naturalWidth)).toBe(24);
      let finishReportLoad = () => {};
      const reportLoading = new Promise<void>((resolve) => { finishReportLoad = resolve; });
      await phone.route("**/v1/app/sessions/*/reports", async (route) => {
        await reportLoading;
        await route.fulfill({ status: 503, json: { error: "Report fixture is temporarily unavailable" } });
      }, { times: 1 });
      await phone.setViewportSize({ width: 320, height: 640 });
      await expect(phone.getByRole("tab", { name: "改动", exact: true })).toHaveCount(0);
      await expect(phone.getByRole("tab", { name: "报告", exact: true })).toHaveCount(0);
      const title = phone.getByRole("heading", { name: "Can you review the attached screenshot?", exact: true });
      await expect.poll(async () => (await title.boundingBox())?.width ?? 0).toBeGreaterThan(190);
      await openMobileReview(phone, "查看报告");
      await phone.setViewportSize({ width: 390, height: 844 });
      await expect(phone.getByTestId("session-timeline")).not.toBeVisible();
      const reports = phone.getByTestId("session-reports");
      try {
        await expect(reports.getByText("正在读取报告…", { exact: true })).toBeVisible();
        await expect(reports.getByRole("button", { name: "刷新", exact: true })).toHaveCount(0);
        await expect(phone.getByRole("tab", { name: "对话", exact: true })).toBeInViewport();
        await phone.screenshot({ path: info.outputPath("mobile-report-loading.png") });
      } finally {
        finishReportLoad();
      }
      await expect(reports.getByText("读取报告失败", { exact: true })).toBeVisible();
      await reports.getByRole("button", { name: "重试", exact: true }).tap();
      const reportLink = phone.getByRole("link", { name: "报告中心", exact: true });
      await expect(reportLink).toBeVisible();
      await phone.screenshot({ path: info.outputPath("mobile-session-reports.png") });
      const reportSource = new URL((await reportLink.getAttribute("href"))!);
      expect(reportSource.searchParams.get("seq")).toMatch(/^\d+$/);
      const unreported = new URL(reportSource);
      unreported.searchParams.set("url", new URL("/run/evidence.txt", unreported.searchParams.get("url")!).href);
      expect((await mobile.request.get(unreported.href)).status()).toBe(403);
      await test.step("Open reports in the current mobile view without a native bridge", async () => {
        const report = await mobile.newPage();
        try {
          await report.goto(phone.url());
          expect(await report.evaluate(() => Boolean(window.AgentTetherHarmony))).toBe(false);
          await openMobileReview(report, "查看报告");
          const entry = report.getByRole("link", { name: "报告中心", exact: true });
          await expect(entry).toHaveAttribute("target", "_self");
          let failOpening = () => {};
          const requestPending = new Promise<void>((resolve) => { failOpening = resolve; });
          await report.route("**/v1/app/sessions/*/local-report", async (route) => {
            expect(route.request().method()).toBe("POST");
            await requestPending;
            await route.fulfill({ status: 503, json: { error: "Report is temporarily unavailable" } });
          }, { times: 1 });
          try {
            await entry.tap();
            await expect(report.getByRole("status").filter({ hasText: "正在打开报告…" })).toBeVisible();
          } finally {
            failOpening();
          }
          await expect(report.getByRole("alert").filter({ hasText: "Report is temporarily unavailable" })).toBeVisible();
          await entry.tap();
          await expect(report.locator("#business-steps")).toHaveCSS("color", "rgb(18, 99, 76)");
          await expect(report).toHaveTitle("报告中心");
          const viewURL = new URL(report.url());
          expect(viewURL.origin).toBe(origin);
          expect(viewURL.pathname).toMatch(/^\/v1\/report-view\//);
          expect(viewURL.hash).toBe("#business-steps");
          viewURL.hash = "";
          expect((await report.request.post(viewURL.href)).status()).toBe(405);
          await report.getByRole("link", { name: "查看测试报告" }).tap();
          await expect(report.getByRole("heading", { name: "逐站测试报告" })).toBeVisible();
          const changedQuery = new URL(report.url());
          changedQuery.searchParams.set("view", "other");
          expect((await report.request.get(changedQuery.href)).status()).toBe(404);
          const shot = report.getByRole("img", { name: "第一站截图" });
          await expect.poll(() => shot.evaluate((element: HTMLImageElement) => element.naturalWidth)).toBe(24);
          await report.getByRole("link", { name: "日志证据", exact: true }).tap();
          await expect(report.getByText("第一站日志证据")).toBeVisible();

          await report.goto(phone.url());
          await openMobileReview(report, "查看报告");
          await report.getByRole("link", { name: "Lite 空箱入库测试报告", exact: true }).tap();
          const visualization = report.frameLocator('iframe[title="可视化报告"]');
          await expect(visualization.getByRole("heading", { name: "本机 HTML 报告" })).toBeVisible();
          await expect.poll(() => visualization.getByRole("img", { name: "HTML 报告截图" })
            .evaluate((element: HTMLImageElement) => element.naturalWidth)).toBe(24);
          expect(new URL(report.url()).origin).toBe(origin);
          expect(mobile.pages()).toEqual([phone, report]);
          await report.goBack();
          await expect(report).toHaveURL(phone.url());

          await report.evaluate(() => window.AgentTetherAppearance?.set("dark"));
          await openMobileReview(report, "查看报告");
          await report.getByRole("link", { name: "报告中心", exact: true }).tap();
          await expect(report.getByRole("heading", { name: "报告中心", exact: true })).toBeVisible();
          await expect(report.locator("body")).toHaveCSS("background-color", "rgb(19, 26, 23)");
          await report.screenshot({ path: info.outputPath("mobile-report-dark.png") });
          await report.goBack();
          await report.evaluate(() => window.AgentTetherAppearance?.set("system"));
        } finally {
          await report.close();
        }
      });
      await phone.getByRole("tab", { name: "改动", exact: true }).tap();
      await expect(phone.getByTestId("session-changes")).toBeVisible();
      await phone.getByRole("button", { name: "返回对话", exact: true }).tap();
      const desktopReview = await page.context().newPage();
      try {
        await desktopReview.setViewportSize({ width: 1280, height: 850 });
        await desktopReview.goto(new URL(page.url()).origin + new URL(phone.url()).search);
        await expect(desktopReview.getByRole("tab", { name: "报告", exact: true })).toBeVisible();
        await desktopReview.getByRole("tab", { name: "报告", exact: true }).click();
        const indexed = desktopReview.getByTestId("session-reports");
        await expect(indexed.getByRole("link", { name: "Lite 空箱入库测试报告", exact: true })).toHaveAttribute("target", "_blank");
        await desktopReview.getByRole("tab", { name: "改动", exact: true }).click();
        const changes = desktopReview.getByTestId("session-changes");
        await changes.getByRole("button", { name: "review target.ts", exact: true }).click();
        await expect(changes.getByText("export const retryLimit = 1;", { exact: true })).toBeVisible();
        await expect(changes.getByText("export const retryLimit = 2;", { exact: true })).toBeVisible();
        await expect(changes.getByText("export const fallbackMode = 'safe';", { exact: true })).toBeVisible();
        await expect(changes.getByText("report-cache.txt", { exact: true })).toBeVisible();
        await desktopReview.screenshot({ path: info.outputPath("desktop-session-changes.png") });
        await desktopReview.getByRole("tab", { name: "对话", exact: true }).click();
        await desktopReview.getByTestId("composer-model").click();
        await desktopReview.getByRole("radio", { name: "Codex Test Model", exact: true }).click();
        await desktopReview.getByRole("radio", { name: "高", exact: true }).click();
        await desktopReview.getByRole("radio", { name: "Codex Fast Model", exact: true }).click();
        await expect(desktopReview.getByRole("radio", { name: "高", exact: true })).toHaveCount(0);
        await expect(desktopReview.getByRole("radio", { name: "低（默认）", exact: true })).toBeChecked();
        await desktopReview.getByRole("button", { name: "应用设置", exact: true }).click();
        await expect(desktopReview.getByRole("button", { name: "Codex Fast Model · 低", exact: true })).toBeVisible();
      } finally {
        await desktopReview.close();
      }
      const input = phone.getByLabel("给原会话发指令");
      let replyRequests = 0;
      phone.on("request", (request) => {
        if (request.method() === "POST" && new URL(request.url()).pathname.endsWith("/replies")) replyRequests++;
      });
      await input.fill("Review these two attachments.");
      await input.press("Enter");
      await input.evaluate((element) => {
        element.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, isComposing: true, bubbles: true, cancelable: true }));
        element.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, repeat: true, bubbles: true, cancelable: true }));
      });
      await expect(input).toHaveValue("Review these two attachments.\n");
      expect(replyRequests).toBe(0);
      await input.evaluate(async (element, imageURL) => {
        const data = new DataTransfer();
        const blob = await (await fetch(imageURL)).blob();
        data.items.add(new File([blob], "pasted.png", { type: "image/png" }));
        element.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
      }, await image.getAttribute("src") ?? "");
      await expect(phone.getByText("pasted.png", { exact: true })).toBeVisible();
      const chooser = phone.waitForEvent("filechooser");
      await phone.getByRole("button", { name: "添加附件", exact: true }).click();
      await (await chooser).setFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("attachment fixture") });
      await expect(phone.getByText("notes.txt", { exact: true })).toBeVisible();
      await phone.route("**/v1/app/sessions/*/models", (route) =>
        route.fulfill({ status: 503, json: { error: "Model fixture is temporarily unavailable" } }), { times: 1 });
      await phone.getByRole("button", { name: "模型", exact: true }).tap();
      await expect(phone.getByText("读取模型失败，请刷新重试。", { exact: true })).toBeVisible();
      await phone.getByRole("dialog").getByRole("button", { name: "刷新", exact: true }).tap();
      await expect(phone.getByText("读取模型失败，请刷新重试。", { exact: true })).toHaveCount(0);
      await expect(phone.getByRole("radio", { name: "Codex Fast Model", exact: true })).toBeDisabled();
      await phone.getByRole("radio", { name: "Codex Test Model", exact: true }).tap();
      await expect(phone.getByRole("radio", { name: "中（默认）", exact: true })).toBeChecked();
      await expect(phone.getByRole("radio", { name: "最高", exact: true })).toHaveCount(0);
      await phone.getByRole("radio", { name: "高", exact: true }).tap();
      await expect(phone.getByRole("radio", { name: "高", exact: true })).toBeChecked();
      await phone.screenshot({ path: info.outputPath("mobile-codex-model-effort.png"), animations: "disabled" });
      await phone.getByRole("button", { name: "应用设置", exact: true }).tap();
      await phone.reload();
      await expect(input).toHaveValue("Review these two attachments.\n");
      await expect(phone.getByText("草稿已保存在此设备", { exact: true })).toBeVisible();
      await expect(phone.getByText("pasted.png", { exact: true })).toBeVisible();
      await expect(phone.getByText("notes.txt", { exact: true })).toBeVisible();
      await expect(phone.getByRole("button", { name: "Codex Test Model · 高", exact: true })).toBeInViewport();
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
      await phone.getByRole("button", { name: "打开会话 manual session fixture", exact: true }).click();
      await expect(phone.getByLabel("给原会话发指令")).toHaveValue("");
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
      await phone.getByRole("button", { name: /^打开会话 Can you review the attached screenshot\?/ }).click();
      await expect(input).toHaveValue("Review these two attachments.\n");
      await expect(phone.getByText("notes.txt", { exact: true })).toBeVisible();
      expect(replyRequests).toBe(0);
      await openMobileReview(phone, "查看改动");
      const changes = phone.getByTestId("session-changes");
      await changes.getByRole("button", { name: "review target.ts", exact: true }).tap();
      await changes.getByRole("button", { name: "选择新行 1", exact: true }).tap();
      await changes.getByRole("button", { name: "选择新行 2", exact: true }).tap();
      await phone.screenshot({ path: info.outputPath("mobile-session-changes.png") });
      await phone.getByRole("button", { name: "写批注", exact: true }).tap();
      await phone.getByLabel("批注内容", { exact: true }).fill("请核对重试上限和回退设置。");
      const addComment = phone.getByRole("button", { name: "添加到原会话草稿", exact: true });
      await expect(addComment).toBeEnabled();
      await phone.screenshot({ path: info.outputPath("mobile-code-comment.png"), animations: "disabled" });
      await addComment.tap();
      await expect(input).toHaveValue(/^Review these two attachments\.\n\n代码批注 · review target\.ts · 新行 1–2 [\s\S]+请核对重试上限和回退设置。$/);
      await expect(phone.getByText("notes.txt", { exact: true })).toBeVisible();
      expect(replyRequests).toBe(0);
      const reviewText = await input.inputValue();
      await phone.screenshot({ path: info.outputPath("codex-mobile-composer.png"), fullPage: true });
      const replyIDs: string[] = [];
      await phone.route("**/v1/app/sessions/*/replies", async (route) => {
        if (route.request().method() !== "POST") return route.continue();
        const body = route.request().postDataJSON() as { id: string; text: string; durable: boolean; reasoningEffort?: string };
        if (body.text !== reviewText) return route.continue();
        expect(body.durable).toBe(true);
        expect(body.reasoningEffort).toBe("high");
        replyIDs.push(body.id);
        if (replyIDs.length === 1) return route.abort("internetdisconnected");
        const saved = await route.fetch();
        expect(saved.status()).toBe(202);
        await route.abort("connectionreset");
      });
      await input.press("Control+Enter");
      await expect.poll(() => replyIDs.length).toBe(1);
      await expect(input).toHaveValue("");
      await expect(phone.getByText("已保存在本机", { exact: true })).toBeVisible();
      await input.fill("Continue composing while the previous reply waits.");
      const offlineChooser = phone.waitForEvent("filechooser");
      await phone.getByRole("button", { name: "添加附件", exact: true }).tap();
      await (await offlineChooser).setFiles({ name: "next-draft.txt", mimeType: "text/plain", buffer: Buffer.from("saved before reconnect") });
      await expect(phone.getByText("next-draft.txt", { exact: true })).toBeVisible();
      await phone.screenshot({ path: info.outputPath("offline-reply-draft.png"), animations: "disabled" });
      let profileDropped = false;
      await phone.route("**/v1/app/me", (route) => {
        if (profileDropped) return route.continue();
        profileDropped = true;
        return route.abort("internetdisconnected");
      });
      await phone.reload();
      await expect(phone.getByText("正在重新连接 Hub，已保存的发送记录会自动恢复。", { exact: true })).toBeVisible();
      await expect(phone.getByLabel("Hub 密码或管理员令牌")).toHaveCount(0);
      await expect(phone.getByRole("heading", { name: "扫码登录" })).toHaveCount(0);
      const timeline = phone.getByTestId("session-timeline");
      const firstMessage = timeline.getByText("Review these two attachments.", { exact: true }).filter({ visible: true });
      await expect(firstMessage).toHaveCount(1, { timeout: 12_000 });
      await expect(firstMessage).toBeVisible();
      await expect(phone.getByRole("button", { name: "查看 pasted.png", exact: true })).toBeVisible();
      const download = phone.waitForEvent("download");
      await phone.getByRole("button", { name: "下载 notes.txt", exact: true }).click();
      expect((await download).suggestedFilename()).toBe("notes.txt");
      await expect(timeline.getByText("Agent 已接收", { exact: true })).toBeVisible({ timeout: 15_000 });
      await expect(input).toHaveValue("Continue composing while the previous reply waits.");
      await expect(phone.getByText("next-draft.txt", { exact: true })).toBeVisible();
      await input.fill("");
      await phone.getByRole("button", { name: /移除.*next-draft\.txt/ }).tap();
      expect(replyIDs).toEqual([replyIDs[0], replyIDs[0]]);
      expect(replyRequests).toBe(2);
      const history = phone.getByRole("button", { name: "发送记录", exact: true });
      await more.click();
      await history.click();
      const firstRecord = phone.getByTestId("send-record").filter({ hasText: "Review these two attachments." });
      await expect(firstRecord.getByText("Agent 已接收", { exact: true })).toBeVisible({ timeout: 12_000 });
      await phone.screenshot({ path: info.outputPath("mobile-reply-recovered.png"), fullPage: true });
      await phone.getByRole("button", { name: "关闭", exact: true }).click();
      // On reconnect the pending reply may already be in the first timeline
      // snapshot. The stream still needs to come back for subsequent changes.
      await expect(phone.getByText("Hub 实时连接", { exact: true })).toBeVisible();
      const runBar = phone.getByTestId("session-run-bar");
      const stop = runBar.getByRole("button", { name: "停止当前回合", exact: true });
      await expect(stop).toBeInViewport();
      const [barBox, inputBox] = await Promise.all([runBar.boundingBox(), input.boundingBox()]);
      expect(barBox!.y + barBox!.height).toBeLessThan(inputBox!.y);
      const beforeVoice = replyRequests;
      await phone.getByRole("button", { name: "Codex Test Model · 高", exact: true }).tap();
      await expect(phone.getByText("当前插话沿用本回合的模型。这里的设置用于下一回合。", { exact: true })).toBeVisible();
      await phone.getByRole("radio", { name: "很高", exact: true }).tap();
      await phone.getByRole("button", { name: "应用设置", exact: true }).tap();
      await expect(phone.getByRole("button", { name: "Codex Test Model · 很高", exact: true })).toBeVisible();
      expect(replyRequests).toBe(beforeVoice);
      await expect(dictation.mic).toHaveCount(0);
      await dictation.enable();
      await input.fill("原有草稿");
      await input.blur();
      await dictation.hold("留在草稿里", { lift: 130 });
      await expect(input).toHaveValue("原有草稿");
      await dictation.finish();
      await expect(input).toHaveValue("原有草稿\n留在草稿里");
      await dictation.hold("这句取消", { lift: 96, left: 85 });
      await expect(input).toHaveValue("原有草稿\n留在草稿里");
      expect(replyRequests).toBe(beforeVoice);
      await input.fill("");
      await input.blur();
      await dictation.hold("Steer the original turn.");
      await expect(phone.getByText("正在等语音识别结果…", { exact: true })).toBeVisible();
      expect(replyRequests).toBe(beforeVoice);
      const steered = phone.waitForRequest((request) => request.method() === "POST" && new URL(request.url()).pathname.endsWith("/replies"));
      await dictation.finish();
      const steerPayload = (await steered).postDataJSON();
      expect(steerPayload).toMatchObject({ steerOnly: true, model: "" });
      expect(steerPayload.reasoningEffort).toBeUndefined();
      await expect(input).toHaveValue("");
      await expect.poll(() => frames.filter((frame) => frame.includes("Codex 已接收")).length).toBeGreaterThanOrEqual(2);
      expect(replyRequests).toBe(beforeVoice + 1);
      await phone.screenshot({ path: info.outputPath("mobile-codex-run-controls.png"), fullPage: true });
      await stop.click();
      await runBar.getByRole("button", { name: "确认停止", exact: true }).click();
      await expect(phone.getByText("已请求停止当前回合", { exact: true })).toBeVisible();
      await expect(runBar).toHaveCount(0);
      await expect(timeline.getByText("回合已中断", { exact: true })).toHaveCount(2);
      await dictation.hold("", { failure: "service-not-allowed" });
      await expect(dictation.mic).toHaveCount(0);
      await expect(phone.getByText("当前浏览器无法语音识别", { exact: true })).toBeVisible();
      await expect(input).toBeEditable();

      const expiredText = "Recover this unsent message.";
      const expiredId = "expired-recovery";
      await mobile.grantPermissions(["clipboard-read", "clipboard-write"], { origin });
      await phone.route("**/v1/app/sessions/*/timeline", async (route) => {
        const response = await route.fetch();
        const page = await response.json() as TimelinePage;
        const createdAt = Date.now();
        page.events.push(
          { kind: "user_reply", seq: page.through + 100, controlId: expiredId, createdAt, text: expiredText },
          { kind: "reply_result", seq: page.through + 101, controlId: expiredId, createdAt, text: "排队期限已过", replyState: "expired" },
        );
        await route.fulfill({ response, json: page });
      });
      let resent: { id: string; text: string; steerOnly: boolean } | undefined;
      await phone.route("**/v1/app/sessions/*/replies", async (route) => {
        if (route.request().method() !== "POST") return route.fallback();
        const body = route.request().postDataJSON();
        if (body.text !== expiredText) return route.fallback();
        resent = body;
        await route.fulfill({ status: 409, json: { error: "Test interception" } });
      });
      await phone.reload();
      await expect(timeline.getByText(expiredText, { exact: true })).toBeVisible();
      await timeline.getByRole("button", { name: "复制消息", exact: true }).click();
      await expect(timeline.getByRole("button", { name: "已复制", exact: true })).toBeVisible();
      expect(await phone.evaluate(() => navigator.clipboard.readText())).toBe(expiredText);
      await timeline.getByRole("button", { name: "重新发送", exact: true }).click();
      await expect(phone.getByText("重新发送到原会话", { exact: true })).toBeVisible();
      expect(resent).toBeUndefined();
      await phone.getByRole("button", { name: "确认发送", exact: true }).click();
      await expect.poll(() => resent?.text).toBe(expiredText);
      expect(resent).toMatchObject({ id: expect.stringMatching(/^reply-/), steerOnly: false });
      await phone.unroute("**/v1/app/sessions/*/timeline");
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
    }
    await test.step("Delete an original session from the public mobile entrance", async () => {
      const original = phone.getByRole("button", { name: "打开会话 WorkBuddy deletion fixture", exact: true });
      await original.click();
      const session = new URL(phone.url()).searchParams.get("session");
      const remove = phone.getByRole("button", { name: "删除会话", exact: true });
      await more.click();
      await remove.click();
      await expect(phone.getByText(/将删除「worker」上的 WorkBuddy 原会话/)).toBeVisible();
      await phone.getByRole("button", { name: "取消", exact: true }).click();
      expect((await mobile.request.get(`/v1/app/sessions/${session}/timeline`)).status()).toBe(200);
      await more.click();
      await remove.click();
      await phone.screenshot({ path: info.outputPath("mobile-delete-confirmation.png"), fullPage: true });
      await phone.getByRole("button", { name: "确认删除", exact: true }).click();
      await expect(phone.getByText("会话已删除", { exact: true })).toBeVisible();
      await expect(original).toHaveCount(0);
      expect((await mobile.request.get(`/v1/app/sessions/${session}/timeline`)).status()).toBe(404);
    });
    await phone.getByRole("button", { name: "设备", exact: true }).click();
    await expect(phone.getByText("worker", { exact: true })).toBeVisible();
    await expect(phone.getByText(`Hub v${process.env.AGENTTETHER_UI_RELEASE}`, { exact: true })).toBeVisible();
    await expect(phone.getByText(`当前 Worker v${process.env.AGENTTETHER_UI_RELEASE}`, { exact: true })).toBeVisible();
    const latestWorker = `Hub 提供 Worker v${process.env.AGENTTETHER_UI_PUBLISHED_RELEASE}`;
    const versions = phone.getByTestId("hub-versions");
    await expect(versions.getByText(latestWorker, { exact: true })).toBeVisible();
    await expect(phone.getByText(latestWorker, { exact: true })).toHaveCount(1);
    await expect(phone.getByText(/^最新发布 v/)).toHaveCount(0);
    await expect(phone.getByRole("button", { name: "更新设置", exact: true })).toHaveCount(0);
    await phone.screenshot({ path: info.outputPath("mobile-worker-versions.png"), fullPage: true });
    await expect(phone.getByRole("button", { name: "添加电脑" })).toHaveCount(0);
    await phone.getByRole("button", { name: "查看项目", exact: true }).click();
    await expect(phone.getByRole("button", { name: "筛选项目电脑", exact: true })).toHaveText(/worker/);
    await expect(phone.getByRole("button", { name: "Work · worker", exact: true })).toBeVisible();
    await phone.getByRole("button", { name: "设备", exact: true }).click();
    await phone.getByRole("button", { name: "查看会话历史", exact: true }).click();
    await expect(computerPicker).toHaveText(/worker/);
    await phone.getByRole("button", { name: "返回最近", exact: true }).click();
    expect((await mobile.request.get("/v1/workers/connect")).status()).toBe(404);
    expect((await mobile.request.get("/v1/admin/devices")).status()).toBe(404);
    expect((await mobile.request.get("/v1/app/worker-updates")).status()).toBe(404);
    expect((await mobile.request.post("/v1/app/link-codes", { headers: { Origin: origin } })).status()).toBe(405);

    await phone.getByRole("button", { name: "派活", exact: true }).click();
    await phone.getByRole("button", { name: "选择项目", exact: true }).click();
    await phone.getByRole("button", { name: "使用独立工作区", exact: true }).click();
    await expect(phone.getByRole("button", { name: "独立工作区", exact: true })).toBeVisible();
    await phone.getByLabel("任务指令").fill("Exercise the public mobile Web flow.");
    await phone.getByRole("button", { name: "发送任务", exact: true }).click();
    await expect(phone.getByText("Hub 实时连接", { exact: true })).toBeVisible();
    await expect(phone.getByText("initial output", { exact: true })).toBeVisible();
    const taskId = new URL(phone.url()).searchParams.get("session")?.slice(2);
    expect(taskId).toBeTruthy();
    const defaultTask = await mobile.request.get(`/v1/app/tasks/${taskId}`);
    expect(await defaultTask.json()).toMatchObject({ projectId: "_default_workspace" });
    await expect.poll(() => frames.some((frame) => frame.includes("initial output"))).toBe(true);
    await phone.screenshot({ path: info.outputPath("funnel-mobile-live.png"), fullPage: true });
    await phone.getByRole("button", { name: "停止任务", exact: true }).click();
    await phone.getByRole("button", { name: "确认停止", exact: true }).click();
    await expect(phone.getByText("已停止", { exact: true }).last()).toBeVisible();

    await test.step("Create and dispatch to a directory outside the registered projects", async () => {
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
      const devices = await (await mobile.request.get("/v1/app/devices")).json() as { id: string; name: string }[];
      const device = devices.find((item) => item.name === "worker");
      expect(device).toBeDefined();
      expect((await mobile.request.post(`/v1/app/devices/${device?.id}/projects`, { headers: { Origin: origin },
        data: { id: "forged-source", name: "Unavailable folder", sourceProjectId: "unknown-folder" } })).status()).toBe(409);
      const folderURL = `/v1/app/devices/${device?.id}/project-folders`;
      expect((await mobile.request.get(`${folderURL}?source=work&path=..%2Foutside`)).status()).toBe(400);
      expect((await mobile.request.get(`${folderURL}?source=unknown-folder`)).status()).toBe(409);
      await phone.getByRole("button", { name: "派活", exact: true }).click();
      await phone.getByRole("button", { name: "worker", exact: true }).click();
      await phone.getByLabel("任务指令").fill("Run in the new project.");
      await phone.getByRole("button", { name: "选择项目", exact: true }).click();
      await phone.getByRole("button", { name: "新建项目", exact: true }).click();
      const create = phone.getByRole("button", { name: "创建项目", exact: true });
      await expect(create).toBeDisabled();
      await phone.getByRole("button", { name: "添加文件夹", exact: true }).click();
      await phone.getByRole("button", { name: "此电脑", exact: true }).click();
      await expect(phone.getByRole("button", { name: /^(系统磁盘|[A-Z]:)$/ }).first()).toBeVisible();
      await phone.getByRole("button", { name: "个人文件夹", exact: true }).click();
      const folder = process.env.AGENTTETHER_UI_UNREGISTERED_FOLDER!;
      await phone.getByRole("button", { name: folder, exact: true }).click();
      await phone.getByRole("button", { name: "services", exact: true }).click();
      await phone.getByRole("button", { name: "worker-api", exact: true }).click();
      await expect(phone.getByText(/services[/\\]worker-api$/)).toBeVisible();
      const addFolder = phone.getByRole("button", { name: "添加此文件夹", exact: true });
      await expect(addFolder).toBeEnabled();
      await phone.screenshot({ path: info.outputPath("mobile-project-source.png"), fullPage: true, animations: "disabled" });
      await addFolder.click();
      await expect(phone.getByLabel("项目名称")).toHaveValue("worker-api");
      await phone.getByLabel("项目名称").fill("手机项目 Demo");
      await phone.screenshot({ path: info.outputPath("mobile-project-form.png"), fullPage: true });
      const submitted = phone.waitForResponse((response) => response.request().method() === "POST" &&
        response.url().endsWith(`/devices/${device?.id}/projects`) && response.status() === 202);
      await create.click();
      const { project, sourceProjectId, sourcePath } = await (await submitted).json() as { project: { id: string }; sourceProjectId: string; sourcePath: string };
      expect(project.id).toMatch(/^hub-/);
      expect(sourceProjectId).toBe("_folder_home");
      expect(sourcePath).toBe(`${folder}/services/worker-api`);
      await expect(phone.getByRole("button", { name: "手机项目 Demo", exact: true })).toBeVisible();
      await expect(phone.getByLabel("任务指令")).toHaveValue("Run in the new project.");
      await phone.screenshot({ path: info.outputPath("mobile-created-project.png"), fullPage: true });
      const dispatched = phone.waitForResponse((response) => response.request().method() === "POST" &&
        response.url().endsWith("/v1/app/tasks") && response.status() === 201);
      await phone.getByRole("button", { name: "发送任务", exact: true }).click();
      const task = await (await dispatched).json();
      expect(task).toMatchObject({ deviceId: device?.id, projectId: project.id });
      await expect.poll(() => new URL(phone.url()).searchParams.get("session")).toBe(`t-${task.id}`);
      await expect(phone.getByText("initial output", { exact: true })).toBeVisible();
      await phone.getByRole("button", { name: "停止任务", exact: true }).click();
      await phone.getByRole("button", { name: "确认停止", exact: true }).click();
      await expect(phone.getByText("已停止", { exact: true }).last()).toBeVisible();
    });

    await test.step("Create an empty project from the project list", async () => {
      await phone.getByRole("button", { name: "返回会话", exact: true }).click();
      await phone.getByRole("radio", { name: "按项目", exact: true }).click();
      await expect(phone.getByRole("button", { name: "手机项目 Demo · worker", exact: true })).toBeVisible();
      await phone.getByRole("button", { name: "新建项目", exact: true }).click();
      await phone.getByLabel("项目名称").fill("空白项目 Demo");
      await phone.getByRole("button", { name: "创建项目", exact: true }).click();
      await expect(phone.getByRole("button", { name: "空白项目 Demo · worker", exact: true })).toBeVisible();
    });

    await test.step("Manage logins and change the Hub password from the paired phone", async () => {
      const button = (name: string) => page.getByRole("button", { name, exact: true });
      const phoneButton = (name: string) => phone.getByRole("button", { name, exact: true });
      const desktopLogin = await (await page.request.get("/v1/app/login-session")).json() as { id: string };

      await button("关闭").click();
      await button("设置").click();
      await button("登录会话").click();
      const current = page.getByTestId("login-session-card").filter({ hasText: "当前会话" });
      await expect(current.getByRole("button", { name: "退出登录", exact: true })).toBeVisible();
      const paired = page.getByTestId("login-session-card").filter({ hasText: "公网浏览器" });
      await expect(paired.getByText("iPhone", { exact: true })).toBeVisible();
      await expect(paired.getByText("具体型号 浏览器未提供", { exact: true })).toBeVisible();
      const cdp = await mobile.newCDPSession(phone);
      await cdp.send("Emulation.setUserAgentOverride", {
        userAgent: "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Mobile Safari/537.36",
        userAgentMetadata: {
          brands: [{ brand: "Google Chrome", version: "134" }],
          fullVersionList: [{ brand: "Google Chrome", version: "134.0.6998.44" }],
          platform: "Android", platformVersion: "15.0.0", architecture: "arm", bitness: "64", model: "Pixel 9", mobile: true, formFactors: ["Mobile"],
        },
      });
      await phone.reload();
      await expect(paired.getByText("Pixel 9", { exact: true })).toBeVisible({ timeout: 10_000 });
      await expect(paired.getByText("浏览器 Chrome 134.0.6998.44", { exact: true })).toBeVisible();
      await expect(paired.getByText("系统 Android 15.0.0", { exact: true })).toBeVisible();
      await expect(paired.getByText("设备类型 手机", { exact: true })).toBeVisible();
      await expect(paired.getByText("近 1 分钟活跃", { exact: true })).toBeVisible();
      await expect(paired.getByText(/^最近活动 20/)).toBeVisible();

      await phoneButton("设置").click();
      await phoneButton("登录会话").click();
      const phoneLogins = phone.getByTestId("login-session-card");
      const self = phoneLogins.filter({ hasText: "当前会话" });
      const desktopCard = phoneLogins.filter({ hasText: desktopLogin.id.slice(-8) });
      const listed = await mobile.request.get("/v1/app/login-sessions");
      expect(listed.status()).toBe(200);
      const loginCount = (await listed.json()).length;
      expect(loginCount).toBeGreaterThan(1);
      await expect(phoneLogins).toHaveCount(loginCount);
      await expect(self).toHaveCount(1);
      await expect(desktopCard).toBeVisible();
      await expect(phone.getByLabel("Hub 密码或管理员令牌")).toHaveCount(0);
      const number = (await self.getByText(/会话编号 /).innerText()).match(/会话编号 [A-Za-z0-9_-]{8}/)?.[0];
      expect(number).toBeTruthy();
      await expect(paired).toContainText(number!);
      await phoneButton("设置设备名称").click();
      await phone.getByLabel("设备名称").fill("测试用手机");
      await phoneButton("保存名称").click();
      await expect(self.getByText("测试用手机", { exact: true })).toBeVisible();
      await expect(paired.getByText("测试用手机", { exact: true })).toBeVisible({ timeout: 10_000 });
      await expect(paired.getByText("型号 Pixel 9", { exact: true })).toBeVisible();
      await page.screenshot({ path: info.outputPath("hub-login-sessions.png"), fullPage: true });
      await phone.screenshot({ path: info.outputPath("mobile-login-management.png"), fullPage: true });
      await desktopCard.getByRole("button", { name: "断开会话", exact: true }).click();
      await expect(phoneButton("确认断开")).toBeDisabled();
      await phone.getByLabel("Hub 密码或管理员令牌").fill("wrong fixture credential");
      await phoneButton("确认断开").click();
      await expect(desktopCard.getByText("Hub 管理员凭据错误", { exact: true })).toBeVisible();
      await expect(phoneLogins).toHaveCount(loginCount);
      await desktopCard.getByRole("button", { name: "取消", exact: true }).click();
      await phoneButton("关闭").click();

      const password = "fixture lantern delta 5736";
      await phoneButton("设置").click();
      await phoneButton("Hub 密码").click();
      await phone.getByLabel("当前凭据", { exact: true }).fill(admin);
      await phone.getByLabel("新密码", { exact: true }).fill(password);
      await phone.getByLabel("确认新密码", { exact: true }).fill(password);
      await phoneButton("保存密码").click();
      await expect(phone.getByText(/^Hub 密码已保存/)).toBeVisible();
      expect((await mobile.request.get("/v1/app/login-sessions")).status()).toBe(200);
      await phoneButton("完成").click();

      await phoneButton("设置").click();
      await phoneButton("登录会话").click();
      await expect(phoneLogins).toHaveCount(loginCount);
      await desktopCard.getByRole("button", { name: "断开会话", exact: true }).click();
      await expect(desktopCard.getByText(/该设备需要重新登录/)).toBeVisible();
      await phone.getByLabel("Hub 密码或管理员令牌").fill(password);
      expect((await page.request.get("/v1/app/me")).status()).toBe(200);
      await phoneButton("确认断开").click();
      await expect(desktopCard).toHaveCount(0);
      await expect(page.getByRole("heading", { name: "登录控制台", exact: true })).toBeVisible();
      expect((await page.request.get("/v1/app/me")).status()).toBe(401);

      await page.getByLabel("Hub 密码或管理员令牌").fill(password);
      await button("登录").click();
      await button("设置").click();
      await button("登录会话").click();
      await paired.getByRole("button", { name: "断开会话", exact: true }).click();
      await button("确认断开").click();
      await expect(paired).toHaveCount(0);
      await expect(phone.getByRole("heading", { name: "扫码登录" })).toBeVisible();
      expect((await mobile.request.get("/v1/app/me")).status()).toBe(401);
      expect((await page.request.get("/v1/app/me")).status()).toBe(200);
      await current.getByRole("button", { name: "退出登录", exact: true }).click();
      await expect(page.getByRole("heading", { name: "登录控制台", exact: true })).toBeVisible();
      expect((await page.request.get("/v1/app/me")).status()).toBe(401);
    });
  } finally {
    await mobile.close();
  }
});
