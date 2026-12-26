import { expect, test } from "@playwright/test";

test("member grants and Worker restrictions show complete labels at phone and desktop widths", async ({ page }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await button("登录").click();
  await button("设置").click();
  await button("共享与用户").click();
  await button("共享 Hub").click();
  const local = (name: string) => page.getByRole("checkbox", {name: name + "电脑本机任务", exact:true});
  for (const name of ["查看", "操作", "审批"]) await expect(local(name)).not.toBeChecked();
  await local("操作").check();
  await expect(local("查看")).toBeChecked();
  await expect(local("审批")).not.toBeChecked();
  await local("审批").check();
  await local("查看").uncheck();
  await expect(local("操作")).not.toBeChecked();
  await expect(local("审批")).not.toBeChecked();
  await local("查看").check();
  const name = "复用本机 Agent";
  const grant = page.getByRole("checkbox", { name, exact: true });
  await grant.check();
  await expect(page.getByText(/普通任务和 Bot 可使用本机已登录的 Codex，并消耗该账号额度/)).toBeVisible();
  const worker = page.getByRole("button", { name: / · 继承成员权限$/ }).first();
  await worker.click();
  const restriction = page.getByRole("checkbox", { name: "禁用 " + name, exact: true });
  await restriction.check();
  await expect(grant).toBeChecked();
  const summary = page.getByRole("button", { name: / · 禁用 1 项$/ });
  await expect(summary).toBeVisible();
  for (const width of [320, 390, 1200]) {
    await page.setViewportSize({ width, height: 844 });
    const clipped = await page.getByRole("checkbox").or(summary).evaluateAll((controls) =>
      controls.filter((control) => {
        const bounds = control.getBoundingClientRect();
        const text = control.lastElementChild!;
        return bounds.left < 0 || bounds.right > window.innerWidth ||
          text.scrollWidth > text.clientWidth + 1 || text.scrollHeight > text.clientHeight + 1;
      }).map((control) => control.getAttribute("aria-label")));
    expect(clipped, `clipped permission labels at ${width}px`).toEqual([]);
  }
  await restriction.uncheck();
  await expect(grant).toBeChecked();
  await expect(worker).toBeVisible();
});

