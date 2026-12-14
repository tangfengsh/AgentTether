import React, { useEffect, useRef, useState, type ReactNode } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import { APIError, errorMessage, type API, type Device, type Session, type SessionProject } from "./api";
import { LoadMore, type Subscribe } from "./ListPagination";
import { hubReadTimeoutMs, timedRequest } from "./requestTimeout";
import { Action, Dialog, Empty, Notice, colors, common } from "./ui";
import { sessionPreviewSize, useSessionPreview } from "./useSessionPreview";

export function SessionProjects({ api, active, revision, devices, deviceId, spaceId, onDevice, expanded, toggle, collapse, showHistory, renderSessions, onExpired, subscribe }: {
  api: API; active: boolean; revision: number; devices: Device[]; deviceId?: string; spaceId?: string; onDevice: (id?: string) => void;
  expanded: ReadonlySet<string>; toggle: (id: string) => void; collapse: () => void;
  showHistory: (project: SessionProject) => void; renderSessions: (sessions: Session[]) => ReactNode; onExpired: () => void;
  subscribe: Subscribe;
}) {
  const [picker, setPicker] = useState(false);
  const [visibleCount, setVisibleCount] = useState(sessionPreviewSize);
  const [catalog, setCatalog] = useState<{ deviceId?: string; groups: SessionProject[] }>();
  const [error, setError] = useState("");
  const groupEnds = useRef(new Map<string, number>());
  const selected = devices.find((item) => item.id === deviceId);

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    setError("");
    const load = async () => {
      try {
        const groups = await timedRequest(controller.signal, hubReadTimeoutMs, (signal) => api.sessionProjects(deviceId, signal, spaceId));
        if (controller.signal.aborted) return;
        setCatalog({ deviceId, groups });
        setError("");
      } catch (reason) {
        if (controller.signal.aborted) return;
        if (reason instanceof APIError && reason.status === 401) onExpired();
        else setError(errorMessage(reason));
      }
      if (!controller.signal.aborted) timer = setTimeout(() => void load(), 5_000);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [api, active, revision, deviceId, spaceId, onExpired]);

  const groups = catalog && catalog.deviceId === deviceId ? catalog.groups : undefined;
  return <>
    <View style={styles.toolbar}>
      <Pressable accessibilityRole="button" accessibilityLabel={label("筛选项目电脑")} onPress={() => setPicker(true)} style={styles.filter}>
        <Text style={common.label} numberOfLines={1}>{selected?.name ?? label("全部电脑")}</Text>
        <Text accessible={false} style={common.muted}>⌄</Text>
      </Pressable>
      {groups?.some((project) => expanded.has(projectKey(project))) && <Action label={label("全部收起")} kind="quiet" onPress={collapse} />}
    </View>
    {picker && <Dialog title={label("选择项目所在电脑")} close={() => setPicker(false)}>
      <Action label={label("全部电脑")} selected={!deviceId} onPress={() => { onDevice(); setPicker(false); }} />
      {devices.map((device) => <Action key={device.id} label={device.name} selected={device.id === deviceId}
        onPress={() => { onDevice(device.id); setPicker(false); }} />)}
    </Dialog>}
    {!!error && <Notice message={error} danger />}
    {!error && !groups?.length && <Empty text={groups ? label("这台电脑暂无已同步项目或会话。") : label("正在读取项目…")} />}
    {groups?.slice(0, visibleCount).map((project) => {
      const key = projectKey(project);
      const open = expanded.has(key);
      const device = devices.find((item) => item.id === project.deviceId);
      const name = device?.name ?? project.deviceId.slice(0, 9);
      const projectTitle = project.key === "standalone" ? label("独立会话") : project.name;
      return <View key={key} style={styles.group} onLayout={({ nativeEvent: { layout } }) => {
        groupEnds.current.set(key, layout.y + layout.height);
      }}>
        <Pressable accessibilityRole="button" accessibilityLabel={`${projectTitle} · ${name}`}
          accessibilityHint={label("{p0} 条会话{p1}", { p0: project.count, p1: project.location ? `，${project.location}` : "" })} accessibilityState={{ expanded: open }}
          aria-expanded={open}
          onPress={() => toggle(key)} style={({ pressed }) => [styles.groupHeader, (open || pressed) && styles.groupOpen]}>
          <Text accessible={false} style={styles.chevron}>{open ? "▾" : "▸"}</Text>
          <View style={styles.groupLabel}>
            <Text style={styles.name} numberOfLines={1}>{projectTitle}</Text>
            <Text style={common.muted} numberOfLines={1}>{name}{project.location ? ` · ${project.location}` : ""}</Text>
          </View>
          <Text style={styles.count}>{project.count}</Text>
        </Pressable>
        {open && <ProjectConversations api={api} active={active} revision={revision} spaceId={spaceId} project={project}
          showHistory={() => showHistory(project)} subscribe={subscribe} groupEnd={() => groupEnds.current.get(key)}
          renderSessions={renderSessions} onExpired={onExpired} />}
      </View>;
    })}
    {groups && groups.length > visibleCount && <LoadMore title={label("加载更多项目")} subscribe={subscribe}
      active={active} load={() => setVisibleCount(visibleCount + sessionPreviewSize)} />}
  </>;
}

