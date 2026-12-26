import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import type { BotRule, BotScope, WorkflowBot } from "../src/api";

const origin = "https://bot.example.test";
const device = { id: "mac", name: "Mac mini", platform: "darwin", online: true, workflowTasks: true, botDispatch: true,
  dispatchAgents: ["codex", "claude-code"], projects: [{ id: "demo", name: "Demo" }, { id: "other", name: "Other" }] };
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

async function phone(page: Page) {
  const requests: unknown[] = [];
  const rules: Record<string, BotRule[]> = { "": [{ role: "requirements", botId: "spec", mode: "auto" },
    { role: "pr-review", botId: "pr", mode: "ask" }] };
  const bots: WorkflowBot[] = [
    { id: "spec", name: "需求评审 Bot", role: "requirements", deviceId: device.id, agent: "codex", skills: "superpowers-brainstorming" },
    { id: "pr", name: "PR Review Bot", role: "pr-review", deviceId: device.id, agent: "codex", skills: "pr-review" },
    { id: "cc", name: "Claude 助手", role: "develop", deviceId: device.id, agent: "claude-code" },
  ];
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(origin + "/**", async route => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    if (path === "/v1/app/bot-rules") {
      if (request.method() === "PUT") {
        const body = request.postDataJSON() as BotScope & { rules: BotRule[] };
        expect(body).toMatchObject({ deviceId: "mac", agent: "codex", spaceId: "default" });
        rules[body.projectId] = body.rules;
        return route.fulfill({ json: body });
      }
      return route.fulfill({ json: { rules: rules[url.searchParams.get("projectId") ?? ""] ?? [] } });
    }
    if (path === "/v1/app/bot-match") {
      const { prompt, projectId } = request.postDataJSON();
      if (prompt.includes("冲突")) return route.fulfill({ json: { mode: "choose" } });
      const role = prompt.includes("PR") ? "pr-review" : "requirements";
      const project = rules[projectId]?.find(r => r.role === role);
      return route.fulfill({ json: { ...(project ?? rules[""]!.find(r => r.role === role)), source: project ? "project" : "device" } });
    }
    if (path === "/v1/app/tasks") {
      requests.push(request.postDataJSON());
      return route.fulfill({ json: { id: request.postDataJSON().id } });
    }
    if (path.startsWith("/v1/app/workflow-bots/") && request.method() === "PUT") {
      const next = request.postDataJSON();
      bots.push(next);
      return route.fulfill({ json: next });
    }
    const api: Record<string, unknown> = {
      "/v1/app/me": { client: "mobile-web", workflows: true, pushProviders: [] },
      "/v1/app/spaces": { items: [{ id: "default", name: "默认空间" }], selectedId: "default" },
      "/v1/app/devices": [device], "/v1/app/session-agents": {}, "/v1/app/workflow-models": {}, "/v1/app/workflow-bots": bots,
    };
    if (path.startsWith("/v1/")) return route.fulfill({ json: api[path] ?? [] });
    return route.fulfill({ path: resolve("dist", path === "/" ? "index.html" : path.slice(1)) });
  });
  await page.goto(origin);
  const click = (name: string) => button(page, name).click();
  await click("派活");
  await click("选择项目");
  await click("Demo");
  return { requests, click, rules, bots, draft: page.getByLabel("任务指令", { exact: true }), match: page.getByTestId("bot-dispatch") };
}

test("按角色覆盖项目规则并恢复电脑默认，切换项目不会复用上次预览", async ({ page }, info) => {
  const { click, draft, match, rules, requests } = await phone(page);
  await draft.fill("需求评审，检查扫码登录的异常场景");
  await expect(match).toContainText("需求评审 Bot");
  await expect(match).toContainText("电脑默认");
  await page.screenshot({ path: info.outputPath("auto.png"), animations: "disabled" });
  await click("修改规则");
  await expect(page.getByText("沿用电脑默认", { exact: true })).toBeVisible();
  await button(page, "需求评审").click();
  await expect(button(page, "Claude 助手")).toHaveCount(0);
  await click("先问我");
  await click("保存规则");
  await expect(page.getByText("规则已保存")).toBeVisible();
  expect(rules.demo).toEqual([{ role: "requirements", mode: "ask", botId: "spec" }]);
  await page.screenshot({ path: info.outputPath("override.png"), animations: "disabled" });
  await click("关闭");
  await expect(match).toContainText("项目规则");
  await expect(match).toContainText("执行前确认");
  await expect(draft).toHaveValue("需求评审，检查扫码登录的异常场景");
  await click("Demo");
  await click("Other");
  await expect(match).toContainText("电脑默认");
  await expect(match).not.toContainText("执行前确认");
  await click("Other");
  await click("Demo");
  await expect(match).toContainText("项目规则");
  await click("修改规则");
  await click("需求评审");
  await click("移除规则");
  await click("保存规则");
  await expect(page.getByText("规则已保存")).toBeVisible();
  await click("关闭");
  await expect(match).toContainText("电脑默认");
  await draft.fill("冲突");
  await expect(match).toContainText("匹配到多个角色");
  await expect(button(page, "发送任务")).toBeDisabled();
  await click("当前 Agent");
  await click("发送任务");
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0]).not.toHaveProperty("bot");
  expect(requests[0]).not.toHaveProperty("stages");
  expect(rules.demo).toEqual([]);
});

test("PR Review 临时改派不覆盖规则，复制 Bot 可以单独设置记忆", async ({ page }) => {
  const { click, draft, match, rules, requests, bots } = await phone(page);
  await draft.fill("PR Review #245");
  await expect(match).toContainText("PR Review Bot");
  await expect(match).toContainText("执行前确认");
  await click("管理 Bot");
  await button(page, "复制").nth(1).click();
  await page.getByLabel("Bot 名称").fill("后端复查");
  await expect(page.getByLabel("Skill 名称")).toHaveValue("pr-review");
  await page.getByLabel("Bot 记忆（可选）").fill("重点检查幂等性");
  await click("保存");
  await expect(page.getByText("后端复查 · PR Review")).toBeVisible();
  await click("关闭");
  await click("选择 Bot");
  await click("后端复查");
  await expect(match).toContainText("仅本次指定");
  await click("发送任务");
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0]).toMatchObject({ bot: { mode: "manual", botId: bots[3]?.id }, prompt: "PR Review #245" });
  expect(bots[1]?.memory).toBeUndefined();
  expect(bots[3]?.memory).toBe("重点检查幂等性");
  expect(bots[3]?.id).not.toBe("pr");
  expect(rules[""]?.[1]).toEqual({ role: "pr-review", botId: "pr", mode: "ask" });
});
