import { expect, test, type Page } from "@playwright/test";
import { resolve } from "node:path";
import { defaultSpaceId } from "../src/links";

const home = "https://work.example.test:9001";
const office = "https://standby.example.test";
const independent = "https://mac-mini.example.test";
const scope = "s".repeat(43);
const hubPair = { home, office, id: "h".repeat(43), node: "home" };
const device = {
  id: "desktop", platform: "darwin", name: "Mac mini", online: true, workflowTasks: true, botDispatch: true,
  dispatchAgents: ["codex", "claude-code"], projects: [{ id: "repo", name: "AgentTether" }],
};
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

async function fixture(page: Page, node: "home" | "office" | "single", shared = false) {
  const origin = node === "office" ? office : home;
  const peer = node === "office" ? home : office;
  const probes: string[] = [];
  const bots: { id: string; name: string }[] = [];
  const writes: string[] = [];
  await page.addInitScript(({ origin, peer, independent, scope, shared }) => {
    localStorage.setItem("agenttether.hubs.v2", JSON.stringify([
      { origin, scope, name: "工作 Hub", role: "所有者" },
      shared ? { origin: peer, role: "fanson", scope: "m".repeat(43), name: "Mac mini" } : { origin: peer, name: "旧的主备书签" },
      { origin: independent, name: "家里的电脑", role: "共享成员" },
    ]));
  }, { origin, peer, independent, scope, shared });
  await page.route("https://**/*", async route => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    if (path === "/v1/app/latency") {
      probes.push(url.origin);
      return route.fulfill({ status: 204, headers: { "Access-Control-Allow-Origin": "*" } });
    }
    if (url.origin !== origin) return route.fulfill({ status: 200, body: "other" });
    if (request.method() !== "GET") writes.push(path);
    if (path === "/v1/app/bot-match") return route.fulfill({ json: { mode: "stay" } });
    if (path.startsWith("/v1/app/workflow-bots/")) {
      if (request.method() === "DELETE") { bots.pop(); return route.fulfill({ status: 204 }); }
      const value = request.postDataJSON();
      bots.splice(0, 1, value);
      return route.fulfill({ json: value });
    }
    const api: Record<string, unknown> = {
      "/v1/app/me": { client: "mobile-web", workflows: true, sharing: true, replyScope: scope, pushProviders: [],
        hubPair: node === "single" ? undefined : { ...hubPair, node } },
      "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId },
      "/v1/app/devices": [device], "/v1/app/session-agents": {}, "/v1/app/workflow-models": {},
      "/v1/app/workflow-bots": bots,
    };
    if (path.startsWith("/v1/")) return route.fulfill({ json: api[path] ?? [] });
    return route.fulfill({ path: resolve("dist", path === "/" ? "index.html" : path.slice(1)) });
  });
  await page.goto(origin);
  await button(page, "设置").click();
  return { origin, peer, probes, bots, writes };
}

for (const node of ["home", "office", "single"] as const) {
  test("设置区分当前线路和独立 Hub · " + node, async ({ page }, info) => {
    await page.setViewportSize({ width: node === "office" ? 1280 : 390, height: 844 });
    const { origin, peer, probes } = await fixture(page, node);
    const paired = node !== "single";
    const routes = page.getByTestId("current-hub");
    const directory = page.getByTestId("hub-directory");
    await expect(routes).toContainText(new URL(origin).host);
    await expect(directory).not.toContainText(new URL(peer).host);
    await expect(directory).toContainText("切换到其他 Hub");
    await expect(directory).toContainText("跨 Hub 会话");
    await expect(routes.getByText(node === "home" ? "当前 Hub · 主线路" : node === "office" ? "当前 Hub · 备用线路" : "当前 Hub", { exact: true })).toBeVisible();
    if (paired) {
      const action = node === "home" ? "切换到备用线路" : "切回主线路";
      await expect(button(page, action)).toContainText(new URL(peer).host);
      await expect(button(page, action)).toContainText("同一 Hub");
    } else {
      await expect(button(page, "切换到备用线路")).toHaveCount(0);
      await expect(button(page, "切回主线路")).toHaveCount(0);
    }
    await page.screenshot({ animations: "disabled", path: info.outputPath("settings-" + node + ".png") });
    await button(page, paired ? "测试主备线路延迟" : "测试当前 Hub 延迟").click();
    await expect(button(page, "重新测试延迟")).toBeVisible();
    expect([...new Set(probes)].sort()).toEqual((paired ? [home, office] : [origin]).sort());
    await button(page, "切换到其他 Hub").click();
    const dialog = page.getByRole("dialog").last();
    await expect(dialog.getByText("旧的主备书签")).toHaveCount(paired ? 0 : 1);
    await expect(dialog.getByText("家里的电脑")).toBeVisible();
    await expect(dialog.getByRole("button", { name: "进入此 Hub" })).toHaveCount(paired ? 1 : 2);
    await page.screenshot({ animations: "disabled", path: info.outputPath("directory-" + node + ".png") });
    if (paired) {
      await dialog.getByLabel("HTTPS 地址或邀请链接").fill(peer);
      await dialog.getByRole("button", { name: "添加 Hub" }).click();
      await expect(dialog.getByText(/这是当前 Hub 的另一条线路/)).toBeVisible();
      expect(new URL(page.url()).origin).toBe(origin);
      await dialog.getByRole("button", { name: "关闭" }).click();
      await button(page, "跨 Hub 会话").click();
      await expect(page.getByText("旧的主备书签")).toHaveCount(0);
      await expect(button(page, "进入此 Hub")).toHaveCount(1);
      await button(page, "进入此 Hub").click();
      await page.waitForURL(independent + "/");
    }
  });
}

