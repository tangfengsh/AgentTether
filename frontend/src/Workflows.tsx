import React, { useEffect, useRef, useState } from "react";
import { ScrollView, StyleSheet, Text, View, useWindowDimensions } from "react-native";

import { APIError, defaultWorkspaceID, errorMessage, randomID, type API, type HubPair, type Device, type Project, type ProjectCreation, type WorkflowBot, type WorkflowInput, type WorkflowLocation, type WorkflowRole, type WorkflowRun, type WorkflowStep } from "./api";
import { label } from "./i18n";
import { readClientPreference, writeClientPreference } from "./platform";
import { NewProjectDialog, canCreateProject } from "./NewProject";
import { ProjectPicker, ProjectRow } from "./ProjectPicker";
import { Action, Chip, colors, common, Dialog, Field, Notice } from "./ui";
import { WorkflowAcceptanceResult } from "./WorkflowAcceptance";

import { BotRules } from "./BotRules";
import { TeamEditor, WorkflowModelPicker, modelText, prompts, botRoles, roles, roleLabels, useTeam, useWorkflowModels } from "./WorkflowTeam";
import type { WorkflowCatalog } from "./api";

const statusLabels: Record<string, string> = {
  pending: "等待上游完成", queued: "等待领单", dispatching: "已派发", claimed: "已领单", running: "运行中",
  completed: "已完成", failed: "失败", stopped: "已停止", unknown: "状态待核对", skipped: "已跳过",
};

type LocationChoice = Pick<WorkflowLocation, "projectId" | "repository">;

function permittedProjects(device?: Device) {
  return device?.projects.filter((project) => !project.observeOnly && project.id !== defaultWorkspaceID) ?? [];
}

function agentLabel(agent: string) {
  return agent === "claude-code" ? "Claude Code" : "Codex";
}

