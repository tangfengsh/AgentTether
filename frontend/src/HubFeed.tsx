import React, { useEffect, useState } from "react";
import { Platform, Pressable, Text, View } from "react-native";
import { APIError, errorMessage, type API, type Profile } from "./api";
import { directoryEntries, hubs, type SavedHub } from "./hubDirectory";
import { feedRows, type HubSnapshot } from "./feedRows";
import type { SessionRoute } from "./links";
import { label } from "./i18n";
import { readHubSnapshot } from "./hubSnapshot";
import { Action, common, Dialog, Empty, Field, Notice } from "./ui";

export type ChooseHub = (item: SavedHub, route?: SessionRoute) => Promise<void>;

export function HubFeed({
  api,
  profile,
  choose,
  open,
  close,
  active,
}: {
  api: API;
  profile: Profile;
  choose: ChooseHub;
  open: (id: string, approval?: string) => void;
  close: () => void;
  active: boolean;
}) {
  const [list, setList] = useState<SavedHub[]>([]);
  const [pages, setPages] = useState<Record<string, HubSnapshot>>({});
  const [error, fail] = useState("");
  const [retry, refresh] = useState(0);
  const [filter, setFilter] = useState("");
  const [pending, onlyPending] = useState(false);
  const [switching, lock] = useState(false);
  const current = (h: SavedHub) => (h.scope ? h.scope === profile.replyScope : h.origin === api.origin);
  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    const timers = new Set<ReturnType<typeof setTimeout>>();
    const { signal } = controller;
    async function poll(hub: SavedHub) {
      const key = hub.scope || hub.origin;
      let result: HubSnapshot;
      try {
        result = await readHubSnapshot(hub, signal, current(hub) ? api : undefined);
      } catch (e) {
        result = {
          hub,
          sessions: [],
          approvals: [],
          devices: [],
          checked: Date.now(),
          error: label(e instanceof APIError && (e.status === 401 || e.status === 403) ? "请重新连接" : "Hub 暂不可达"),
        };
      }
      if (signal.aborted) return;
      setPages((previous) => ({ ...previous, [key]: result }));
      const next = setTimeout(
        () => {
          timers.delete(next);
          void poll(hub);
        },
        result.error ? 18000 : 8000
      );
      timers.add(next);
    }
    void hubs()
      .then((saved) => {
        if (signal.aborted) return;
        const all = directoryEntries(api.origin, profile, saved);
        setList(all);
        fail("");
        setPages((previous) =>
          Object.fromEntries(
            all.flatMap((h) => {
              const key = h.scope || h.origin;
              return previous[key] ? [[key, previous[key]]] : [];
            })
          )
        );
        for (const h of all) if (current(h) || (Platform.OS !== "web" && h.scope)) void poll(h);
      })
      .catch((e) => fail(errorMessage(e)));
    return () => {
      controller.abort();
      timers.forEach(clearTimeout);
    };
  }, [active, api, profile.replyScope, profile.hubPair?.home, profile.hubPair?.office, profile.hubPair?.id, profile.member?.Name, retry]);
  const rows = feedRows(Object.values(pages)).filter(
    (r) =>
      (!pending || r.approval) &&
      [r.device, r.hub.name, r.hub.origin, r.session?.title, r.session?.preview]
        .join(" ")
        .toLowerCase()
        .includes(filter.trim().toLowerCase())
  );
  function go(h: SavedHub, route?: SessionRoute) {
    if (current(h) && route) {
      close();
      open(route.sessionId, route.approvalId);
      return;
    }
    lock(true);
    void choose(h, route)
      .then(close)
      .catch((e) => {
        lock(false);
        fail(errorMessage(e));
      });
  }
  return (
    <Dialog bottom title={label("跨 Hub 会话")} close={close}>
      {Platform.OS === "web" && list.length > 1 && (
        <Notice message={label("浏览器各站点独立登录。使用 iOS 或 Android 客户端可合并查看。")} />
      )}
      {list.map((h) => {
        const key = h.scope || h.origin;
        const sheet = pages[key];
        const link = !current(h) && (Platform.OS === "web" || !h.scope);
        return (
          <View key={key} style={common.row}>
            <View style={{ flex: 1 }}>
              <Text numberOfLines={1} style={common.label}>
                {h.name || h.origin} {h.role === "所有者" ? label("所有者") : h.role}
              </Text>
              {sheet && !sheet.error && (
                <Text style={common.muted} numberOfLines={1}>
                  {sheet.elapsed} ms{h.name || sheet.origin !== h.origin ? " · " + sheet.origin : ""}
                </Text>
              )}
            </View>
            {link ? (
              <Action dense label={label("进入此 Hub")} disabled={switching} onPress={() => go(h)} />
            ) : (
              <Text style={common.muted}>
                {sheet?.error ||
                  (sheet
                    ? label("{n} 台在线", { n: sheet.devices.filter((d) => d.online || d.peerOnline).length })
                    : label("连接中…"))}
              </Text>
            )}
          </View>
        );
      })}
      {!!error && <Notice message={error} danger />}
      <Field label={label("查找电脑或会话")} value={filter} onChangeText={setFilter} />
      <View style={common.row}>
        <Action dense label={label("全部")} selected={!pending} onPress={() => onlyPending(false)} />
        <Action dense label={label("待处理")} selected={pending} onPress={() => onlyPending(true)} />
        <Action dense kind="quiet" label={label("刷新")} onPress={() => refresh((n) => n + 1)} />
      </View>
      {!rows.length && <Empty text={label(!Object.keys(pages).length && !error ? "连接中…" : "没有匹配的会话")} />}
      {rows.map((row) => (
        <Pressable
          accessibilityRole="button"
          style={common.card}
          key={row.key}
          disabled={switching}
          onPress={() => go(row.hub, { sessionId: row.sessionId, approvalId: row.approval?.id, hubScope: row.hub.scope })}
        >
          <Text style={common.muted} numberOfLines={1}>
            {row.hub.name || row.hub.origin} · {row.device} · {row.session?.agent}
          </Text>
          <Text style={common.label} numberOfLines={2}>
            {row.session?.title || row.session?.preview || row.sessionId}
          </Text>
          <Text style={common.muted}>
            {label(
              row.approval
                ? row.approval.questions?.length
                  ? "待回答"
                  : "待审批"
                : row.session?.status === "running"
                  ? "运行中"
                  : "最近会话"
            )}
          </Text>
        </Pressable>
      ))}
    </Dialog>
  );
}
