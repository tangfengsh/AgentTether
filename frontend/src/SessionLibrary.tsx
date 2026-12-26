import React, { useEffect, useMemo, useState } from "react";
import { ScrollView, Text, View } from "react-native";
import type { API, Session, TimelineEvent } from "./api";
import { label } from "./i18n";
import { useLibrary } from "./Library";
import { markedRows } from "./organizer";
import { Action, common, Dialog, Empty, Field, Notice } from "./ui";

const modes = ["all", "unread", "running", "star", "recent", "hidden"] as const;
export type ListMode = (typeof modes)[number];
const names = ["全部", "未读", "运行中", "收藏", "最近打开", "已隐藏"];
export function ListFilters({ mode, change, feed }: { feed: () => void; mode: ListMode; change: (m: ListMode) => void }) {
  return (
    <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={{ gap: 4 }} style={{ flexGrow: 0 }}>
      <Action dense label={label("跨 Hub 会话")} glyph="⇄" onPress={feed} />
      {modes.map((m, i) => (
        <Action key={m} dense selected={mode === m} kind="quiet" label={label(names[i]!)} onPress={() => change(m)} />
      ))}
    </ScrollView>
  );
}

// Re-authorize pinned items that have fallen off the first page. Never persist
// a member's session titles, previews or host capabilities in the library.
export function useSortedSessions(api: API, items: Session[], mode: ListMode, active: boolean, space?: string) {
  const {
    data: { marks },
  } = useLibrary();
  const [more, set] = useState<{ ids: string; items: Session[] }>();
  const ids = JSON.stringify(
    Object.keys(marks)
      .filter((id) => {
        const m = marks[id]!;
        if (items.some((i) => i.id === id) || (space && m.space && m.space !== space)) return false;
        return mode === "hidden"
          ? m.hidden
          : !m.hidden &&
              (m.pin || (mode === "star" && m.star) || (mode === "recent" && m.visited) || (mode === "unread" && m.unread));
      })
      .sort((a, b) => (marks[b]!.visited ?? 0) - (marks[a]!.visited ?? 0))
  );
  useEffect(() => {
    if (!active || ids === "[]") return;
    const controller = new AbortController();
    void (async () => {
      const list: Session[] = [];
      const keys: string[] = JSON.parse(ids);
      for (let start = 0; start < keys.length && !controller.signal.aborted; start += 4) {
        const pages = await Promise.allSettled(keys.slice(start, start + 4).map((id) => api.summary(id, controller.signal)));
        for (const p of pages) if (p.status === "fulfilled" && (!space || p.value.spaceId === space)) list.push(p.value);
      }
      if (!controller.signal.aborted) set({ ids, items: list });
    })();
    return () => controller.abort();
  }, [active, api, ids, space]);
  return useMemo(
    () => markedRows(active && more?.ids === ids ? [...items, ...more.items] : items, marks, mode),
    [items, active, ids, marks, mode, more]
  );
}

export function FindMessages({
  initial,
  events,
  more,
  loading,
  problem,
  load,
  jump,
  close,
}: {
  initial: string;
  events: TimelineEvent[];
  more: boolean;
  loading: boolean;
  problem: string;
  load: () => void;
  jump: (seq: number) => void;
  close: () => void;
}) {
  const [text, set] = useState(initial);
  const [searchAll, search] = useState(false);
  const [limit, show] = useState(30);
  const term = text.trim().toLowerCase();
  const results = useMemo(
    () =>
      term
        ? events
            .filter(
              (e) =>
                ["user_message", "user_reply", "output", "progress"].includes(e.kind) && e.text?.toLowerCase().includes(term)
            )
            .reverse()
        : [],
    [events, term]
  );
  useEffect(() => {
    if (!searchAll || loading || !more || problem || !term) return;
    const task = setTimeout(load, 60);
    return () => clearTimeout(task);
  }, [searchAll, loading, more, problem, term, load]);
  return (
    <Dialog title={label("查找消息")} close={close} bottom>
      <Field
        label={label("会话内搜索")}
        value={text}
        maxLength={160}
        onChangeText={(q) => {
          set(q);
          show(30);
          search(false);
        }}
      />
      <View style={common.row}>
        <Text style={common.muted}>{label("已找到 {n} 条", { n: results.length })}</Text>
        {more && (
          <Action
            disabled={!term}
            label={label(searchAll && !problem ? "停止查找" : "搜索全部历史")}
            onPress={() => {
              if (problem) load();
              search(!searchAll || !!problem);
            }}
          />
        )}
      </View>
      {!!problem && <Notice message={problem} danger />}
      {results.slice(0, limit).map((e) => {
        const body = e.text!;
        const start = Math.max(0, body.toLowerCase().indexOf(term) - 45);
        return (
          <View key={e.seq} style={common.card}>
            <Text style={common.text} numberOfLines={4}>
              {start ? "…" : ""}
              {body.slice(start, start + 180)}
            </Text>
            <Action label={label("定位消息") + " #" + e.seq} onPress={() => jump(e.seq)} />
          </View>
        );
      })}
      {!!term && !more && !results.length && <Empty text={label("没有匹配的消息")} />}
      {limit < results.length && <Action label={label("显示更多")} onPress={() => show(limit + 30)} />}
    </Dialog>
  );
}
