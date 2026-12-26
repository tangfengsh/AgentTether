import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";

const origin = "https://ota.example.test";
const index = readFileSync("dist/index.html", "utf8");
const version = index.match(/name="agenttether-ota" content="(\d+)"/)?.[1];
const entry = index.match(/\/_expo\/static\/js\/web\/index-[a-f0-9]{32}\.js/)![0];
const staleEntry = entry.replace(/[a-f0-9]{32}/, "0".repeat(32));

async function phone(page: Page, stale: boolean) {
  const events = { navigations: 0, checks: 0, reports: [] as string[][], stale };
  await page.setViewportSize({ width: 390, height: 844 });
  await page.exposeFunction("otaReport", (...args: string[]) => { events.reports.push(args); });
  await page.addInitScript({ content: `
    window.AgentTetherHarmonyVersion = "1.0.0";
    window.AgentTetherHarmony = {
      openHubDirectory() {},
      reportOtaVersion: (...args) => window.otaReport(...args),
      openAppSettings() { window.dispatchEvent(new Event("agenttether-ota-check")); }
    };
    ${readFileSync("../harmony/entry/src/main/resources/rawfile/harmony-ota.js", "utf8")}
  ` });
  await page.route(origin + "/**", route => {
    const { pathname } = new URL(route.request().url());
    if (pathname === "/") {
      const navigation = route.request().isNavigationRequest();
      if (navigation) events.navigations++; else events.checks++;
      const old = navigation && events.stale && events.navigations === 1;
      return route.fulfill({ contentType: "text/html", body: old ? index.replace(entry, staleEntry) : index });
    }
    if (pathname === "/v1/app/me") return route.fulfill({ json: { client: "mobile-web", pushProviders: [], replyScope: "phone" } });
    if (pathname === "/v1/app/spaces") return route.fulfill({ json: {
      items: [{ id: "default", name: "默认空间" }], selectedId: "default", editable: false,
    } });
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: [] });
    return route.fulfill({ path: resolve("dist", (pathname === staleEntry ? entry : pathname).slice(1)) });
  });
  await page.goto(origin, { waitUntil: "domcontentloaded" });
  await expect.poll(() => events.reports.length).toBe(stale ? 2 : 1);
  return events;
}

test("鸿蒙冷启动自动替换旧界面，原生和 Hub 双重注入只会检查一次", async ({ page }, info) => {
  const events = await phone(page, true);
  expect(events.navigations).toBe(2);
  expect(events.checks).toBe(2);
  const last = events.reports.at(-1)!;
  expect(last[0]).toBe(origin);
  expect(last[1]).toBe(last[2]);
  expect(last.slice(3)).toEqual([version, version]);
  await page.getByRole("button", { name: "设置", exact: true }).click();
  const versions = page.getByRole("button", { name: "App 版本与更新" });
  await versions.scrollIntoViewIfNeeded();
  await expect(versions).toContainText(`App 1.0.0 · OTA ${version}`);
  await expect(versions).not.toContainText(/#|UTC|[a-f0-9]{10}/);
  await page.screenshot({ path: info.outputPath("versions.png"), animations: "disabled" });
  await versions.click();
  await expect.poll(() => events.checks).toBe(3);
  expect(events.navigations).toBe(2);
});

test("鸿蒙在编辑期间发现新版本时保留草稿，清空后自动更新", async ({ page }) => {
  const events = await phone(page, false);
  await page.evaluate(() => {
    const text = document.createElement("textarea");
    text.id = "example-draft";
    text.value = "未发送";
    document.body.appendChild(text);
    document.querySelector<HTMLMetaElement>('meta[name="agenttether-ota"]')!.content = "999";
    window.dispatchEvent(new Event("agenttether-ota-check"));
  });
  await expect.poll(() => events.reports.length).toBe(2);
  await expect(page.locator("#example-draft")).toHaveValue("未发送");
  expect(events.navigations).toBe(1);
  await page.evaluate(() => { document.getElementById("example-draft")!.remove(); });
  await expect.poll(() => events.navigations, { timeout: 9000 }).toBe(2);
  await expect(page.getByRole("button", { name: "设置", exact: true })).toBeVisible();
});
