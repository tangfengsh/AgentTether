import React, { useEffect, useState } from "react";
import { Text, View } from "react-native";
import { errorMessage, type API, type CodexModel, type WorkflowBot, type WorkflowCatalog, type WorkflowLocation, type WorkflowModel, type WorkflowProfile, type WorkflowRole, type WorkflowSelection } from "./api";
import { label } from "./i18n";
import { filterModels, ModelSearch } from "./ModelPicker";
import { ReasoningLevels, reasoningLabel } from "./ReasoningLevels";
import { Action, Field, Notice, common } from "./ui";

export const roles: WorkflowRole[] = ["pm", "ba", "architect", "develop", "review", "regression", "devops", "custom"];
export const botRoles: WorkflowRole[] = ["requirements", "architect", "develop", "review", "pr-review", "regression", "devops", "coordinator", "pm", "ba", "custom"];
export const roleLabels = {
  requirements: "需求评审", "pr-review": "PR Review", coordinator: "协调",
  pm: "PM · 项目经理", ba: "BA · 业务分析师", architect: "架构师", develop: "DEV · 开发工程师",
  review: "Reviewer · 代码评审", regression: "QA · 测试工程师", devops: "DevOps · 运维工程师",
  custom: "自定义角色", prepare: "锁定基线", integrate: "整合开发成果",
};
export const prompts: Record<WorkflowRole, string> = {
  requirements: "评审需求的目标、范围、边界和验收标准，指出冲突并列出需要澄清的问题。只做评审，不改代码。",
  "pr-review": "只读评审指定 PR 的实际差异，按严重程度给出文件、行号和复现依据。无法读取时说明缺少的权限或材料。不要发布评论、批准或合并。",
  coordinator: "依据用户目标、电脑上的项目约定和 Skill 决定何时请求其他角色，核对结果并汇总。",
  pm: "明确目标、任务依赖、风险和交付顺序，列出需要确认的决策和负责人。",
  ba: "梳理业务场景、边界条件和异常流程，给出可验证的验收标准，标明未确认的假设。",
  architect: "核对项目结构和约束，给出模块边界、接口、数据兼容方案和主要风险。",
  develop: "按验收标准和个人分工实现改动。补充相关测试，执行自检，说明修改范围、验证结果和遗留风险。",
  review: "核对需求和实际变更，检查正确性、兼容性、安全和测试覆盖。按严重度列出问题、代码位置和复现依据。先运行 git rev-parse HEAD，与 Worker 指定的本轮初始提交核对，报告开头注明短哈希。返工后只在当前工作树重新验证，不切换版本、不提取旧版文件、不沿用历史结论。",
  regression: "根据验收标准验证主流程、边界、异常和受影响的已有功能。列出测试环境、步骤、预期与实际结果、证据和未覆盖项。先运行 git rev-parse HEAD，与 Worker 指定的本轮初始提交核对，报告开头注明短哈希。返工后只在当前工作树重新验证，不切换版本、不提取旧版文件、不沿用历史结论。",
  devops: "核对构建、配置、迁移和回滚条件，给出发布检查清单及风险。不要执行部署。",
  custom: "按分工完成分析，列出结论、依据和待确认项。",
};
const presets: Record<string, WorkflowRole[]> = {
  "开发交付": ["develop", "review", "regression"], "需求到交付": ["ba", "architect", "develop", "review", "regression"],
  "快速修复": ["develop", "regression"], "仅测试": ["regression"], "仅评审": ["review"],
  "需求分析": ["ba", "architect"], "发布检查": ["regression", "devops"],
};

export function modelText(value?: Partial<WorkflowModel>) {
  return [value?.model, value?.reasoningEffort && reasoningLabel(value.reasoningEffort)].filter(Boolean).join(" · ");
}

