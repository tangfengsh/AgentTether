import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { defaultSpaceId } from "../src/links";

for (const mobile of [true, false]) {
  test(`Codex 异步提问在${mobile ? "手机" : "桌面"}显示待回答，不提供命令批准按钮`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 });
    const origin = "https://questions.example.test";
    const id = "s-" + "a".repeat(43);
    const path = "/v1/app/sessions/" + id;
    const session = { id, deviceId: "pc", projectId: "project", reference: id, source: "manual", agent: "codex",
      title: "评估任务", status: "running", updatedAt: Date.now(), online: true };
    const approvals = ["选择范围", "补充说明"].map((question, index) => ({
      id: "question-" + index, sessionId: id, source: "manual", deviceId: "pc", projectId: "project",
      tool: "request_user_input_async", expiresAt: Date.now() + 600000, remoteDecision: true, canApprove: false,
      questions: [{ question, options: index ? [] : [{ label: "当前项目" }], multiSelect: false }],
    }));
    const events = approvals.map(({ id, tool, questions }, i) =>
      ({ seq: i + 1, kind: "approval", approvalId: id, tool, questions, createdAt: Date.now() }));
    const data: Record<string, unknown> = {
      "/v1/app/me": { client: "web", pushProviders: [] },
      "/v1/app/devices": [{ id: "pc", name: "Mac", online: true, projects: [] }],
      "/v1/app/approvals": approvals, "/v1/app/session-agents": {},
      "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
      "/v1/app/sessions": [session], [path]: session, [path + "/timeline"]: { events, through: 2 },
    };
    const submissions: unknown[] = [];
    await page.route(origin + "/**", (route) => {
      const { pathname } = new URL(route.request().url());
      if (pathname.endsWith("/decision")) {
        submissions.push([pathname, route.request().postDataJSON()]);
        return route.fulfill({ status: 202, json: { queued: true } });
      }
      if (pathname.startsWith("/v1/")) return route.fulfill({ json: data[pathname] ?? [] });
      return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
    });
    await page.goto(origin);
    const row = page.getByRole("button", { name: "打开会话 评估任务" });
    await expect(row).toContainText("待回答");
    const inbox = page.getByText("待审批 2", { exact: true });
    await inbox.click({ timeout: 5000 });
    const cards = page.getByTestId("codex-question-card");
    await expect(cards).toHaveCount(2);
    await expect(cards.first()).toContainText("待回答");
    await expect(cards.getByRole("button", { name: /批准|拒绝/ })).toHaveCount(0);
    await cards.first().getByText("打开对应会话").click();
    const banner = page.getByTestId("pending-codex-question");
    await expect(banner).toContainText("Codex 等待你回答");
    await expect(page.getByTestId("codex-question-history")).toHaveCount(2);
    await expect(page.getByRole("dialog")).toContainText("Codex 的问题");
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    await banner.getByText("查看问题").click();
    await expect(cards).toHaveCount(2);
    await expect(cards.last()).toContainText("补充说明");
    await cards.first().getByRole("radio", { name: "当前项目" }).click();
    await cards.first().getByText("提交回答").click();
    await expect(cards.first()).toContainText("已提交，等待原会话接收");
    await cards.last().getByRole("textbox").fill("先核对范围");
    await cards.last().getByText("提交回答").click();
    await expect(cards.last()).toContainText("已提交，等待原会话接收");
    expect(submissions).toEqual([
      [path + "/approvals/question-0/decision", { decision: "answer", answer: "当前项目" }],
      [path + "/approvals/question-1/decision", { decision: "answer", answer: "先核对范围" }],
    ]);
  });
}
