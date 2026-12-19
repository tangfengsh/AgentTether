import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import type { Approval, TimelineEvent } from "../src/api";
import { defaultSpaceId, routeQuery } from "../src/links";

test.use({ isMobile: true, hasTouch: true, viewport: { width: 360, height: 640 } });
const origin = "https://claude.example.test";
const sessionId = "s-" + "b".repeat(43);
const path = "/v1/app/sessions/" + sessionId;
const tool = "AskUserQuestion";
const approvalId = "toolu_question";
const questions = [{ question: "选择测试范围", options: [{ label: "全部" }, { label: "仅前端" }] }];

async function open(page: Page, approval?: Partial<Approval>, events: TimelineEvent[] = []) {
  const session = { id: sessionId, source: "manual", agent: "claude-code", deviceId: "pc", projectId: "project",
    reference: sessionId, title: "确认测试范围", status: "running", updatedAt: Date.now(), online: true };
  const item = { ...session, id: approvalId, sessionId, tool, questions, remoteDecision: true, canApprove: false,
    expiresAt: Date.now() + 600000, ...approval };
  const data: Record<string, unknown> = {
    "/v1/app/me": { client: "web", pushProviders: [] },
    "/v1/app/devices": [{ id: "pc", name: "Mac", online: true, projects: [{ id: "project", name: "示例" }] }],
    "/v1/app/approvals": approval ? [item] : [],
    "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId },
    "/v1/app/sessions": [session], [path]: session, [path + "/timeline"]: { events, through: events.length },
  };
  const submissions: unknown[] = [];
  await page.route(origin + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    if (route.request().method() === "POST" && pathname === path + "/approvals/" + approvalId + "/decision") {
      submissions.push(route.request().postDataJSON());
      item.decisionState = "queued";
      return route.fulfill({ status: 202, json: { queued: true } });
    }
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: data[pathname] ?? [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(origin + "/" + routeQuery({ sessionId, approvalId: approval ? approvalId : undefined }));
  return { card: page.getByTestId("claude-question-card"), item, submissions };
}

test("手机直接回答本机 Claude Code 问题，失败后可以重新提交全部回答", async ({ page }, info) => {
  const { card, submissions } = await open(page, { decisionState: "failed", questions: [
    { ...questions[0]!, multiSelect: true, options: [{ label: "网页" }, { label: "手机" }] },
    { question: "补充要求", options: [{ label: "无" }] },
  ] });
  await expect(card).toContainText("Claude Code 未确认回答");
  await expect(card.getByRole("button", { name: /批准|拒绝|接管/ })).toHaveCount(0);
  const submit = card.getByRole("button", { name: "提交回答" });
  await card.getByRole("checkbox", { name: "网页" }).tap();
  await card.getByRole("checkbox", { name: "手机" }).tap();
  await expect(submit).toBeDisabled();
  await card.getByRole("textbox", { name: /补充要求/ }).fill("记录结果");
  await page.screenshot({ animations: "disabled", path: info.outputPath("mobile-claude-direct.png") });
  await submit.tap();
  await expect(card).toContainText("已提交，等待原会话接收");
  await expect(submit).toBeDisabled();
  expect(submissions).toEqual([{ decision: "claude_answer", answers: ["网页, 手机", "记录结果"] }]);
});

test("接管需要先核对回答并明确确认，取消后可改选", async ({ page }, info) => {
  const { card, submissions } = await open(page, { claudeHandoffTurnId: "turn-a" });
  const review = card.getByRole("button", { name: "核对回答" });
  const confirm = card.getByRole("button", { name: "确认接管并发送" });
  await card.getByRole("radio", { name: "全部" }).tap();
  await review.tap();
  await expect(card).toContainText("结束本机 Claude Code 进程");
  await expect(card).toContainText("作为新消息发到原会话");
  await card.getByRole("button", { name: "取消" }).tap();
  await expect(confirm).toHaveCount(0);
  await card.getByRole("radio", { name: "仅前端" }).tap();
  await page.screenshot({ animations: "disabled", path: info.outputPath("mobile-claude-choice.png") });
  await review.tap();
  await expect(card.getByText("仅前端", { exact: true })).toBeVisible();
  await expect(confirm).toBeInViewport();
  await page.screenshot({ animations: "disabled", path: info.outputPath("mobile-claude-handoff.png") });
  expect(submissions).toEqual([]);
  await confirm.tap();
  await expect(card).toContainText("已提交，等待原会话接收");
  expect(submissions).toEqual([{ decision: "claude_answer", answers: ["仅前端"], claudeHandoffTurnId: "turn-a" }]);
});

test("接管核对期间回合变更会清除旧确认", async ({ page }) => {
  await page.clock.install();
  const { card, submissions, item } = await open(page, { claudeHandoffTurnId: "turn-a" });
  await card.getByRole("radio", { name: "全部" }).tap();
  await card.getByRole("button", { name: "核对回答" }).tap();
  const confirm = card.getByRole("button", { name: "确认接管并发送" });
  await expect(confirm).toBeVisible();
  item.claudeHandoffTurnId = "turn-b";
  await page.clock.fastForward(6500);
  await expect(confirm).toHaveCount(0);
  await expect(card.getByRole("button", { name: "核对回答" })).toBeDisabled();
  expect(submissions).toEqual([]);
});

test("远程回答接通后可在已打开的弹窗选择，提交冲突不会误报送达", async ({ page }) => {
  await page.clock.install();
  const { card, submissions, item } = await open(page, { remoteDecision: false });
  await expect(card).toContainText("仅供查看");
  await expect(card.getByRole("radio")).toHaveCount(0);
  item.remoteDecision = true;
  await page.clock.fastForward(6500);
  await card.getByRole("radio", { name: "仅前端" }).tap();
  await page.route(origin + path + "/approvals/" + approvalId + "/decision",
    (route) => route.fulfill({ status: 409, json: { error: "conflict" } }), { times: 1 });
  const submit = card.getByRole("button", { name: "提交回答" });
  await submit.tap();
  await expect(card.getByRole("alert")).toContainText("请重新核对原会话");
  await expect(card).not.toContainText("已提交");
  await expect(submit).toBeEnabled();
  await submit.tap();
  await expect(card).toContainText("已提交，等待原会话接收");
  expect(submissions).toEqual([{ decision: "claude_answer", answers: ["仅前端"] }]);
});

test("接管的回答成功回执优先于终端取消，原生成功只显示一次，失败显示详情", async ({ page }) => {
  const row = { kind: "approval", tool, questions };
  const accepted = { kind: "desktop_approval_result", tool, success: true, text: "成功回执" };
  const closed = { kind: "local_approval_resolved", tool };
  await open(page, undefined, [
    { ...row, seq: 1, approvalId: "a" },
    { ...accepted, seq: 2, approvalId: "a" },
    { ...closed, seq: 3, approvalId: "a", success: false },
    { ...row, seq: 4, approvalId: "b" },
    { ...closed, seq: 5, approvalId: "b", success: true },
    { ...accepted, seq: 6, approvalId: "b" },
    { ...row, seq: 7, approvalId: "c" },
    { ...accepted, seq: 8, approvalId: "c", success: false, text: "当前回合已变化" },
  ]);
  const timeline = page.getByTestId("session-timeline");
  await expect(timeline.getByText("已回答", { exact: true })).toHaveCount(2);
  await expect(timeline.getByText("已结束", { exact: true })).toHaveCount(0);
  await expect(timeline.getByText("成功回执")).toHaveCount(0);
  await expect(timeline.getByText("当前回合已变化")).toBeVisible();
});
