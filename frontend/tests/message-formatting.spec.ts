import { resolve } from "node:path";
import { expect, test } from "@playwright/test";

import type { Session } from "../src/api";
import { defaultSpaceId } from "../src/links";

test.use({ hasTouch: true });

const origin = "https://conversation-format.example.test";
const id = "s-" + "a".repeat(43);
const java = "public void failExit() {\n    transitionTo(WorkflowInstanceStatus." + "LONG_STATE_NAME_".repeat(6) + ");\n}";
const diff = "- return hasError || timedOut;\n+ return hasError;";
const table = [
  "| 环节 | `master` | 未提交版本 | 改动原因 |",
  "| --- | --- | --- | --- |",
  "| **在途取消** | 先停止新增叫车，处理本地还未发送的指令。 | 按原叫车任务号和原控制器逐笔取消，保留已确认的回执。 | 可以使用设备返回的业务结果推进退出。 |",
  "| **已到站** | 等待任务返回终态后再确认当前站点。 | 以对应 `releaseAgv` 的成功回包为准。 | 标识符_" + "uninterrupted_identifier_".repeat(5) + " |",
  ...Array.from({ length: 10 }, (_, index) => `| 步骤 ${index + 3} | 等待原任务返回设备状态。 | 读取该次操作的成功回包。 | 按确认结果决定是否继续。 |`),
].join("\n");
const shortTable = "| 设备 | 延迟 |\n| --- | ---: |\n| 主 Hub | 12 ms |\n| 备用 Hub | 350 ms |";

