import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { defaultSpaceId } from "../src/links";

test.use({ actionTimeout: 6000, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
const origin = "https://workspace.example.test";
const id = "s-" + "m".repeat(43);
const openSession = origin + "/?session=" + id;
const button = (p: Page, name: string) => p.getByRole("button", { name, exact: true });
const field = (p: Page, name: string) => p.getByRole("textbox", { name, exact: true });
async function menu(p: Page, name: string) {
  await button(p, "更多会话操作").click();
  await button(p, name).click();
}
function deliveries() {
  return { sent: [] as { id: string; text: string }[], receipts: new Map<string, object>(), online: true, reads: 0 };
}
async function workspace(page: Page, shared = deliveries()) {
  const fixture = {
    id,
    deviceId: "desktop",
    projectId: "project",
    title: "手机测试",
    source: "manual",
    status: "idle",
    updatedAt: Date.now(),
    online: true,
    agent: "codex",
    reference: "t1",
    canReply: true,
    codexService: "desktop",
    spaceId: defaultSpaceId,
  };
  const rules: Record<string, string> = {};
  const tools: { kind: string; input?: string; sequence?: number; x?: number; y?: number }[] = [];
  const { sent, receipts } = shared;
  const screenshot = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 390;
    canvas.height = 844;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "#17a064";
    ctx.fillRect(0, 0, 390, 844);
    return canvas.toDataURL("image/jpeg").split(",")[1];
  });
  await page.route(origin + "/**", (route) => {
    const req = route.request();
    const { pathname } = new URL(req.url());
    const api = pathname.slice("/v1/app/".length);
    const session = "sessions/" + id;
    const json = (value: unknown) => route.fulfill({ json: value });
    if (api === "me") return json({ client: "web", pushProviders: [], replyScope: "m".repeat(43) });
    if (api === "spaces")
      return json({ items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, notifications: rules });
    if (api.startsWith("notification-rules/")) {
      rules[api.split("/")[1]!] = req.postDataJSON().mode;
      return json({});
    }
    if (api === "sessions") return json([fixture]);
    if (api === "approvals" || api === session + "/models" || api === session + "/subagents") return json([]);
    if (api === "devices")
      return json([
        { id: "desktop", name: "办公室", platform: "macos", online: true, projects: [{ id: "project", name: "代码" }] },
      ]);
    if (api === "skills")
      return json({
        reports: {
          desktop: {
            Local: [
              { Name: "test-runner", Agent: "codex" },
              { Name: "other-agent", Agent: "claude" },
            ],
          },
        },
      });
    if (api === session) {
      shared.reads++;
      return json({ ...fixture, online: shared.online });
    }
    if (api === session + "/timeline")
      return json({ events: [{ seq: 1, kind: "output", text: "关键内容和其他文字" }], through: 1 });
    if (api === session + "/replies") {
      const body = req.postDataJSON();
      sent.push(body);
      const receipt = {
        id: body.id,
        state: body.text === "失败" ? "failed" : body.text === "等回执" ? "accepted" : "completed",
        revision: 2,
      };
      receipts.set(body.id, receipt);
      return json(receipt);
    }
    if (api.startsWith(session + "/replies/") && receipts.has(api.split("/").at(-1)!))
      return json(receipts.get(api.split("/").at(-1)!));
    if (api === session + "/tools") {
      const input = req.postDataJSON();
      tools.push(input);
      switch (input.kind) {
        case "files":
          return json({ entries: [{ name: "demo file.txt", size: 5 }] });
        case "file":
          return json({ text: "hello" });
        case "quota":
          return json({ windows: [{ minutes: 300, used: 78 }], updated: Date.now() });
        case "sources":
          return json({ sources: ["http://127.0.0.1:4567/site/"] });
        case "terminal-open":
          return json({ text: "$ " });
        case "terminal-input":
        case "terminal-poll":
          return json({ text: "console output", sequence: 1 });
        case "preview-open":
        case "preview-poll":
        case "preview-click":
        case "preview-reload":
          return json({ content: screenshot, sequence: input.sequence });
        case "preview-close":
        case "terminal-close":
          return json({ exited: true });
      }
    }
    if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(openSession);
  const draft = field(page, "给原会话发指令");
  await expect(draft).toBeEditable();
  return { draft, tools, sent, rules, screenshot };
}

test("手机整理会话、静音、搜索、部分引用、项目指令和电脑 Skill", async ({ page }) => {
  const { draft, rules } = await workspace(page);
  await menu(page, "整理会话");
  await button(page, "会话静音").click();
  await expect.poll(() => rules["mute-" + id]).toBe("off");
  await menu(page, "整理会话");
  await field(page, "本机别名").fill("提测");
  await button(page, "保存别名").click();
  await menu(page, "整理会话");
  await button(page, "收藏").click();
  await expect(field(page, "本机别名")).toHaveCount(0);
  await expect
    .poll(() =>
      page.evaluate((id) => {
        const data = localStorage.getItem("agenttether.library.v1." + "m".repeat(43));
        return data && JSON.parse(data).marks[id];
      }, id)
    )
    .toMatchObject({ alias: "提测", star: true });
  await page.goto(origin);
  await expect(button(page, "打开会话 提测")).toBeVisible();
  await button(page, "收藏").click();
  await button(page, "打开会话 提测").click();
  await menu(page, "查找消息");
  await field(page, "会话内搜索").fill("关键");
  await button(page, "定位消息 #1").click();
  await button(page, "引用消息 #1").click();
  await field(page, "消息原文").focus();
  await page.keyboard.press("Home");
  for (let i = 0; i < 4; i++) await page.keyboard.press("Shift+ArrowRight");
  await button(page, "加入草稿").click();
  await expect(draft).toHaveValue("> #1 关键内容\n\n");
  await draft.fill("");
  await draft.fill("/");
  await expect(button(page, "test-runner")).toBeVisible();
  await expect(button(page, "other-agent")).toHaveCount(0);
  await button(page, "新建指令").click();
  await field(page, "指令名称").fill("提测流程");
  await field(page, "指令内容").fill("先运行全量测试");
  await button(page, "保存").click();
  await button(page, "提测流程").click();
  await expect(draft).toHaveValue("先运行全量测试");
  await menu(page, "快捷指令");
  await button(page, "test-runner").click();
  await expect(draft).toHaveValue(/test-runner/);
});

test("手机队列刷新后保持暂停，编辑合并后逐轮执行，失败停发", async ({ page }) => {
  const { draft, sent } = await workspace(page);
  async function add(text: string) {
    await draft.fill(text);
    await menu(page, "待发队列");
    await button(page, "加入待发队列").click();
    await expect(button(page, "加入待发队列")).toBeDisabled();
    await button(page, "关闭").click();
    await expect(draft).toHaveValue("");
  }
  await add("甲");
  await add("乙");
  await page.reload();
  await button(page, "待发队列 · 2").click();
  const start = await page.getByTestId("queue-grip-0").boundingBox();
  const end = await page.getByTestId("queue-grip-1").boundingBox();
  if (!start || !end) throw Error("Missing queue grips");
  const input = await page.context().newCDPSession(page);
  const point = { x: start.x + 10, y: start.y + 10 };
  await input.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [point] });
  for (let i = 1; i <= 5; i++) {
    await input.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: [{ ...point, y: point.y + (i * (end.y - start.y)) / 5 }],
    });
  }
  await input.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  await input.detach();
  await expect(page.getByText("1. 乙", { exact: true })).toBeVisible();
  await button(page, "下移").first().click();
  await expect(page.getByText("1. 甲", { exact: true })).toBeVisible();
  await button(page, "上移").last().click();
  await expect(page.getByText("1. 乙", { exact: true })).toBeVisible();
  await button(page, "合并为一条").click();
  await expect(button(page, "编辑")).toHaveCount(1);
  await button(page, "编辑").click();
  await expect(field(page, "修改待发消息")).toHaveValue("乙\n\n甲");
  await field(page, "修改待发消息").fill("合并");
  await button(page, "保存").click();
  await button(page, "关闭").click();
  await add("失败");
  await add("保留");
  expect(sent).toHaveLength(0);
  await button(page, "待发队列 · 3").click();
  await button(page, "开始逐条发送").click();
  await expect(page.getByText("请核对上轮结果或过期指令")).toBeVisible({ timeout: 14000 });
  expect(sent.map((i) => i.text)).toEqual(["合并", "失败"]);
  await button(page, "开始逐条发送").click();
  await expect.poll(() => sent.map((i) => i.text), { timeout: 10000 }).toEqual(["合并", "失败", "保留"]);
  expect(new Set(sent.map((i) => i.id)).size).toBe(3);
});

