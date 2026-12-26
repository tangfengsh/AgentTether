import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";
import { errorMessage, type API, type BotRule, type BotScope, type Device, type WorkflowBot, type WorkflowRole } from "./api";
import { label } from "./i18n";
import { ProjectPicker, ProjectRow } from "./ProjectPicker";
import { Action, Field, Notice, common } from "./ui";
import { botRoles, roleLabels } from "./WorkflowTeam";

const names: Record<BotRule["mode"], string> = { auto: "自动交给", ask: "先问我", stay: "当前 Agent" };
const modes = Object.keys(names) as BotRule["mode"][];
const roleID = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/;
function roleName(role: string) {
  return botRoles.includes(role as WorkflowRole) ? label(roleLabels[role as WorkflowRole]) : role;
}

export function BotRules({ api, devices, bots, initialDevice, initialAgent, initialProject }: {
  api: API; devices: Device[]; bots: WorkflowBot[]; initialDevice?: string; initialAgent?: string; initialProject?: string;
}) {
  const capable = devices.filter(d => d.botDispatch);
  const [deviceId, setDevice] = useState(initialDevice ?? capable[0]?.id);
  const [agentId, setAgent] = useState(initialAgent);
  const [projectId, setProject] = useState(initialProject ?? "");
  const [picking, pick] = useState(false);
  const [dirty, setDirty] = useState(false);
  const device = capable.find(d => d.id === deviceId);
  const projects = device?.projects.filter(p => !p.observeOnly) ?? [];
  const project = projects.find(p => p.id === projectId);
  const agents = device?.dispatchAgents ?? ["codex"];
  const agent = agents.find(a => a === agentId) ?? agents[0];
  const spaceId = device?.spaceId ?? "default";
  const scope = { spaceId, deviceId: device?.id ?? "", agent: agent ?? "", projectId };
  if (!capable.length) return <Notice message={label("请先升级电脑上的 Worker 再使用 Bot")} />;
  return <View style={common.block}>
    <Text style={common.muted}>{label("电脑上的 Agent 或 Skill 决定何时请求角色。这里指定谁来接手。")}</Text>
    <View style={common.row}>
      {capable.map(d => <Action dense key={d.id} label={d.name} selected={device === d} disabled={dirty} onPress={() => {
        if (d !== device) { setDevice(d.id); setAgent(undefined); setProject(""); }
      }} />)}
    </View>
    <View style={common.row}>
      {agents.map(a => <Action dense key={a} label={a === "claude-code" ? "Claude Code" : "Codex"} selected={agent === a}
        disabled={dirty} onPress={() => setAgent(a)} />)}
    </View>
    <Text style={common.label}>{label("适用范围")}</Text>
    <View style={common.row}>
      <Action dense label={label("电脑默认")} selected={!projectId} disabled={dirty} onPress={() => setProject("")} />
      <Action dense label={label("指定项目")} selected={!!projectId} disabled={!projects.length || dirty} onPress={() => pick(true)} />
    </View>
    {picking && device && <ProjectPicker device={device} projects={projects} selected={projectId}
      close={() => pick(false)} choose={id => { setProject(id); pick(false); }} />}
    {!!project && <ProjectRow name={project.name} detail={label("只覆盖列出的角色，其他角色沿用电脑默认。")}
      disabled={dirty} onPress={() => pick(true)} />}
    {!device || !agent || projectId && !project ? <Notice danger message={label("电脑、Agent 或权限已变化，请重新选择任务类型。")} /> :
      <RuleList key={JSON.stringify(scope)} api={api} scope={scope} setDirty={setDirty}
        bots={bots.filter(b => b.deviceId === device.id && b.agent === agent)} />}
  </View>;
}

