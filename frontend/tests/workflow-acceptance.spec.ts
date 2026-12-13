import { readFile } from "node:fs/promises";
import { extname, resolve } from "node:path";
import { expect, test } from "@playwright/test";
import type { WorkflowAcceptance, WorkflowRun } from "../src/api";

test("phone inbox accepts a workflow and returns a code annotation for revision", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const origin = "https://agenttether-acceptance.test";
  const web = resolve(process.env.AGENTTETHER_UI_WEB_DIR ?? "dist");
  const submissions: { id: string; candidate: string; decision: string; note: string }[] = [];
  const runs = new Map<string, WorkflowRun>();
  for (const [id, prompt, digit] of [["first", "Optimize session switching", "a"], ["second", "Record query timing", "b"]] as const) {
    const candidate = digit.repeat(40);
    runs.set(id, {
      id, sessionId: `w-${id}`, spaceId: "default", status: "completed", prompt, baseRef: "HEAD", candidate,
      acceptance: { candidate, writable: true },
      steps: (["develop", "review", "regression"] as const).map((role) => ({
        role, taskId: `${id}-${role}`, sessionId: `t-${id}-${role}`, bot: role, agent: "codex",
        deviceId: "mac", device: "Mac mini", project: "AgentTether", status: "completed", checkedCommit: candidate,
        preview: role === "review" ? "No blocking review findings." : role === "regression" ? "go test ./... passed." : undefined,
        online: true,
      })),
    });
  }
  await page.route(`${origin}/**`, async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/v1/app/me") return route.fulfill({
      json: { client: "mobile-web", expiresAt: 0, pushProviders: [], replyScope: "fixture", workflows: true, workflowAcceptance: true },
    });
    if (path === "/v1/app/spaces") return route.fulfill({ json: { selectedId: "default", items: [{ id: "default", name: "" }], editable: false } });
    if (["devices", "approvals", "sessions"].some((name) => path === `/v1/app/${name}`)) return route.fulfill({ json: [] });
    if (path === "/v1/app/workflow-acceptances") {
      return route.fulfill({ json: [...runs.values()].filter((run) => !run.acceptance?.decision)
        .map((run) => ({ id: run.id, title: run.prompt, candidate: run.candidate })) });
    }
    const match = /^\/v1\/app\/workflows\/([^/]+)(\/acceptance)?$/.exec(path);
    if (match?.[1]) {
      const run = runs.get(match[1]);
      if (!run) throw new Error(`Missing workflow fixture for ${path}`);
      if (!match[2]) return route.fulfill({ json: run });
      const input = route.request().postDataJSON();
      submissions.push({ id: run.id, ...input });
      const result: WorkflowAcceptance = {
        ...input, writable: false, revisionId: input.decision === "changes_requested" ? "revision-second" : undefined,
      };
      run.acceptance = result;
      return route.fulfill({ json: result });
    }
    if (path === "/v1/app/sessions/t-second-develop/diff") {
      return route.fulfill({ json: { base: "0".repeat(40), taskBase: true, patch:
        "diff --git a/timing.go b/timing.go\n--- a/timing.go\n+++ b/timing.go\n@@ -1 +1 @@\n-return nil\n+return readTiming()\n" } });
    }
    if (path.startsWith("/v1/")) throw new Error(`Missing API fixture for ${path}`);
    const file = path === "/" ? "index.html" : path.slice(1);
    const types: Record<string, string> = { ".js": "text/javascript", ".css": "text/css", ".html": "text/html", ".svg": "image/svg+xml" };
    try { await route.fulfill({ body: await readFile(resolve(web, file)), contentType: types[extname(file)] }); }
    catch (error) {
      if (path === "/") throw error;
      await route.fulfill({ status: 404 });
    }
  });

  await page.goto(origin);
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  const card = (title: string) => page.getByText(title, { exact: true }).locator("..");
  await button("待审批 2").click();
  await expect(page.getByRole("heading", { name: "待我处理" })).toBeVisible();
  await card("Optimize session switching").getByRole("button", { name: "查看验收" }).click();
  const acceptance = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "工作流验收" }) });
  await expect(acceptance.getByText("a".repeat(40), { exact: true })).toBeVisible();
  await expect(acceptance.getByText("No blocking review findings.")).toBeVisible();
  await expect(acceptance.getByText("go test ./... passed.")).toBeVisible();
  await test.info().attach("phone-workflow-acceptance", { body: await page.screenshot(), contentType: "image/png" });
  await acceptance.getByRole("button", { name: "验收通过" }).click();
  await expect(acceptance.getByText("已验收", { exact: true })).toBeVisible();
  await acceptance.getByRole("button", { name: "关闭", exact: true }).click();
  await expect(card("Optimize session switching")).toHaveCount(0);

  await card("Record query timing").getByRole("button", { name: "查看验收" }).click();
  await button("要求修改").click();
  await expect(button("发送修改意见")).toBeDisabled();
  await button("查看改动并批注").click();
  await button("timing.go").click();
  await button("选择新行 1").click();
  await button("写批注").click();
  await page.getByLabel("批注内容", { exact: true }).fill("Separate connection wait from SQL execution.");
  await button("添加到修改意见").click();
  await expect(page.getByLabel("修改意见", { exact: true })).toHaveValue(/timing\.go[\s\S]*readTiming\(\)[\s\S]*Separate connection wait/);
  await button("发送修改意见").click();
  await expect(acceptance.getByText("已要求修改", { exact: true })).toBeVisible();
  await expect(button("查看修订工作流")).toBeVisible();
  await expect(button("打开原开发任务")).toBeVisible();
  await acceptance.getByRole("button", { name: "关闭", exact: true }).click();
  await expect(button("待审批")).toBeVisible();
  expect(submissions).toEqual([
    { id: "first", candidate: "a".repeat(40), decision: "accepted", note: "" },
    { id: "second", candidate: "b".repeat(40), decision: "changes_requested", note: expect.stringMatching(/timing\.go[\s\S]*Separate connection wait/) },
  ]);
});
