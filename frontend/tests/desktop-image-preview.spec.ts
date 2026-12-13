import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import type { Session } from "../src/api";
import { defaultSpaceId } from "../src/links";

test("Windows desktop closes generated image previews without leaving the conversation", async ({ page, context }, info) => {
  const origin = "https://desktop-preview.example.test";
  const session: Session = {
    id: "s-" + "b".repeat(43), deviceId: "desktop", projectId: "preview", source: "manual", reference: "preview-fixture",
    title: "检查图片预览", agent: "codex", status: "idle", updatedAt: Date.now(), online: false,
  };
  const sessionPath = "/v1/app/sessions/" + session.id;
  const previewData = "草稿截图\n\n![生成的截图](/tmp/overview.png)\n\n" +
    "[诊断原图](http://localhost:8080/log.PNG?view=1) · [查看 HTML 报告](/tmp/report.html)";
  const earlier = Array.from({ length: 40 }, (_, index) => ({ kind: "output", seq: index + 1, text: `早前消息 ${index + 1}` }));
  let diagnosticsReady = false;
  await page.route(origin + "/**", async (route) => {
    const url = new URL(route.request().url());
    const api: Record<string, unknown> = {
      "/v1/app/me": { client: "web", expiresAt: Date.now() + 60_000, pushProviders: [] },
      "/v1/app/devices": [], "/v1/app/sessions": [session], "/v1/app/approvals": [], "/v1/app/session-agents": {},
      "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
      [sessionPath]: session,
      [sessionPath + "/timeline"]: { events: [...earlier, { kind: "output", seq: 41, text: previewData }], through: 41 },
      [sessionPath + "/subagents"]: [],
    };
    if (Object.hasOwn(api, url.pathname)) return route.fulfill({ json: api[url.pathname] });
    if (url.pathname === sessionPath + "/local-report") {
      const inline = url.searchParams.get("localFile") === "/tmp/overview.png";
      const diagnostic = url.searchParams.get("url") === "http://localhost:8080/log.PNG?view=1";
      if (url.searchParams.get("seq") === "41" && (inline || (diagnostic && diagnosticsReady))) {
        return route.fulfill({ contentType: "image/png", path: resolve("../cmd/agenttether-desktop/icon.png"),
          headers: { "Cache-Control": "no-store" } });
      }
      return route.fulfill({ status: 503, body: "Image temporarily unavailable" });
    }
    if (url.pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", url.pathname === "/" ? "index.html" : url.pathname.slice(1)) });
  });

  const address = origin + "/?session=" + session.id + "&desktop=windows";
  await page.goto(address);
  const timeline = page.getByTestId("session-timeline");
  const opener = timeline.getByRole("button", { name: "生成的截图", exact: true });
  const dialog = page.getByRole("dialog");
  await opener.scrollIntoViewIfNeeded();
  const getScroll = () => timeline.evaluate((element) => element.scrollTop);
  const before = await getScroll();
  const navigation = await page.evaluate(() => performance.timeOrigin);
  await opener.click();
  await expect(dialog.getByRole("button", { name: "关闭预览", exact: true })).toBeVisible();
  await expect.poll(() => dialog.locator("img").evaluate((element: HTMLImageElement) => element.naturalWidth)).toBeGreaterThan(0);
  await expect(page).toHaveURL(address);
  expect(context.pages()).toEqual([page]);
  await dialog.screenshot({ path: info.outputPath("desktop-image-preview.png") });
  await dialog.getByRole("button", { name: "关闭预览", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
  expect(Math.abs(await getScroll() - before)).toBeLessThanOrEqual(1);

  const original = timeline.getByRole("button", { name: "诊断原图", exact: true });
  await original.click();
  await expect(dialog.getByText("图片加载失败", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", { name: "关闭预览", exact: true })).toBeVisible();
  diagnosticsReady = true;
  await dialog.getByRole("button", { name: "重试", exact: true }).click();
  await expect.poll(() => dialog.locator("img").evaluate((element: HTMLImageElement) => element.naturalWidth)).toBeGreaterThan(0);
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(original).toBeFocused();
  await expect(page).toHaveURL(address);
  expect(await page.evaluate(() => performance.timeOrigin)).toBe(navigation);
  await expect(timeline.getByRole("link", { name: "查看 HTML 报告", exact: true })).toHaveAttribute("target", "_blank");
});
