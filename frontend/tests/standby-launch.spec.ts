import { test, expect } from "@playwright/test";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";

const office = "https://office.example.test";
const home = "https://home.example.test";
const bundle = "/_expo/static/js/web/index-0123456789abcdef0123456789abcdef.js";
const bootstrap = readFileSync("scripts/standby-launch.js", "utf8");
const app = `
  window.starts = (window.starts || 0) + 1;
  document.getElementById("root").textContent = document.currentScript.src;
`;
const integrity = "sha384-" + createHash("sha384").update(app).digest("base64");

for (const mode of ["fast", "stalled", "local-error", "different", "offline", "blocked", "both-fail"] as const) {
  test(`public standby launch with ${mode} download`, async ({ page, context }) => {
    await context.addCookies([{ name: "test", value: "private", url: home, sameSite: "None", secure: true }]);
    await page.addInitScript(() => {
      const original = window.fetch.bind(window);
      window.fetch = (resource, init) => {
        init?.signal?.addEventListener("abort", () => Reflect.set(window, "cancelled", true));
        return original(resource, init);
      };
    });
    const remoteRequests: Array<{ url: string; headers: Record<string, string> }> = [];
    let release!: () => void;
    const stalled = new Promise<void>((resolve) => { release = resolve; });
    const alternate = mode === "local-error" || mode === "stalled";
    const immediate = mode === "local-error" || mode === "both-fail";
    await page.route("**/*", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      if (url.origin === office && url.pathname === "/") {
        return route.fulfill({
          contentType: "text/html",
          headers: { "Content-Security-Policy": `default-src 'self'; script-src 'self' '${integrity}'; object-src 'none'` },
          body: `<html><head><script src="/appearance.js?v=2" data-src="${bundle}" data-primary="${home}" data-integrity="${integrity}"></script></head><body><div id="root"></div></body></html>`,
        });
      }
      if (request.url() === office + "/appearance.js?v=2") {
        return route.fulfill({ contentType: "text/javascript", body: bootstrap });
      }
      if (request.url() === office + bundle) {
        if (immediate) return route.abort();
        if (mode !== "fast") await stalled;
        return route.fulfill({ contentType: "text/javascript", body: app });
      }
      if (url.origin === home) {
        remoteRequests.push({ url: request.url(), headers: await request.allHeaders() });
        if (mode === "offline" || mode === "both-fail") return route.abort();
        return route.fulfill({
          contentType: "text/javascript",
          // Playwright supplies the request origin automatically when omitted.
          headers: { "Access-Control-Allow-Origin": mode === "blocked" ? "https://unrelated.example.test" : office },
          body: mode === "different" ? "document.title = 'unexpected'" : app,
        });
      }
      return route.abort();
    });
    const pageURL = office + "/?session=private#pair=hidden";
    try {
      await page.goto(pageURL, { waitUntil: "domcontentloaded" });
      if (mode !== "fast") {
        await expect.poll(() => remoteRequests.length, { timeout: immediate ? 2000 : 7000 }).toBeGreaterThan(0);
        if (!alternate) release();
      }
      if (mode === "both-fail") {
        await expect(page.getByRole("button")).toBeVisible();
      } else {
        await expect(page.locator("#root")).toHaveText((alternate ? home : office) + bundle);
      }
      if (mode === "stalled") {
        await expect.poll(() => page.evaluate(() => Reflect.get(window, "cancelled"))).toBe(true);
      } else if (!alternate) {
        expect(await page.evaluate(() => Reflect.get(window, "cancelled"))).toBeUndefined();
      }
      release();
      await page.waitForLoadState("networkidle");
      expect(await page.evaluate(() => Reflect.get(window, "starts") ?? 0)).toBe(mode === "both-fail" ? 0 : 1);
      await expect(page).not.toHaveTitle("unexpected");
      expect(page.url()).toBe(pageURL);
      if (mode === "fast") expect(remoteRequests).toHaveLength(0);
      for (const request of remoteRequests) {
        expect(request.url).toBe(home + bundle);
        expect(request.headers.cookie).toBeUndefined();
        expect(request.headers.referer).toBeUndefined();
        expect(request.headers.origin).toBe(office);
      }
    } finally {
      release();
    }
  });
}