export function WorkflowDialog({ api, pair, space, devices, initialDevice, initialProject, initialPrompt, projectReady, close, done }: {
  api: API; pair?: HubPair; space: string; devices: Device[]; initialDevice?: string; initialProject?: string; initialPrompt: string; projectReady: () => void; close: () => void; done: (session: string) => void;
}) {
  const mobile = useWindowDimensions().width < 900;
  const [bots, setBots] = useState<WorkflowBot[]>([]);
  const [mode, setMode] = useState<"run" | "bots">("run");
  const [editing, setEditing] = useState<WorkflowBot>();
  const [stage, setStage] = useState<"projects" | "roles">("projects");
  const [sourceDeviceId, setSourceDeviceId] = useState(() =>
    devices.find((item) => item.id === initialDevice && item.workflowTasks && !item.revoked)?.id
    ?? devices.find((item) => item.workflowTasks && !item.revoked)?.id);
  const [source, setSource] = useState<LocationChoice | undefined>(() =>
    initialDevice === sourceDeviceId && initialProject ? { projectId: initialProject } : undefined);
  const [locations, setLocations] = useState<Record<string, LocationChoice | null>>({});
  const [remembered, setRemembered] = useState<{ key: string; items: WorkflowLocation[] }>();
  const [created, setCreated] = useState<ProjectCreation[]>([]);
  const [prompt, setPrompt] = useState(initialPrompt);
  const [module, setModule] = useState("");
  const [baseRef, setBaseRef] = useState("HEAD");
  const [picker, setPicker] = useState<{ deviceId: string; create?: boolean }>();
  const [addingForRun, setAddingForRun] = useState(false);
  const [preview, setPreview] = useState<WorkflowInput>();
  const [submitted, setSubmitted] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const [error, setError] = useState("");
  const pendingKey = `agenttether.workflow.pending.v1:${pair?.id ?? api.storageOrigin}:${space}`;
  const onDone = useRef(done);
  onDone.current = done;
  const capable = devices.filter((device) => device.workflowTasks && !device.revoked).map((device) => {
    const extra = created.filter((item) => item.deviceId === device.id && !device.projects.some((p) => p.id === item.project.id));
    return extra.length ? { ...device, projects: [...device.projects, ...extra.map((item) => item.project)] } : device;
  });

  useEffect(() => {
    const request = new AbortController();
    const load = async () => {
      try {
        const versioned = await api.workflowBots(space, request.signal);
        if (request.signal.aborted) return;
        setBots(versioned);
        const saved = await readClientPreference(pendingKey).catch(() => null);
        if (!saved || request.signal.aborted) return;
        const input = JSON.parse(saved) as WorkflowInput;
        if (!input.id || input.spaceId !== space || !input.steps?.length) return;
        setPreview(input);
        setSubmitted(true);
        try {
          const run = await api.workflow(input.id, request.signal);
          if (request.signal.aborted) return;
          await writeClientPreference(pendingKey, "").catch(() => {});
          onDone.current(run.sessionId);
        } catch (error) {
          if (!(error instanceof APIError && error.status === 404)) throw error;
        }
      } catch (error) {
        if (!request.signal.aborted) setError(label(errorMessage(error)));
      } finally {
        if (!request.signal.aborted) setLoading(false);
      }
    };
    void load();
    return () => request.abort();
  }, [api, space, pendingKey]);

  const sourceDevice = capable.find((device) => device.id === sourceDeviceId);
  const sourceProject = permittedProjects(sourceDevice).find((project) => project.id === source?.projectId);
  const sourceRepository = source?.repository?.trim() ?? "";
  const sourceKey = JSON.stringify([space, sourceDevice?.id, sourceProject?.id, sourceRepository]);
  useEffect(() => {
    if (!sourceDevice || !sourceProject) return;
    const request = new AbortController();
    const timer = setTimeout(() => {
      void api.workflowLocations(space, { deviceId: sourceDevice.id, projectId: sourceProject.id, repository: sourceRepository }, request.signal)
        .then((items) => { if (!request.signal.aborted) setRemembered({ key: sourceKey, items }); })
        .catch(() => {});
    }, 280);
    return () => { clearTimeout(timer); request.abort(); };
  }, [api, sourceKey]);

  function locationFor(device: Device) {
    if (device.id === sourceDeviceId) return source;
    if (device.id in locations) return locations[device.id];
    return remembered?.key === sourceKey ? remembered.items.find((item) => item.deviceId === device.id) : undefined;
  }
  function projectFor(device: Device) {
    return permittedProjects(device).find((item) => item.id === locationFor(device)?.projectId);
  }
  function selectLocation(deviceId: string, value: LocationChoice) {
    if (deviceId === sourceDeviceId) {
      setSource(value);
      if (source?.projectId !== value.projectId || sourceRepository !== (value.repository?.trim() ?? "")) setLocations({});
    } else {
      setLocations((previous) => ({ ...previous, [deviceId]: value }));
    }
  }
  const mapped = capable.filter((device) => projectFor(device));
  const planner = useTeam(api, space, sourceDevice && sourceProject ? {
    deviceId: sourceDevice.id, projectId: sourceProject.id, repository: sourceRepository,
  } : undefined, bots, Object.fromEntries(mapped.map((d) => [d.id, {
    deviceId: d.id, projectId: projectFor(d)!.id, repository: locationFor(d)?.repository?.trim() || undefined,
  }])));
  function makePreview() {
    const defaults = planner.profile;
    if (!defaults || planner.warning || !planner.steps.length) return;
    setError("");
    setPreview({
      id: randomID(pair ? `workflow-${pair.node}` : "workflow"), spaceId: space, prompt: prompt.trim(), module: module.trim() || undefined, baseRef: baseRef.trim() || "HEAD",
      version: 2, template: planner.custom ? "custom" : planner.template, instructions: defaults.instructions, skills: defaults.skills,
      retries: defaults.retries, steps: planner.steps,
    });
  }

  async function launch() {
    if (!preview || saving.current) return;
    saving.current = true;
    setBusy(true);
    setError("");
    try {
      await writeClientPreference(pendingKey, JSON.stringify(preview));
      setSubmitted(true);
      const result = await api.createWorkflow(preview);
      await writeClientPreference(pendingKey, "").catch(() => {});
      onDone.current(result.sessionId);
    } catch (error) {
      setError(label(errorMessage(error)));
      if (error instanceof APIError && error.status >= 400 && error.status < 500 && error.status !== 401 &&
          error.message !== "workflow_id_conflict") {
        await writeClientPreference(pendingKey, "").catch(() => {});
        setSubmitted(false);
      }
    } finally {
      saving.current = false;
      setBusy(false);
    }
  }

  function addBot(role: WorkflowRole) {
    const fromRun = mode === "run";
    setAddingForRun(fromRun);
    setMode("bots");
    setEditing({ id: randomID("bot"), role, name: "", deviceId: fromRun ? sourceDeviceId ?? "" : "", agent: "" });
  }

  const pickingDevice = capable.find((device) => device.id === picker?.deviceId);
  if (pickingDevice && picker) {
    const selected = (id: string) => {
      selectLocation(pickingDevice.id, { projectId: id });
      setPicker(undefined);
    };
    if (picker.create) return <NewProjectDialog api={api} devices={[pickingDevice]} initialDevice={pickingDevice.id} fixedDevice
      close={() => setPicker({ deviceId: pickingDevice.id })} onCreated={(result) => {
        setCreated((previous) => [...previous, result]);
        selected(result.project.id);
        projectReady();
      }} />;
    return <ProjectPicker device={pickingDevice} projects={permittedProjects(pickingDevice)} selected={projectFor(pickingDevice)?.id}
      close={() => setPicker(undefined)} choose={selected}
      create={canCreateProject(pickingDevice) ? () => setPicker({ deviceId: pickingDevice.id, create: true }) : undefined} />;
  }

  function projectField(device: Device) {
    const project = projectFor(device);
    const sameName = !project && device.id !== sourceDeviceId && permittedProjects(device).some((item) => item.name === sourceProject?.name);
    return <View key={device.id} style={common.card}>
      <View style={common.row}>
        <Text style={common.label}>{device.name}</Text>
        {!device.online && !device.peerOnline && !device.standby && <Chip tone="warn">{label("离线")}</Chip>}
      </View>
      <ProjectRow name={project?.name ?? label("选择项目")} detail={project?.location || (sameName ? label("有同名项目，请核对目录") : undefined)}
        onPress={() => setPicker({ deviceId: device.id })} />
      {project && device.id !== sourceDeviceId && !(device.id in locations) && <Text style={common.muted}>{label("此仓库上次使用的项目")}</Text>}
      {project && <Field label={label("仓库子目录（可选）")} maxLength={512} autoCapitalize="none" autoCorrect={false}
        value={locationFor(device)?.repository ?? ""} onChangeText={(repository) => selectLocation(device.id, { projectId: project.id, repository })} />}
      {project && device.id !== sourceDeviceId && <Action label={label("本次跳过此电脑")} kind="quiet"
        onPress={() => setLocations((previous) => ({ ...previous, [device.id]: null }))} />}
    </View>;
  }

  return <Dialog title={label(preview ? "确认工作流计划" : "编排任务")} bodyKey={preview ? "preview" : mode === "run" ? stage : mode} bottom={mobile} close={close}>
    {loading ? <Notice message={label("正在加载…")} /> : preview ? <>
      <Text style={common.text}>{preview.prompt}</Text>
      <Text style={common.muted}>{label("模块")} {preview.module ?? label("整个仓库")} · {label("基线")} {preview.baseRef}</Text>
      {!!preview.instructions && <Text style={common.text}>{preview.instructions}</Text>}
      {!!preview.skills && <Text style={common.muted}>{label("项目 Skill 名称")} · {preview.skills}</Text>}
      {preview.version === 2 && <Text style={common.muted}>{label("确认缺陷后最多返工次数")} · {preview.retries}</Text>}
      {preview.steps.map((step, index) => {
        const role = step.role ?? (["develop", "review", "regression"] as const)[index]!;
        const bot = bots.find((item) => item.id === step.botId);
        const device = capable.find((item) => item.id === step.deviceId);
        const project = device?.projects.find((item) => item.id === step.projectId);
        return <View key={step.botId} style={common.card}>
          <Text style={common.label}>{step.stage ?? index + 1} · {label(roleLabels[role])} · {bot?.name ?? step.botId}</Text>
          {step.model && <Text style={common.text}>{agentLabel(step.agent ?? "")} · {modelText(step)}</Text>}
          {!!step.assignment && <Text style={common.muted}>{step.assignment}</Text>}
          <Text style={common.muted}>{device?.name ?? step.deviceId} · {project?.name ?? step.projectId}{step.repository ? ` / ${step.repository}` : ""}</Text>
        </View>;
      })}
      {submitted && <Notice message={label("工作流发送待确认")} />}
      <View style={common.row}>
        {!submitted && <Action label={label("返回")} kind="quiet" disabled={busy} onPress={() => { setPreview(undefined); setError(""); }} />}
        <Action label={label(busy ? "正在发送…" : submitted ? "用同一 ID 重试" : "启动工作流")}
          kind="primary" disabled={busy} onPress={() => void launch()} />
      </View>
    </> : <>
      <View style={common.row}>
        <Action label={label("新建工作流")} selected={mode === "run"} onPress={() => { setMode("run"); setError(""); }} />
        <Action label={label("管理 Bot")} selected={mode === "bots"} onPress={() => { setMode("bots"); setAddingForRun(false); setEditing(undefined); setError(""); }} />
      </View>
      {!capable.length && <Notice message={label("需要支持工作流的 Worker")} />}
      {mode === "bots" ? <WorkflowBots api={api} bots={bots} catalog={planner.catalog} refresh={planner.refresh} devices={addingForRun ? mapped : capable} editing={editing} setEditing={setEditing} add={addBot}
        saved={(bot, removed) => {
          setBots((items) => removed ? items.filter((item) => item.id !== bot.id) :
            items.some((item) => item.id === bot.id) ? items.map((item) => item.id === bot.id ? bot : item) : [...items, bot]);
          if (addingForRun && !removed) planner.choose(bot.role, [...new Set([...planner.selected(bot.role), bot.id])]);
          setEditing(undefined);
          if (addingForRun) { setMode("run"); setAddingForRun(false); }
        }} /> : stage === "projects" ? <>
        <Text style={common.label}>{label("项目所在电脑")}</Text>
        <View style={common.row}>{capable.map((device) => <Action key={device.id} label={device.name} selected={sourceDeviceId === device.id}
          onPress={() => {
            if (device.id === sourceDeviceId) return;
            setSourceDeviceId(device.id);
            setSource(undefined);
            setLocations({});
          }} />)}</View>
        {sourceDevice && projectField(sourceDevice)}
        {sourceProject && capable.some((item) => item.id !== sourceDeviceId) && <>
          <Text style={common.label}>{label("其他电脑上的同一仓库")}</Text>
          <Text style={common.muted}>{label("为参与工作流的电脑选择对应项目，其余可留空。")}</Text>
          {capable.filter((item) => item.id !== sourceDeviceId).map(projectField)}
        </>}
        <Action label={label("选择 Bot")} kind="primary" disabled={!sourceProject} onPress={() => setStage("roles")} />
      </> : <>
        <View style={common.row}>
          <Text style={common.label}>{sourceDevice?.name} · {sourceProject?.name}{sourceRepository ? " / " + sourceRepository : ""}</Text>
          <Action label={label("更改项目")} kind="quiet" onPress={() => setStage("projects")} />
        </View>
        <Field label={label("任务指令")} multiline maxLength={1300} value={prompt} onChangeText={setPrompt} />
        <TeamEditor key={sourceKey} api={api} planner={planner} names={Object.fromEntries(mapped.map((d) => [d.id, d.name]))} add={addBot} />
        <Field label={label("模块（可选）")} placeholder={label("整个仓库")} maxLength={512} autoCorrect={false} autoCapitalize="none"
          value={module} onChangeText={setModule} />
        <Field label={label("基线分支或提交")} maxLength={128} autoCorrect={false} autoCapitalize="none" value={baseRef} onChangeText={setBaseRef} />
        <Action label={label("预览计划")} kind="primary" disabled={!prompt.trim() || !planner.profile || !!planner.warning || !planner.steps.length} onPress={makePreview} />
      </>}
    </>}
    {!!error && <Notice message={error} danger />}
  </Dialog>;
}

