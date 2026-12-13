import React, { useCallback, useEffect, useRef, useState } from "react";
import { Text, View } from "react-native";
import { label } from "./i18n";

import { APIError, defaultWorkspaceID, errorMessage, randomID, type API, type Device, type ProjectCreation, type ProjectSourceFolder } from "./api";
import { ProjectFolderPicker, ProjectRow, sourceLocation } from "./ProjectPicker";
import { Action, Dialog, Empty, Field, Notice, common } from "./ui";

export function canCreateProject(device: Device) {
  return !device.revoked && device.projects.some((project) => project.id === defaultWorkspaceID && project.canCreateProjects);
}

export function NewProjectDialog({ api, devices, initialDevice, fixedDevice, close, onCreated }: {
  api: API; devices: Device[]; initialDevice?: string; fixedDevice?: boolean;
  close: () => void; onCreated: (result: ProjectCreation) => void;
}) {
  const options = devices.filter(canCreateProject);
  const [deviceId, setDevice] = useState(initialDevice);
  const device = deviceId ? options.find((item) => item.id === deviceId) : options.find((item) => item.online) ?? options[0];
  const folderRoots = device?.projects.find((project) => project.id === defaultWorkspaceID)?.folderRoots ?? [];
  const projects = device?.projects.filter((project) => project.canUseAsSource && !project.observeOnly) ?? [];
  const sources = [...folderRoots, ...projects];
  const [name, setName] = useState("");
  const [folder, setFolder] = useState<ProjectSourceFolder>();
  const source = sources.find((item) => item.id === folder?.projectId);
  const [choosing, setChoosing] = useState(false);
  const [pending, setPending] = useState<ProjectCreation>();
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<{ key: string; id: string } | null>(null);
  const submitting = useRef(false);
  const ready = useRef(onCreated);
  ready.current = onCreated;
  const busy = sending || !!pending;

  const finish = useCallback((result: ProjectCreation) => {
    setPending(undefined);
    if (result.state === "ready") {
      ready.current(result);
      return;
    }
    setError(result.error || "等待电脑确认项目超时，请查看项目列表");
    if (result.state === "failed") request.current = null;
  }, []);

  useEffect(() => {
    if (!pending) return;
    const controller = new AbortController();
    let timeout: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const result = await api.projectCreation(pending.deviceId, pending.id, controller.signal);
        if (controller.signal.aborted) return;
        if (result.state !== "pending") { finish(result); return; }
        setError("");
      } catch (reason) {
        if (controller.signal.aborted) return;
        if ((reason instanceof APIError && reason.status < 500) || Date.now() >= pending.expiresAt + 5000) {
          setPending(undefined);
          setError(errorMessage(reason));
          return;
        }
        setError(label("暂时无法查询创建进度，正在重试"));
      }
      timeout = setTimeout(() => void poll(), 700);
    };
    void poll();
    return () => { controller.abort(); clearTimeout(timeout); };
  }, [api, finish, pending]);

  const create = async () => {
    const title = name.trim();
    if (!device?.online || !title || (folder && !source) || busy || submitting.current) return;
    const key = JSON.stringify([device.id, title, folder?.projectId, folder?.path]);
    if (request.current?.key !== key) request.current = { key, id: randomID("project") };
    submitting.current = true;
    setSending(true);
    setError("");
    try {
      const result = await api.createProject(device.id, request.current.id, title, folder);
      if (result.state === "pending") setPending(result);
      else finish(result);
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      submitting.current = false;
      setSending(false);
    }
  };

  if (choosing && device) return <ProjectFolderPicker api={api} device={device} sources={projects} places={folderRoots} selected={folder}
    close={() => setChoosing(false)} choose={(selection) => {
      const project = sources.find((item) => item.id === selection.projectId);
      if (!project) return;
      setFolder(selection);
      if (!name.trim()) setName(selection.path.split("/").at(-1) || project.name);
      setError("");
      setChoosing(false);
    }} />;

  return <Dialog title={label("创建项目")} close={close} closeLabel={fixedDevice ? label("返回") : label("关闭")}
    footer={device && <Action label={busy ? label("正在创建项目…") : label("创建项目")} kind="primary" onPress={() => void create()}
      disabled={busy || !device.online || !name.trim() || (!!folder && !source)} />}>
    {fixedDevice ? !!device && <Text style={common.muted}>{device.name}</Text> : <>
      <Text style={common.label}>{label("执行电脑")}</Text>
      <View style={common.row}>{options.map((item) => <Action key={item.id} role="radio" selected={device?.id === item.id}
        label={item.online ? item.name : label("{p0} · 离线", { p0: item.name })} disabled={busy} onPress={() => {
          setDevice(item.id);
          setFolder(undefined);
          setChoosing(false);
          setError("");
        }} />)}</View>
    </>}
    {!device && <Empty text={label("还没有支持创建项目的电脑。")} />}
    {!!device && <>
      {!device.online && <Notice message={label("电脑上线后可以创建项目。")} />}
      <Field label={label("项目名称")} value={name} onChangeText={setName} maxLength={100} editable={!busy} placeholder={label("例如 发布工具")} />
      <View style={common.block}>
        <Text style={common.label}>{label("源文件夹")}</Text>
        <ProjectRow name={folder ? label("更换文件夹") : label("添加文件夹")}
          detail={source && folder ? sourceLocation(source, folder.path) : label("可从这台电脑选择现有目录")}
          end={folder ? "›" : "+"} disabled={busy || !device.online} onPress={() => setChoosing(true)} />
        {folder ? <View style={common.row}>
          {!source && <Notice message={label("源文件夹已不可用，请重新选择。")} danger />}
          <Action label={label("移除文件夹")} kind="quiet" disabled={busy} onPress={() => { setFolder(undefined); setError(""); }} />
        </View> : <Text style={common.muted}>{label("未添加文件夹时，创建空白项目。")}</Text>}
      </View>
      {!!error && <Notice message={error} danger />}
    </>}
  </Dialog>;
}