function projectKey(project: SessionProject) {
  return JSON.stringify([project.deviceId, project.key]);
}

function ProjectConversations({ api, active, revision, project, spaceId, showHistory, renderSessions, onExpired, subscribe, groupEnd }: {
  api: API; active: boolean; revision: number; project: SessionProject; spaceId?: string; showHistory: () => void;
  renderSessions: (sessions: Session[]) => ReactNode; onExpired: () => void;
  subscribe: Subscribe; groupEnd: () => number | undefined;
}) {
  const { key, deviceId, count, updatedAt } = project;
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const filter = { deviceId, project: key, space: spaceId, source: "conversation" } as const;
  const preview = useSessionPreview((before, signal) => timedRequest(signal, hubReadTimeoutMs,
    (timeout) => api.history(filter, before, timeout, sessionPreviewSize)), onExpired);
  const { updateFirst } = preview;

  useEffect(() => {
    if (!active || count === 0) return;
    const controller = new AbortController();
    setError("");
    void timedRequest(controller.signal, hubReadTimeoutMs,
      (signal) => api.history(filter, undefined, signal, sessionPreviewSize)).then((result) => {
      if (!controller.signal.aborted) updateFirst(result);
    }).catch((reason) => {
      if (controller.signal.aborted) return;
      if (reason instanceof APIError && reason.status === 401) onExpired();
      else setError(errorMessage(reason));
    });
    return () => controller.abort();
  }, [api, active, key, deviceId, spaceId, count, updatedAt, revision, retry, onExpired, updateFirst]);

  if (count === 0) return <View style={styles.groupBody}><Empty text={label("这个项目还没有会话。")} /></View>;
  return <View style={styles.groupBody}>
    {!!error && <View style={styles.groupFooter}><Notice message={error} danger />
      <Action label={label("重试")} kind="quiet" onPress={() => setRetry(retry + 1)} /></View>}
    {preview.items ? renderSessions(preview.items) : !error && <Empty text={label("正在读取会话…")} />}
    {preview.more && <View style={styles.groupFooter}>
      <LoadMore title={label("加载更早的会话")} subscribe={subscribe} groupEnd={groupEnd}
        active={active} load={preview.loadMore} loading={preview.loading} error={preview.error} />
      <Action label={label("查看项目历史")} kind="quiet" onPress={showHistory} />
    </View>}
  </View>;
}

const styles = StyleSheet.create({
  toolbar: { flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 },
  filter: { flexDirection: "row", alignItems: "center", gap: 10, minHeight: 44, maxWidth: "65%", paddingHorizontal: 12,
    borderWidth: 1, borderRadius: 10, borderColor: colors.line, backgroundColor: colors.panel },
  group: { borderWidth: 1, borderColor: colors.line, borderRadius: 12, backgroundColor: colors.panel, overflow: "hidden" },
  groupHeader: { flexDirection: "row", alignItems: "center", gap: 10, minHeight: 56, paddingHorizontal: 12, paddingVertical: 9 },
  groupOpen: { backgroundColor: colors.raised },
  chevron: { width: 12, fontSize: 16, color: colors.accent, textAlign: "center" },
  groupLabel: { flex: 1, minWidth: 0, gap: 2 },
  name: { color: colors.text, fontSize: 15, fontWeight: "700" },
  count: { color: colors.subtle, fontSize: 12, fontVariant: ["tabular-nums"] },
  groupBody: { borderTopWidth: 1, borderTopColor: colors.line },
  groupFooter: { alignItems: "flex-start", paddingHorizontal: 10, paddingVertical: 3 },
});