test("手机查看额度、搜索下载项目文件、@ 引用和独立终端", async ({ page }) => {
  const { draft, tools } = await workspace(page);
  await menu(page, "额度快照");
  await expect(page.getByText(/已使用 78%/)).toBeVisible();
  await button(page, "关闭").click();
  await draft.fill("@");
  await field(page, "搜索文件名").fill("demo");
  await button(page, "demo file.txt").click();
  await expect(page.getByText("hello", { exact: true })).toBeVisible();
  const download = page.waitForEvent("download");
  await button(page, "下载文件").click();
  expect((await download).suggestedFilename()).toBe("demo file.txt");
  await button(page, "引用到对话").click();
  await expect(draft).toHaveValue('@"demo file.txt" ');
  await menu(page, "独立终端");
  expect(tools.some((t) => t.kind === "terminal-open")).toBe(false);
  await button(page, "启动独立终端").click();
  await field(page, "终端输入").fill("echo ok");
  await button(page, "输入并回车").click();
  await expect(page.getByText("console output")).toBeVisible();
  await button(page, "关闭").click();
  await expect.poll(() => tools.at(-1)?.kind).toBe("terminal-close");
  expect(tools.filter((i) => i.kind === "terminal-input")).toEqual([
    expect.objectContaining({ input: "echo ok\r", sequence: 1 }),
  ]);
});

