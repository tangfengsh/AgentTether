import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { defaultSpaceId } from "../src/links";

for (const permissions of [[], ["useBot"], ["orchestrate"], ["useBot", "orchestrate"]]) {
  test("成员派活独立授权 " + (permissions.join("+") || "默认"), async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const origin = "https://plan.example.test";
    const member = { ID: "user", Name: "Alice", Grant: { Rights: ["create", "codex", ...permissions], All: true, AllProjects: true, Skills: [], Git: "local" } };
    const base = "/v1/app/workspace";
    const device = { id: "mac", name: "Mac", platform: "darwin", online: true, botDispatch: permissions.includes("useBot"), projects: [{ id: "repo", name: "Repo" }], dispatchAgents: ["codex"] };
    const requests: unknown[] = [];
    let reads = 0;
    await page.route(origin + "/**", async route => {
      const request = route.request();
      const { pathname } = new URL(request.url());
      if (pathname === base + "/workflow-bots") reads++;
      if (pathname === "/v1/app/shared" && request.method() === "POST") {
        requests.push(request.postDataJSON());
        return route.fulfill({ json: { id: "member-" + "a".repeat(43) } });
      }
      const api: Record<string, unknown> = {
        "/v1/app/me": { client: "mobile-web", member, memberWorkspace: true, pushProviders: [] },
        [base + "/spaces"]: { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId },
        [base + "/devices"]: [device], [base + "/session-agents"]: {},
        [base + "/bot-match"]: { mode: "auto", source: "device", role: "develop", botId: "dev" },
        [base + "/workflow-bots"]: [{ id: "dev", name: "开发助手", agent: "codex", deviceId: "mac", role: "develop" }],
      };
      if (pathname.startsWith("/v1/")) return route.fulfill({ json: api[pathname] ?? [] });
      return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
    });
    await page.goto(origin);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    await button("派活").click();
    await expect(button("发送任务")).toBeVisible();
    const canUse = permissions.includes("useBot");
    await expect(button("工作流")).toHaveCount(0);
    await expect(page.getByText(/阶段 1/)).toHaveCount(0);
    await expect(button("自动匹配")).toHaveCount(canUse ? 1 : 0);
    await expect(button("管理 Bot")).toHaveCount(0);
    await page.getByLabel("任务指令", { exact: true }).fill("开发一个新入口");
    if (canUse) {
      await expect(page.getByTestId("bot-dispatch")).toContainText("开发助手");
      if (!permissions.includes("orchestrate")) {
        await button("选择 Bot").click();
        await button("开发助手").click();
      }
    }
    await button("发送任务").click();
    await expect.poll(() => requests.length).toBe(1);
    expect(reads).toBe(canUse ? 1 : 0);
    const body = requests[0] as { Bot?: unknown; Stages?: unknown };
    expect(body.Stages).toBeUndefined();
    expect(body.Bot).toEqual(canUse ? { mode: permissions.includes("orchestrate") ? "auto" : "manual", botId: "dev", expectedMode: permissions.includes("orchestrate") ? "auto" : undefined } : undefined);
  });
}

