import { test, expect, type Page } from "@playwright/test";
import { readFile, writeFile, readlink, mkdir, symlink, lstat } from "node:fs/promises";
import { join } from "node:path";
import type { SkillPage } from "../src/api";

test("Skill Center manages a scoped checkout on desktop and phone", async ({ page, browser }, info) => {
  const fixture = process.env.AGENTTETHER_UI_SKILL_FIXTURE;
  test.skip(!fixture, "requires TestSkillCenterBrowser's disposable Hub and native Workers");
  const origin = process.env.AGENTTETHER_UI_ORIGIN!;
  if (new URL(origin).hostname !== "127.0.0.1" || !fixture) throw new Error("requires a loopback fixture");
  test.setTimeout(210_000);
  const { active, inactive, root, archive } = JSON.parse(fixture);
  const btn = (p: Page, name: string) => p.getByRole("button", { name, exact: true }).last();
  const tab = (p: Page, name: string) => p.getByRole("tab", { name, exact: true });
  const login = async (p: Page) => {
    await p.goto(origin);
    await p.getByLabel("Hub 密码或管理员令牌").fill(process.env.AGENTTETHER_UI_ADMIN!);
    await btn(p, "登录").click();
    await btn(p, "设置").click();
    await btn(p, "技能中心").click();
    await expect(tab(p, "Worker 管理")).toHaveAttribute("aria-selected", "true");
    await expect(p.getByText("跨空间共享", { exact: true })).toBeVisible();
  };
  const status = async () => (await (await page.request.get("/v1/app/skills")).json()) as SkillPage;
  const local = join(root, "shared", "fixture", "SKILL.md");
  const link = join(root, ".agents", "skills", "agenttether", "fixture", "SKILL.md");
  const body = (n: number) => "---\nname: fixture\ndescription: A temporary test\n---\nversion " + n;
  const edit = async (p: Page, n: number) => {
    await p.getByTestId("skill-fixture").getByRole("button", { name: "查看", exact: true }).click();
    await btn(p, "编辑文件").click();
    await p.getByLabel("文件内容", { exact: true }).fill(body(n));
    await btn(p, "发布版本").click();
    await expect(p.getByTestId("skill-fixture").getByText("v" + n, { exact: true })).toBeVisible();
  };
  await login(page);
  const desktopWorker = page.getByTestId("device-" + active);
  await desktopWorker.getByRole("button", { name: "设置目录" }).click();
  await page.getByLabel("Worker 上的目录").fill(join(root, "shared"));
  await btn(page, "对比目录").click();
  await expect(page.getByText("目录对比", { exact: true })).toBeVisible({ timeout: 15_000 });
  const preview = await status();
  expect(preview.reports[active]?.Directory).toBe("");
  expect(preview.reports[active]?.Local).toBeUndefined();
  expect(preview.reports[active]?.Review?.Items).toEqual([]);
  expect(preview.enrolled[active]).toBeUndefined();
  await btn(page, "下一步").click();
  await page.screenshot({ animations: "disabled", path: info.outputPath("desktop-directory.png") });
  await btn(page, "确认仅设置目录").click();
  await expect(desktopWorker.getByText(join(root, "shared"), { exact: true })).toBeVisible({ timeout: 15_000 });
  expect((await status()).enrolled[active]).toContain("codex");
  await tab(page, "共享技能库").click();
  await btn(page, "新建 Skill").click();
  await page.getByLabel("Skill 名称", { exact: true }).fill("fixture");
  await page.getByLabel("SKILL.md", { exact: true }).fill(body(1));
  await btn(page, "发布版本").click();
  await expect(page.getByTestId("skill-fixture")).toBeVisible();
  await expect(readFile(local)).rejects.toMatchObject({ code: "ENOENT" });
  await page.getByTestId("skill-fixture").getByRole("button", { name: "分配", exact: true }).click();
  const allowed = page.getByTestId("assign-" + active);
  await expect(page.getByTestId("assign-" + inactive)).toHaveCount(0);
  await allowed.getByRole("checkbox", { name: "Codex", exact: true }).click();
  await btn(page, "保存分配").click();
  await expect.poll(() => readFile(link, "utf8").catch(() => ""), { timeout: 14_000 }).toBe(body(1));
  await page.screenshot({ animations: "disabled", path: info.outputPath("desktop-assignments.png") });
  const phone = await browser.newPage({ viewport: { width: 375, height: 812 }, isMobile: true, hasTouch: true, locale: "zh-CN", ignoreHTTPSErrors: true });
  try {
    await login(phone);
    await tab(phone, "共享技能库").click();
    await expect(phone.getByTestId("skill-fixture")).toBeVisible();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-library.png") });
    await edit(phone, 2);
    await expect.poll(() => readFile(local, "utf8"), { timeout: 12_000 }).toBe(body(2));
    await writeFile(local, body(3));
    await expect.poll(async () => (await status()).history.fixture?.length, { timeout: 12_000 }).toBe(3);
    await btn(phone, "刷新").click();
    await expect(phone.getByTestId("skill-fixture").getByText("v3", { exact: true })).toBeVisible();
    await phone.getByTestId("skill-fixture").getByRole("button", { name: "历史", exact: true }).click();
    await phone.getByRole("button", { name: "文件差异" }).first().click();
    await btn(phone, "修改 · SKILL.md").click();
    await expect(phone.getByText("+ version 3", { exact: true })).toBeVisible();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-diff.png") });
    await btn(phone, "关闭").click();
    await phone.getByRole("button", { name: "恢复此版本" }).first().click();
    await btn(phone, "确认恢复").click();
    await expect.poll(() => readFile(local, "utf8"), { timeout: 12_000 }).toBe(body(2));
    await tab(phone, "Worker 管理").click();
    await expect(phone.getByTestId("device-" + inactive).getByText("未启用", { exact: true })).toBeVisible();
    await phone.getByTestId("device-" + active).getByRole("button", { name: "管理安装" }).click();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-devices.png") });
    const state = await status();
    expect(state.reports[inactive]?.Local).toBeUndefined();
    expect(state.reports[inactive]?.Installs).toBeUndefined();
    expect(state.reports[active]?.Local?.some(i => i.Name === "private")).toBe(true);
    await expect.poll(async () => (await status()).reports[active]?.Installs?.[0]?.Version, { timeout: 12_000 }).toBe(4);
    await tab(phone, "共享技能库").click();
    await phone.getByTestId("skill-fixture").getByRole("button", { name: "分配", exact: true }).click();
    const target = phone.getByTestId("assign-" + active);
    await target.getByRole("radio", { name: "仅接收" }).click();
    await btn(phone, "保存分配").click();
    await expect.poll(async () => (await status()).targets.fixture?.[0]?.mode).toBe("receive");
    await expect.poll(async () => { const p = await status(); return p.reports[active]?.Revision === p.versions[0]?.Revision; }, { timeout: 12_000 }).toBe(true);
    await writeFile(local, "read-only local edit");
    await expect.poll(() => readFile(local, "utf8"), { timeout: 12_000 }).toBe(body(2));
    expect((await status()).history.fixture).toHaveLength(4);
    // Two Agents on one computer must be able to follow different versions.
    await target.getByRole("radio", { name: "固定版本" }).click();
    await btn(phone, "v1").click();
    await target.getByRole("checkbox", { name: "Claude Code", exact: true }).click();
    await btn(phone, "保存分配").click();
    const claude = join(root, ".claude", "skills", "fixture", "SKILL.md");
    await expect.poll(() => readFile(claude, "utf8").catch(() => ""), { timeout: 12_000 }).toBe(body(2));
    await expect.poll(() => readFile(link, "utf8"), { timeout: 12_000 }).toBe(body(1));
    await writeFile(local, body(5));
    await expect.poll(async () => (await status()).history.fixture?.length, { timeout: 12_000 }).toBe(5);
    await btn(phone, "刷新").click();
    await expect(target.getByText("当前 · Hub 提供 · v5")).toBeVisible({ timeout: 15_000 });
    await expect(target.getByText("当前 · Hub 提供 · v1")).toBeVisible();
    expect(await readFile(link, "utf8")).toBe(body(1));
    expect(await readFile(claude, "utf8")).toBe(body(5));
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-pinned.png") });
    await btn(phone, "清空选择").click();
    await btn(phone, "保存分配").click();
    await btn(phone, "确认保存").click();
    await expect.poll(() => readFile(link, "utf8").catch(() => "removed"), { timeout: 12_000 }).toBe("removed");
    expect(await readlink(join(root, ".agents", "skills", "private"))).toBe(join(root, "original"));
    await expect(readFile(claude)).rejects.toMatchObject({ code: "ENOENT" });
    expect((await status()).history.fixture).toHaveLength(5);

    // Publishing a local Skill is explicit and does not assign it. An
    // identical file reuses the user's link. Divergence keeps local priority.
    await tab(phone, "Worker 管理").click();
    const worker = phone.getByTestId("device-" + active);
    await worker.getByRole("button", { name: "管理安装" }).click();
    const personal = worker.getByText("private", { exact: true }).locator("..");
    await personal.getByRole("button", { name: "上传本机版本" }).click();
    await btn(phone, "确认上传本机版本").click();
    await expect.poll(async () => (await status()).history.private?.length, { timeout: 15_000 }).toBe(1);
    expect((await status()).targets.private).toBeUndefined();
    await btn(phone, "刷新").click();
    await tab(phone, "共享技能库").click();
    const card = phone.getByTestId("skill-private");
    await card.getByRole("button", { name: "分配", exact: true }).click();
    await target.getByRole("checkbox", { name: "Codex", exact: true }).click();
    await btn(phone, "保存分配").click();
    const originOfPrivate = async () => (await status()).reports[active]?.Installs?.find(i => i.Name === "private")?.Source;
    await expect.poll(originOfPrivate, { timeout: 15_000 }).toBe("same");
    await btn(phone, "刷新").click();
    await tab(phone, "共享技能库").click();
    await card.getByRole("button", { name: "查看", exact: true }).click();
    await btn(phone, "编辑文件").click();
    await phone.getByLabel("文件内容", { exact: true }).fill("changed only on Hub");
    await btn(phone, "发布版本").click();
    await expect.poll(originOfPrivate, { timeout: 15_000 }).toBe("local");
    await btn(phone, "刷新").click();
    await tab(phone, "Worker 管理").click();
    await worker.getByRole("button", { name: "管理安装" }).click();
    await btn(phone, "使用 Hub 版本").click();
    await btn(phone, "启用 Hub 别名").click();
    await expect.poll(originOfPrivate, { timeout: 15_000 }).toBe("alias");
    const alias = join(root, ".agents", "skills", "agenttether", "private-hub", "SKILL.md");
    expect(await readFile(alias, "utf8")).toContain("name: private-hub");
    await btn(phone, "刷新").click();
    await expect(worker.getByText("private-hub", { exact: true })).toBeVisible();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-alias.png") });
    await btn(phone, "保留本地").click();
    await btn(phone, "保留本地").click();
    await expect.poll(originOfPrivate, { timeout: 15_000 }).toBe("local");
    await expect(readFile(alias)).rejects.toMatchObject({ code: "ENOENT" });
    expect(await readFile(join(root, "original", "SKILL.md"), "utf8")).toBe("private");
    expect(await readlink(join(root, ".agents", "skills", "private"))).toBe(join(root, "original"));

    // A package upload creates a library entry, without installing it. Batch
    // assignment includes the two selected Skills and leaves private alone.
    await tab(phone, "共享技能库").click();
    const chooser = phone.waitForEvent("filechooser");
    await btn(phone, "上传文件").click();
    await (await chooser).setFiles({ name: "archive.zip", mimeType: "application/zip", buffer: Buffer.from(archive, "base64") });
    await btn(phone, "发布版本").click();
    const uploaded = phone.getByTestId("skill-archive");
    await expect(uploaded.getByText("未分配", { exact: true })).toBeVisible();
    const note = join(root, ".agents", "skills", "agenttether", "archive", "references", "note.md");
    await expect(readFile(note)).rejects.toMatchObject({ code: "ENOENT" });
    await expect(uploaded.getByRole("button", { name: "收起", exact: true })).toBeVisible();
    await btn(phone, "references/note.md").click();
    await expect(phone.getByText("Nested file from the phone", { exact: true })).toBeVisible();
    await btn(phone, "关闭").click();
    await uploaded.getByRole("button", { name: "分配", exact: true }).click();
    await btn(phone, "选择技能").click();
    await phone.getByRole("checkbox", { name: "fixture", exact: true }).click();
    await btn(phone, "确定选择 · 2").click();
    await btn(phone, "全部 Codex").click();
    await btn(phone, "保存分配").click();
    await expect.poll(() => readFile(note, "utf8").catch(() => ""), { timeout: 15_000 }).toBe("Nested file from the phone");
    await expect.poll(() => readFile(link, "utf8").catch(() => ""), { timeout: 15_000 }).toBe(body(5));
    await expect.poll(originOfPrivate, { timeout: 15_000 }).toBe("local");
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-batch.png") });
    for (const name of ["archive", "fixture"]) {
      expect((await status()).targets[name]).toEqual([{ device: active, agent: "codex", mode: "sync" }]);
    }
    // Reconfigure on the phone. Only this directory is compared. The
    // approved batch must preserve existing files, links and assignments.
    const next = join(root, "Team Skills");
    for (const name of ["same", "different", "upload", "skip"]) {
      await mkdir(join(next, name), { recursive: true });
      await writeFile(join(next, name, "SKILL.md"), name);
    }
    await symlink(join(root, "original"), join(next, "user-link"));
    await writeFile(join(next, "upload", ".env"), "private");
    const original = await lstat(join(next, "user-link"));
    const umbrella = await lstat(join(root, ".agents", "skills", "agenttether"));
    for (const name of ["same", "different", "download"]) {
      const base = (await status()).versions[0]!.Revision;
      const created = await page.request.post("/v1/app/skills", {
        headers: { Origin: origin }, data: { Action: "create", Base: base, Name: name, Text: name === "different" ? "on hub" : name },
      });
      expect(created.status()).toBe(200);
    }
    await tab(phone, "Worker 管理").click();
    await btn(phone, "刷新").click();
    await worker.getByRole("button", { name: "对比与设置" }).click();
    await phone.getByLabel("Worker 上的目录").fill(next);
    await btn(phone, "对比目录").click();
    await expect(phone.getByText("目录对比", { exact: true })).toBeVisible({ timeout: 15_000 });
    const before = await status();
    expect(before.reports[active]?.Directory).toBe(join(root, "shared"));
    expect(before.history.upload).toBeUndefined();
    await expect(readFile(join(next, "download", "SKILL.md"))).rejects.toMatchObject({ code: "ENOENT" });
    await expect(phone.getByTestId("review-same").getByRole("checkbox")).toHaveAttribute("aria-checked", "true");
    await expect(phone.getByTestId("review-user-link").getByText("已有软链接，保留原样")).toBeVisible();
    await expect(phone.getByTestId("review-different").getByRole("radio", { name: "保留本机" })).toHaveAttribute("aria-checked", "true");
    await phone.getByTestId("review-upload").getByRole("checkbox").click();
    await phone.getByTestId("review-download").getByRole("checkbox").click();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-review.png") });
    await btn(phone, "下一步").click();
    await phone.screenshot({ animations: "disabled", path: info.outputPath("mobile-confirm.png") });
    await btn(phone, "确认并同步").click();
    await expect.poll(async () => (await status()).reports[active]?.Directory, { timeout: 20_000 }).toBe(next);
    await expect(worker.getByText(next, { exact: true })).toBeVisible({ timeout: 12_000 });
    const after = await status();
    expect(after.versions[0]!.Revision).toBe(before.versions[0]!.Revision + 1);
    for (const name of ["upload", "download", "same"]) {
      expect(after.targets[name]).toEqual([{ device: active, agent: "codex", mode: "sync" }]);
      expect(await readFile(join(next, name, "SKILL.md"), "utf8")).toBe(name);
    }
    for (const name of ["private", "archive", "fixture"]) expect(after.targets[name]).toEqual(before.targets[name]);
    expect(after.files["upload/.env"]).toBeUndefined();
    expect(after.history.skip).toBeUndefined();
    expect(after.targets.different).toBeUndefined();
    expect(after.files["different/SKILL.md"]).toEqual(before.files["different/SKILL.md"]);
    expect(await readFile(join(next, "different", "SKILL.md"), "utf8")).toBe("different");
    expect(await readFile(local, "utf8")).toBe(body(5));
    expect((await lstat(join(next, "user-link"))).ino).toBe(original.ino);
    expect((await lstat(join(root, ".agents", "skills", "agenttether"))).ino).toBe(umbrella.ino);
    expect(after.reports[active]?.Error).toBe("");
    expect(after.reports[inactive]?.Directory).toBe("");
    expect(after.reports[inactive]?.Review).toBeUndefined();
    expect((await status()).reports[inactive]?.Local).toBeUndefined();
  } finally { await phone.close(); }
});