// Managing a Bot doesn't require a project or restoring a pending workflow.
export function ManageBotsDialog({ api, space, devices, initialDevice, initialAgent, initialProject, initialRules, close }: {
  api: API; space: string; devices: Device[]; initialDevice?: string; initialAgent?: string; initialProject?: string; initialRules?: boolean; close: () => void;
}) {
  const [bots, setBots] = useState<WorkflowBot[]>();
  const [rules, showRules] = useState(initialRules ?? false);
  const [error, setError] = useState("");
  const [retry, reload] = useState(0);
  const [editing, setEditing] = useState<WorkflowBot>();
  const { catalog, refresh, modelError } = useWorkflowModels(api, space);
  const capable = devices.filter(device => device.workflowTasks && !device.revoked);
  useEffect(() => {
    const request = new AbortController();
    setError("");
    api.workflowBots(space, request.signal)
      .then(items => { if (!request.signal.aborted) setBots(items); })
      .catch(e => { if (!request.signal.aborted) setError(errorMessage(e)); });
    return () => request.abort();
  }, [api, space, retry]);
  return <Dialog title={label("管理 Bot")} close={close} bodyKey={editing?.id ?? (rules ? "rules" : "list")} bottom={useWindowDimensions().width < 600}>
    {!!error ? <>
      <Notice danger message={label(error)} />
      <Action label={label("重试")} onPress={() => reload(n => n + 1)} />
    </> : !bots ? <Notice message={label("正在读取 Bot…")} /> : <>
      {!capable.length && <Notice message={label("需要支持工作流的 Worker")} />}
      {!!modelError && <Notice danger message={label(modelError)} />}
      {!editing && <View style={common.row}>
        <Action dense label={label("Bot 角色")} selected={!rules} onPress={() => showRules(false)} />
        <Action dense label={label("自动匹配")} selected={rules} onPress={() => showRules(true)} />
      </View>}
      {rules ? <BotRules api={api} devices={capable} bots={bots} initialDevice={initialDevice}
        initialAgent={initialAgent} initialProject={initialProject} /> :
      <WorkflowBots personal key={editing?.id} api={api} bots={bots} catalog={catalog} refresh={refresh} devices={capable}
        editing={editing} setEditing={setEditing} add={role => {
          const device = capable.find(item => item.id === initialDevice) ?? (capable.length === 1 ? capable[0] : undefined);
          setEditing({ id: randomID("bot"), role, name: "", deviceId: device?.id ?? "", agent: device?.id === initialDevice ? initialAgent ?? "" : "" });
        }} saved={(bot, removed) => {
          setBots(items => removed ? items?.filter(item => item.id !== bot.id) :
            items?.some(item => item.id === bot.id) ? items.map(item => item.id === bot.id ? bot : item) : [...(items ?? []), bot]);
          setEditing(undefined);
        }} />}
    </>}
  </Dialog>;
}