test("手机交互预览、标注并把有原图和标记的 PNG 加到草稿", async ({ page }, info) => {
  const { tools, sent } = await workspace(page);
  await menu(page, "网页预览");
  await button(page, "http://127.0.0.1:4567/site/").click();
  await button(page, "操作预览页面").click();
  await expect.poll(() => tools.at(-1)?.kind).toBe("preview-click");
  expect(Math.abs((tools.at(-1)?.x ?? 0) - 195)).toBeLessThan(3);
  expect(Math.abs((tools.at(-1)?.y ?? 0) - 422)).toBeLessThan(3);
  await button(page, "重新打开首页").click();
  await expect.poll(() => tools.at(-1)?.kind).toBe("preview-reload");
  await button(page, "截图反馈").click();
  const surface = page.getByTestId("notes-surface");
  await surface.click();
  const marker = surface.locator("circle");
  await expect.poll(async () => Math.abs(Number(await marker.getAttribute("cx")) - 195)).toBeLessThan(3);
  await expect.poll(async () => Math.abs(Number(await marker.getAttribute("cy")) - 422)).toBeLessThan(3);
  await page.screenshot({ path: info.outputPath("annotation.png") });
  await button(page, "添加到回复").click();
  const image = button(page, "标注图片 feedback.png").locator("img");
  await expect(image).toHaveCount(1, { timeout: 12000 });
  const pixels = await image.evaluate(async (element) => {
    const source = element as HTMLImageElement;
    await source.decode();
    const canvas = document.createElement("canvas");
    canvas.width = source.naturalWidth;
    canvas.height = source.naturalHeight;
    const ctx = canvas.getContext("2d")!;
    ctx.drawImage(source, 0, 0);
    const data = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
    let red = 0,
      green = 0;
    for (let i = 0; i < data.length; i += 4) {
      if (data[i]! > 200 && data[i + 1]! < 100) red++;
      if (data[i]! < 70 && data[i + 1]! > 120) green++;
    }
    return { red, green };
  });
  expect(pixels.red).toBeGreaterThan(10);
  expect(pixels.green).toBeGreaterThan(5000);
  expect(sent).toHaveLength(0);
});

