import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { defaultSpaceId } from "../src/links";

test("共享成员手机预览经过工作空间授权并显示电脑离线原因", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const origin = "https://member-preview.example.test";
  const session = {
    id: "s-" + "b".repeat(43), deviceId: "mac", projectId: "repo", source: "manual",
    reference: "thread", title: "预览文件", agent: "codex", status: "idle", updatedAt: Date.now(), online: false,
  };
  const member = { ID: "user", Name: "Alice", Grant: { Rights: ["viewLocal"], All: true, AllProjects: true } };
  const base = "/v1/app/workspace";
  const path = base + "/sessions/" + session.id;
  const requests: unknown[] = [];
  await page.route(origin + "/**", async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname === path + "/local-report") {
      requests.push(request.postDataJSON());
      return route.fulfill({ status: 503, json: { error: "电脑离线，暂时无法预览文件。" } });
    }
    const data: Record<string, unknown> = {
      "/v1/app/me": { client: "mobile-web", member, memberWorkspace: true, pushProviders: [] },
      [base + "/spaces"]: { items: [{ id: defaultSpaceId, name: "默认空间" }], selectedId: defaultSpaceId },
      [base + "/sessions"]: [session], [base + "/session-agents"]: {},
      [path]: session, [path + "/timeline"]: {
        events: [{ kind: "output", seq: 42, text: "[Task.java:749](/repo/Task.java:749)" }], through: 42,
      },
    };
    if (pathname.startsWith("/v1/")) return route.fulfill({ json: data[pathname] ?? [] });
    return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
  });
  await page.goto(origin + "/?session=" + session.id);
  const link = page.getByRole("link", { name: "Task.java:749" });
  await expect(link).toHaveAttribute("href", new RegExp(path + "/local-report\\?"));
  await link.click();
  await expect(page.getByText("电脑离线，暂时无法预览文件。")).toBeVisible();
  expect(requests).toEqual([{ localFile: "/repo/Task.java:749", seq: 42 }]);
});