test("owner invites a member without replacing the original login", async ({ page, browser }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "共享与用户" }).click();
  await page.getByRole("button", { name: "共享 Hub" }).click();
  await page.getByRole("checkbox", { name: "提交到任务分支", exact: true }).check();
  await page.getByLabel("成员名称").fill("Share test");
  await page.getByLabel("确认 Git 提交姓名").fill("Member");
  await page.getByLabel("确认 Git 提交邮箱").fill("member@example.test");
  await page.getByRole("button", { name: "生成邀请" }).click();
  const link = await page.getByText(/^https:.*#pair=/).textContent();
  const guestContext = await browser.newContext({ ignoreHTTPSErrors: true, locale: "zh-CN" });
  const guest = await guestContext.newPage();
  const denied: string[] = [];
  guest.on("response", (response) => {
    if (response.status() === 403) denied.push(new URL(response.url()).pathname);
  });
  await guest.goto(link!);
  await guest.getByRole("button", { name: "确认登录" }).click();
  await expect(guest.getByText(/Share test ·/)).toBeVisible();
  await expect(guest.getByRole("button", { name: "共享与用户" })).toHaveCount(0);
  const button = (name: string) => guest.getByRole("button", { name, exact: true });
  await button("设置").click();
  await expect(button("桌面版")).toHaveCount(0);
  for (const name of ["切换到其他 Hub", "测试当前 Hub 延迟", "语言", "管理空间", "退出登录"]) await expect(button(name)).toBeVisible();
  for (const name of ["登录会话", "Hub 密码", "共享与用户", "技能中心", "升级主 Hub"]) await expect(button(name)).toHaveCount(0);
  await button("切换到其他 Hub").click();
  await expect(guest.getByRole("dialog").last().getByText("当前 Hub", { exact: true })).toBeVisible();
  await expect(button("进入此 Hub")).toHaveCount(0);
  await guest.getByRole("button", { name: "关闭", exact: true }).last().click();
  await button("共享账号").click();
  await expect(guest.getByText(/Share test · .*台授权设备/)).toBeVisible();
  await button("关闭").click();
  await expect(button("共享账号")).toBeVisible();
  await button("关闭").click();

  const desktop = await guest.context().newPage();
  await desktop.addInitScript(() => {
    window.AgentTetherDesktopVersion = "0.1.142";
    const bridge = new EventTarget();
    Reflect.set(bridge, "postMessage", (message: { kind: string }) => {
      const { kind } = message;
      if (kind === "desktop-hub-open") Reflect.set(window, "openedHubMenu", message);
      const status = kind === "desktop-update-state" ? "current" : kind === "desktop-check-update" ? "available"
        : kind === "desktop-install-update" ? "restarting" : "";
      if (status) bridge.dispatchEvent(new MessageEvent("message", {
        data: { kind: "desktop-update", status, latest: "0.1.143" },
      }));
    });
    Reflect.set(window.chrome ??= {}, "webview", bridge);
  });
  await desktop.goto(new URL("/?desktop=windows", guest.url()).href);
  const action = (name: string) => desktop.getByRole("button", { name, exact: true });
  await action("设置").click();
  await expect(action("Worker 更新")).toHaveCount(0);
  await expect(action("共享与用户")).toHaveCount(0);
  await desktop.setViewportSize({ width: 390, height: 844 });
  await expect(action("切换到其他 Hub")).toBeInViewport();
  await expect(action("管理 Hub 列表")).toBeInViewport();
  await action("管理 Hub 列表").click();
  await action("重命名").click();
  await desktop.getByLabel("显示名称", { exact: true }).fill("Mac mini · 团队");
  await action("保存").click();
  await expect(desktop.getByText("Mac mini · 团队", { exact: true })).toBeVisible();
  await expect(desktop.getByText("Share test", { exact: true }).last()).toBeVisible();
  await action("关闭").last().click();
  await expect(action("切换到其他 Hub")).toContainText("独立的电脑和会话");
  await desktop.screenshot({ animations: "disabled", path: test.info().outputPath("member-settings.png") });
  await action("切换到其他 Hub").click();
  const opened = await desktop.evaluate(() => Reflect.get(window, "openedHubMenu"));
  expect(opened.kind).toBe("desktop-hub-open");
  expect(opened.hubs).toContainEqual({ origin: new URL(desktop.url()).origin, name: "Mac mini · 团队", role: "Share test" });
  expect(JSON.stringify(opened)).not.toContain("scope");
  await action("桌面版").click();
  await action("检查桌面版更新").click();
  await expect(desktop.getByText("最新版本 v0.1.143")).toBeVisible();
  await action("安装并重启桌面版").click();
  await expect(desktop.getByText("正在重启桌面版…")).toBeVisible();
  await desktop.evaluate(() => {
    const bridge = window.chrome!.webview as unknown as EventTarget;
    bridge.dispatchEvent(new MessageEvent("message", { data: { kind: "desktop-update", status: "unconfigured" } }));
  });
  await expect(action("下载桌面版安装包")).toBeVisible();
  await desktop.close();

  await expect(button("历史记录")).toBeVisible();
  await expect(button("成员任务")).toHaveCount(0);
  await expect(guest.getByRole("button", { name: /^打开会话 / })).toHaveCount(0);
  const devices = await guest.evaluate(async () => (await fetch("/v1/app/workspace/devices")).json());
  const worker = devices.find((d: { online: boolean; projects: unknown[] }) => d.online && d.projects.length);
  await button("派活").click();
  await expect(button(worker.name)).toBeVisible();
  await expect(guest.getByRole("radio", { name: "Codex", exact: true })).toBeChecked();
  for (const name of ["使用 Bot", "工作流", "管理 Bot"]) await expect(button(name)).toHaveCount(0);
  await expect(button("提交到任务分支")).toBeVisible();
  await expect(button("推送任务分支")).toHaveCount(0);
  const models = guest.waitForResponse(r => r.url().includes("/workspace/workflow-models"));
  await button("Agent 默认").click();
  expect((await models).status()).toBe(200);
  await button("应用设置").click();
  await button(worker.projects.length === 1 ? "Work" : "选择项目").click();
  await expect(button("新建项目")).toHaveCount(0);
  await guest.getByLabel("搜索项目").fill("Work");
  await button("Work").click();
  const prompt = "Edit shared checkout fixture";
  await guest.getByLabel("任务指令", { exact: true }).fill(prompt);
  await guest.screenshot({ animations: "disabled", path: test.info().outputPath("member-dispatch.png") });
  await guest.setViewportSize({ width: 390, height: 844 });
  await expect(button("发送任务")).toBeInViewport();
  await expect(guest.getByLabel("任务指令", { exact: true })).toHaveValue(prompt);
  await guest.setViewportSize({ width: 1240, height: 820 });
  const updates = guest.waitForResponse((r) => r.ok() && r.url().includes("/events?after="));
  await button("发送任务").click();
  await updates;
  const composer = guest.getByLabel("继续追问", { exact: true });
  await expect(composer).toBeVisible({ timeout: 15000 });
  const initialURL = guest.url();
  await composer.fill("Continue shared edits");
  const turn = guest.waitForResponse((r) => r.url().endsWith("/shared") && r.request().method() === "POST");
  await button("发送追问").click();
  expect((await turn).status()).toBe(201);
  await expect(guest.getByText("Continue shared edits", { exact: true })).toBeVisible({ timeout: 15000 });
  await expect.poll(async () => guest.evaluate(async () =>
    (await (await fetch("/v1/app/workspace/sessions")).json())[0]?.status), { timeout: 15000 }).toBe("completed");
  await expect(composer).toBeVisible({ timeout: 15000 });
  expect(guest.url()).toBe(initialURL);
  const sessions = await guest.evaluate(async () => (await fetch("/v1/app/workspace/sessions")).json());
  expect(sessions).toHaveLength(1);
  expect(sessions[0].sharedTurn).toBe(1);
  const toolPath = "/v1/app/sessions/" + sessions[0].id + "/tools";
  for (const client of [guest,page]) {
    const response = await client.request.post(new URL(toolPath,client.url()).href, {
      headers:{Origin:new URL(client.url()).origin},data:{kind:"files"},
    });
    expect(response.status()).toBe(403);
  }
  await button("更多会话操作").click();
  for (const name of ["项目文件","独立终端","网页预览","额度快照"]) await expect(button(name)).toHaveCount(0);
  await button("归档会话").click();
  await button("历史记录").click();
  await button("已归档").click();
  await expect(button("打开会话 " + prompt)).toBeVisible();
  expect(denied).toEqual([]);
  await page.getByRole("button", { name: "完成", exact: true }).click();
  await page.getByRole("button", { name: "停用", exact: true }).click();
  await expect(guest.getByText(/登录已过期/)).toBeVisible({ timeout: 12000 });
  await guestContext.close();
  await page.reload();
  const ownerButton = (name: string) => page.getByRole("button", { name, exact: true });
  for (const width of [320, 390, 1240]) {
    await page.setViewportSize({ width, height: 820 });
    await expect(ownerButton("成员任务")).toBeInViewport();
    const controls = [page.getByRole("heading", { name: "最近会话" }), ownerButton("成员任务"), ownerButton("历史记录")];
    const boxes = await Promise.all(controls.map(control => control.boundingBox()));
    const centers = boxes.map(box => box!.y + box!.height / 2);
    expect(Math.max(...centers) - Math.min(...centers)).toBeLessThan(2);
    await page.screenshot({ animations: "disabled", path: test.info().outputPath("member-header-" + width + ".png") });
  }
  await ownerButton("成员任务").click();
  await page.getByRole("button", { name: "Share test", exact: true }).click();
  await expect(page.getByRole("button", { name: "打开会话 " + prompt })).toBeVisible();
  await expect(page.getByRole("button", { name: /^打开会话 / })).toHaveCount(1);
  await page.setViewportSize({ width: 320, height: 820 });
  await ownerButton("历史记录").click();
  await expect(ownerButton("Share test")).toBeInViewport();
  await expect(ownerButton("切换空间")).toBeInViewport();
  await ownerButton("全部会话").click();
  await ownerButton("返回最近").click();
  await page.setViewportSize({ width: 1240, height: 820 });
  await expect(ownerButton("成员任务")).toBeVisible();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await expect(page.getByRole("button", { name: "共享与用户" })).toBeVisible();
});

