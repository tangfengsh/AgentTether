import React, { useEffect, useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { label } from "./i18n";

import { defaultWorkspaceID, errorMessage, type API, type Device, type Project, type ProjectFolderRoot, type ProjectSourceFolder } from "./api";
import { Action, Dialog, Empty, Field, Notice, colors, common } from "./ui";

export function ProjectRow({ name, detail, selected, disabled, end, onPress }: {
  name: string; detail?: string; selected?: boolean; disabled?: boolean; end?: string; onPress: () => void;
}) {
  return <Pressable accessibilityRole="button" accessibilityLabel={name} accessibilityHint={detail}
    accessibilityState={{ disabled, selected }} disabled={disabled} onPress={onPress}
    style={({ pressed }) => [styles.row, (selected || pressed) && styles.highlight, disabled && styles.disabled]}>
    <View style={styles.description}>
      <Text style={common.label} numberOfLines={2}>{name}</Text>
      {!!detail && <Text style={common.muted} numberOfLines={2}>{detail}</Text>}
    </View>
    <Text accessible={false} style={styles.end}>{selected ? "✓" : end ?? "›"}</Text>
  </Pressable>;
}

export function ProjectPicker({ device, projects, selected, close, choose, create }: {
  device: Device; projects: Project[]; selected?: string; close: () => void; choose: (id: string) => void; create?: () => void;
}) {
  const [search, setSearch] = useState("");
  const term = search.trim().toLocaleLowerCase();
  const existing = projects.filter((project) => project.id !== defaultWorkspaceID &&
    `${project.name} ${project.location ?? ""}`.toLocaleLowerCase().includes(term));
  const independent = !term && projects.find((project) => project.id === defaultWorkspaceID);
  return <Dialog title={label("选择项目")} close={close} closeLabel={label("返回")}
    footer={create && <Action label={label("新建项目")} kind="primary" onPress={create} />}>
    <Text style={common.muted}>{device.name}{device.online || device.standby || device.peerOnline ? "" : ` · ${label("离线")}`}</Text>
    <Field label={label("搜索项目")} value={search} onChangeText={setSearch} placeholder={label("按名称或目录搜索")} autoCorrect={false} />
    {!!existing.length && <View style={styles.list}>{existing.map((project) => (
      <ProjectRow key={project.id} name={project.name} detail={[project.location, project.recent && "最近使用"].filter(Boolean).join(" · ")}
        selected={selected === project.id} onPress={() => choose(project.id)} />
    ))}</View>}
    {!existing.length && <Empty text={term ? label("没有匹配的项目。") : label("这台电脑还没有已登记的项目。")} />}
    {independent && <ProjectRow name={label("使用独立工作区")} detail={label("在这台电脑的 AgentTether 工作目录执行")}
      selected={selected === independent.id} onPress={() => choose(independent.id)} />}
  </Dialog>;
}

export function sourceLocation(project: Project, path: string) {
  const location = project.location || project.name;
  if (!path) return location;
  if (project.id.startsWith("_folder_")) {
    const separator = location.includes("\\") ? "\\" : "/";
    return location + (location.endsWith(separator) ? "" : separator) + path.replaceAll("/", separator);
  }
  return `${location} / ${path.replaceAll("/", " / ")}`;
}

export function ProjectFolderPicker({ api, device, sources, places, selected, close, choose }: {
  api: API; device: Device; sources: Project[]; places: ProjectFolderRoot[]; selected?: ProjectSourceFolder;
  close: () => void; choose: (source: ProjectSourceFolder) => void;
}) {
  const canBrowse = device.projects.some((project) => project.id === defaultWorkspaceID && project.canBrowseFolders);
  const start = places[0];
  const [location, setLocation] = useState<ProjectSourceFolder | undefined>(() =>
    canBrowse ? selected ?? (start && { projectId: start.id, path: "" }) : undefined);
  const projectId = location?.projectId;
  const path = location?.path ?? "";
  const root = places.find((place) => place.id === projectId) ?? sources.find((project) => project.id === projectId);
  const [folders, setFolders] = useState<string[]>();
  const [more, setMore] = useState(false);
  const [after, setAfter] = useState("");
  const [retry, setRetry] = useState(0);
  const [loading, setLoading] = useState(!!root);
  const [error, setError] = useState("");
  const [selectionError, setSelectionError] = useState("");

  useEffect(() => {
    if (!device.online || !canBrowse || !projectId || !root) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void api.projectFolders(device.id, { projectId, path }, after, controller.signal).then((page) => {
      if (controller.signal.aborted) return;
      setFolders((current) => after ? [...(current ?? []), ...page.folders] : page.folders);
      setMore(!!page.more);
      setSelectionError(page.selectionError ?? "");
    }).catch((reason) => {
      if (!controller.signal.aborted) setError(errorMessage(reason));
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [api, device.id, device.online, canBrowse, projectId, root?.id, path, after, retry]);

  const navigate = (next?: ProjectSourceFolder) => {
    setLocation(next);
    setAfter("");
    setFolders(undefined);
    setMore(false);
    setLoading(!!next);
    setError("");
    setSelectionError("");
  };
  const goBack = () => {
    if (root && path) navigate({ projectId: root.id, path: path.split("/").slice(0, -1).join("/") });
    else if (root) navigate();
  };
  return <Dialog title={label("添加文件夹")} close={close} closeLabel={label("取消")} bodyKey={`${projectId ?? ""}/${path}`}
    footer={root && location && <Action label={label("添加此文件夹")} kind="primary"
      disabled={!device.online || !folders || loading || !!error || !!selectionError} onPress={() => choose(location)} />}>
    <Text style={common.muted}>{device.name}</Text>
    {!device.online && <Notice message={label("电脑上线后可以浏览文件夹。")} />}
    {root ? <>
      <View style={common.row}>
        <Action label={label("上一级")} onPress={goBack} />
        {!!places.length && <Action label={label("此电脑")} kind="quiet" onPress={() => navigate()} />}
      </View>
      <Text style={styles.path}>{sourceLocation(root, path)}</Text>
      {!!selectionError && <Notice message={selectionError} />}
      {device.online && loading && !folders && <Empty text={label("正在读取文件夹…")} />}
      {!!error && <><Notice message={error} danger /><Action label={label("重试")} onPress={() => setRetry((value) => value + 1)} /></>}
      {folders && !folders.length && <Empty text={label("这个文件夹没有可选的子文件夹。")} />}
      {!!folders?.length && <View style={styles.list}>{folders.map((name) => <ProjectRow key={name} name={name} disabled={loading || !device.online}
        onPress={() => navigate({ projectId: root.id, path: [path, name].filter(Boolean).join("/") })} />)}</View>}
      {more && !error && <Action label={loading ? label("正在读取…") : label("加载更多文件夹")} disabled={loading}
        onPress={() => { const last = folders?.at(-1); if (last) setAfter(last); }} />}
    </> : <>
      {!!places.length && <>
        <Text style={common.label}>{label("此电脑")}</Text>
        <View style={styles.list}>{places.map((place) => (
          <ProjectRow key={place.id} name={place.name} detail={place.location} disabled={!device.online}
            onPress={() => navigate({ projectId: place.id, path: "" })} />
        ))}</View>
      </>}
      {!!sources.length && <Text style={common.label}>{places.length ? label("项目快捷入口") : label("可用目录")}</Text>}
      {!sources.length && !places.length && <Empty text={label("这台电脑暂无可用的源文件夹。")} />}
      {!!sources.length && <View style={styles.list}>{sources.map((project) => (
        <ProjectRow key={project.id} name={project.name} detail={project.location} selected={!canBrowse && selected?.projectId === project.id}
          disabled={!device.online} end={canBrowse ? "›" : "+"} onPress={() => {
            const next = { projectId: project.id, path: "" };
            if (canBrowse) navigate(next);
            else choose(next);
          }} />
      ))}</View>}
    </>}
  </Dialog>;
}

const styles = StyleSheet.create({
  row: { minHeight: 48, flexDirection: "row", alignItems: "center", gap: 12, borderRadius: 10,
    borderWidth: 1, borderColor: colors.line, backgroundColor: colors.panel, paddingHorizontal: 12, paddingVertical: 9 },
  highlight: { borderColor: colors.accent, backgroundColor: colors.greenWash },
  disabled: { opacity: 0.55 },
  description: { flex: 1, minWidth: 0, gap: 2 },
  end: { color: colors.accent, fontSize: 18, minWidth: 16, textAlign: "center" },
  list: { gap: 6 },
  path: { ...common.muted, padding: 10, borderRadius: 8, backgroundColor: colors.raised },
});