test("断线、切到后台和双页面恢复时仅发送一次，Agent 接收后仍等到本轮成功", async ({ page, context }) => {
  const state = deliveries();
  const { draft } = await workspace(page, state);
  for (const text of ["等回执", "下一步"]) {
    await draft.fill(text);
    await menu(page, "待发队列");
    await button(page, "加入待发队列").click();
    await expect(page.getByText(new RegExp("[12]\\. " + text))).toBeVisible();
    await button(page, "关闭").click();
    await expect(draft).toHaveValue("");
  }
  const peer = await context.newPage();
  await workspace(peer, state);
  async function visibility(p: Page, visible: boolean) {
    await p.evaluate((visible) => {
      Object.defineProperty(document, "visibilityState", { configurable: true, value: visible ? "visible" : "hidden" });
      document.dispatchEvent(new Event("visibilitychange"));
    }, visible);
  }
  state.online = false;
  await button(page, "待发队列 · 2").click();
  const before = state.reads;
  await button(page, "开始逐条发送").click();
  await expect.poll(() => state.reads).toBeGreaterThan(before);
  await expect(button(page, "暂停队列")).toBeEnabled();
  await expect(peer.getByText(/逐轮发送中/)).toBeVisible();
  await visibility(page, false);
  await visibility(peer, false);
  state.online = true;
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await button(page, "暂停队列").click();
  await button(page, "开始逐条发送").click();
  await expect(button(page, "暂停队列")).toBeEnabled();
  expect(state.sent).toEqual([]);
  await Promise.all([visibility(page, true), visibility(peer, true)]);
  await expect.poll(() => state.sent.map((i) => i.text)).toEqual(["等回执"]);
  const previous = state.sent[0]!.id;
  await expect(page.getByText("1. 下一步", { exact: true })).toBeVisible();
  await button(page, "暂停队列").click();
  await expect(button(page, "开始逐条发送")).toBeEnabled();
  state.receipts.set(previous, { id: previous, state: "completed", revision: 3 });
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await expect(peer.getByText(/已暂停.*下一步/)).toBeVisible();
  expect(state.sent).toHaveLength(1);
  await button(page, "开始逐条发送").click();
  await expect.poll(() => state.sent.map((i) => i.text), { timeout: 15000 }).toEqual(["等回执", "下一步"]);
  await expect(button(peer, "待发队列 · 1")).toHaveCount(0);
  await peer.close();
});

test("320 像素手机跨页定位历史消息，返回最新并保留手动输入的斜线", async ({ page }, info) => {
  await page.setViewportSize({ width: 320, height: 690 });
  const { draft } = await workspace(page);
  const date = Date.now() - 120000;
  const pages: number[] = [];
  await page.route(origin + "/v1/app/sessions/" + id + "/timeline*", (route) => {
    const before = new URL(route.request().url()).searchParams.get("before");
    const end = before ? Number(before.split(".")[1]) - 1 : 125;
    const start = Math.max(1, end - 49);
    const events = Array.from({ length: end - start + 1 }, (_, i) => {
      const seq = start + i;
      return {
        seq,
        kind: seq === 87 ? "progress" : "output",
        text: seq === 87 ? "新页面目标" : seq === 9 ? "旧页面目标" : "普通消息 " + seq,
        createdAt: date + seq,
      };
    });
    pages.push(start);
    return route.fulfill({
      json: { through: 125, events, before: start > 1 ? { createdAt: date + start, seq: start } : undefined },
    });
  });
  await page.reload();
  await expect(page.getByTestId("message-125")).toBeInViewport();
  await button(page, "更多会话操作").click();
  await expect(button(page, "查找消息")).toBeVisible();
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        .filter((a) => a.effect?.getComputedTiming().iterations === 1)
        .map((a) => a.finished.catch(() => {}))
    )
  );
  await page.screenshot({ path: info.outputPath("menu-320.png") });
  await button(page, "查找消息").click();
  await field(page, "会话内搜索").fill("目标");
  await button(page, "搜索全部历史").click();
  await expect(button(page, "定位消息 #9")).toBeVisible();
  expect(pages).toContain(1);
  await button(page, "定位消息 #87").click();
  await expect(page.getByTestId("message-87")).toBeInViewport();
  // A layout pass after the search sheet closes must not follow the last
  // page's delayed scroll event back to the bottom.
  await page.setViewportSize({ width: 320, height: 566 });
  await expect(page.getByTestId("message-87")).toBeInViewport();
  await page.setViewportSize({ width: 320, height: 690 });
  await expect(page.getByTestId("message-87")).toBeInViewport();
  await menu(page, "查找消息");
  await field(page, "会话内搜索").fill("旧页面");
  await button(page, "定位消息 #9").click();
  await expect(page.getByTestId("message-9")).toBeInViewport();
  await button(page, "回到最新").click();
  await expect(page.getByTestId("message-125")).toBeInViewport();
  await draft.fill("/");
  await button(page, "关闭").click();
  await expect(draft).toHaveValue("/");
});