test("Hub bookmarks retain the owner session and never store a pairing secret", async ({ page }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "切换到其他 Hub", exact: true }).click();
  await page.getByRole("button", { name: "重命名", exact: true }).click();
  await page.getByLabel("显示名称", { exact: true }).fill("Hub one");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await expect(page.getByText("Hub one", { exact: true })).toBeVisible();
  const entry = page.getByLabel("HTTPS 地址或邀请链接");
  await entry.fill("http://other.invalid/");
  await page.getByRole("button", { name: "添加 Hub" }).click();
  await expect(page.getByText(/Hub 地址必须是 HTTPS/)).toBeVisible();
  const secret = "Q".repeat(43);
  await page.route("https://second.example.test/**", (route) =>
    route.fulfill({ status: 200, contentType: "text/html", body: "second" }),
  );
  await entry.fill("https://second.example.test/#pair=" + secret);
  await page.getByRole("button", { name: "添加 Hub" }).click();
  await page.waitForURL("https://second.example.test/#pair=" + secret);
  await page.goto("/");
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "切换到其他 Hub", exact: true }).click();
  await expect(page.getByText("Hub one", { exact: true })).toBeVisible();
  await expect(page.getByText("https://second.example.test", { exact: true })).toBeVisible();
  const saved = await page.evaluate(() => localStorage.getItem("agenttether.hubs.v2"));
  expect(saved).toBeTruthy();
  expect(saved).not.toContain(secret);
  expect(saved).not.toContain(admin);
  await page.getByRole("button", { name: "移除", exact: true }).click();
  await expect(page.getByText("https://second.example.test", { exact: true })).toHaveCount(0);
});