test("成员可刷新 Bot，设备限制不泄漏 Bot 或降级发送", async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const origin = "https://member.example.test";
  const member = { ID: "user", Name: "Alice", Grant: {
    Rights: ["create", "useBot", "orchestrate", "codex", "claude-code", "reuseAgent"], Blocked: { win: ["useBot", "orchestrate", "reuseAgent"] },
    All: true, AllProjects: true, Skills: [], Git: "local",
  } };
  const base = "/v1/app/workspace";
  const mac = { id: "mac", name: "Mac mini", online: true, botDispatch: true, projects: [{ id: "repo", name: "AgentTether" }], dispatchAgents: ["codex", "claude-code"] };
  const devices = [mac, { ...mac, id: "win", name: "Windows" }];
  let reads = 0, sent = 0;
  const unsafe: string[] = [];
  await page.route(origin + "/**", route => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname.includes("workflow-bots") && (request.method() !== "GET" || pathname !== base + "/workflow-bots")) unsafe.push(pathname);
    if (pathname === "/v1/app/shared" && request.method() === "POST") sent++;
    if (pathname === base + "/workflow-bots") {
      reads++;
      if (reads === 2) return route.fulfill({ status: 503, json: { error: "暂时无法读取 Bot" } });
      return route.fulfill({ json: reads === 3 ? [
        { id: "dev", name: "开发助手", role: "develop", deviceId: "mac", agent: "codex" },
        { id: "other", name: "其他电脑", role: "develop", deviceId: "win", agent: "codex" },
        { id: "claude", name: "其他 Agent", role: "develop", deviceId: "mac", agent: "claude-code" },
      ] : [] });
    }
    const api: Record<string, unknown> = {
      "/v1/app/me": { client: "mobile-web", member, memberWorkspace: true, pushProviders: [], workflows: true, sharing: true },
      "/v1/app/shared": { member, devices, tasks: [], skills: {} },
      [base + "/spaces"]: { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId },
      [base + "/devices"]: devices, [base + "/session-agents"]: {},
    };
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: api[pathname] ?? [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(origin);
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  const click = (name: string) => button(name).click();
  await click("设置");
  await expect(button("管理 Bot")).toHaveCount(0);
  await click("共享账号");
  await expect(page.getByText("复用本机 Agent · 已授权")).toBeVisible();
  await expect(page.getByText("复用本机 Agent · 未授权")).toBeVisible();
  await expect(page.getByText("使用 Bot · 已授权")).toBeVisible();
  await expect(page.getByText("编排任务 · 未授权")).toBeVisible();
  await click("关闭");
  await click("关闭");
  await click("派活");
  await click("选择 Bot");
  await expect(page.getByText(/请联系 Hub 所有者在「设置 → 管理 Bot」中添加/)).toBeVisible();
  await page.screenshot({ animations: "disabled", path: info.outputPath("member-bots-empty.png") });
  await page.getByLabel("任务指令", { exact: true }).fill("核对改动");
  await expect(button("发送任务")).toBeDisabled();
  await click("刷新 Bot");
  await expect(page.getByText("暂时无法读取 Bot")).toBeVisible();
  await expect(button("发送任务")).toBeDisabled();
  await click("刷新 Bot");
  await click("开发助手");
  await expect(button("其他 Agent")).toHaveCount(0);
  await expect(button("其他电脑")).toHaveCount(0);
  await expect(button("发送任务")).toBeEnabled();
  await expect(button("工作流")).toHaveCount(0);
  await expect(page.getByTestId("bot-dispatch")).toContainText("仅本次指定");
  await page.screenshot({ animations: "disabled", path: info.outputPath("member-manual-bot.png") });
  await click("选择 Bot");
  await click("刷新 Bot");
  await expect(page.getByText("请重新选择可用的 Bot。")).toBeVisible();
  await expect(button("发送任务")).toBeDisabled();
  await click("Windows");
  await expect(button("工作流")).toHaveCount(0);
  await expect(button("使用 Bot")).toHaveCount(0);
  await expect(button("发送任务")).toBeDisabled();
  await click("当前 Agent");
  await expect(button("发送任务")).toBeEnabled();
  expect(reads).toBe(4);
  expect(sent).toBe(0);
  expect(unsafe).toEqual([]);
});

test("已安装的鸿蒙外壳首次加载和手动检查都能自动更新，输入后保留草稿", async ({ page }) => {
  const origin = "https://ota.example.test";
  const hashes = ["a", "b", "c", "d"].map(letter => letter.repeat(32));
  let loads = 0, checks = 0;
  await page.addInitScript(() => {
    Object.assign(window, { AgentTetherHarmonyVersion: "v0.1.9 #145", AgentTetherHarmony: { reportOta() {} } });
  });
  await page.route(origin + "/**", async route => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname === "/appearance.js") return route.fulfill({ path: resolve("dist/appearance.js") });
    if (pathname !== "/") return route.fulfill({ contentType: "text/javascript", body: "" });
    // Announce a new build on first launch, then another on each manual check.
    const current = request.isNavigationRequest() ? loads++ : Math.ceil(++checks / 2);
    return route.fulfill({ contentType: "text/html", body: '<script src="/appearance.js?v=2"></script>' +
      '<script src="/_expo/static/js/web/index-' + hashes[current] + '.js"></script><textarea></textarea>' });
  });
  await page.goto(origin);
  await expect.poll(() => loads).toBe(2);
  await expect.poll(() => checks).toBeGreaterThanOrEqual(2);
  const check = () => page.evaluate(() => window.dispatchEvent(new Event("agenttether-ota-check")));
  await check();
  await expect.poll(() => loads).toBe(3);
  await page.locator("textarea").fill("保留草稿");
  const before = checks;
  await check();
  await expect.poll(() => checks).toBeGreaterThan(before);
  await expect(page.locator("textarea")).toHaveValue("保留草稿");
  expect(loads).toBe(3);
});