test("上传图片裁剪、标箭头和撤销，保留原图并在重载后恢复草稿", async ({ page }, info) => {
  const { screenshot, sent } = await workspace(page);
  await page
    .locator('input[type="file"]')
    .setInputFiles({ name: "original.jpg", mimeType: "image/jpeg", buffer: Buffer.from(screenshot!, "base64") });
  await button(page, "标注图片 original.jpg").click();
  const surface = page.getByTestId("notes-surface");
  await button(page, "裁剪").click();
  await surface.click({ position: { x: 10, y: 50 } });
  await surface.click({ position: { x: 160, y: 210 } });
  await button(page, "箭头").click();
  await surface.click({ position: { x: 60, y: 60 } });
  await surface.click({ position: { x: 165, y: 183 } });
  await expect(surface.locator("polygon")).toHaveCount(1);
  await button(page, "撤销").click();
  await expect(surface.locator("polygon")).toHaveCount(0);
  await button(page, "画框").click();
  await field(page, "标注说明（可选）").fill("Review");
  await surface.click({ position: { x: 50, y: 50 } });
  await surface.click({ position: { x: 168, y: 193 } });
  await expect(surface.locator("rect")).toHaveCount(1);
  await page.screenshot({ path: info.outputPath("crop.png"), animations: "disabled" });
  await button(page, "添加到回复").click();
  const feedback = button(page, "标注图片 feedback.png");
  await expect(feedback).toBeEnabled();
  await page.reload();
  await expect(button(page, "标注图片 original.jpg")).toBeVisible();
  await expect(feedback).toBeVisible();
  const ratio = await feedback.locator("img").evaluate(async (el) => {
    const image = el as HTMLImageElement;
    await image.decode();
    return image.naturalWidth / image.naturalHeight;
  });
  expect(ratio).toBeCloseTo(150 / 160, 1);
  expect(sent).toHaveLength(0);
});

test("跨 Hub 列表只访问当前浏览器站点，按登录保存通知分类", async ({ page }, info) => {
  const { rules } = await workspace(page);
  await page.evaluate(() => {
    const saved = JSON.parse(localStorage.getItem("agenttether.hubs.v2") ?? "[]");
    saved.push({ origin: "https://secondary.example.test", scope: "z".repeat(43), name: "远程电脑" });
    localStorage.setItem("agenttether.hubs.v2", JSON.stringify(saved));
  });
  let external = 0;
  await page.route("https://secondary.example.test/**", (route) => {
    external++;
    return route.abort();
  });
  await page.goto(origin);
  await expect(button(page, "跨 Hub 会话")).toHaveCount(0);
  await button(page, "设置").click();
  await button(page, "跨 Hub 会话").click();
  await expect(page.getByText(/浏览器各站点独立登录/)).toBeVisible();
  await expect(page.getByText("手机测试", { exact: true }).last()).toBeVisible();
  await expect(page.getByText(/远程电脑/)).toBeVisible();
  await expect(page.getByText("1 台在线", { exact: true })).toBeVisible();
  await page.screenshot({ path: info.outputPath("hub-list.png") });
  await button(page, "待处理").click();
  await expect(page.getByText("没有匹配的会话")).toBeVisible();
  expect(external).toBe(0);
  await button(page, "关闭").click();
  await button(page, "设置").click();
  await button(page, "通知分类").click();
  const local = page.getByLabel("本机会话回合结果", { exact: true });
  await expect(local).not.toBeChecked();
  await local.click();
  await expect.poll(() => rules["event-local"]).toBe("on");
  await expect(local).toBeChecked();
  await page.getByLabel("任务完成", { exact: true }).click();
  await expect.poll(() => rules["event-completed"]).toBe("off");
});

