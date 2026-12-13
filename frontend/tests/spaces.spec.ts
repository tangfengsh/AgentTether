import { expect, test, type Page } from "@playwright/test";
import type { Device, Session, SpaceList } from "../src/api";

test("single Hub spaces retain pairing and history across desktop and mobile", async ({ page, browser }, info) => {
  const origin = process.env.AGENTTETHER_UI_ORIGIN;
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  test.skip(process.env.AGENTTETHER_UI_SPACES !== "1", "requires the isolated single Hub data copy");
  if (!origin || !admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw new Error("Run against the isolated single Hub fixture");
  const button = (p: Page, name: string | RegExp) => p.getByRole("button", { name, exact: typeof name === "string" });
  const spaceList = async (p: Page) => (await (await p.request.get("/v1/app/spaces")).json()) as SpaceList;
  const sessionList = async (p: Page, query: string) => (await (await p.request.get(`/v1/app/sessions?${query}`)).json()) as Session[];
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await button(page, "登录").click();
  await expect(button(page, "切换空间")).toHaveText(/全部/);
  const devices = ((await (await page.request.get("/v1/app/devices?space=default")).json()) as Device[]).filter((d) => !d.revoked);
  const [first, second] = devices;
  if (!first || !second) throw new Error("The data copy needs two already paired computers");
  const original = (await sessionList(page, `view=recent&deviceId=${first.id}`))[0];
  if (!original) throw new Error("The data copy needs an existing session on its first computer");

  await test.step("Create a desktop space with an existing computer", async () => {
    await button(page, "切换空间").click();
    await button(page, "新建空间").click();
    await page.getByLabel("空间名称").fill("E2E Office");
    await page.getByRole("checkbox", { name: `${first.name} · 默认空间`, exact: true }).click();
    await button(page, "创建空间").click();
    await expect(button(page, "切换空间")).toHaveText(/E2E Office/);
    await expect(button(page, "派活")).toBeEnabled();
    await button(page, "设备").click();
    await expect(page.getByText(first.name, { exact: true })).toBeVisible();
    await expect(page.getByText(second.name, { exact: true })).toHaveCount(0);
    await button(page, "派活").click();
    await expect(button(page, new RegExp(first.name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")))).toBeVisible();
    await expect(page.getByText(second.name, { exact: true })).toHaveCount(0);
    await button(page, "关闭").click();
    const office = (await spaceList(page)).items.find((space) => space.name === "E2E Office")!;
    const history = await sessionList(page, `view=recent&space=${office.id}`);
    expect(history.some((item) => item.id === original.id)).toBe(true);
    expect(history.every((item) => item.deviceId === first.id)).toBe(true);
    expect((await page.request.post("/v1/app/tasks", {
      headers: { Origin: origin }, data: { id: "space-mismatch", deviceId: second.id, spaceId: office.id, prompt: "fixture" },
    })).status()).toBe(409);

    await button(page, "切换空间").click();
    await page.getByRole("radio", { name: "全部", exact: true }).click();
    await expect(button(page, "切换空间")).toHaveText(/全部/);
    await button(page, "设备").click();
    await expect(page.getByText(first.name, { exact: true })).toBeVisible();
    await expect(page.getByText(second.name, { exact: true })).toBeVisible();
    await button(page, "切换空间").click();
    await page.getByRole("radio", { name: "E2E Office", exact: true }).click();
  });

  await button(page, "设置").click();
  await button(page, "连接手机").click();
  await button(page, "内网手机浏览器").click();
  await button(page, "生成登录二维码").click();
  const qr = page.getByLabel("二维码链接");
  await expect(qr).toHaveValue(/#pair=/);
  const mobile = await browser.newContext({
    locale: "zh-CN", viewport: { width: 390, height: 844 }, ignoreHTTPSErrors: true, isMobile: true, hasTouch: true,
  });
  try {
    const phone = await mobile.newPage();
    await test.step("Pair a phone, create its space, and restore both selections", async () => {
      await phone.goto(await qr.inputValue());
      await button(phone, "确认登录").click();
      await expect(button(phone, "切换空间")).toHaveText(/全部/);
      await button(phone, "切换空间").click();
      await button(phone, "新建空间").click();
      await phone.getByLabel("空间名称").fill("E2E Home");
      await phone.getByRole("checkbox", { name: `${second.name} · 默认空间`, exact: true }).click();
      await button(phone, "创建空间").click();
      await expect(button(phone, "切换空间")).toHaveText(/E2E Home/);
      await phone.goto(origin + "/");
      await expect(button(phone, "切换空间")).toHaveText(/E2E Home/);
      await page.goto(origin + "/");
      await expect(button(page, "切换空间")).toHaveText(/E2E Office/);
      await button(phone, "设备").click();
      await expect(phone.getByText(second.name, { exact: true })).toBeVisible();
      await expect(phone.getByText(first.name, { exact: true })).toHaveCount(0);
      await phone.screenshot({ path: info.outputPath("mobile-space.png") });
    });

    await test.step("Restore a manual language choice without changing spaces", async () => {
      await button(phone, "设置").click();
      await button(phone, "语言").click();
      for (const [name, space, nav, locale] of [
        ["English", "Switch space", "Sessions", "en"], ["日本語", "スペースを切り替える", "セッション", "ja"],
        ["한국어", "공간 전환", "세션", "ko"], ["繁體中文", "切換空間", "對話", "zh-TW"],
      ] as const) {
        await phone.getByRole("radio", { name, exact: true }).click();
        await expect(phone.locator("html")).toHaveAttribute("lang", locale);
        await expect(button(phone, space)).toHaveText(/E2E Home/);
        await expect(button(phone, nav)).toBeVisible();
      }
      await phone.reload();
      await expect(button(phone, "切換空間")).toHaveText(/E2E Home/);
    });

    await test.step("Rename a space, move a computer, and delete its destination", async () => {
      const office = (await spaceList(page)).items.find((space) => space.name === "E2E Office")!;
      const home = (await spaceList(page)).items.find((space) => space.name === "E2E Home")!;
      await button(page, "切换空间").click();
      await button(page, "管理空间").click();
      const dialog = page.getByRole("dialog");
      const spaceCard = (name: string) => dialog.getByText(name, { exact: true }).locator("..");
      await spaceCard("E2E Office").getByRole("button", { name: "重命名空间" }).click();
      await page.getByLabel("空间名称").fill("E2E Work");
      await button(page, "保存").click();
      await button(page, "关闭").click();
      await expect(button(page, "切换空间")).toHaveText(/E2E Work/);
      expect((await spaceList(page)).items.find((space) => space.name === "E2E Work")?.id).toBe(office.id);

      await button(page, "设备").click();
      await button(page, "移动到空间").click();
      await page.getByRole("radio", { name: "E2E Home", exact: true }).click();
      await button(page, "保存").click();
      await expect(page.getByText(first.name, { exact: true })).toHaveCount(0);
      const moved = await sessionList(page, `view=recent&space=${home.id}`);
      expect(moved.some((session) => session.id === original.id)).toBe(true);

      await button(page, "切换空间").click();
      await button(page, "管理空间").click();
      await spaceCard("E2E Home").getByRole("button", { name: "删除空间" }).click();
      await button(page, "删除空间").click();
      await expect(phone.getByRole("button", { name: "切換空間", exact: true })).toHaveText(/全部/);
      const fallback = await sessionList(page, "view=recent&space=default");
      expect(fallback.some((session) => session.id === original.id)).toBe(true);
    });
  } finally {
    await mobile.close();
  }
});