test("另一条线路保存的共享成员可以独立打开，不转交所有者登录", async ({ page }) => {
  const { peer, writes } = await fixture(page, "home", true);
  await button(page, "切换到其他 Hub").click();
  const dialog = page.getByRole("dialog").last();
  await expect(dialog.getByText("同一 Hub 的其他账号")).toBeVisible();
  await expect(dialog.getByText("fanson", { exact: true })).toBeVisible();
  await button(page, "切换账号").click();
  await page.waitForURL(peer + "/");
  expect(writes.filter(path => path.includes("hub-pair"))).toEqual([]);
});

test("旧桌面版安装失败后可以下载修复工具、手动更新或重试", async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => {
    window.AgentTetherDesktopVersion = "0.1.144";
    const bridge = new EventTarget();
    Reflect.set(bridge, "postMessage", ({ kind }: { kind: string }) => {
      if (kind !== "desktop-update-state" && kind !== "desktop-install-update") return;
      const detail = kind === "desktop-install-update" ? { reason: "locked", code: 32 } : {};
      bridge.dispatchEvent(new MessageEvent("message", {
        data: { kind: "desktop-update", latest: "0.1.148", status: "failed", step: "replace", ...detail },
      }));
    });
    Reflect.set(window.chrome ??= {}, "webview", bridge);
  });
  const { origin } = await fixture(page, "single");
  let available = false;
  await page.route(origin + "/desktop-releases/**", route => {
    const filename = new URL(route.request().url()).pathname.split("/").pop();
    return available ? route.fulfill({ body: "fixture", contentType: "application/octet-stream",
      headers: { "Content-Disposition": "attachment; filename=" + filename } }) : route.fulfill({ status: 404 });
  });
  await button(page, "桌面版").click();
  await expect(page.getByText("桌面版更新在「安装更新」阶段失败")).toBeVisible();
  await button(page, "下载修复工具").click();
  await expect(page.getByText("这个 Hub 暂未提供自动更新修复工具。")).toBeVisible();
  available = true;
  for (const [action, filename] of [["下载修复工具", "AgentTether-Upgrade.exe"], ["下载桌面版安装包", "AgentTether-Windows.zip"]] as const) {
    const file = page.waitForEvent("download");
    await button(page, action).click();
    expect((await file).suggestedFilename()).toBe(filename);
  }
  await expect(page.getByText(/保留 hub-url.txt 和证书/)).toBeVisible();
  await button(page, "重试更新").click();
  await expect(page.getByText(/程序文件正被占用。.*Windows 32/)).toBeVisible();
  await expect(page.getByText(/AgentTether-Upgrade.exe/)).toBeVisible();
  await expect(page.getByText(/保留 hub-url.txt 和证书/)).toHaveCount(0);
  const dialog = page.getByRole("dialog").last();
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await page.screenshot({ animations: "disabled", path: info.outputPath("desktop-repair.png") });
});

test("独立共享 Hub 无权查询客户端更新时仍可手动下载", async ({ page }) => {
  await page.addInitScript(() => {
    window.AgentTetherDesktopVersion = "0.1.147";
    Reflect.set(window.chrome ??= {}, "webview", Object.assign(new EventTarget(), { postMessage() {} }));
  });
  await fixture(page, "single");
  await button(page, "桌面版").click();
  await expect(page.getByText("暂时无法检查桌面版更新")).toBeVisible({ timeout: 9000 });
  await expect(button(page, "下载桌面版安装包")).toBeVisible();
  await expect(button(page, "安装并重启桌面版")).toHaveCount(0);
});

test("所有者在设置配置 Bot，派活直接进入管理且保留草稿", async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { bots, writes } = await fixture(page, "single");
  const click = (name: string) => button(page, name).click();
  await click("管理 Bot");
  await expect(page.getByText(/还没有 Bot/)).toBeVisible();
  await page.screenshot({ animations: "disabled", path: info.outputPath("owner-bots-empty.png") });
  await click("添加 Bot");
  await page.getByLabel("Bot 名称").fill("开发助手");
  await page.screenshot({ animations: "disabled", path: info.outputPath("owner-add-bot.png") });
  await click("保存");
  await expect(page.getByText("开发助手 · DEV · 开发工程师")).toBeVisible();
  expect(bots).toMatchObject([{ name: "开发助手", deviceId: "desktop", agent: "codex" }]);
  await click("关闭");
  await click("关闭");
  await click("派活");
  await expect(button(page, "工作流")).toHaveCount(0);
  await expect(button(page, "自动匹配")).toBeVisible();
  await page.getByLabel("任务指令", { exact: true }).fill("保留这份草稿");
  await click("管理 Bot");
  await click("编辑");
  await page.getByLabel("Bot 名称").fill("开发助手 2");
  await click("保存");
  await expect(page.getByText("开发助手 2 · DEV · 开发工程师")).toBeVisible();
  await page.screenshot({ animations: "disabled", path: info.outputPath("owner-management.png") });
  await click("关闭");
  await expect(page.getByLabel("任务指令", { exact: true })).toHaveValue("保留这份草稿");
  await click("管理 Bot");
  await click("编辑");
  await click("删除");
  await click("删除");
  await expect(page.getByText(/还没有 Bot/)).toBeVisible();
  expect(bots).toHaveLength(0);
  expect(writes).not.toContain("/v1/app/workflows");
});