test("只观察项目不能进入项目文件、终端或网页预览", async ({ page }) => {
  const { draft, tools } = await workspace(page);
  await page.route(origin + "/v1/app/sessions/" + id, (route) =>
    route.fulfill({
      json: {
        id,
        deviceId: "desktop",
        projectId: "_agent_sessions",
        source: "manual",
        agent: "codex",
        reference: "local",
        canReply: true,
        title: "仅观察",
        online: true,
        updatedAt: Date.now(),
        status: "idle",
      },
    })
  );
  await page.reload();
  await expect(draft).toBeEditable();
  await draft.fill("@");
  await expect(draft).toHaveValue("@");
  await button(page, "更多会话操作").click();
  await expect(button(page, "额度快照")).toBeVisible();
  for (const name of ["项目文件", "独立终端", "网页预览"]) await expect(button(page, name)).toHaveCount(0);
  expect(tools).toHaveLength(0);
});

test("手机经真实 Hub 和 Worker 查看文件、执行终端命令和切换预览尺寸", { tag: "@workspace-worker" }, async ({ page }) => {
  const session = process.env.AGENTTETHER_UI_WORKSPACE_SESSION;
  test.skip(!session, "requires the isolated TestWorkspaceOwnerThroughHub fixture");
  const hub = process.env.AGENTTETHER_UI_ORIGIN!;
  const site = process.env.AGENTTETHER_UI_WORKSPACE_SITE!;
  expect(new URL(hub).hostname).toBe("127.0.0.1");
  expect(new URL(site).hostname).toBe("127.0.0.1");
  const login = await page.request.post("/v1/app/login", {
    headers: { Origin: hub },
    data: { token: process.env.AGENTTETHER_UI_ADMIN },
  });
  expect(login.status()).toBe(201);
  await page.goto("/?session=" + session);
  await menu(page, "额度快照");
  await expect(page.getByText(/已使用 42\.5%/)).toBeVisible();
  await button(page, "关闭").click();
  await menu(page, "项目文件");
  await button(page, "docs").click();
  await button(page, "docs/scope.txt").click();
  await expect(page.getByText("scoped text", { exact: true })).toBeVisible();
  await button(page, "关闭").click();

  async function closeTool(kind: string) {
    const reply = page.waitForResponse((r) =>
      r.url().endsWith("/tools") && r.request().postDataJSON()?.kind === kind
    );
    await button(page, "关闭").click();
    expect((await reply).status()).toBe(200);
  }
  await menu(page, "独立终端");
  await button(page, "启动独立终端").click();
  await field(page, "终端输入").fill(process.platform === "win32" ? "type docs\\scope.txt" : "cat docs/scope.txt");
  await button(page, "输入并回车").click();
  await expect(page.getByText(/scoped text/)).toBeVisible({ timeout: 10000 });
  await closeTool("terminal-close");
  if (process.env.AGENTTETHER_CHROME) {
    await menu(page, "网页预览");
    await button(page, site).click();
    const frame = button(page, "操作预览页面").locator("img");
    const size = () => frame.evaluate(async (image: HTMLImageElement) => {
      await image.decode();
      return [image.naturalWidth, image.naturalHeight];
    });
    await expect(frame).toHaveCount(1, { timeout: 20000 });
    expect(await size()).toEqual([390, 844]);
    await button(page, "电脑版").click();
    await expect.poll(size, { timeout: 10000 }).toEqual([1280, 800]);
    await closeTool("preview-close");
  }
});