function WorkflowBots({ personal, api, bots, catalog, refresh, devices, editing, setEditing, add, saved }: {
  personal?: boolean; api: API; bots: WorkflowBot[]; catalog: WorkflowCatalog; refresh: () => void; devices: Device[]; editing?: WorkflowBot; setEditing: (bot?: WorkflowBot) => void;
  add: (role: WorkflowRole) => void; saved: (bot: WorkflowBot, removed?: boolean) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [removing, setRemoving] = useState(false);
  const device = devices.find((device) => device.id === editing?.deviceId);
  const agents = device?.dispatchAgents ?? (device ? ["codex"] : []);
  const agent = agents.find((item) => item === editing?.agent) ?? agents[0];
  const defaults = personal ? { ...prompts,
    review: "核对需求和实际改动，按严重程度给出问题、代码位置和复现依据。只做评审，不改代码。",
    regression: "根据验收标准验证主流程、边界和回归风险。列出步骤、预期和实际结果、证据及未覆盖项。",
  } : prompts;

  async function save(remove: boolean) {
    if (!editing || busy || (!remove && (!device || !agent || !editing.name.trim()))) return;
    setBusy(true);
    setError("");
    try {
      if (remove) {
        await api.removeWorkflowBot(editing.id);
        saved(editing, true);
      } else {
        const bot = await api.saveWorkflowBot({ ...editing, rolePrompt: editing.rolePrompt?.trim() || label(defaults[editing.role]), name: editing.name.trim(), agent: agent!, model: editing.model?.trim(),
          reasoningEffort: agent === "codex" ? editing.reasoningEffort?.trim() : undefined });
        saved(bot);
      }
      setRemoving(false);
    } catch (error) {
      setError(label(errorMessage(error)));
    } finally {
      setBusy(false);
    }
  }

  if (!editing) return <>
    {!bots.length && <Text style={common.muted}>{label("还没有 Bot。选择电脑和 Agent，设置角色与指令后，已授权的成员就能使用。")}</Text>}
    <View style={common.row}><Action label={label("添加 Bot")} kind="primary" disabled={!devices.length} onPress={() => add("develop")} /></View>
    {bots.map((bot) => <View key={bot.id} style={common.card}>
      <Text style={common.label}>{bot.name} · {label(roleLabels[bot.role])}</Text>
      <Text style={common.muted}>{devices.find((item) => item.id === bot.deviceId)?.name ?? label("需要支持工作流的 Worker")} · {agentLabel(bot.agent)}</Text>
      <Text style={common.muted}>{modelText(bot) || label("沿用项目默认")}{bot.specialty ? " · " + bot.specialty : ""}</Text>
      {!!bot.skills && <Text style={common.muted}>Skill · {bot.skills}</Text>}
      <View style={common.row}>
        <Action dense label={label("编辑")} onPress={() => setEditing(bot)} />
        <Action dense label={label("复制")} onPress={() => setEditing({ ...bot, id: randomID("bot"), name: bot.name.slice(0, 40) + " " + label("副本") })} />
      </View>
    </View>)}
  </>;
  const edit = (value: Partial<WorkflowBot>) => setEditing({ ...editing, ...value });
  return <>
    <Field label={label("Bot 名称")} value={editing.name} maxLength={48} onChangeText={(name) => edit({ name })} />
    <Text style={common.label}>{label("角色")}</Text>
    <View style={common.row}>{(personal ? botRoles : roles).map((role) => <Action dense key={role} label={label(roleLabels[role])} selected={editing.role === role}
      onPress={() => edit({ role, rolePrompt: editing.role === role ? editing.rolePrompt : undefined })} />)}</View>
    <Text style={common.label}>{label("电脑")}</Text>
    <View style={common.row}>{devices.map((device) => <Action key={device.id} label={device.name} selected={editing.deviceId === device.id}
      onPress={() => edit({ deviceId: device.id, agent: "", model: "", reasoningEffort: "" })} />)}</View>
    {!!agents.length && <Text style={common.label}>{label("执行 Agent")}</Text>}
    {!!agents.length && <View style={common.row}>{agents.map((id) => <Action key={id} label={agentLabel(id)} selected={agent === id}
      onPress={() => edit({ agent: id, model: "", reasoningEffort: "" })} />)}</View>}
    {agent && <>
      <Text style={common.label}>{label("模型与思考级别")}</Text>
      <WorkflowModelPicker key={editing.deviceId + agent} models={catalog[editing.deviceId]?.[agent]} value={editing}
        inherit={label("沿用项目默认")} change={(value) => edit({ model: value?.model, reasoningEffort: value?.reasoningEffort })} />
      <Action kind="quiet" label={label("刷新模型")} onPress={refresh} />
    </>}
    <Field label={label("专长")} maxLength={100} value={editing.specialty ?? ""} onChangeText={(specialty) => edit({ specialty })} />
    <Field label={label("Skill 名称")} maxLength={160} value={editing.skills ?? ""} onChangeText={(skills) => edit({ skills })} />
    {personal && <Text style={common.muted}>{label("填写电脑上的 Skill 目录名，多个用逗号分隔。未安装或未授权时不会启动此 Bot。")}</Text>}
    <Field label={label("角色指令")} multiline maxLength={500} value={editing.rolePrompt ?? label(defaults[editing.role])} onChangeText={(rolePrompt) => edit({ rolePrompt })} />
    <Action label={label("恢复默认指令")} kind="quiet" onPress={() => edit({ rolePrompt: label(defaults[editing.role]) })} />
    <Field label={label("补充指令")} multiline maxLength={650} value={editing.instructions ?? ""} onChangeText={(instructions) => edit({ instructions })} />
    <Field label={label("Bot 记忆（可选）")} multiline maxLength={950} value={editing.memory ?? ""} onChangeText={memory => edit({ memory })} />
    <Text style={common.muted}>{label("只保存你填写的长期约定。使用此 Bot 的任务都会收到这些内容，请勿填写密钥。")}</Text>
    {removing && <Notice message={label("删除这个 Bot？")} danger />}
    <View style={common.row}>
      <Action label={label("取消")} kind="quiet" onPress={() => { setEditing(undefined); setRemoving(false); setError(""); }} disabled={busy} />
      {removing ? <Action label={label("删除")} kind="danger" disabled={busy} onPress={() => void save(true)} /> : <>
        {bots.some((bot) => bot.id === editing.id) && <Action label={label("删除")} kind="quiet" disabled={busy} onPress={() => setRemoving(true)} />}
        <Action label={label("保存")} kind="primary" disabled={busy || !device || !agent || !editing.name.trim()} onPress={() => void save(false)} />
      </>}
    </View>
    {!!error && <Notice message={error} danger />}
  </>;
}

export function WorkflowDetail({ api, id, active, onExpired, close, open, openAcceptance }: {
  api: API; id: string; active: boolean; onExpired: () => void; close: () => void; open: (session: string) => void;
  openAcceptance: () => void;
}) {
  const [run, setRun] = useState<WorkflowRun>();
  const [error, setError] = useState("");
  const expire = useRef(onExpired);
  expire.current = onExpired;
  useEffect(() => {
    if (!active) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      try {
        const data = await api.workflow(id, request.signal);
        if (!request.signal.aborted) { setRun(data); setError(""); }
      } catch (error) {
        if (request.signal.aborted) return;
        if (error instanceof APIError && error.status === 401) { expire.current(); return; }
        setError(label(errorMessage(error)));
      }
      if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 1100);
    };
    void refresh();
    return () => { request.abort(); clearTimeout(timer); };
  }, [api, id, active]);
  const settled = run && !["queued", "running"].includes(run.status);
  return <ScrollView style={styles.scroll} contentContainerStyle={styles.detail}>
    <View style={common.row}>
      <Action label={label("返回会话")} kind="quiet" onPress={close} />
      {run && <Status state={run.status} />}
    </View>
    {!!error && <Notice message={error} danger />}
    {!run && !error && <Notice message={label("正在加载…")} />}
    {run && <>
      {run.peerSyncPending && <Notice message={label("workflow_peer_offline")} />}
      <Text accessibilityRole="header" style={common.section}>{run.prompt}</Text>
      <Text style={common.muted}>{label("模块")} {run.module ?? label("整个仓库")} · {label("基线")} {run.baseRef}</Text>
      {!!run.round && <Text style={common.muted}>{label("第 {p0} 轮", { p0: run.round })}</Text>}
      {!!run.next && <Action label={label("查看修订工作流")} onPress={() => open("w-" + run.next)} />}
      {!!run.revisionOf && <View style={common.row}>
        <Action label={label("查看原工作流")} kind="quiet" onPress={() => open(`w-${run.revisionOf}`)} />
      </View>}
      {run.candidate && <View style={common.card}>
        <Text style={common.label}>{label("候选提交")}</Text>
        <Text selectable style={common.code}>{run.candidate}</Text>
      </View>}
      {run.acceptance && <View style={common.card}>
        {run.acceptance.decision ? <WorkflowAcceptanceResult result={run.acceptance} open={open} /> : <View style={common.row}>
          <Chip tone="warn">{label("工作流待验收")}</Chip>
          <Action label={label("查看验收")} onPress={openAcceptance} />
        </View>}
      </View>}
      {run.steps.map((step) => <WorkflowStepCard key={step.taskId} step={step} showProgress={!settled} open={() => open(step.sessionId)} />)}
      {settled && <View style={common.card}>
        <Text accessibilityRole="header" style={common.label}>{label("汇总")}</Text>
        {run.steps.map((step) => <View key={step.taskId} style={common.block}>
          <View style={common.row}>
            <Text style={common.text}>{label(roleLabels[step.role])} · {step.bot}</Text>
            <Status state={step.status} />
          </View>
          {!!step.preview && <Text style={common.muted}>{step.preview}</Text>}
        </View>)}
      </View>}
    </>}
  </ScrollView>;
}

