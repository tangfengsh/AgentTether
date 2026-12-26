import { expect, test } from "@playwright/test";
import type { Device, WorkflowBot, WorkflowInput, WorkflowProfile } from "../src/api";

for (const width of [390, 1240]) {
  for (const paired of [false,true]) test(`${paired ? "Paired" : "Single"} Hub project-first workflow with computer-specific checkouts at width ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const devices: Device[] = [
      { id: "mac", name: "Mac mini", platform: "darwin", online: true, revoked: false, workflowTasks: true,
        projects: [{ id: "mac-wcs", name: "WCS", location: "/projects/wcs" }, { id: "ops", name: "Ops" }] },
      { id: "win", name: "Windows", platform: "windows", online: !paired, peerOnline: paired, revoked: false, workflowTasks: true,
        projects: [{ id: "unrelated", name: "WCS", location: "D:/archive/wcs" }, { id: "current", name: "Work", location: "E:/work" }] },
    ];
    if (paired) {
      await page.route("**/v1/app/me", async (route) => {
        const response = await route.fetch();
        if (!response.ok()) return route.fulfill({ response });
        const home = new URL(route.request().url()).origin;
        return route.fulfill({ json: { ...(await response.json()), hubPair: {
          id: "a".repeat(43), home, office: "https://peer.example", node: "home" } } });
      });
    }
    const bots: WorkflowBot[] = [
      { id: "review", role: "review", name: "Reviewer", model: "review-model", deviceId: "win", agent: "codex" },
      { id: "regression", role: "regression", name: "Tester", deviceId: "win", agent: "codex" },
    ];
    bots.push({ id: "qa2", role: "regression", name: "QA2", deviceId: "mac", agent: "codex" });
    const models = [{ id: "review-model", name: "Review" }, { id: "project-model", name: "Project" }, { id: "actual", name: "Actual", default: true, reasoningEfforts: ["low", "high"], defaultReasoningEffort: "high" }];
    await page.route("**/v1/app/workflow-models?**", (route) => route.fulfill({ json: { win: { codex: models }, mac: { codex: models } } }));
    await page.route("**/v1/app/workflow-profile?**", (route) => route.fulfill({ json: {
      spaceId: "default", deviceId: "mac", projectId: "mac-wcs", retries: 2, team: { regression: ["regression"] },
    } }));
    await page.route("**/v1/app/devices?**", (route) => route.fulfill({ json: devices }));
    await page.route("**/v1/app/workflow-bots?**", (route) => route.fulfill({ json: bots }));
    await page.route("**/v1/app/workflow-bots/*", (route) => {
      const bot: WorkflowBot = route.request().postDataJSON();
      bots.push(bot);
      return route.fulfill({ json: bot });
    });
    await page.route("**/v1/app/workflow-project-locations?**", (route) => {
      const project = new URL(route.request().url()).searchParams.get("projectId");
      return route.fulfill({ json: project === "ops" ? [{ deviceId: "win", projectId: "current", repository: "ops" }] : [] });
    });
    let saved: WorkflowProfile | undefined;
    await page.route("**/v1/app/workflow-profile", (route) => {
      saved = route.request().postDataJSON();
      return route.fulfill({ json: saved });
    });
    let launched: WorkflowInput | undefined;
    await page.route("**/v1/app/workflows", (route) => {
      launched = route.request().postDataJSON();
      return route.fulfill({ status: 409, json: { error: "workflow_bot_changed" } });
    });

    await page.goto("/");
    await page.getByLabel("Hub 密码或管理员令牌").fill(process.env.AGENTTETHER_UI_ADMIN!);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    await button("登录").click();
    await button("设置").click();
    await button("多机工作流").click();
    await button("选择项目").first().click();
    await button("WCS").click();
    await expect(button("WCS")).toBeVisible();
    await expect(page.getByText("有同名项目，请核对目录")).toBeVisible();
    await button("选择 Bot").click();
    await page.getByLabel("任务指令", { exact: true }).fill("Review the target repository");
    await expect(button("Reviewer · Windows")).toHaveCount(0);
    await expect(button("预览计划")).toBeDisabled();
    await button("更改项目").click();
    await button("选择项目").click();
    await button("Work").click();
    await page.getByLabel("仓库子目录（可选）").nth(1).fill("services/wcs");
    await button("WCS").click();
    await button("Ops").click();
    await expect(page.getByText("此仓库上次使用的项目")).toBeVisible();
    await expect(page.getByLabel("仓库子目录（可选）").nth(1)).toHaveValue("ops");
    await button("Ops").click();
    await button("WCS").click();
    await expect(button("Work")).toHaveCount(0);
    await button("选择项目").click();
    await button("Work").click();
    await page.getByLabel("仓库子目录（可选）").nth(1).fill("services/wcs");
    await button("选择 Bot").click();
    await button("添加 Bot").click();
    await page.getByLabel("Bot 名称").fill("Developer");
    const prompt = page.getByLabel("角色指令", { exact: true });
    await expect(prompt).toHaveValue(/验收标准/);
    for (const role of ["Reviewer · 代码评审", "QA · 测试工程师"]) {
      await button(role).click();
      await expect(prompt).toHaveValue(/git rev-parse HEAD.*返工后/);
      await prompt.fill("custom check");
      await button("恢复默认指令").click();
      await expect(prompt).toHaveValue(/git rev-parse HEAD.*返工后/);
    }
    await button("DEV · 开发工程师").click();
    await prompt.fill("custom instruction");
    await button("恢复默认指令").click();
    await expect(prompt).toHaveValue(/验收标准/);
    await button("保存").click();
    await expect(button("Developer · Mac mini")).toBeVisible();
    await expect(page.getByLabel("任务指令", { exact: true })).toHaveValue("Review the target repository");
    await button("开发交付").first().click();
    await button("仅测试").click();
    await expect(button("Reviewer · Windows")).toHaveCount(0);
    await button("仅测试").click();
    await button("开发交付").click();
    await button("QA2 · Mac mini").click();
    await expect(page.getByText("不同电脑可并行，同一台电脑依次执行。")).toBeVisible();
    await button("actual · 高").first().click();
    await button("低").click();
    await button("项目默认与模板").click();
    await button("Agent 默认").first().click();
    await button("project-model").click();
    await button("保存为项目默认团队和配置").click();
    await expect(page.getByText("已保存项目默认配置")).toBeVisible();
    expect(saved?.models?.codex?.model).toBe("project-model");
    expect(saved?.team?.regression).toHaveLength(2);
    await button("预览计划").click();
    await expect(page.getByText("Windows · Work / services/wcs", { exact: true })).toHaveCount(2);
    await test.info().attach("workflow-plan", { body: await page.screenshot(), contentType: "image/png" });
    await button("启动工作流").click();
    await expect.poll(() => launched?.id).toMatch(paired ? /^workflow-home-/ : /^workflow-[^-]+-[^-]+$/);
    expect(launched?.version).toBe(2);
    expect(launched?.retries).toBe(2);
    expect(launched?.steps.map((s) => [s.stage, s.model, s.reasoningEffort])).toEqual([
      [1, "actual", "low"], [2, "review-model", undefined], [3, "project-model", undefined], [3, "project-model", undefined],
    ]);
    expect(launched?.steps).toMatchObject([
      { botId: expect.stringMatching(/^bot-/), deviceId: "mac", projectId: "mac-wcs" },
      { botId: "review", deviceId: "win", projectId: "current", repository: "services/wcs" },
      { botId: "qa2", deviceId: "mac", projectId: "mac-wcs" },
      { botId: "regression", deviceId: "win", projectId: "current", repository: "services/wcs" },
    ]);
  });
}
