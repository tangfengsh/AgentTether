import React, { useEffect, useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";

import { APIError, type API, type SessionSubagent } from "./api";
import Conversation from "./Conversation";
import { label } from "./i18n";
import { useTimeline } from "./live";
import { Action, Chip, colors, common, Dialog, Empty, Notice } from "./ui";

function subagentName(item: SessionSubagent) {
  return item.name || `${label("子智能体")} ${item.id.slice(-6)}`;
}

const subagentStatus = new Map([
  ["running", "运行中"], ["completed", "已完成"], ["interrupted", "已中断"], ["ended", "已结束"],
]);

export function SessionSubagents({ api, sessionId, active, running, onExpired }: {
  api: API; sessionId: string; active: boolean; running: boolean; onExpired: () => void;
}) {
  const [items, setItems] = useState<SessionSubagent[]>([]);
  const [expanded, setExpanded] = useState(false);
  const [open, setOpen] = useState<SessionSubagent>();
  useEffect(() => {
    if (!active) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const next = await api.subagents(sessionId, request.signal);
        if (!request.signal.aborted) setItems(next);
      } catch (error) {
        if (!request.signal.aborted && error instanceof APIError && error.status === 401) onExpired();
        if (error instanceof APIError && error.status === 404) return;
      }
      if (!request.signal.aborted) timer = setTimeout(() => void poll(), running || expanded ? 3500 : 7500);
    };
    void poll();
    return () => { request.abort(); clearTimeout(timer); };
  }, [active, api, expanded, onExpired, running, sessionId]);

  if (!items.length) return null;
  const title = label("子智能体 · {p0}", { p0: items.length });
  return <View style={styles.panel} testID="session-subagents">
    <Pressable accessibilityRole="button" accessibilityLabel={title} accessibilityState={{ expanded }}
      style={styles.heading} onPress={() => setExpanded((value) => !value)}>
      <Text style={common.label}>{title}</Text>
      <Text style={common.muted}>{expanded ? "▾" : "▸"}</Text>
    </Pressable>
    {expanded && items.map((item) => <Pressable key={item.id} accessibilityRole="button"
      accessibilityLabel={label("查看子智能体 {p0}", { p0: subagentName(item) })}
      onPress={() => setOpen(item)} style={styles.item}>
      <View style={styles.itemText}>
        <Text style={common.label} numberOfLines={1}>{subagentName(item)}</Text>
        {!!item.preview && <Text style={common.muted} numberOfLines={2}>{item.preview}</Text>}
      </View>
      <Chip tone={item.status === "running" ? "good" : "neutral"}>
        {label(subagentStatus.get(item.status) ?? "空闲")}
      </Chip>
    </Pressable>)}
    {open && <SubagentDetail key={open.id} api={api} item={open} active={active} close={() => setOpen(undefined)} onExpired={onExpired} />}
  </View>;
}

function SubagentDetail({ api, item, active, close, onExpired }: {
  api: API; item: SessionSubagent; active: boolean; close: () => void; onExpired: () => void;
}) {
  const timeline = useTimeline(api, item.id, active, onExpired);
  return <Dialog title={subagentName(item)} close={close}>
    {timeline.hasOlder && <Action label={label(timeline.loadingOlder ? "正在加载更早消息…" : "加载更早消息")}
      kind="quiet" disabled={timeline.loadingOlder} onPress={() => void timeline.loadOlder(() => {})} />}
    {!!timeline.olderError && <Notice message={timeline.olderError} danger />}
    {!timeline.items.length && <Empty text={label(timeline.loaded ? "还没有会话消息。" : "正在加载最近消息…")} />}
    <Conversation api={api} sessionId={item.id} agent="codex" events={timeline.items} sendRecords={[]} recover={() => null} />
  </Dialog>;
}

const styles = StyleSheet.create({
  panel: { backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 10 },
  heading: { ...common.row, flexWrap: "nowrap", justifyContent: "space-between", minHeight: 44, paddingHorizontal: 11 },
  item: { ...common.row, flexWrap: "nowrap", alignItems: "flex-start", borderTopWidth: 1, borderColor: colors.line,
    minHeight: 44, paddingHorizontal: 11, paddingVertical: 8 },
  itemText: { flex: 1, minWidth: 0, gap: 2 },
});
