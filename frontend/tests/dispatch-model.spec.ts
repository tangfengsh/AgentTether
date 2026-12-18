import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import type { Task } from "../src/api";

for (const width of [390, 1240]) {
  test(`dispatch uses only the target computer and agent's model at width ${width}`, async ({ page }, info) => {
    const origin = "https://dispatch.example.test";
    const sent: (Task & { originSessionId?: string })[] = [];
    const linked = width === 1240;
    const session = { id: "s-" + "s".repeat(43), deviceId: "pc0", projectId: "repo", reference: "test",
      source: "manual", agent: "codex", title: "Review", status: "idle", updatedAt: Date.now(), online: true };
    const devices = ["Mac mini", "Windows"].map((name, i) => ({
      id: "pc" + i, name, online: true, dispatchAgents: ["codex", "claude-code"],
      projects: [{ id: "repo", name: "Repo" }], spaceId: "default",
    }));
    await page.setViewportSize({ width, height: 844 });
    await page.route(origin + "/**", (route) => {
      const { pathname, searchParams } = new URL(route.request().url());
      if (pathname === "/v1/app/tasks") {
        sent.push(route.request().postDataJSON());
        return route.fulfill({ status: 409, json: { error: "retry" } });
      }
      if (pathname === "/v1/app/workflow-models") {
        expect(searchParams.get("space")).toBe("default");
        return route.fulfill({ json: {
          pc0: { codex: [{ id: "model-a", name: "Model A", reasoningEfforts: ["low", "high"], defaultReasoningEffort: "high" }],
            "claude-code": [{ id: "sonnet[1m]", name: "Sonnet" }] },
          pc1: { codex: [{ id: "model-b", name: "Model B" }] },
        } });
      }
      const data: Record<string, unknown> = {
        "/v1/app/me": { client: "web", linkedDispatches: true, pushProviders: [], replyScope: "operator" },
        "/v1/app/devices": devices, "/v1/app/approvals": [], "/v1/app/sessions": linked ? [session] : [], "/v1/app/session-agents": {},
        [`/v1/app/sessions/${session.id}`]: session,
        [`/v1/app/sessions/${session.id}/timeline`]: { events: [], through: 0 },
        "/v1/app/spaces": { items: [{ id: "default", name: "默认空间" }], selectedId: "default", editable: false },
      };
      if (Object.hasOwn(data, pathname)) return route.fulfill({ json: data[pathname] });
      if (pathname.startsWith("/v1/")) return route.fulfill({ status: 404 });
      return route.fulfill({ path: resolve("dist", pathname === "/" ? "index.html" : pathname.slice(1)) });
    });
    await page.goto(origin);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    const radio = (name: string) => page.getByRole("radio", { name, exact: true });
    if (linked) {
      await button("打开会话 Review").click();
      await button("更多会话操作").click();
      await button("从本会话派活").click();
    } else {
      await button("派活").click();
    }
    await page.getByLabel("任务指令", { exact: true }).fill("Run tests");
    await button("Agent 默认").click();
    await radio("Model A").click();
    await radio("低").click();
    await button("应用设置").click();
    await expect(button("model-a · 低")).toBeVisible();
    await page.screenshot({ animations: "disabled", path: info.outputPath("dispatch-model.png") });
    const send = async () => {
      await button("发送任务").click();
      await expect(page.getByText("retry", { exact: true })).toBeVisible();
    };
    await send();
    expect(sent[0]?.originSessionId).toBe(linked ? session.id : undefined);
    expect(sent[0]).toMatchObject({ agent: "codex", deviceId: "pc0", model: "model-a", reasoningEffort: "low", prompt: "Run tests" });
    await button("model-a · 低").click();
    await radio("Agent 默认").click();
    await button("应用设置").click();
    await send();
    expect(sent[1]?.id).not.toBe(sent[0]?.id);
    expect(sent[1]).not.toHaveProperty("model");
    expect(sent[1]).not.toHaveProperty("reasoningEffort");
    await radio("Claude Code").click();
    await button("Agent 默认").click();
    await radio("Sonnet").click();
    await button("应用设置").click();
    await send();
    expect(sent[2]).toMatchObject({ agent: "claude-code", model: "sonnet[1m]" });
    expect(sent[2]).not.toHaveProperty("reasoningEffort");
    await button("Windows").click();
    await button("Agent 默认").click();
    await expect(radio("Model B")).toBeVisible();
    await expect(radio("Model A")).toHaveCount(0);
  });
}