test("phone codes identify the selected member and the owner can disconnect just that login", async ({ page, browser }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await button("登录").click();
  await button("设置").click();
  const headers = { Origin: new URL(page.url()).origin };
  const invite = await page.request.post("/v1/app/sharing", {
    headers, data: { Action: "invite", Member: {
      Name: "Riley", Author: "Riley", Email: "riley@example.test", Grant: { Git: "local", Rights: [] },
    } },
  });
  expect(invite.ok()).toBeTruthy();
  await button("连接手机").click();
  const generate = button("生成登录二维码");
  await expect(generate).toBeDisabled();
  await button("外网手机浏览器").click();
  await button("Hub 所有者").click();
  await expect(page.getByText("拥有全部管理权限，仅供本人使用。")).toBeVisible();
  await generate.click();
  await expect(page.getByLabel("二维码链接")).toBeVisible();
  await button("更换用户").click();
  await expect(page.getByLabel("二维码链接")).toHaveCount(0);
  await button("Riley · riley@example.test").click();
  await generate.click();
  const url = await page.getByLabel("二维码链接").inputValue();
  expect(new URL(url).origin).toBe(process.env.AGENTTETHER_UI_MOBILE_ORIGIN);
  expect(url).not.toContain("riley");
  const phone = await browser.newPage({ ignoreHTTPSErrors: true, locale: "zh-CN", viewport: { width: 390, height: 844 } });
  try {
    await phone.goto(url);
    await expect(phone.getByText("以成员「Riley」登录")).toBeVisible();
    await phone.getByRole("button", { name: "确认登录" }).click();
    await expect(phone.getByText(/Riley ·/)).toBeVisible();
    const me = new URL("/v1/app/me", url).href;
    expect((await (await phone.request.get(me)).json()).member.ID).toBe((await invite.json()).id);
    await page.reload();
    await button("设置").click();
    await button("登录会话").click();
    const card = page.getByTestId("login-session-card").filter({ hasText: "riley@example.test" });
    await expect(card).toContainText("Riley");
    await expect(card).toContainText("公网浏览器");
    await card.getByRole("button", { name: "断开会话" }).click();
    await button("确认断开").click();
    await expect(card).toHaveCount(0);
    expect((await phone.request.get(me)).status()).toBe(401);
    expect((await page.request.get("/v1/app/me")).status()).toBe(200);
  } finally {
    await phone.close();
  }
});

