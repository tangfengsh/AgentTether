import type { SkillAction, SkillPage, SkillReport, SkillReview } from "./api";

export type SkillControls = {
  page: SkillPage;
  busy: boolean;
  problem?: string;
  run: (command: SkillAction, success: string) => Promise<boolean>;
  assign: (name: string) => void;
};
export const latestRevision = (page: SkillPage) => page.versions[0]?.Revision ?? 0;
export const enabledWorkers = (page: SkillPage) => page.devices.filter(d =>
  page.enrolled[d.id]?.length && (!page.reports[d.id] || !!page.reports[d.id]?.Directory));
export const skillNames = (page: SkillPage) => Object.keys(page.history).filter(name => page.files[name + "/SKILL.md"]).sort();
export const agentName = (id: string) => id === "codex" ? "Codex" : id === "claude-code" ? "Claude Code" : id === "directory" ? "本机目录" : "冲突副本";
export const fresh = (page: SkillPage, report?: SkillReport) => !!report && page.now - report.Seen < 30_000;
export const modeName = { sync: "双向同步", receive: "仅接收", pinned: "固定版本" };
export const sourceName = { hub: "Hub 提供", same: "复用本机", local: "本地优先", alias: "Hub 别名", blocked: "入口受阻" };

export const reviewGroups = ["本机独有", "仅在 Hub", "内容相同", "同名不同", "保留原样", "已有分配"] as const;
export function compareDirectory(page: SkillPage, review: SkillReview, device: string) {
  const local = new Map(review.Items.map(item => [item.Name, item]));
  const names = new Set([...local.keys(), ...skillNames(page)]);
  return [...names].sort().map(name => {
    const item = local.get(name);
    const sum = Object.hasOwn(page.checksums, name) ? page.checksums[name] : undefined;
    const assigned = Object.hasOwn(page.targets, name) && page.targets[name]?.some(t => t.device === device);
    const group: typeof reviewGroups[number] = assigned ? "已有分配" : item?.Error ? "保留原样" :
      !item ? "仅在 Hub" : !sum ? "本机独有" : item.Checksum === sum ? "内容相同" : "同名不同";
    return { name, group, item, version: page.history[name]?.length };
  });
}

export function editSource(page: SkillPage, rev: number) {
  const change = page.versions.find(v => v.Revision === rev);
  if (!change) return "";
  const name = page.devices.find(d => d.id === change.Device)?.name ??
    (change.Device === "restore" ? "历史恢复" : change.Device === "hub" ? "Hub 编辑" : "历史导入");
  return name + " · " + new Date(change.Time).toLocaleString();
}

export function fileChanges(name: string, before: SkillPage["files"], after: SkillPage["files"]) {
  return [...new Set([...Object.keys(before), ...Object.keys(after)])].sort().flatMap(path => {
    if (!path.startsWith(name + "/")) return [];
    const a = before[path], b = after[path];
    if (a?.digest === b?.digest && !!a?.executable === !!b?.executable) return [];
    return [{ path, action: !a ? "新增" : !b ? "删除" : "修改" }];
  });
}

// Keep previews bounded even for minified scripts. Unchanged prefix and
// suffix lines do not obscure the actual edit on narrow screens.
export function changedLines(before: string, after: string) {
  const a = before ? before.split("\n") : [], b = after ? after.split("\n") : [];
  let start = 0, end = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  while (end < a.length - start && end < b.length - start && a[a.length - end - 1] === b[b.length - end - 1]) end++;
  const chunk = (lines: string[], prefix: string) => lines.slice(start, Math.min(start + 150, lines.length - end))
    .map(line => prefix + " " + line.slice(0, 600)).join("\n");
  return { start: start + 1, removed: chunk(a, "−"), added: chunk(b, "+"), limited: Math.max(a.length, b.length) - start - end > 150 || [...a, ...b].some(x => x.length > 600) };
}

export async function boundedRequest<T>(read: (signal: AbortSignal) => Promise<T>, parent?: AbortSignal, ms = 15_000) {
  const controller = new AbortController();
  const cancel = () => controller.abort();
  parent?.addEventListener("abort", cancel);
  const timeout = setTimeout(cancel, ms);
  try {
    return await read(controller.signal);
  } catch (error) {
    if (controller.signal.aborted) throw new Error("Hub 响应超时，请刷新核对结果。");
    throw error;
  } finally {
    clearTimeout(timeout);
    parent?.removeEventListener("abort", cancel);
  }
}