test("conversation code and tables stay readable in wide and narrow panes", async ({ page, context }, info) => {
  const session: Session = {
    id, deviceId: "markdown-pc", projectId: "workspace", source: "manual", reference: id,
    title: "Markdown 对话", agent: "codex", status: "idle", updatedAt: Date.now(), online: false,
  };
  const message = "```java\n" + java + "\n```\n\n[WorkflowInstance.java](/tmp/WorkflowInstance.java:42)\n\n" +
    "**失败留页。** 继续查看 `EXIT_FAILED`。\n\n```diff\n" + diff + "\n```\n\n## 所有工站共用的规则\n\n" + table +
    "\n\n## 两列表格\n\n" + shortTable;
  await page.route(origin + "/**", async (route) => {
    const { pathname } = new URL(route.request().url());
    const data: Record<string, unknown> = {
      "/v1/app/me": { client: "web", expiresAt: Date.now() + 60_000, pushProviders: [] },
      "/v1/app/devices": [], "/v1/app/sessions": [session], "/v1/app/approvals": [], "/v1/app/session-agents": {},
      "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
      ["/v1/app/sessions/" + id]: session,
      ["/v1/app/sessions/" + id + "/timeline"]: { events: [{ kind: "output", seq: 1, text: message }], through: 1 },
      ["/v1/app/sessions/" + id + "/subagents"]: [],
    };
    if (Object.hasOwn(data, pathname)) return route.fulfill({ json: data[pathname] });
    if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(origin + "/?session=" + id);
  const timeline = page.getByTestId("session-timeline");
  const javaBlock = timeline.getByTestId("message-code").filter({ hasText: "Java" });
  const diffBlock = timeline.getByTestId("message-code").filter({ hasText: "Diff" });
  const rules = timeline.getByTestId("message-table").filter({ has: page.getByRole("columnheader", { name: "环节" }) });
  await expect(javaBlock.locator(".token.keyword").first()).toHaveText("public");
  await expect(diffBlock.locator(".inserted-sign")).toHaveText("+ return hasError;");
  await expect(diffBlock.locator(".deleted-sign")).toHaveText("- return hasError || timedOut;");
  await expect(timeline.getByRole("link", { name: "WorkflowInstance.java" })).toBeVisible();
  await expect(rules.getByRole("columnheader", { name: "master" })).toBeVisible();
  await expect(rules.getByRole("rowheader", { name: "在途取消" })).toBeVisible();
  await expect(rules.getByRole("button", { name: "按行查看" })).toBeHidden();

  await page.setViewportSize({ width: 320, height: 700 });
  const grid = rules.locator("table");
  const scroll = rules.locator(".message-table-scroll");
  await expect(grid).toHaveCSS("display", "table");
  await expect(grid.locator("tbody tr")).toHaveCount(12);
  await expect(rules.getByText("左右滑动查看各列", { exact: true })).toBeVisible();
  const horizontalOverflow = (element: HTMLElement) => element.scrollWidth > element.clientWidth + 1;
  expect(await page.locator("html").evaluate(horizontalOverflow)).toBe(false);
  expect(await scroll.evaluate(horizontalOverflow)).toBe(true);
  await scroll.scrollIntoViewIfNeeded();
  await rules.screenshot({ path: info.outputPath("mobile-table.png") });

  const frame = await scroll.boundingBox();
  expect(frame).not.toBeNull();
  const device = await context.newCDPSession(page);
  await device.send("Input.synthesizeScrollGesture", {
    x: Math.round(frame!.x + frame!.width * 0.8), y: Math.round(frame!.y + 80),
    xDistance: -155, yDistance: 0, gestureSourceType: "touch", speed: 650,
  });
  await device.detach();
  await expect.poll(() => scroll.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);

  const pinned = await scroll.evaluate((element) => {
    element.scrollLeft = element.scrollWidth;
    element.scrollTop = element.scrollHeight;
    const frame = element.getBoundingClientRect();
    const corner = element.querySelector("thead th:first-child")!.getBoundingClientRect();
    const lastRow = element.querySelector("tbody tr:last-child th")!.getBoundingClientRect();
    const lastCell = element.querySelector("tbody tr:last-child td:last-child")!.getBoundingClientRect();
    return {
      x: element.scrollLeft, y: element.scrollTop,
      pinnedHeader: Math.abs(corner.top - frame.top - element.clientTop) < 2,
      pinnedFirstColumn: Math.abs(lastRow.left - frame.left - element.clientLeft) < 2,
      endVisible: lastRow.top >= corner.bottom && lastCell.left >= lastRow.right && lastCell.right <= frame.right,
    };
  });
  expect(pinned.x).toBeGreaterThan(0);
  expect(pinned.y).toBeGreaterThan(0);
  expect(pinned).toMatchObject({ pinnedHeader: true, pinnedFirstColumn: true, endVisible: true });
  await rules.screenshot({ path: info.outputPath("mobile-table-scrolled.png") });

  const compact = timeline.getByTestId("message-table").filter({ has: page.getByRole("columnheader", { name: "设备", exact: true }) });
  await expect(compact.getByRole("cell", { name: "350 ms" })).toBeVisible();
  expect(await compact.locator(".message-table-scroll").evaluate(horizontalOverflow)).toBe(false);
  await expect(compact.getByText("左右滑动查看各列", { exact: true })).toHaveCount(0);

  await rules.getByRole("button", { name: "按行查看" }).click();
  await expect(grid).toHaveCSS("display", "block");
  await expect(rules.locator(".message-table-cell-label").filter({ hasText: "改动原因" }).first()).toBeVisible();
  await rules.getByRole("button", { name: "返回表格" }).click();
  await expect(grid).toHaveCSS("display", "table");
  await rules.getByRole("button", { name: "复制表格" }).click();
  await expect(rules.getByRole("button", { name: "已复制" })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(table);

  const code = javaBlock.locator("pre");
  expect(await code.evaluate(horizontalOverflow)).toBe(true);
  await javaBlock.getByRole("button", { name: "自动换行" }).click();
  expect(await code.evaluate(horizontalOverflow)).toBe(false);
  await javaBlock.getByRole("button", { name: "复制代码" }).click();
  await expect(javaBlock.getByRole("button", { name: "已复制" })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(java);
  await javaBlock.screenshot({ path: info.outputPath("mobile-code.png") });

  await page.evaluate(() => { navigator.clipboard.writeText = () => Promise.reject(new Error("Clipboard unavailable")); });
  await javaBlock.getByRole("button", { name: "已复制" }).click();
  await expect(page.getByRole("dialog").getByText("长按选择并复制原文。")).toBeVisible();
});