export function WorkflowModelPicker({ models = [], value, effective, inherit, change }: {
  models?: CodexModel[]; value?: Partial<WorkflowModel>; effective?: Partial<WorkflowModel>; inherit: string; change: (value?: WorkflowModel) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const selected = models.find((m) => m.id === (value ?? effective)?.model);
  const matching = filterModels(models, query);
  return <View style={common.block}>
    <View style={common.row}>
      <Action label={modelText(value) || inherit} selected={open} onPress={() => { setQuery(""); setOpen(!open); }} />
      {value?.model ? <Action kind="quiet" label={inherit} onPress={() => change()} /> : null}
    </View>
    {open && <>
      {!models.length && <Notice message={label("暂无模型，请检查 Worker 和 Agent 后刷新")} />}
      {!!selected?.reasoningEfforts?.length && <ReasoningLevels inline model={selected}
        value={(value ?? effective)?.reasoningEffort || selected.defaultReasoningEffort}
        choose={(level) => { change({ model: selected.id, reasoningEffort: level }); setOpen(false); }} />}
      {(models.length > 5 || !!query) && <ModelSearch query={query} change={setQuery} />}
      {!!models.length && !matching.length && <Notice message={label("没有匹配的模型")} />}
      <View style={common.row}>{matching.map((m) => <Action key={m.id} label={m.id} selected={selected === m}
        onPress={() => { setQuery(""); change({ model: m.id, reasoningEffort: m.defaultReasoningEffort }); if (!m.reasoningEfforts?.length) setOpen(false); }} />)}</View>
    </>}
  </View>;
}

type Override = { model?: WorkflowModel; assignment?: string };
export function effectiveModel(bot: WorkflowBot, models: CodexModel[], project?: WorkflowModel, override?: WorkflowModel) {
  const fallback = models.find((m) => m.default);
  const value = override ?? (bot.model ? bot : project) ?? (fallback && { model: fallback.id, reasoningEffort: fallback.defaultReasoningEffort });
  const model = models.find((m) => m.id === value?.model);
  const effort = value?.reasoningEffort || model?.defaultReasoningEffort;
  const source = override ? "本次任务" : bot.model ? "Bot" : project ? "项目默认" : "Agent 默认";
  const valid = !!model && (!effort || !!model.reasoningEfforts?.includes(effort));
  return { model: value?.model, reasoningEffort: effort, valid, source };
}

export function useWorkflowModels(api: API, space: string) {
  const [catalog, setCatalog] = useState<WorkflowCatalog>({});
  const [modelError, setModelError] = useState("");
  const [reloadModels, refresh] = useState(0);
  useEffect(() => {
    const ctl = new AbortController();
    setModelError("");
    void api.workflowModels(space, ctl.signal).then((data) => { if (!ctl.signal.aborted) setCatalog(data); })
      .catch((e) => { if (!ctl.signal.aborted) setModelError(errorMessage(e)); });
    return () => ctl.abort();
  }, [api, space, reloadModels]);
  return { catalog, modelError, refresh: () => refresh(n => n + 1) };
}

export function useTeam(api: API, space: string, source: WorkflowLocation | undefined, bots: WorkflowBot[], locations: Record<string, WorkflowLocation>) {
  const { catalog, modelError, refresh } = useWorkflowModels(api, space);
  const [profile, setProfile] = useState<WorkflowProfile>();
  const [changes, setChanges] = useState<Record<string, Override>>({});
  const [custom, setCustom] = useState<WorkflowRole[]>();
  const [retry, setRetry] = useState(0);
  const [loadError, setLoadError] = useState("");
  const key = JSON.stringify([space, source]);
  useEffect(() => {
    setProfile(undefined);
    setCustom(undefined);
    setChanges({});
    setLoadError("");
    if (!source) return;
    const ctl = new AbortController();
    const timer = setTimeout(() => {
      void api.workflowProfile(space, source, ctl.signal).then((p) => { if (!ctl.signal.aborted) setProfile(p); })
        .catch((e) => { if (!ctl.signal.aborted) setLoadError(errorMessage(e)); });
    }, 180);
    return () => { clearTimeout(timer); ctl.abort(); };
  }, [api, key, retry]);

  const templates = { ...presets, ...profile?.templates };
  const template = profile?.template || "开发交付";
  const stages = custom ?? (Object.hasOwn(templates, template) ? templates[template] : undefined) ?? presets["开发交付"]!;
  function options(role: WorkflowRole) {
    return bots.filter((b) => b.role === role && locations[b.deviceId])
      .sort((a, b) => Number(b.deviceId === source?.deviceId) - Number(a.deviceId === source?.deviceId));
  }
  const selected = (role: WorkflowRole) => profile?.team?.[role] ?? options(role).slice(0, 1).map((b) => b.id);
  function choose(role: WorkflowRole, ids: string[]) {
    setProfile((p) => p && ({ ...p, team: { ...p.team, [role]: ids } }));
  }
  function update(id: string, patch: Override) { setChanges((old) => ({ ...old, [id]: { ...old[id], ...patch } })); }
  function configuration(bot: WorkflowBot) {
    const models = catalog[bot.deviceId]?.[bot.agent] ?? [];
    const change = changes[bot.id];
    return { models, change, assignment: change?.assignment ?? bot.specialty ?? "",
      resolved: effectiveModel(bot, models, profile?.models?.[bot.agent], change?.model) };
  }

  const steps: WorkflowSelection[] = [];
  let stage = 0;
  let warning = "";
  const team = { ...profile?.team };
  for (const role of stages) {
    const ids = selected(role);
    team[role] = ids;
    const list = options(role).filter((b) => ids.includes(b.id));
    if (list.length !== ids.length) warning ||= "团队成员不可用，请重新选择 Bot 或映射项目";
    if (!list.length) warning ||= "请为每个阶段选择 Bot";
    const assignments = new Set<string>();
    for (const [i, bot] of list.entries()) {
      if (!i || profile?.serial?.[role]) stage++;
      const { resolved, assignment } = configuration(bot);
      if (!resolved.valid) warning ||= "请为每个 Bot 选择可用的模型和思考级别";
      if (role === "develop" && list.length > 1) {
        if (!assignment.trim() || assignments.has(assignment.trim())) warning ||= "多名开发需分别填写分工";
        assignments.add(assignment.trim());
      }
      if ((!steps.length || (role === "develop" && !i)) && bot.deviceId !== source?.deviceId) warning ||= "首个阶段和开发阶段需包含项目所在电脑的 Bot";
      steps.push({ ...locations[bot.deviceId]!, role, stage, botId: bot.id, agent: bot.agent, assignment: assignment.trim() || undefined,
        model: resolved.model, reasoningEffort: resolved.reasoningEffort });
    }
  }
  if (steps.length > 16) warning = "最多选择 16 个 Bot";
  return { profile, setProfile, stages, template, templates, custom, setCustom, catalog, team, selected, options, configuration, choose, update, steps,
    warning, loadError, modelError, retry: () => setRetry(retry + 1), refresh };
}

export function TeamEditor({ api, planner: p, names, add }: {
  api: API; planner: ReturnType<typeof useTeam>; names: Record<string, string>; add: (role: WorkflowRole) => void;
}) {
  const [advanced, toggle] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [picker, setPicker] = useState(false);
  const profile = p.profile;
  if (!profile) return p.loadError ? <>
    <Notice danger message={label(p.loadError)} /><Action label={label("重试")} onPress={p.retry} />
  </> : <Notice message={label("正在加载…")} />;
  function patch(values: Partial<WorkflowProfile>) {
    setNotice("");
    p.setProfile((prev) => prev && { ...prev, ...values });
  }
  const save = async () => {
    if (!profile || busy) return;
    const key = name.trim();
    if (p.custom && (!key || key in p.templates)) { setNotice(label("请填写新的模板名称")); return; }
    setBusy(true);
    try {
      const saved = await api.saveWorkflowProfile({ ...profile, team: p.team, template: p.custom ? key : p.template,
        templates: p.custom ? { ...profile.templates, [key]: p.custom } : profile.templates });
      p.setProfile(saved);
      p.setCustom(undefined);
      setName("");
      setNotice(label("已保存项目默认配置"));
    } catch (e) { setNotice(label(errorMessage(e))); }
    finally { setBusy(false); }
  };
  const agents = ["codex", "claude-code"];
  return <>
    <View style={common.row}>
      <Action compact label={p.custom ? label("自定义模板") : label(p.template)} selected={picker} onPress={() => setPicker(!picker)} />
      <Action compact label={label(advanced ? "收起配置" : "项目默认与模板")} selected={advanced} onPress={() => toggle(!advanced)} />
      <Action compact kind="quiet" label={label("刷新模型")} onPress={p.refresh} />
    </View>
    {!!p.modelError && <Notice danger message={label(p.modelError)} />}
    {advanced && <View style={common.card}>
      {agents.map((agent) => {
        const unique = new Map(Object.values(p.catalog).flatMap((group) => group[agent] ?? []).map((m) => [m.id, m]));
        return <View key={agent} style={common.block}>
          <Text style={common.label}>{agent === "codex" ? "Codex" : "Claude Code"} · {label("项目默认")}</Text>
          <WorkflowModelPicker models={[...unique.values()]} value={profile.models?.[agent]} inherit={label("Agent 默认")}
            change={(value) => patch({ models: { ...profile.models, [agent]: value } })} />
        </View>;
      })}
      <Field label={label("项目补充指令")} multiline maxLength={400} value={profile.instructions ?? ""} onChangeText={(instructions) => patch({ instructions })} />
      <Field label={label("项目 Skill 名称")} maxLength={160} value={profile.skills ?? ""} onChangeText={(skills) => patch({ skills })} />
      <Text style={common.label}>{label("确认缺陷后最多返工次数")}</Text>
      <View style={common.row}>{[0, 1, 2, 3].map((retries) => <Action compact key={retries} label={String(retries)}
        selected={retries === profile.retries} onPress={() => patch({ retries })} />)}</View>
      <Text style={common.label}>{label("按执行顺序选择角色")}</Text>
      <View style={common.row}>{roles.map((role) => <Action compact key={role} label={label(roleLabels[role])} selected={p.stages.includes(role)}
        onPress={() => p.setCustom(p.stages.includes(role) ? p.stages.filter((r) => r !== role) : [...p.stages, role])} />)}</View>
      {p.custom && <Field label={label("另存为模板")} value={name} maxLength={24} onChangeText={setName} />}
      <Action compact label={label("保存为项目默认团队和配置")} disabled={busy || !p.stages.length} onPress={() => void save()} />
      {!!notice && <Text style={common.muted}>{notice}</Text>}
    </View>}
    {picker && <View style={common.row}>{Object.keys(p.templates).map((key) =>
      <Action compact key={key} label={label(key)} selected={!p.custom && p.template === key}
        onPress={() => { p.setCustom(undefined); setPicker(false); patch({ template: key }); }} />)}</View>}
    <Text style={common.muted}>{p.stages.map((r) => label(roleLabels[r])).join(" → ")}</Text>
    {p.stages.map((role) => {
      const options = p.options(role);
      const ids = p.selected(role);
      const serial = !!profile.serial?.[role];
      const available = options.filter((bot) => ids.includes(bot.id));
      return <View key={role} style={common.card}>
        <View style={common.row}>
          <Text style={common.label}>{label(roleLabels[role])}</Text>
          <Action compact kind="quiet" label={options.length ? label("新增") : label("添加 Bot")} onPress={() => add(role)} />
        </View>
        <View style={common.row}>
          {options.map((bot) => <Action compact key={bot.id} selected={ids.includes(bot.id)} label={bot.name + " · " + names[bot.deviceId]}
            onPress={() => p.choose(role, ids.includes(bot.id) ? ids.filter((id) => id !== bot.id) : [...ids, bot.id])} />)}
        </View>
        {available.length !== ids.length && <Action compact label={label("移除不可用的 Bot")} onPress={() => p.choose(role, available.map((b) => b.id))} />}
        {available.length > 1 && <>
          <View style={common.row}>{[false, true].map((value) => <Action compact key={String(value)} label={label(value ? "依次执行" : "并行执行")}
            selected={serial === value} onPress={() => patch({ serial: { ...profile.serial, [role]: value } })} />)}</View>
          {!serial && <Text style={common.muted}>{label("不同电脑可并行，同一台电脑依次执行。")}</Text>}
        </>}
        {available.map((bot) => {
          const { resolved, models, change, assignment } = p.configuration(bot);
          return <View style={common.block} key={bot.id}>
            <Text style={common.muted}>{bot.name} · {bot.agent === "codex" ? "Codex" : "Claude Code"} · {label(resolved.source)}</Text>
            <WorkflowModelPicker models={models} effective={resolved} value={change?.model} inherit={change?.model ? label("恢复默认") : modelText(resolved) || label("选择模型")}
              change={(model) => p.update(bot.id, { model })} />
            {!resolved.valid && <Notice danger message={label(models.length ? "请选择可用模型和思考级别" : "暂无模型，请检查 Worker 和 Agent 后刷新")} />}
            {(available.length > 1 || advanced) && <Field label={bot.name + " · " + label("本次分工")} value={assignment} maxLength={200}
              onChangeText={(assignment) => p.update(bot.id, { assignment })} />}
          </View>;
        })}
      </View>;
    })}
    {!!p.warning && <Notice message={label(p.warning)} />}
  </>;
}
