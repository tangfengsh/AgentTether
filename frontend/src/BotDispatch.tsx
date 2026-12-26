import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";
import { errorMessage, type API, type BotMatch, type BotPick, type BotScope, type WorkflowBot } from "./api";
import { label } from "./i18n";
import { Action, Notice, common } from "./ui";
import { modelText } from "./WorkflowTeam";

type Selection = { key: string; mode: "auto" | "manual" | "plain"; botId?: string };
type Catalog = { key: string; bots: WorkflowBot[]; error?: string };
type Preview = { key: string; match?: BotMatch; error?: string };

// Only a role choice is sent. Instructions, memory and Skill contents are
// resolved by the Worker for this task and never copied into a member draft.
export function useBotDispatch(api: API, scope: BotScope, enabled: boolean, prompt: string, busy: boolean,
  manage?: (rules: boolean) => void) {
  const { spaceId, deviceId, agent, projectId } = scope;
  const [draft, select] = useState<Selection>();
  const [catalog, setCatalog] = useState<Catalog>();
  const [preview, setPreview] = useState<Preview>();
  const [retry, reload] = useState(0);
  const [expanded, expand] = useState(false);
  const key = JSON.stringify([api.workspace?.ID, api.workspace?.Revision, spaceId, deviceId, agent, enabled]);
  const catalogKey = JSON.stringify([key, retry]);
  const changed = draft?.mode === "manual" && draft.key !== key;
  const mode = draft?.mode ?? "auto";
  const list = catalog?.key === catalogKey ? catalog : undefined;
  const bots = list?.bots ?? [];
  const read = enabled && mode !== "plain";
  useEffect(() => {
    if (!read) return;
    const request = new AbortController();
    api.workflowBots(spaceId, request.signal).then(items => {
      if (!request.signal.aborted) setCatalog({ key: catalogKey, bots: items.filter(b => b.deviceId === deviceId && b.agent === agent) });
    }).catch(error => {
      if (!request.signal.aborted) setCatalog({ key: catalogKey, bots: [], error: errorMessage(error) });
    });
    return () => request.abort();
  }, [api, catalogKey, read, spaceId, deviceId, agent]);

  const text = prompt.trim();
  const needsPreview = read && mode === "auto" && !!bots.length && !!projectId;
  const previewKey = JSON.stringify([catalogKey, projectId, text]);
  const current = needsPreview && text && preview?.key === previewKey ? preview : undefined;
  useEffect(() => {
    if (!needsPreview || !text) return;
    const request = new AbortController();
    const timer = setTimeout(() => {
      api.botMatch({ spaceId, deviceId, agent, projectId }, text, request.signal).then(match => {
        if (!request.signal.aborted) setPreview({ key: previewKey, match });
      }).catch(error => {
        if (!request.signal.aborted) setPreview({ key: previewKey, error: errorMessage(error) });
      });
    }, 250);
    return () => { clearTimeout(timer); request.abort(); };
  }, [api, previewKey, needsPreview, spaceId, deviceId, agent, projectId, text]);

  const match = current?.match;
  const selected = mode === "manual" ? draft?.botId : match?.botId;
  const bot = !changed && read ? bots.find(b => b.id === selected) : undefined;
  const error = read && (list?.error || current?.error || (selected && list && !bot && !changed ? "请重新选择可用的 Bot。" : ""));
  const conflict = match?.mode === "choose";
  const valid = !changed && (!read || (!!list && !error && (mode === "manual" ? !!bot : !needsPreview || (!!match && !conflict))));
  async function pick(value: string): Promise<BotPick | undefined> {
    if (changed) throw new Error(label("电脑、Agent 或权限已变化，请重新选择任务类型。"));
    if (!read) return;
    if (!list || error) throw new Error(label(error || "正在读取 Bot…"));
    if (mode === "manual") {
      if (!bot) throw new Error(label("请重新选择可用的 Bot。"));
      return { mode: "manual", botId: bot.id };
    }
    if (!bots.length) return;
    // Voice "send now" can supply a newer value than the rendered draft.
    const result = text === value && match ? match : await api.botMatch(scope, value);
    if (result.mode === "choose") throw new Error(label("匹配到多个角色，请手动选择 Bot。"));
    if (result.botId && !bots.some(item => item.id === result.botId)) throw new Error(label("请重新选择可用的 Bot。"));
    return { mode: "auto", botId: result.botId, expectedMode: result.mode };
  }
  function refresh() { reload(n => n + 1); }
  function choose(mode: Selection["mode"], botId?: string) {
    select({ key, mode, botId });
    if (mode !== "manual" || botId) expand(false);
  }
  const source = match?.source === "project" ? "项目规则" : "电脑默认";
  const description = mode === "manual" ? "仅本次指定" : mode === "plain" ? "本次不调用 Bot" :
    !text || !projectId ? "选好项目并输入任务后匹配" : !match ? "正在匹配…" :
    match.source ? source : "未匹配，交给当前 Agent";
  const controls = (enabled || changed) && <View testID="bot-dispatch" style={common.block}>
    <View style={[common.row, { justifyContent: "space-between" }]}>
      <Text style={common.label}>{label("本次交给")}</Text>
      {manage && enabled && <Action dense kind="quiet" label={label("管理 Bot")} disabled={busy} onPress={() => manage(false)} />}
    </View>
    <View style={common.row}>
      {enabled && <>
        <Action dense label={label("自动匹配")} selected={mode === "auto"} disabled={busy} onPress={() => choose("auto")} />
        <Action dense label={label("选择 Bot")} selected={mode === "manual" && !changed} disabled={busy}
          onPress={() => { choose("manual", bot?.id); expand(true); }} />
      </>}
      <Action dense label={label("当前 Agent")} selected={mode === "plain"} disabled={busy} onPress={() => choose("plain")} />
    </View>
    {changed ? <Notice message={label("电脑、Agent 或权限已变化，请重新选择任务类型。")} /> :
      error ? <Notice danger message={label(error)} /> :
      read && !list ? <Text style={common.muted}>{label("正在读取 Bot…")}</Text> :
      read && !bots.length ? <Text style={common.muted}>{label(manage ? "暂无可用 Bot，任务由当前 Agent 处理。" : "当前电脑和 Agent 暂无可用 Bot。请联系 Hub 所有者在「设置 → 管理 Bot」中添加。")}</Text> :
      conflict ? <Notice message={label("匹配到多个角色，请手动选择 Bot。")} /> :
      mode === "manual" && (expanded || !bot) ? <View style={common.row}>{bots.map(item =>
        <Action dense key={item.id} label={item.name} selected={bot?.id === item.id} disabled={busy} onPress={() => choose("manual", item.id)} />)}</View> :
      <View style={common.row}>
        <Text accessibilityLiveRegion="polite" style={[common.muted, { flex: 1, minWidth: 0 }]}>
          {bot && <Text style={common.label}>{bot.name} · </Text>}
          {label(description)}{match?.mode === "ask" && " · " + label("执行前确认")}{match?.mode === "stay" && !!match.source && " · " + label("当前 Agent")}{bot?.model ? " · " + modelText(bot) : ""}
        </Text>
        {manage && mode === "auto" && <Action dense kind="quiet" label={label("修改规则")} disabled={busy} onPress={() => manage(true)} />}
      </View>}
    {read && (error || !bots.length || mode === "manual" && expanded) && !!list && <View style={common.row}>
      <Action dense kind="quiet" label={label("刷新 Bot")} disabled={busy} onPress={refresh} />
    </View>}
  </View>;
  return { controls, valid, pick, refresh, selection: JSON.stringify([key, mode, selected]) };
}
