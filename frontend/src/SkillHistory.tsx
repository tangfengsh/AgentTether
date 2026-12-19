import React, { useState } from "react";
import { Text, View } from "react-native";
import { type API, errorMessage } from "./api";
import { type SkillControls, boundedRequest, changedLines, editSource, fileChanges, latestRevision } from "./skillCenter";
import { Action, Chip, Dialog, Field, Notice, colors, common } from "./ui";

type Revision = { index: number; rev: number; previous: number; files: ReturnType<typeof fileChanges> };
export default function SkillHistory({ api, page, busy, initial, run }: SkillControls & { api: API; initial: string }) {
  const [name, select] = useState(initial);
  const [query, search] = useState("");
  const [diff, inspect] = useState<Revision>();
  const [detail, preview] = useState<{ path: string; lines: ReturnType<typeof changedLines> }>();
  const [pending, wait] = useState(false);
  const [problem, show] = useState("");
  const [restore, ask] = useState<{ index: number; base: number; rev: number }>();
  const history = page.history[name] ?? [];
  const deleted = !page.files[name + "/SKILL.md"];
  async function view(index: number, rev: number) {
    wait(true); show("");
    const previous = history[index - 1] ?? 0;
    try {
      const [a, b] = await Promise.all([previous ? boundedRequest(signal => api.skills(previous, signal)) : undefined, boundedRequest(signal => api.skills(rev, signal))]);
      inspect({ index, rev, previous, files: fileChanges(name, a?.files ?? {}, b.files) });
    } catch (e) { show(errorMessage(e)); }
    finally { wait(false); }
  }
  async function compare(version: Revision, file: Revision["files"][number]) {
    wait(true); show("");
    const read = (rev: number) => boundedRequest(signal => api.skillFile(rev, file.path, signal));
    try {
      const [a, b] = await Promise.all([file.action === "新增" ? "" : read(version.previous), file.action === "删除" ? "" : read(version.rev)]);
      preview({ path: file.path, lines: changedLines(a, b) });
    } catch (e) { show(errorMessage(e)); }
    finally { wait(false); }
  }
  if (!name) return <>
    <Field label="查找历史版本" value={query} onChangeText={search} />
    {Object.keys(page.history).sort().filter(n => n.toLowerCase().includes(query.trim().toLowerCase())).map(n =>
      <Action key={n} label={n + (page.files[n + "/SKILL.md"] ? "" : " · 已移除")} onPress={() => select(n)} />)}
    {!Object.keys(page.history).length && <Notice message="尚无版本记录。" />}
  </>;
  return <>
    <View style={common.row}>
      <Text style={[common.section, { flexShrink: 1 }]}>{name}</Text>
      {deleted && <Chip tone="warn">已移除</Chip>}
      <Action label="其他技能" disabled={pending} onPress={() => { select(""); inspect(undefined); show(""); }} />
    </View>
    {!!problem && <Notice danger message={problem} />}
    {history.map((rev, index) => {
      const active = !deleted && index === history.length - 1;
      return <View style={common.card} key={rev}>
        <View style={common.row}><Text style={common.label}>v{index + 1}</Text>{active && <Chip tone="good">当前版本</Chip>}</View>
        <Text style={common.muted}>{editSource(page, rev)}</Text>
        <View style={common.row}>
          <Action label={diff?.rev === rev ? "收起差异" : "文件差异"} disabled={pending} onPress={() => diff?.rev === rev ? inspect(undefined) : void view(index, rev)} />
          {!active && <Action label="恢复此版本" disabled={busy || pending} onPress={() => ask({ index, rev, base: latestRevision(page) })} />}
        </View>
        {diff?.rev === rev && diff.files.map(file => <Action key={file.path} kind="quiet" disabled={pending}
          label={file.action + " · " + file.path.slice(name.length + 1)} onPress={() => compare(diff, file)} />)}
      </View>;
    }).reverse()}
    {detail && <Dialog title="文件差异" maxWidth={790} close={() => preview(undefined)}>
      <Text selectable style={common.label}>{detail.path}</Text>
      <Text style={common.muted}>从第 {detail.lines.start} 行起{detail.lines.limited ? " · 已截取部分内容" : ""}</Text>
      {!!detail.lines.removed && <Text selectable style={[common.code, { color: colors.danger }]}>{detail.lines.removed}</Text>}
      {!!detail.lines.added && <Text selectable style={[common.code, { color: colors.accent }]}>{detail.lines.added}</Text>}
      {!detail.lines.added && !detail.lines.removed && <Text style={common.muted}>文本内容相同，文件属性有变化。</Text>}
    </Dialog>}
    {restore && <Dialog title="恢复单个 Skill" close={() => ask(undefined)}>
      <Text style={common.text}>将 {name} 的 v{restore.index + 1} 发布为新版本。{deleted ? "恢复后需重新分配。" : "固定版本的目标和其他 Skill 保持原样。"}</Text>
      <Action kind="primary" label="确认恢复" disabled={busy} onPress={() => {
        ask(undefined); void run({ Action: "restore", Name: name, Revision: restore.rev, Base: restore.base }, "已为 " + name + " 创建恢复版本。");
      }} />
    </Dialog>}
  </>;
}
