import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { defaultSpaceId } from "../src/links";
import { browserDictationFixture } from "./dictationFixture";

async function openSession(page: Page) {
  const origin = "https://voice.example.test";
  const id = "s-" + "d".repeat(43);
  const path = "/v1/app/sessions/" + id;
  const session = { id, deviceId: "pc", projectId: "project", reference: id, source: "manual", agent: "codex",
    title: "桌面听写", status: "idle", updatedAt: Date.now(), online: true, canReply: true, codexService: "desktop" };
  const data: Record<string, unknown> = {
    "/v1/app/me": { client: "web", pushProviders: [], replyScope: "voice-test" },
    "/v1/app/devices": [{ id: "pc", name: "Windows", platform: "windows", online: true, revoked: false, projects: [] }],
    "/v1/app/approvals": [], "/v1/app/session-agents": {},
    "/v1/app/spaces": { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId, editable: false },
    "/v1/app/sessions": [session], [path]: session, [path + "/subagents"]: [],
    [path + "/timeline"]: { latestModel: { turnId: "t", model: "test-model", reasoningEffort: "xhigh" }, events: [
      { seq: 2, kind: "output", text: "请继续" },
    ], through: 2 },
    [path + "/models"]: [{ id: "test-model", name: "GPT Test", images: true, reasoningEfforts: ["high", "xhigh"], defaultReasoningEffort: "high" }],
  };
  const replies: unknown[] = [];
  await page.route(origin + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === path + "/replies" && route.request().method() === "POST") replies.push(route.request().postDataJSON());
    if (Object.hasOwn(data, pathname)) return route.fulfill({ json: data[pathname] });
    if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(origin);
  await page.getByRole("button", { name: "打开会话 桌面听写" }).click();
  const draft = page.getByRole("textbox", { name: "给原会话发指令" });
  await expect(draft).toBeEditable();
  return { draft, replies, mic: page.getByRole("button", { name: "语音输入", exact: true }) };
}

test("Windows 语音入口仅在真实点击时聚焦回复框并请求系统听写", async ({ page }) => {
  const script = readFileSync(resolve("../cmd/agenttether-desktop/voice.js"), "utf8");
  await page.addInitScript({ content: `
    window.voiceCalls = [];
    window.chrome ??= {};
    window.chrome.webview = Object.assign(new EventTarget(), { postMessage: message => { if (message.kind === "desktop-voice") window.voiceCalls.push(message); } });
    (${script})("test-only");
  ` });
  const { draft, mic, replies } = await openSession(page);
  const calls = () => page.evaluate(() => Reflect.get(window, "voiceCalls"));
  await expect(mic).toHaveAttribute("data-at-voice", "windows");
  await mic.evaluate((node) => (node as HTMLElement).click());
  expect(await calls()).toEqual([]);
  await mic.click();
  await expect(draft).toBeFocused();
  expect(await calls()).toEqual([{ kind: "desktop-voice", token: "test-only" }]);
  expect(replies).toEqual([]);
});

test("桌面听写保留草稿，模型栏优先显示所选级别", async ({ page }) => {
  const voice = await browserDictationFixture(page);
  await page.addInitScript(() => document.addEventListener("DOMContentLoaded", () => Reflect.get(window, "enableDictationFixture")()));
  const { draft, mic, replies } = await openSession(page);
  await page.evaluate(() => Reflect.get(window, "prepareDictationFixture")("语音草稿", ""));
  await mic.click();
  await page.getByRole("button", { name: "结束听写", exact: true }).click();
  await voice.finish();
  await expect(draft).toHaveValue("语音草稿");
  const model = page.getByTestId("composer-model");
  await expect(model).toHaveAccessibleName("GPT Test · 很高");
  await model.click();
  await page.getByRole("radio", { name: "GPT Test" }).click();
  await page.getByRole("button", { name: "应用设置" }).click();
  await expect(model).toHaveAccessibleName("GPT Test · 高");
  expect(replies).toEqual([]);
});
