import { expect, test, type Page } from "@playwright/test";
import { resolve } from "node:path";

const names = ["GPT-6.3-Astra", "GPT-6.2-Astra", "GPT-6.2-Sol", "GPT-6.1 Terra", "GPT-6.1-Sol",
  "GPT-6-Astra", "GPT-6-Sol", "GPT-6-Luna", "GPT-5.6-Luna", "Test Model", "Fast Model", "Text Model"];

async function openSession(page: Page) {
  const origin = "https://models.example.test";
  const id = "s-" + "m".repeat(43);
  const path = "/v1/app/sessions/" + id;
  const session = { id, deviceId: "pc", projectId: "repo", reference: id, source: "manual", agent: "codex",
    title: "模型选择", status: "idle", updatedAt: Date.now(), online: true, canReply: true, codexService: "desktop" };
  const models = names.map((name, i) => ({
    id: "model-" + i, name, images: i !== 11,
    reasoningEfforts: i === 11 ? [] : i === 10 ? ["low", "medium"] : i === 9 ? ["auto", "thorough"] :
      ["low", "medium", "high", "xhigh", "max", "ultra", "persistent"],
    defaultReasoningEffort: i === 11 || i === 9 ? undefined : "low",
  }));
  const data: Record<string, unknown> = {
    "/v1/app/me": { client: "mobile-web", pushProviders: [], replyScope: "picker" },
    "/v1/app/devices": [{ id: "pc", name: "Mac mini", platform: "darwin", online: true, revoked: false, projects: [] }],
    "/v1/app/approvals": [], "/v1/app/session-agents": {},
    "/v1/app/spaces": { items: [{ id: "default", name: "Work" }], selectedId: "default", editable: false },
    "/v1/app/sessions": [session], [path]: session, [path + "/subagents"]: [],
    [path + "/timeline"]: { latestModel: { turnId: "turn", model: "model-0", reasoningEffort: "persistent" },
      events: [{ seq: 1, kind: "output", text: "请继续" }], through: 1 },
    [path + "/models"]: models,
  };
  await page.route(origin + "/**", route => {
    const { pathname } = new URL(route.request().url());
    if (Object.hasOwn(data, pathname)) return route.fulfill({ json: data[pathname] });
    if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(origin);
  await page.getByRole("button", { name: "打开会话 模型选择" }).click();
  await page.getByTestId("composer-model").click();
}

for (const [width, height] of [[390, 844], [320, 568], [1250, 780]] as const) {
  test(`long model lists keep reasoning controls and apply in reach at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height });
    await openSession(page);
    const radio = (name: string) => page.getByRole("radio", { name, exact: true });
    const apply = page.getByRole("button", { name: "应用设置", exact: true });
    const search = page.getByRole("textbox", { name: "搜索模型" });
    const options = page.getByTestId("model-efforts");
    await expect(radio("持续")).toBeChecked();
    await expect(radio("沿用会话模型")).toBeChecked();
    const ticks = page.getByTestId("model-effort-scale").getByRole("radio");
    await expect(ticks).toHaveCount(7);
    const bounds = await ticks.evaluateAll(items => items.map(item => item.getBoundingClientRect().toJSON()));
    expect(new Set(bounds.map(b => b.y)).size).toBe(1);
    expect(bounds.every(b => b.height >= 44 && b.width >= 36)).toBe(true);
    await expect(radio("低（默认）")).toBeInViewport({ ratio: 1 });
    await expect(radio("持续")).toBeInViewport({ ratio: 1 });
    await expect(apply).toBeInViewport({ ratio: 1 });
    await radio("持续").click();
    await expect(radio("GPT-6.3-Astra")).toBeChecked();
    if (width === 390) await expect(radio("GPT-5.6-Luna")).toBeInViewport({ ratio: 1 });
    await page.screenshot({ path: info.outputPath("picker.png"), animations: "disabled" });
    const before = await options.boundingBox();
    await radio("Text Model").scrollIntoViewIfNeeded();
    await expect(radio("Text Model")).toBeInViewport();
    await expect(radio("持续")).toBeInViewport({ ratio: 1 });
    expect(await options.boundingBox()).toEqual(before);
    const searchBox = await search.boundingBox();
    await search.fill("NO-SUCH-MODEL");
    await expect(page.getByText("没有匹配的模型")).toBeVisible();
    expect((await search.boundingBox())?.y).toEqual(searchBox?.y);
    await page.getByRole("button", { name: "清空搜索" }).click();
    await search.fill("luna");
    await expect(page.getByTestId("model-list").getByRole("radio")).toHaveCount(2);
    await radio("GPT-6-Luna").click();
    await expect(search).toHaveValue("");
    await expect(radio("GPT-6-Luna")).toBeInViewport({ ratio: 1 });
    await expect(radio("持续")).toBeChecked();
    await radio("极致").click();
    await apply.click();
    await expect(page.getByTestId("composer-model")).toHaveAccessibleName("GPT-6-Luna · 极致");
    await page.getByTestId("composer-model").click();
    await expect(radio("GPT-6-Luna")).toBeChecked();
    await expect(radio("极致")).toBeChecked();
    await search.fill("MODEL-10");
    await radio("Fast Model").click();
    await expect(radio("极致")).toHaveCount(0);
    await expect(radio("低（默认）")).toBeChecked();
    await radio("Text Model").click();
    await expect(options).toHaveCount(0);
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    await expect(page.getByTestId("composer-model")).toHaveAccessibleName("GPT-6-Luna · 极致");
  });
}

test("typing a search with a short on-screen keyboard viewport keeps results and the current selection usable", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openSession(page);
  const search = page.getByRole("textbox", { name: "搜索模型" });
  await search.focus();
  await page.setViewportSize({ width: 390, height: 364 });
  await expect(search).toBeFocused();
  await search.pressSequentially("TERRA");
  const terra = page.getByRole("radio", { name: "GPT-6.1 Terra" });
  await expect(terra).toBeInViewport();
  await terra.click();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole("radio", { name: "高", exact: true })).toBeInViewport({ ratio: 1 });
  await expect(terra).toBeChecked();
});

test("drag, arrow keys and reset adjust the preview before applying", async ({ page }) => {
  await openSession(page);
  const radio = (name: string) => page.getByRole("radio", { name, exact: true });
  const first = (await radio("持续").boundingBox())!;
  const last = (await radio("中").boundingBox())!;
  await page.mouse.move(first.x + first.width / 2, first.y + 12);
  await page.mouse.down();
  await page.mouse.move(last.x + last.width / 2, last.y + 12, { steps: 10 });
  await page.mouse.up();
  await expect(radio("中")).toBeChecked();
  await radio("中").press("ArrowRight");
  await expect(radio("高")).toBeChecked();
  await expect(radio("高")).toBeFocused();
  await page.getByRole("button", { name: "恢复默认 · 低" }).click();
  await expect(radio("低（默认）")).toBeChecked();
  await page.getByRole("button", { name: "应用设置" }).click();
  await expect(page.getByTestId("composer-model")).toHaveAccessibleName("GPT-6.3-Astra · 低");
});

test("custom levels without a default retain the explicit inherit option", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 });
  await openSession(page);
  await page.getByRole("textbox", { name: "搜索模型" }).fill("model-9");
  await page.getByRole("radio", { name: "Test Model", exact: true }).click();
  await expect(page.getByTestId("model-effort-scale")).toHaveCount(0);
  await expect(page.getByRole("radio", { name: "沿用会话级别" })).toBeChecked();
  await page.getByRole("radio", { name: "thorough" }).click();
  await page.getByRole("button", { name: "应用设置" }).click();
  await expect(page.getByTestId("composer-model")).toHaveAccessibleName("Test Model · thorough");
});

test.describe("phone reasoning scale", () => {
  test.use({ hasTouch: true, isMobile: true, colorScheme: "dark", viewport: { width: 390, height: 844 } });
  test("touch drag selects the release point and a cancelled drag keeps the original selection", async ({ page }, info) => {
    await openSession(page);
    const scale = page.getByTestId("model-effort-scale");
    const high = scale.getByRole("radio", { name: "高", exact: true });
    const cdp = await page.context().newCDPSession(page);
    const bounds = (await scale.boundingBox())!;
    const point = (i: number) => [{ x: bounds.x + (i + 0.5) * bounds.width / 7, y: bounds.y + 12 }];
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: point(6) });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: point(2) });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await expect(high).toBeChecked();
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: point(2) });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: point(5) });
    await expect(scale.getByRole("radio", { name: "极致" })).toBeChecked();
    await cdp.send("Input.dispatchTouchEvent", { type: "touchCancel", touchPoints: [] });
    await expect(high).toBeChecked();
    await page.screenshot({ path: info.outputPath("picker-dark.png"), animations: "disabled" });
    await page.getByRole("button", { name: "应用设置" }).tap();
    await expect(page.getByTestId("composer-model")).toHaveAccessibleName("GPT-6.3-Astra · 高");
  });
});
