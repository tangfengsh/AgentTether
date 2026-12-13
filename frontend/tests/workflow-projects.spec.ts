import { expect, test } from "@playwright/test";
import type { Device, WorkflowBot, WorkflowInput } from "../src/api";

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
      { id: "review", role: "review", name: "Reviewer", deviceId: "win", agent: "codex" },
      { id: "regression", role: "regression", name: "Tester", deviceId: "win", agent: "codex" },
    ];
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
    let launched: WorkflowInput | undefined;
    await page.route("**/v1/app/workflows", (route) => {
      launched = route.request().postDataJSON();
      return route.fulfill({ status: 409, json: { error: "workflow_bot_changed" } });
    });

    await page.goto("/");
    await page.getByLabel("Hub 密码或管理员令牌").fill(process.env.AGENTTETHER_UI_ADMIN!);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    await button("登录").click();
    await button("派活").click();
    await button("选择项目").click();
    await button("WCS").click();
    await page.getByLabel("任务指令", { exact: true }).fill("Review the target repository");
    await button("编排任务").click();
    await expect(button("WCS")).toBeVisible();
    await expect(page.getByText("有同名项目，请核对目录")).toBeVisible();
    await button("选择 Bot").click();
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
    await button("保存").click();
    await expect(button("Developer · Mac mini")).toBeVisible();
    await expect(page.getByLabel("任务指令", { exact: true })).toHaveValue("Review the target repository");
    await button("预览计划").click();
    await expect(page.getByText("Windows · Work / services/wcs", { exact: true })).toHaveCount(2);
    await test.info().attach("workflow-plan", { body: await page.screenshot(), contentType: "image/png" });
    await button("启动工作流").click();
    await expect.poll(() => launched?.id).toMatch(paired ? /^workflow-home-/ : /^workflow-[^-]+-[^-]+$/);
    await expect.poll(() => launched?.steps).toEqual([
      { botId: expect.stringMatching(/^bot-/), deviceId: "mac", projectId: "mac-wcs" },
      { botId: "review", deviceId: "win", projectId: "current", repository: "services/wcs" },
      { botId: "regression", deviceId: "win", projectId: "current", repository: "services/wcs" },
    ]);
  });
}