test("member can read local history with view permission alone", async ({ page, browser }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "共享与用户" }).click();
  await page.getByRole("button", { name: "共享 Hub" }).click();
  await page.getByLabel("成员名称").fill("Local viewer");
  await page.getByLabel("确认 Git 提交姓名").fill("Member");
  await page.getByLabel("确认 Git 提交邮箱").fill("viewer@example.test");
  await page.getByRole("checkbox", { name: "查看电脑本机任务", exact: true }).check();
  await page.getByRole("button", { name: "生成邀请" }).click();
  const link = await page.getByText(/^https:.*#pair=/).textContent();
  const guestContext = await browser.newContext({ ignoreHTTPSErrors: true, locale: "zh-CN" });
  const guest = await guestContext.newPage();
  try {
    await guest.goto(link!);
    await guest.getByRole("button", { name: "确认登录" }).click();
    await expect(guest.getByText(/Local viewer ·/)).toBeVisible();
    const timeline = guest.waitForResponse(r => /workspace\/sessions\/s-[^/]+\/timeline/.test(r.url()));
    await guest.getByRole("button", { name: /^打开会话 / }).first().click();
    expect((await timeline).status()).toBe(200);
    await expect(guest.getByRole("textbox", { name: "给原会话发指令" })).toHaveCount(0);
  } finally {
    await guestContext.close();
  }
});

