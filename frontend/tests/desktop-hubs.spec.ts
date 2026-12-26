import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, test } from "@playwright/test";

test("Windows Hub selector shows local aliases and sends only bookmark metadata", async ({ page }) => {
  const script = readFileSync(resolve("../cmd/agenttether-desktop/hubs.js"), "utf8");
  await page.addInitScript({ content: `
    window.calls = [];
    window.chrome ??= {};
    window.chrome.webview = Object.assign(new EventTarget(), {postMessage: m => window.calls.push(m)});
    (${script})();
  ` });
  for (const [origin, name, role] of [
    ["https://one.test", "个人电脑", "所有者"], ["https://two.test", "Mac mini · 团队", "fanson"],
  ] as const) {
    await page.route(origin + "/**", route => route.fulfill({ contentType: "text/html", body:
      '<title>AgentTether</title><div role="heading" ' + (role === "所有者" ? 'data-testid="hub-brand"' : '') +
      '>AgentTether</div>' }));
    await page.goto(origin);
    await page.evaluate(({ name, role }) => {
      localStorage.setItem("agenttether.hubs.v2", JSON.stringify([
        { origin: location.origin, name, role, scope: "secret", token: "secret" },
        { origin: "https://other.test/#pair=secret" },
      ]));
      window.dispatchEvent(new Event("agenttether-hubs-changed"));
    }, { name, role });
    const trigger = page.getByRole("button", {name:"切换到其他 Hub"});
    await expect(trigger).toHaveAttribute("title", /当前 Hub.*[\s\S]*切换到其他 Hub/);
    await expect(trigger).toContainText(name);
    await page.reload();
    await expect(trigger).toContainText(name);
    await trigger.click();
    const expected = {kind:"desktop-hub-open", hubs:[{origin,name,role}]};
    expect(await page.evaluate(() => Reflect.get(window,"calls").at(-1))).toEqual(expected);
    await page.keyboard.press("Control+Shift+H");
    expect(await page.evaluate(() => Reflect.get(window,"calls").filter((m: {kind:string}) => m.kind === "desktop-hub-open"))).toEqual([expected,expected]);
  }
});
