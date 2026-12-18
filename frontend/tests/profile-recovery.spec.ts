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