test("owner binds roles and a member approves a real Worker handoff from the phone", async ({ page, browser }) => {
  const admin = process.env.AGENTTETHER_UI_ADMIN;
  if (!admin || process.env.AGENTTETHER_UI_WRITE !== "1") throw Error("Test fixture required");
  const owner = (name: string) => page.getByRole("button", { name, exact: true });
  await page.goto("/");
  await page.getByLabel("Hub 密码或管理员令牌").fill(admin);
  await owner("登录").click();
  await owner("设置").click();
  await owner("共享与用户").click();
  await owner("共享 Hub").click();
  await page.getByLabel("成员名称").fill("Bot tester");
  await page.getByLabel("确认 Git 提交姓名").fill("Bot tester");
  await page.getByLabel("确认 Git 提交邮箱").fill("bot-tester@example.test");
  for (const name of ["使用 Bot", "编排任务"]) await page.getByRole("checkbox", { name, exact: true }).check();
  await owner("生成邀请").click();
  const link = await page.getByText(/^https:.*#pair=/).textContent();
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, locale: "zh-CN", ignoreHTTPSErrors: true });
  try {
    const guest = await context.newPage();
    const member = (name: string) => guest.getByRole("button", { name, exact: true });
    await guest.goto(link!);
    await member("确认登录").click();
    await member("派活").click();
    await expect(member("管理 Bot")).toHaveCount(0);
    await expect(member("自动匹配")).toBeVisible();
    await expect(guest.getByText(/请联系 Hub 所有者/)).toBeVisible();
    const devices = await (await guest.request.get(new URL("/v1/app/workspace/devices", guest.url()).href)).json();
    const worker = devices.find((d: { online: boolean; projects: { name: string }[] }) => d.online && d.projects.some(p => p.name === "Work"));
    expect(worker).toBeTruthy();
    await page.goto("/");
    await owner("设置").click();
    await owner("管理 Bot").click();
    await owner("添加 Bot").click();
    await owner(worker.name).click();
    await owner("Codex").click();
    await page.getByLabel("Bot 名称").fill("测试开发助手");
    await page.getByLabel("角色指令", { exact: true }).fill("developer rubric");
    await page.getByLabel("Bot 记忆（可选）").fill("saved instructions");
    await page.getByLabel("补充指令").fill("Check the member fixture.");
    const save = page.waitForResponse(r => r.url().includes("/workflow-bots/") && r.request().method() === "PUT");
    await owner("保存").click();
    const saved = await save;
    expect(saved.status()).toBe(200);
    const bot = await saved.json();
    await owner("添加 Bot").click();
    await owner(worker.name).click();
    await owner("Codex").click();
    await owner("Reviewer · 代码评审").click();
    await page.getByLabel("Bot 名称").fill("测试评审助手");
    await page.getByLabel("角色指令", { exact: true }).fill("review rubric");
    await owner("保存").click();
    await expect(page.getByText(/测试评审助手 ·/)).toBeVisible();
    await owner("自动匹配").click();
    await owner(worker.name).click();
    await owner("Codex").click();
    await owner("添加规则").click();
    await owner("DEV · 开发工程师").last().click();
    await owner("测试开发助手").click();
    await owner("保存规则").click();
    await expect(page.getByText("规则已保存")).toBeVisible();
    await owner("添加规则").click();
    await owner("Reviewer · 代码评审").last().click();
    await owner("测试评审助手").click();
    await owner("先问我").click();
    await owner("保存规则").click();
    await expect(page.getByText("规则已保存")).toBeVisible();

    const read = guest.waitForResponse(r => r.url().includes("/workspace/workflow-bots"));
    await member("刷新 Bot").click();
    const catalog = await read;
    expect(catalog.status()).toBe(200);
    expect(await catalog.text()).not.toContain("Check the member fixture.");
    expect(await catalog.text()).not.toContain("saved instructions");
    await expect(member("工作流")).toHaveCount(0);
    await member(worker.projects.length === 1 ? "Work" : "选择项目").click();
    await guest.getByLabel("搜索项目").fill("Work");
    await member("Work").click();
    await guest.getByLabel("任务指令", { exact: true }).fill("开发 dispatch-fixture-parent");
    await expect(guest.getByTestId("bot-dispatch")).toContainText("测试开发助手");
    await expect(guest.getByTestId("bot-dispatch")).toContainText("电脑默认");
    const posted = guest.waitForResponse(r => r.url().endsWith("/shared") && r.request().method() === "POST");
    await member("发送任务").click();
    const task = await posted;
    expect(task.status()).toBe(201);
    expect(task.request().postDataJSON().Stages).toBeUndefined();
    expect(task.request().postDataJSON().Bot).toMatchObject({ mode: "auto", botId: bot.id });
    await expect(guest.getByText(/确认交给 测试评审助手/).first()).toBeVisible({ timeout: 12000 });
    await expect(member("当前 Agent").first()).toBeVisible();
    await member("当前 Agent").first().click();
    await member("测试评审助手").first().click();
    await member("批准").first().click();
    await member("确认批准").first().click();
    const result = await task.json();
    await expect.poll(async () => guest.evaluate(async id => {
      const sessions = await (await fetch("/v1/app/workspace/sessions")).json();
      return sessions.find((s: { id: string }) => s.id === "t-" + id)?.status;
    }, result.id), { timeout: 20000 }).toBe("completed");
    await expect(guest.getByText(/received: reviewed draft in checkout/).first()).toBeVisible({ timeout: 10000 });
  } finally {
    await context.close();
  }
});
