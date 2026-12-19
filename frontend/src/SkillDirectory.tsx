import React, { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import type { Device, SkillChoice, SkillReport, SkillReview } from "./api";
import { agentName, compareDirectory, fresh, latestRevision, reviewGroups, type SkillControls } from "./skillCenter";
import { Action, Chip, colors, common, Dialog, Field, Notice } from "./ui";

type Props = SkillControls & { device: Device; report: SkillReport; close: () => void };
type Decision = SkillChoice["Action"];
const verbs = { upload: "上传", replace: "替换 Hub", download: "下载", reuse: "复用" };

export default function SkillDirectory(props: Props) {
  const { device, report, page, busy, run, close, problem } = props;
  const windows = device.platform === "windows";
  const recommended = (report.BaseDir ?? "") + (windows ? "\\Shared" : "/Shared");
  const [path, changePath] = useState(report.Suggested || report.Directory || recommended);
  const [previous] = useState(report.Directory);
  const [compared, showReview] = useState(false);
  const [attempted, attempt] = useState(false);
  const review = compared ? report.Review : undefined;
  const absolute = windows ? /^(?:[a-z]:|%USERPROFILE%|~)[\\/]/i.test(path.trim()) : /^(?:~)?\//.test(path.trim());
  const changed = previous !== report.Directory;
  const disabled = busy || !fresh(page, report) || !!report.Command.ID || changed || report.Paused;
  async function compare() {
    attempt(true);
    if (await run({ Action: "compare", Device: device.id, Path: path.trim(), Previous: previous }, "")) showReview(true);
  }
  if (review) return <Review key={review.ID} {...props} review={review} back={() => showReview(false)} />;
  return <Dialog title="设置同步目录" close={close} maxWidth={640}
    footer={<Action kind="primary" label={busy ? "正在对比…" : "对比目录"} onPress={compare} disabled={disabled || !absolute} />}>
    <View style={common.row}><Chip tone="info">第 1 步 · 选择目录</Chip><Text style={common.label}>{device.name}</Text></View>
    <Text style={common.text}>填写这台 Worker 上存放 Skill 的文件夹。每个 Skill 占一个子目录，里面有 SKILL.md。</Text>
    <Field label="Worker 上的目录" value={path} onChangeText={changePath} autoCorrect={false} autoCapitalize="none"
      placeholder={windows ? "D:\\project\\skill" : "~/project/skill"} style={{ fontFamily: "monospace" }} />
    <View style={common.row}>
      {!!report.Directory && <Action label="使用当前目录" onPress={() => changePath(report.Directory)} />}
      {!!report.BaseDir && <Action label="使用推荐目录" onPress={() => changePath(recommended)} />}
    </View>
    {!absolute && <Notice danger message={windows ? "请输入包含盘符的完整路径，例如 D:\\project\\skill" : "请输入绝对路径或以 ~/ 开头的路径"} />}
    <Text style={common.muted}>对比只读取所选目录中的 Skill 名称和文件摘要。确认前不会创建目录、上传内容或改动软链接。</Text>
    {changed && <Notice danger message="当前目录已变化，请关闭后重新打开。" />}
    {attempted && !!problem && <Notice danger message={problem} />}
  </Dialog>;
}

function Review({ page, device, review, report, busy, run, problem, back, close }: Props & { review: SkillReview; back: () => void }) {
  const rows = compareDirectory(page, review, device.id);
  const [choices, choose] = useState(() => new Map(rows.filter(row => row.group === "内容相同").map(row => [row.name, "reuse" as Decision])));
  const [agents, select] = useState<string[]>(["codex"]);
  const [confirm, ask] = useState(false);
  const [existing, expand] = useState(false);
  const stale = review.Base !== latestRevision(page) || review.Previous !== report.Directory || review.Expires <= page.now;
  const disabled = stale || busy || !!report.Command.ID || report.Paused || !fresh(page, report) || !agents.length;
  const list: SkillChoice[] = [...choices].map(([Name, Action]) => ({ Name, Action }));
  const uploads = list.filter(x => x.Action === "upload" || x.Action === "replace");
  const replace = uploads.filter(x => x.Action === "replace");
  const selected = list.length;
  const assigned = rows.filter(row => row.group === "已有分配").length;
  const changed = !!report.Directory && review.Directory !== report.Directory;
  function cancel() {
    if (!busy && fresh(page, report) && !report.Command.ID) {
      void run({ Action: "dismiss", Device: device.id, ReviewID: review.ID, Previous: review.Previous }, "");
    }
    close();
  }
  const summary = (Object.keys(verbs) as Decision[]).map(a => {
    const count = list.filter(x => x.Action === a).length;
    return count ? verbs[a] + " " + count : "";
  }).filter(Boolean).join(" · ") || "没有新增同步项";
  function change(names: string[], action?: Decision) {
    const next = new Map(choices);
    for (const name of names) {
      if (action) next.set(name, action);
      else next.delete(name);
    }
    choose(next);
  }
  async function submit() {
    if (disabled) return;
    const ok = await run({ Action: "confirm", Device: device.id, Base: review.Base, ReviewID: review.ID,
      Previous: review.Previous, Path: review.Directory, Agents: agents, Choices: list },
      device.name + " 已确认目录。可在「管理安装」查看每个 Skill 的实际来源。");
    if (ok) close();
    else ask(false);
  }
  const title = confirm ? "确认同步范围" : "目录对比";
  return <Dialog title={title} maxWidth={720} bodyKey={title} close={cancel} closeLabel="取消" footer={<View style={common.block}>
    {stale ? <Notice danger message="对比已过期或技能库有更新，请重新对比。" /> : !!problem && <Notice danger message={problem} />}
    {!confirm && <Text style={common.label}>{summary}</Text>}
    <View style={[common.row, { justifyContent: "space-between" }]}>
      <Action label={confirm ? "返回选择" : "修改目录"} disabled={busy} onPress={() => confirm ? ask(false) : back()} />
      <Action label={busy ? "等待回执…" : confirm ? (selected || assigned ? "确认并同步" : "确认仅设置目录") : "下一步"}
        disabled={disabled} kind="primary" onPress={() => confirm ? submit() : ask(true)} />
    </View>
  </View>}>
    <View style={common.row}><Chip tone="info">{confirm ? "第 3 步 · 确认" : "第 2 步 · 选择 Skill"}</Chip>
      <Text style={common.label}>{device.name}</Text><Chip>{review.Exists ? "已有目录" : "确认后新建"}</Chip></View>
    <Text style={common.code} selectable>{review.Directory}</Text>
    {changed && <Text style={common.muted}>切换后旧目录停止同步，文件保留在原处。</Text>}
    {confirm ? <>
      <Text style={common.section}>{summary}</Text>
      {!!selected && <Text style={common.text}>{agents.map(agentName).join("、")} · 新分配自动双向同步</Text>}
      {!!assigned && <Text style={common.muted}>{assigned} 个已有分配继续使用原来的 Agent 和同步方式。</Text>}
      {list.map(item => <View key={item.Name} style={common.row}>
        <Chip tone={item.Action === "replace" ? "warn" : "info"}>{verbs[item.Action]}</Chip>
        <Text style={[common.text, styles.grow]}>{item.Name}</Text>
      </View>)}
      {!selected && !assigned && <Notice message="只保存目录。没有勾选任何 Skill，暂不上传、下载或安装。" />}
      {!!uploads.length && <Notice message="上传会向所有空间发布所选 Skill 的完整版本。请先检查内容，避免分享私人文件或凭证。" />}
      {!!replace.length && <Notice danger message={"将替换 Hub 中的 " + replace.map(x => x.Name).join("、") + "。其他跟随最新版的电脑也会收到更新。"} />}
      <Text style={common.muted}>原有文件和链接保持不变。上传或复用的原件可在版本一致时回传修改。Hub 更新写入独立副本，编辑位置见「管理安装」。</Text>
    </> : <>
      <Text style={common.label}>新分配安装到</Text>
      <View style={common.row}>{report.Agents?.map(agent =>
        <Action key={agent} role="checkbox" selected={agents.includes(agent)} label={agentName(agent)}
          onPress={() => select(agents.includes(agent) ? agents.filter(a => a !== agent) : [...agents, agent])} />)}</View>
      {!agents.length && <Notice danger message="请至少选择一个 Agent。" />}
      <Text style={common.muted}>只同步勾选项。新分配默认双向同步，未选中的本机 Skill 和软链接保持原样。</Text>
      {!rows.length && <Notice message="两边都没有 Skill。可以先确认目录，稍后从共享技能库分配。" />}
      {reviewGroups.map(group => {
        const entries = rows.filter(row => row.group === group);
        if (!entries.length) return null;
        const act: Decision | undefined = group === "本机独有" ? "upload" : group === "仅在 Hub" ? "download" : group === "内容相同" ? "reuse" : undefined;
        const all = entries.every(row => choices.has(row.name));
        return <View key={group} style={styles.group}>
          <View style={[common.row, { justifyContent: "space-between" }]}>
            <Text style={common.label}>{group} · {entries.length}</Text>
            {act && <Action label={all ? "取消全选" : "全部" + verbs[act]} kind="quiet"
              onPress={() => change(entries.map(x => x.name), all ? undefined : act)} />}
            {group === "已有分配" && <Action label={existing ? "收起" : "展开"} onPress={() => expand(!existing)} />}
          </View>
          {group === "已有分配" && <Text style={common.muted}>沿用当前分配及同步方式。同名本机文件优先保留，可在共享技能库调整分配。</Text>}
          {group === "同名不同" && <Text style={common.muted}>默认保留本机，不加入同步。也可单独保存 Hub 副本，或用本机内容更新 Hub。</Text>}
          {group === "内容相同" && <Text style={common.muted}>复用已有入口，原文件不改动。双向同步使用独立副本。</Text>}
          {(group !== "已有分配" || existing) && entries.map(({ name, item, version }) => {
            const value = choices.get(name);
            return <View key={name} style={styles.line} testID={"review-" + name}>
              {act ? <Pressable accessibilityRole="checkbox" accessibilityLabel={name} aria-checked={!!value}
                accessibilityState={{ checked: !!value }} style={[common.row, styles.option]} onPress={() => change([name], value ? undefined : act)}>
                <View style={[styles.check, !!value && styles.checked]}><Text style={styles.tick}>{value ? "✓" : ""}</Text></View>
                <View style={styles.grow}><Text style={common.text}>{name}</Text>
                  <Text style={common.muted}>{[item && item.Files + " 个本机文件", version && "Hub v" + version].filter(Boolean).join(" · ")}</Text></View>
                <Chip tone={value ? "good" : "neutral"}>{value ? verbs[value] : "未选"}</Chip>
              </Pressable> : <>
                <Text style={common.text}>{name}</Text>
                {!!item?.Error && <Text style={common.muted}>{item.Error}</Text>}
                {group === "同名不同" && <>
                  <Text style={common.muted}>本机 {item?.Files} 个文件 · Hub v{version}</Text>
                  <View style={common.row}>
                    <Action role="radio" label="保留本机" selected={!value} onPress={() => change([name])} />
                    <Action role="radio" label="另存 Hub" selected={value === "download"} onPress={() => change([name], "download")} />
                    <Action role="radio" label="替换 Hub" selected={value === "replace"} onPress={() => change([name], "replace")} />
                  </View>
                </>}
              </>}
            </View>;
          })}
        </View>;
      })}
    </>}
  </Dialog>;
}

const styles = StyleSheet.create({
  grow: { flex: 1, minWidth: 0 },
  group: { gap: 8, borderWidth: 1, borderColor: colors.line, borderRadius: 12, padding: 12 },
  line: { borderTopWidth: 1, borderTopColor: colors.line, paddingTop: 8, gap: 6 },
  option: { minHeight: 46, gap: 10 },
  check: { width: 21, height: 21, borderRadius: 6, borderWidth: 1, borderColor: colors.subtle, justifyContent: "center", alignItems: "center" },
  checked: { borderColor: colors.accent, backgroundColor: colors.accent },
  tick: { color: colors.ink, fontWeight: "700" },
});
