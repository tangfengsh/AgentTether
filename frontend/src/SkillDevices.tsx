import React, { useState } from "react";
import { Text, View } from "react-native";
import { common, Action, Chip, Dialog, Notice } from "./ui";
import type { Device, LocalSkill, SkillAction, SkillInstall } from "./api";
import { type SkillControls, agentName, fresh, latestRevision, modeName, sourceName } from "./skillCenter";

import SkillDirectory from "./SkillDirectory";

type Prompt = { summary: string; command: SkillAction; submit: string };

export default function SkillDevices(controls: SkillControls) {
  const { page, busy, run, assign } = controls;
  const [expanded, expand] = useState("");
  const [editing, settings] = useState("");
  const device = page.devices.find(d => d.id === editing);
  const report = page.reports[editing];
  const [confirm, ask] = useState<Prompt>();
  const latest = latestRevision(page);
  function publish(d: Device, s: LocalSkill) {
    ask({
      summary: "将从 " + d.name + " 的" + agentName(s.Agent) + " 读取 " + s.Name + " 的 " + s.Files + " 个文件，发布到跨空间技能库。"
        + (page.files[s.Name + "/SKILL.md"] ? "这会替换整个 Skill，并更新所有跟随最新版的目标。" : "新增后需要单独分配。")
        + "请先在电脑上确认内容可以共享。",
      command: { Action: "import", Device: d.id, Name: s.Name, Agent: s.Agent, Checksum: s.Checksum, Base: latest },
      submit: "确认上传本机版本",
    });
  }
  function switchSource(d: Device, i: SkillInstall, hub: boolean) {
    const targets = (page.targets[i.Name] ?? []).map(t => t.device === d.id && t.agent === i.Agent ? { ...t, useHub: hub } : t);
    ask({
      summary: hub ? "保留本机入口，为 " + agentName(i.Agent) + " 另建 " + i.Name + "-hub 别名来使用 Hub 版本。" :
        "移除 AgentTether 创建的别名，继续使用原本的本机入口。",
      command: { Action: "assign", Base: latest, Assignments: { [i.Name]: targets } },
      submit: hub ? "启用 Hub 别名" : "保留本地",
    });
  }
  return <>
    <Text style={common.muted}>每台 Worker 单独选目录，先对比再确认。未设置目录的电脑不参与同步。</Text>
    {!page.devices.length && <Notice message="请先在设备中接入电脑。" />}
    {page.devices.map(d => {
      const r = page.reports[d.id];
      const live = fresh(page, r);
      const enrolled = !!page.enrolled[d.id];
      const enabled = r ? !!r.Directory : enrolled;
      const disabled = busy || !live || !!r?.Command.ID || !r?.Center;
      const block = disabled || !!r?.Paused || !enabled;
      const current = live && r?.Revision === latest && !r.Error && !r.Paused;
      const installs = r?.Installs ?? [];
      const local = r?.Local ?? [];
      const other = local.filter(l => !installs.some(i => i.Name === l.Name && (i.LocalAgent ?? i.Agent) === l.Agent));
      const open = expanded === d.id;
      const windows = d.platform === "windows";
      const status = !live ? "等待上报" : !r?.Center ? "待升级" : r.Command.ID ? "等待执行" : r.Error ? "同步异常" : !enabled ? "未启用" : r.Paused ? "已暂停" : current ? "已同步" : "同步中";
      const planned = Object.values(page.targets).flat().filter(t => t.device === d.id).length;
      return <View key={d.id} style={common.card} testID={"device-" + d.id}>
        <View style={common.row}>
          <Text style={[common.label, { flexShrink: 1, fontSize: 16 }]}>{d.name}</Text>
          <Chip tone={live || d.online || d.peerOnline ? "good" : "neutral"}>{live || d.online || d.peerOnline ? "在线" : "离线"}</Chip>
          <Chip tone={status === "已同步" ? "good" : r?.Error ? "error" : "neutral"}>{status}</Chip>
        </View>
        <Text style={common.muted}>{d.platform === "darwin" ? "macOS" : windows ? "Windows" : "Linux"} · Worker {d.workerVersion ?? "未知版本"} · {planned} 项分配</Text>
        {r?.Directory ? <Text style={common.code} selectable>{r.Directory}</Text> :
          <Text style={common.muted}>{enabled ? "等待 Worker 上报目录" : "未设置目录 · 不读取本机 Skill"}</Text>}
        {live && !r?.DirectorySetup && <Notice message="请升级这台 Worker 后再配置目录。" />}
        {!!r?.SetupError && <Notice danger message={r.SetupError} />}
        {!!r?.Error && <Notice danger message={r.Error} />}
        {!!r?.Conflicts && <Notice message={"已保留 " + r.Conflicts + " 份冲突副本，可在管理安装中检查本机版本。"} />}
        {enabled && (r?.Agents ?? page.enrolled[d.id] ?? []).map(agent => {
          const actual = installs.filter(i => i.Agent === agent);
          const personal = actual.filter(i => i.Source === "local" || i.Source === "same").length;
          const blocked = actual.filter(i => i.Source === "blocked").length;
          return <Text key={agent} style={common.text}>{agentName(agent)} · {r?.Installs || current ?
            "Hub " + (actual.length - personal - blocked) + " · 本机 " + personal + (blocked ? " · 受阻 " + blocked : "") : "暂无安装回执"}</Text>;
        })}
        <View style={common.row}>
          {enabled && <>
            <Action label={open ? "收起安装" : "管理安装"} onPress={() => expand(open ? "" : d.id)} />
            <Action label="立即同步" disabled={block} onPress={() => run({ Action: "sync", Device: d.id }, "已请求重新同步。")} />
          </>}
          <Action label={enabled ? "对比与设置" : "设置目录"} kind={enabled ? "secondary" : "primary"}
            disabled={disabled || !r?.DirectorySetup || !!r.Paused} onPress={() => settings(d.id)} />
          {enabled && <Action label={r?.Paused ? "恢复同步" : "暂停同步"} kind="quiet" disabled={disabled}
            onPress={() => run({ Action: r?.Paused ? "resume" : "pause", Device: d.id }, "已发送操作，等待 Worker 上报。")} />}
        </View>
        {open && <>
          {!current && <Notice message="以下为最近一次回执，待电脑同步后再核对实际安装。" />}
          {installs.map(i => {
            const target = page.targets[i.Name]?.find(t => t.device === d.id && t.agent === i.Agent);
            const copy = local.find(l => l.Name === i.Name && l.Agent === (i.LocalAgent ?? i.Agent));
            return <View key={i.Agent + "/" + i.Name} style={common.card}>
              <Text style={common.label}>{i.Name}{i.Source === "alias" ? "-hub" : ""}</Text>
              <Text style={common.muted}>{agentName(i.Agent)} · {sourceName[i.Source]} · Hub v{i.Version}{target && " · " + modeName[target.mode]}</Text>
              {!!i.Checkout && <><Text style={common.muted}>{target?.mode === "sync" ? "独立同步副本 · 编辑此处可同步" : "独立同步副本"}</Text><Text selectable style={common.code}>{i.Checkout}</Text></>}
              {i.Source === "local" && <Notice message={copy?.Error || "本机入口优先。内容不同或无法核对时，保留原文件和软链接。"} />}
              {i.Error && <Notice danger message={i.Error} />}
              <View style={common.row}>
                {target && <Action label="调整分配" onPress={() => assign(i.Name)} />}
                {target && (i.Source === "local" || i.Source === "alias" || !!i.LocalAgent && !!target.useHub) && <Action label={target.useHub ? "保留本地" : "使用 Hub 版本"}
                  disabled={block} onPress={() => switchSource(d, i, !target.useHub)} />}
                {copy && copy.Checksum && copy.Checksum !== i.Checksum && i.Source !== "same" && <Action label="上传本机版本" disabled={block || !current} onPress={() => publish(d, copy)} />}
              </View>
            </View>;
          })}
          {!!other.length && <Text style={common.label}>本机保留</Text>}
          {other.map(s => <View key={s.Agent + "/" + s.Name} style={common.card}>
            <Text style={common.label}>{s.Name}</Text>
            <Text style={common.muted}>{agentName(s.Agent)} · {s.Files} 个文件 · 不自动上传</Text>
            {s.Error ? <Notice message={s.Error} /> : <Action label="上传本机版本" disabled={block || !current} onPress={() => publish(d, s)} />}
          </View>)}
          {!installs.length && !other.length && <Text style={common.muted}>暂无安装记录。</Text>}
        </>}
      </View>;
    })}
    {device && report && <SkillDirectory {...controls} device={device} report={report} close={() => settings("")} />}
    {confirm && <Dialog title="确认本机操作" close={() => ask(undefined)}>
      <Text style={common.text}>{confirm.summary}</Text>
      <Action label={confirm.submit} disabled={busy} onPress={() => {
        ask(undefined); void run(confirm.command, "已提交操作，请核对这台电脑的最新回执。");
      }} />
    </Dialog>}
  </>;
}