function Status({ state }: { state: string }) {
  return <Chip tone={state === "completed" ? "good" : state === "failed" ? "error" : state === "unknown" ? "warn" : state === "running" ? "info" : "neutral"}>
    {label(statusLabels[state] ?? state)}
  </Chip>;
}

function WorkflowStepCard({ step, open, showProgress }: { step: WorkflowStep; open: () => void; showProgress: boolean }) {
  const [expanded, expand] = useState(false);
  const system = step.role === "prepare" || step.role === "integrate";
  return <View style={common.card}>
    <View style={common.row}>
      <Text accessibilityRole="header" style={common.label}>{label(roleLabels[step.role])} · {step.bot}</Text>
      <Status state={step.status} />
      {!step.online && ["queued", "dispatching", "claimed", "running"].includes(step.status) &&
        <Chip tone="warn">{label("等待电脑连线")}</Chip>}
    </View>
    <Text style={common.muted}>{step.device} · {system ? "Git" : agentLabel(step.agent)} · {step.project}{step.repository ? ` / ${step.repository}` : ""}</Text>
    {!!step.model && <Text style={common.muted}>{modelText(step)}</Text>}
    {!!step.started && !!step.updated && <Text style={common.muted}>{Math.max(0, ((step.status === "running" ? Date.now() : step.updated) - step.started) / 1000).toFixed(1)} s</Text>}
    {!system && !!step.prompt && <>
      <Action compact kind="quiet" label={label("任务指令")} onPress={() => expand(!expanded)} />
      {expanded && <Text selectable style={common.text}>{step.prompt}</Text>}
    </>}
    {step.checkedCommit && <Text selectable style={common.code}>{label("已核对提交")} {step.checkedCommit}</Text>}
    {!!step.detail && <Notice message={label(step.detail)} danger={step.status === "failed"} />}
    {showProgress && !!step.preview && <Text style={common.text} numberOfLines={4}>{step.preview}</Text>}
    {!system && step.status !== "pending" && step.status !== "skipped" && <View style={common.row}>
      <Action label={label("打开步骤会话")} onPress={open} />
    </View>}
  </View>;
}

const styles = StyleSheet.create({
  scroll: { flex: 1, backgroundColor: colors.bg },
  detail: { padding: 16, paddingBottom: 28, gap: 12 },
});
