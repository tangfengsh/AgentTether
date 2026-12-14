import { resolve } from "node:path";
import { expect, test } from "@playwright/test";

import type { Session, SessionDispatch } from "../src/api";
import { defaultSpaceId } from "../src/links";

const origin = "https://dispatch-history.example.test";
const id = "s-" + "d".repeat(43);
const sessionPath = `/v1/app/sessions/${id}`;

for (const mobile of [false, true]) {
  test(`派活记录不打断原会话的回复 ${mobile ? "窄屏" : "桌面"}`, async ({ page }, info) => {
    const now = Date.now();
    const original: Session = { id, deviceId: "mac", projectId: "project", reference: id, source: "manual", agent: "codex",
      title: "跟进原会话", status: "idle", updatedAt: now, online: true, canReply: true, codexService: "desktop" };
    const standalone: Session = { id: "t-standalone", deviceId: "windows", projectId: "project", reference: "standalone", source: "managed",
      title: "独立验收任务", preview: "Background PowerShell diagnostic output", status: "completed", updatedAt: now + 1, online: true };
    const dispatch: SessionDispatch = { id: "linked", title: "打开图片验收", device: "Windows Worker", agent: "codex", status: "completed",
      initiator: "agent", initiatorAgent: "codex", result: "图片验收通过", createdAt: now };
    const events = Array.from({ length: 60 }, (_, index) => ({
      seq: index + 1, kind: index % 2 === 0 ? "user_message" : "output", text: `原对话第 ${index + 1} 条`,
    }));
    let dispatchRequests = 0;
    const replies: { path: string; text: string }[] = [];

    await page.setViewportSize(mobile ? { width: 390, height: 760 } : { width: 1440, height: 900 });
    await page.route(origin + "/**", (route) => {
      const { pathname, searchParams } = new URL(route.request().url());
      if (pathname === "/v1/app/sessions") {
        const sessions = searchParams.get("source") === "managed" ? [standalone]
          : searchParams.get("excludeManaged") === "1" ? [original] : [standalone, original];
        return route.fulfill({ json: sessions });
      }
      if (pathname === sessionPath + "/dispatches") {
        dispatchRequests++;
        return route.fulfill({ json: [dispatch] });
      }
      if (pathname === sessionPath + "/replies" && route.request().method() === "POST") {
        const data = route.request().postDataJSON();
        replies.push({ path: pathname, text: data.text });
        return route.fulfill({ status: 202, json: { id: data.id, revision: 1, state: "completed", expiresAt: now + 60_000 } });
      }
      const data: Record<string, unknown> = {
        "/v1/app/me": { client: "web", pushProviders: [], linkedDispatches: true, replyScope: "test-operator" },
        "/v1/app/devices": [{ id: original.deviceId, name: "Mac", platform: "darwin", online: true, revoked: false, projects: [] }],
        "/v1/app/approvals": [], "/v1/app/session-agents": {},
        "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
        [sessionPath]: original,
        [sessionPath + "/timeline"]: { events, through: events.length },
        [sessionPath + "/subagents"]: [], [sessionPath + "/models"]: [],
      };
      if (Object.hasOwn(data, pathname)) return route.fulfill({ json: data[pathname] });
      if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
      return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
    });

    await page.goto(origin);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    const originalRow = button("打开会话 跟进原会话");
    const standaloneRow = button("打开会话 独立验收任务");
    await expect(originalRow).toBeVisible();
    await expect(standaloneRow).toHaveCount(0);
    await button("历史记录").click();
    await page.getByRole("radio", { name: "独立派活", exact: true }).click();
    await expect(standaloneRow).toBeVisible();
    await expect(originalRow).toHaveCount(0);
    await expect(page.getByText(standalone.preview!, { exact: true })).toHaveCount(0);
    await button("返回最近").click();
    await originalRow.click();

    const timeline = page.getByTestId("session-timeline");
    const draft = page.getByRole("textbox", { name: "给原会话发指令", exact: true });
    await expect(timeline.getByText("原对话第 60 条", { exact: true })).toHaveCount(1);
    await expect(draft).toBeEditable();
    await draft.fill("继续这一条原会话");
    await expect.poll(() => timeline.evaluate((element) => element.scrollTop)).toBeGreaterThan(250);
    await timeline.evaluate((element) => new Promise<void>((resolve) => {
      element.addEventListener("scroll", () => requestAnimationFrame(() => resolve()), { once: true });
      element.scrollTop = 250;
    }));
    await expect.poll(() => timeline.evaluate((element) => element.scrollTop)).toBe(250);
    await expect(timeline.getByTestId("conversation-dispatches")).toHaveCount(0);
    expect(dispatchRequests).toBe(0);

    await button("更多会话操作").click();
    await button("派活记录").click();
    const records = page.getByTestId("conversation-dispatches");
    await expect(records.getByText("打开图片验收", { exact: true })).toBeVisible();
    await expect(records.getByText(/Windows Worker.*Codex 发起/)).toBeVisible();
    await expect(records.getByText("已完成", { exact: true })).toBeVisible();
    await records.getByRole("button", { name: "查看结果", exact: true }).click();
    await expect(records.getByText("图片验收通过", { exact: true })).toBeVisible();
    await page.screenshot({ path: info.outputPath("dispatch-records.png") });
    await button("关闭").click();

    await expect(records).toHaveCount(0);
    await expect(draft).toHaveValue("继续这一条原会话");
    await expect.poll(() => timeline.evaluate((element) => element.scrollTop)).toBe(250);
    await page.screenshot({ path: info.outputPath("resume-conversation.png") });
    if (!mobile) {
      for (const [width, height] of [[900, 600], [1240, 720], [1440, 900]] as const) {
        await page.setViewportSize({ width, height });
        await expect.poll(() => timeline.evaluate((el) => el.clientHeight)).toBeGreaterThanOrEqual(height - 220);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        await expect(button("发送回复")).toBeInViewport();
      }
      await expect(button("派活记录")).toHaveCount(0);
      await button("收起会话列表").click();
      await expect(originalRow).toBeHidden();
      await button("展开会话列表").click();
      await expect(originalRow).toBeVisible();
      await draft.fill("多行草稿\n".repeat(12));
      await expect.poll(() => draft.evaluate(el => el.clientHeight)).toBeGreaterThan(60);
      expect(await draft.evaluate(el => el.clientHeight)).toBeLessThanOrEqual(108);
      await draft.fill("继续这一条原会话");
      await expect.poll(() => draft.evaluate(el => el.clientHeight)).toBeLessThan(50);
    }
    await button("发送回复").click();
    await expect.poll(() => replies).toEqual([{ path: sessionPath + "/replies", text: "继续这一条原会话" }]);
  });
}
