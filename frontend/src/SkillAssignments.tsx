import React, { useState } from "react";
import { Text, View } from "react-native";
import type { SkillMode, SkillTarget } from "./api";
import { type SkillControls, agentName, fresh, enabledWorkers, latestRevision, modeName, skillNames, sourceName } from "./skillCenter";
import { Action, Chip, Dialog, Field, Notice, common } from "./ui";

type Targets = Record<string, SkillTarget[]>;
type Update = (name: string, targets: SkillTarget[]) => SkillTarget[];

export default function SkillAssignments({ page, busy, initial, devices, run }: SkillControls & { initial: string; devices: () => void }) {
  const names = skillNames(page);
  const [selection, select] = useState<string[]>(initial ? [initial] : []);
  const [picker, showPicker] = useState(false);
  const [query, search] = useState("");
  const [draft, setDraft] = useState<{ base: number; items: Targets }>();
  const [pin, choosePin] = useState<SkillTarget>();
  const [confirm, confirmSave] = useState(false);
  const enabled = enabledWorkers(page);
  const agents = [...new Set(enabled.flatMap(d => page.enrolled[d.id] ?? []))];
  const targets = draft?.items ?? page.targets;
  const stale = !!draft && draft.base !== latestRevision(page);
  const changes = draft ? Object.keys(draft.items).filter(name => JSON.stringify(draft.items[name]) !== JSON.stringify(page.targets[name] ?? [])) : [];
  const single = selection.length === 1 ? selection[0] : undefined;
  const available = names.filter(n => n.toLowerCase().includes(query.toLowerCase().trim()));

  function update(fn: Update) {
    const items: Targets = { ...draft?.items };
    for (const name of selection) items[name] = fn(name, targets[name] ?? []);
    setDraft({ base: draft?.base ?? latestRevision(page), items });
  }
  function toggle(checked: boolean, device?: string, agent?: string) {
    update((_, current) => {
      if (!checked) return current.filter(item => (device && item.device !== device) || (agent && item.agent !== agent));
      const next = [...current];
      for (const d of enabled) {
        if (device && device !== d.id) continue;
        for (const a of page.enrolled[d.id] ?? []) {
          if ((agent && agent !== a) || current.some(t => t.device === d.id && t.agent === a)) continue;
          next.push({ device: d.id, agent: a, mode: "sync" });
        }
      }
      return next;
    });
  }
  function change(target: SkillTarget, values: Partial<SkillTarget>) {
    update((_, list) => list.map(t => t.device === target.device && t.agent === target.agent ? { ...t, ...values } : t));
  }
  async function submit() {
    confirmSave(false);
    if (!draft || stale) return;
    const assignments = Object.fromEntries(changes.map(n => [n, draft.items[n]!]));
    if (await run({ Action: "assign", Base: draft.base, Assignments: assignments }, "已保存分配。在线电脑会自动安装，离线电脑将在重连后处理。")) setDraft(undefined);
  }
  const removals = changes.reduce((total, n) => total + (page.targets[n] ?? []).filter(t => !targets[n]?.some(x => x.device === t.device && x.agent === t.agent)).length, 0);
  return <>
    <View style={common.row}>
      <Text style={[common.section, { flexShrink: 1 }]}>{single ?? (selection.length ? "已选 " + selection.length + " 个 Skill" : "分配管理")}</Text>
      <Action label="选择技能" disabled={!!draft} onPress={() => showPicker(true)} />
    </View>
    {!names.length ? <Notice message="请先在技能库创建或上传 Skill。" /> : !selection.length &&
      <><Field label="查找要分配的 Skill" value={query} onChangeText={search} />
        {available.map(n => <Action key={n} label={n} onPress={() => select([n])} />)}</>}
    {!enabled.length && <View style={common.block}><Notice message="请先为一台 Worker 指定目录并确认对比结果。" /><Action label="前往 Worker 管理" onPress={devices} /></View>}
    {!!selection.length && !!enabled.length && <>
      <Text style={common.muted}>新分配默认双向同步。固定版本和仅接收都不会自动回传修改。已有本机入口优先保留。</Text>
      <View style={common.row}>
        <Action label="全部已启用电脑" disabled={busy} onPress={() => toggle(true)} />
        {agents.map(agent => <Action key={agent} label={"全部 " + agentName(agent)} disabled={busy} onPress={() => toggle(true, undefined, agent)} />)}
        <Action label="清空选择" kind="quiet" disabled={busy} onPress={() => toggle(false)} />
      </View>
      {enabled.map(device => {
        const report = page.reports[device.id];
        const options = page.enrolled[device.id] ?? [];
        const checked = selection.every(n => options.every(a => targets[n]?.some(t => t.device === device.id && t.agent === a)));
        return <View key={device.id} style={common.card} testID={"assign-" + device.id}>
          <View style={common.row}>
            <Action role="checkbox" selected={checked} label={device.name} disabled={busy} onPress={() => toggle(!checked, device.id)} />
            <Chip tone={!fresh(page, report) || report?.Paused ? "warn" : "good"}>{!fresh(page, report) ? "离线待同步" : report?.Paused ? "已暂停" : "在线"}</Chip>
          </View>
          {options.map(agent => {
            const items = selection.flatMap(n => (targets[n] ?? []).filter(t => t.device === device.id && t.agent === agent));
            const all = items.length === selection.length;
            const first = items[0];
            const actual = report?.Installs?.find(i => i.Name === single && i.Agent === agent);
            return <View key={agent} style={common.block}>
              <View style={common.row}>
                <Action role="checkbox" selected={all} label={agentName(agent)} disabled={busy} onPress={() => toggle(!all, device.id, agent)} />
                {!all && !!first && <Chip>部分已选</Chip>}
                {actual && <Text style={common.muted}>{fresh(page, report) ? "当前" : "上次"} · {sourceName[actual.Source]} · v{actual.Version}</Text>}
              </View>
              {all && first && <View style={common.row}>
                {(["sync", "receive", "pinned"] as SkillMode[]).map(mode => {
                  const current = items.every(t => t.mode === mode);
                  if (mode === "pinned" && !single) return null;
                  const index = single ? page.history[single]?.indexOf(first.pin ?? -1) ?? -1 : -1;
                  return <Action key={mode} role="radio" selected={current} disabled={busy}
                    label={modeName[mode] + (current && mode === "pinned" && index >= 0 ? " v" + (index + 1) : "")}
                    onPress={() => mode === "pinned" ? choosePin(first) : change(first, { mode, pin: undefined })} />;
                })}
              </View>}
            </View>;
          })}
        </View>;
      })}
      {stale && <Notice danger message="编辑期间技能库已变化。请重新加载分配后再选择，避免覆盖其他修改。" />}
      <View style={common.row}>
        <Action kind="primary" label="保存分配" disabled={busy || !changes.length || stale} onPress={() => removals ? confirmSave(true) : void submit()} />
        {draft && <Action label={stale ? "重新加载" : "放弃修改"} onPress={() => { setDraft(undefined); select(selection.filter(n => names.includes(n))); }} />}
      </View>
    </>}
    {picker && <Dialog title="批量选择技能" close={() => showPicker(false)}
      footer={<Action label={"确定选择 · " + selection.length} kind="primary" onPress={() => showPicker(false)} />}>
      <Field label="搜索技能" value={query} onChangeText={search} />
      <View style={common.row}>
        <Action label="全选匹配项" onPress={() => select([...new Set([...selection, ...available])])} />
        <Action label="清空" onPress={() => select([])} />
      </View>
      {available.map(n => <Action key={n} role="checkbox" label={n} selected={selection.includes(n)}
        onPress={() => select(selection.includes(n) ? selection.filter(x => x !== n) : [...selection, n])} />)}
    </Dialog>}
    {pin && single && <Dialog title="固定版本" close={() => choosePin(undefined)}>
      {(page.history[single] ?? []).map((rev, i) => <Action key={rev} label={"v" + (i + 1)} selected={pin.pin === rev}
        onPress={() => { change(pin, { mode: "pinned", pin: rev }); choosePin(undefined); }} />).reverse()}
    </Dialog>}
    {confirm && <Dialog title="确认取消分配" close={() => confirmSave(false)}>
      <Text style={common.text}>将取消 {removals} 个 Agent 的分配。仅撤下托管入口并停止同步，本机原有 Skill 和链接仍保留。</Text>
      <Action label="确认保存" kind="danger" disabled={busy || stale} onPress={submit} />
    </Dialog>}
  </>;
}