function RuleList({ api, scope, bots, setDirty }: {
  api: API; scope: BotScope; bots: WorkflowBot[]; setDirty: (dirty: boolean) => void;
}) {
  const { spaceId, deviceId, agent, projectId } = scope;
  const [saved, setSaved] = useState<BotRule[]>();
  const [defaults, setDefaults] = useState<BotRule[]>([]);
  const [draft, setDraft] = useState<BotRule[]>();
  const [editing, edit] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [attempt, retry] = useState(0);
  const [error, setError] = useState("");
  const [success, setSuccess] = useState(false);
  const rules = draft ?? saved ?? [];
  useEffect(() => {
    const request = new AbortController();
    const query = { spaceId, deviceId, agent, projectId };
    setError("");
    Promise.all([api.botRules(query, request.signal),
      projectId ? api.botRules({ ...query, projectId: "" }, request.signal) : undefined
    ]).then(([local, inherited]) => {
      if (request.signal.aborted) return;
      setSaved(local.rules);
      setDefaults(inherited?.rules ?? []);
    }).catch(e => { if (!request.signal.aborted) setError(errorMessage(e)); });
    return () => request.abort();
  }, [api, spaceId, deviceId, agent, projectId, attempt]);
  const bot = (id?: string) => bots.find(b => b.id === id);
  const summary = (rule: BotRule) => [label(names[rule.mode]), rule.botId && (bot(rule.botId)?.name ?? label("Bot 不可用")), rule.keyword].filter(Boolean).join(" · ");
  function change(next?: BotRule[]) {
    setDraft(next); setDirty(!!next); setSuccess(false); setError("");
  }
  function add(initial?: BotRule) {
    const role = bots.find(b => !rules.some(r => r.role === b.role))?.role ?? botRoles.find(r => !rules.some(item => item.role === r)) ?? "";
    change([...rules, initial ?? { role, mode: "auto", botId: bots.find(b => b.role === role)?.id }]);
    edit(rules.length);
  }
  async function save() {
    if (busy || !draft) return;
    setBusy(true);
    try {
      const result = await api.saveBotRules({ ...scope, rules: draft });
      setSaved(result.rules);
      change(); edit(undefined); setSuccess(true);
    } catch (e) { setError(errorMessage(e)); }
    finally { setBusy(false); }
  }
  if (!saved) return error ? <>
    <Notice danger message={label(error)} />
    <Action label={label("重试")} onPress={() => retry(n => n + 1)} />
  </> : <Text style={common.muted}>{label("正在读取 Bot…")}</Text>;
  const inherited = defaults.filter(rule => !rules.some(r => r.role === rule.role));
  const invalid = rules.some((rule, i) => !roleID.test(rule.role) || (rule.mode !== "stay" && !bot(rule.botId)) ||
    rules.some((item, k) => k !== i && (rule.role === item.role || (rule.keyword?.trim() && item.keyword?.trim().toLowerCase() === rule.keyword.trim().toLowerCase()))));
  return <>
    {!rules.length && !inherited.length && <Text style={common.muted}>{label("还没有规则，可以手选 Bot 或使用当前 Agent。")}</Text>}
    {rules.map((r, i) => {
      function update(next: Partial<BotRule>) { change(rules.map((item, n) => n === i ? { ...item, ...next } : item)); }
      const custom = !botRoles.includes(r.role as WorkflowRole) || r.role === "custom";
      return <View key={i} style={[common.block, { gap: 6 }]}>
        <ProjectRow name={roleName(r.role) || label("自定义角色")} detail={summary(r)} disabled={busy}
          end={editing === i ? "⌃" : "›"} onPress={() => edit(i === editing ? undefined : i)} />
        {editing === i && <View style={common.card}>
          <Text style={common.label}>{label("请求角色")}</Text>
          <View style={common.row}>{botRoles.map(role =>
            <Action dense key={role} label={roleName(role)} disabled={busy || rules.some((item, n) => n !== i && item.role === role && role !== "custom")}
              selected={role === "custom" ? custom : role === r.role} onPress={() => update({
                role, botId: r.mode === "stay" ? undefined : bots.find(b => b.role === role)?.id
              })} />)}</View>
          {custom && <Field label={label("角色标识")} value={r.role} maxLength={64} onChangeText={role => update({ role })} />}
          <Text selectable style={common.muted}>{label("电脑请求标识")} · {r.role}</Text>
          <Field label={label("额外匹配关键词（可选）")} value={r.keyword ?? ""} maxLength={64} onChangeText={keyword => update({ keyword })} />
          <View style={common.row}>{modes.map(mode =>
            <Action dense key={mode} label={label(names[mode])} disabled={busy} selected={r.mode === mode}
              onPress={() => update({ mode, botId: mode === "stay" ? undefined : r.botId ?? bots.find(b => b.role === r.role)?.id })} />)}</View>
          {r.mode !== "stay" && <>
            <Text style={common.label}>{label("选择 Bot")}</Text>
            {!bots.length && <Notice message={label("暂无可用 Bot，任务由当前 Agent 处理。")} />}
            <View style={common.row}>{bots.map(b => <Action dense key={b.id} label={b.name} selected={r.botId === b.id}
              disabled={busy} onPress={() => update({ botId: b.id })} />)}</View>
          </>}
          <View style={common.row}>
            <Action dense label={label("移除规则")} kind="danger" disabled={busy}
              onPress={() => { change(rules.filter((_, n) => n !== i)); edit(undefined); }} />
            <Action dense label={label("收起")} disabled={busy} onPress={() => edit(undefined)} />
          </View>
        </View>}
      </View>;
    })}
    {!!error && <Notice danger message={label(error)} />}
    {invalid && <Notice message={label("请选择可用 Bot，角色标识和关键词不能重复。")} />}
    {success && <Text accessibilityLiveRegion="polite" style={common.muted}>{label("规则已保存")}</Text>}
    <View style={common.row}>
      <Action dense label={label("添加规则")} disabled={busy || rules.length >= 32} onPress={() => add()} />
      {draft && <Action dense label={label("取消")} disabled={busy} onPress={() => { change(); edit(undefined); }} />}
      <Action dense kind="primary" label={label("保存规则")} disabled={busy || invalid || !draft} onPress={() => void save()} />
    </View>
    {!!inherited.length && <Text style={common.label}>{label("沿用电脑默认")}</Text>}
    {inherited.map(rule => <ProjectRow key={rule.role} name={roleName(rule.role)} detail={summary(rule)} disabled={busy || rules.length >= 32}
      end={label("覆盖")} onPress={() => add({ ...rule })} />)}
  </>;
}
