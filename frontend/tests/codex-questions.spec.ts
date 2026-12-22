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
      tool: "request_user_input_async", expiresAt: Date.now() + 600000, remoteDecision: true, canApprove: false, decisionState: index ? "" : "failed",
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
        approvals.find((a) => pathname.endsWith("/" + a.id + "/decision"))!.decisionState = "queued";
        return route.fulfill({ status: 202, json: { queued: true } });
      }
      if (pathname.startsWith("/v1/")) return route.fulfill({ json: data[pathname] ?? [] });
      return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
    });
    let receipt: ((items: unknown[]) => void) | undefined;
    await page.routeWebSocket("wss://questions.example.test/v1/app/live", (socket) => {
      socket.onMessage((payload) => {
        const { app, subscription, sessionId } = JSON.parse(payload.toString());
        if (app) socket.send(JSON.stringify({ type: "ready", overview: true }));
        if (sessionId === id) receipt = (items) => socket.send(JSON.stringify({ type: "events", subscription, events: items }));
      });
    });
    await page.goto(origin);
    const row = page.getByRole("button", { name: "打开会话 评估任务" });
    await expect(row).toContainText("待回答");
    const inbox = page.getByText("待审批 2", { exact: true });
    await inbox.click({ timeout: 5000 });
    const cards = page.getByTestId("codex-question-card");
    await expect(cards).toHaveCount(2);
    await expect(cards.first()).toContainText("回答未确认");
    await expect(cards.getByRole("button", { name: /批准|拒绝/ })).toHaveCount(0);
    await cards.first().getByText("打开对应会话").click();
    const banner = page.getByTestId("pending-codex-question");
    await expect(banner).toContainText("回答未确认");
    await expect(page.getByTestId("codex-question-history")).toHaveCount(2);
    await expect(page.getByRole("dialog")).toContainText("Codex 的问题");
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    const inline = page.getByTestId("codex-question-history").first();
    const choice = inline.getByRole("radio", { name: "当前项目" });
    await choice.click();
    await expect(choice).toBeChecked();
    expect(submissions).toHaveLength(0);
    await banner.getByText("查看问题").click();
    await expect(cards).toHaveCount(2);
    await expect(cards.last()).toContainText("补充说明");
    await expect(cards.first().getByRole("radio", { name: "当前项目" })).toBeChecked();
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    await inline.getByText("提交回答").click();
    await expect(inline).toContainText("待确认");
    await expect(choice).toBeDisabled();
    await expect(banner).toContainText("待确认");
    await banner.getByText("查看问题").click();
    await expect(cards.first()).toContainText("已提交，等待原会话接收");
    await cards.last().getByRole("textbox").fill("先核对范围");
    await cards.last().getByText("提交回答").click();
    await expect(cards.last()).toContainText("已提交，等待原会话接收");
    expect(submissions).toEqual([
      [path + "/approvals/question-0/decision", { decision: "answer", answer: "当前项目" }],
      [path + "/approvals/question-1/decision", { decision: "answer", answer: "先核对范围" }],
    ]);
    await expect.poll(() => !!receipt).toBeTruthy();
    const tool = "request_user_input_async";
    // The timeline can arrive before the inbox catches up.
    receipt!([
      { seq: 3, tool, approvalId: "question-0", kind: "desktop_approval_result", success: false },
      { seq: 4, tool, approvalId: "question-0", kind: "local_approval_resolved", success: true },
      { seq: 5, tool, approvalId: "question-1", kind: "desktop_approval_result", success: true },
    ]);
    await expect(banner).toHaveCount(0);
    if (!mobile) await expect(page.getByText("待审批", { exact: true })).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page.getByTestId("session-timeline").getByText("已回答", { exact: true })).toHaveCount(2);
    await expect(page.getByText(/Codex 未确认回答/)).toHaveCount(0);
    await expect(page.getByTestId("inline-question")).toHaveCount(0);
  });
}

for (const mobile of [true, false]) {
  for (const ended of [true, false]) {
    test(`Codex detached turn on ${mobile ? "mobile" : "desktop"}: ${ended ? "draft after completion" : "explicit follow-up"}`, async ({ page }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      const origin = "https://questions.example.test";
      const id = "s-" + "b".repeat(43);
      const path = "/v1/app/sessions/" + id;
      const session = { id, deviceId: "pc", projectId: "project", reference: id, source: "manual", agent: "codex",
        title: "原会话", status: ended ? "idle" : "running", updatedAt: Date.now(), online: true, canReply: true };
      const question = { tool: "request_user_input_async", questions: [{ question: "范围？", options: [{ label: "本地" }] }] };
      const events = [
        { ...question, seq: 1, turnId: "turn", kind: "approval", approvalId: "q" },
        { seq: 2, tool: question.tool, kind: "desktop_approval_result", approvalId: "q", text: "当前 Codex 服务未连接提问的原回合，回答尚未发送" },
        ...(ended ? [{ seq: 3, kind: "turn_completed", turnId: "turn" }] : []),
      ].map((e) => ({ ...e, createdAt: Date.now() }));
      const data: Record<string, unknown> = {
        "/v1/app/me": { client: "web", pushProviders: [], replyScope: "test" },
        "/v1/app/devices": [{ id: "pc", name: "Windows", online: true, projects: [] }],
        "/v1/app/approvals": ended ? [] : [{ ...question, id: "q", sessionId: id, deviceId: "pc", projectId: "project",
          source: "manual", expiresAt: Date.now() + 600000, remoteDecision: true, decisionState: "failed" }],
        "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
        "/v1/app/sessions": [session], [path]: session, [path + "/timeline"]: { events, through: events.length },
      };
      const posts: unknown[] = [];
      await page.route(origin + "/**", (route) => {
        const { pathname } = new URL(route.request().url());
        if (pathname.endsWith("/decision") || pathname.endsWith("/replies")) {
          posts.push([pathname, route.request().postDataJSON()]);
          data["/v1/app/approvals"] = [];
          return route.fulfill({ status: 202, json: { id: "qnext-q", state: "queued" } });
        }
        if (pathname.startsWith("/v1/")) return route.fulfill({ json: data[pathname] ?? [] });
        return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
      });
      await page.routeWebSocket("wss://questions.example.test/v1/app/live", () => {});
      await page.goto(origin + "/?session=" + id);
      const card = page.getByTestId("codex-question-history");
      await card.getByRole("radio", { name: "本地" }).click({ timeout: 8000 });
      if (ended) {
        const composer = page.locator("textarea").last();
        await composer.fill("已写好的草稿");
        await expect(card.getByText("填入回复框")).toBeDisabled();
        await expect(composer).toHaveValue("已写好的草稿");
        await composer.fill("");
        await card.getByText("填入回复框").click({ timeout: 5000 });
        await expect(page.locator("textarea").last()).toHaveValue("关于「范围？」，我的回答是「本地」。");
        await expect(card.getByText("填入回复框")).toBeDisabled();
        expect(posts).toEqual([]);
      } else {
        await card.getByText("排队到下一回合").click({ timeout: 5000 });
        expect(posts).toEqual([]);
        await card.getByText("确认排队发送").click();
        await expect(page.getByTestId("pending-codex-question")).toHaveCount(0);
        expect(posts).toEqual([[path + "/replies", expect.objectContaining({ id: "qnext-q", text: "关于「范围？」，我的回答是「本地」。",
          model: "", durable: true, steerOnly: false, expectedTurnId: "", attachments: [] })]]);
        await expect(card.getByText("已回答")).toHaveCount(0);
      }
    });
  }
}
