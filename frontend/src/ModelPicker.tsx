import React, { useEffect, useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";

import type { API, CodexModel, WorkflowModel } from "./api";
import { label } from "./i18n";
import { Action, colors, common, Dialog, Notice } from "./ui";

const effortLabels = new Map([
  ["none", "关闭思考"], ["minimal", "极低"], ["low", "低"], ["medium", "中"],
  ["high", "高"], ["xhigh", "很高"], ["max", "最高"], ["ultra", "Ultra"],
]);

export function reasoningLabel(effort: string) {
  return label(effortLabels.get(effort) ?? effort);
}

export function ModelPickerButton({ name, effort, compact, disabled, open }: {
  name?: string; effort?: string; compact?: boolean; disabled: boolean; open: () => void;
}) {
  const model = name ?? label(compact ? "模型" : "沿用会话模型");
  const level = effort ? reasoningLabel(effort) : compact || !name ? "" : label("沿用会话级别");
  return <Pressable testID="composer-model" accessibilityRole="button" accessibilityLabel={level ? `${model} · ${level}` : model}
    accessibilityState={{ disabled }} disabled={disabled} onPress={open}
    style={({ pressed }) => [styles.trigger, compact ? styles.compact : styles.desktop, (pressed || disabled) && styles.inactive]}>
    <View style={[styles.triggerText, !compact && styles.inline]}>
      <Text numberOfLines={1} style={[styles.modelName, !compact && { flexShrink: 1, fontSize: 13 }]}>{model}</Text>
      {!!level && <Text numberOfLines={1} style={styles.level}>{level}</Text>}
    </View>
    <Text style={common.muted}>▾</Text>
  </Pressable>;
}

export function TaskModelPicker({ api, space, device, agent, value, close, apply }: {
  api: API; space: string; device: string; agent: string; value?: WorkflowModel;
  close: () => void; apply: (selection?: WorkflowModel) => void;
}) {
  const [models, setModels] = useState<CodexModel[]>([]);
  const [load, setLoad] = useState<"loading" | "ready" | "error">("loading");
  const [revision, refresh] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setLoad("loading");
    setModels([]);
    void api.workflowModels(space, controller.signal).then((catalog) => {
      if (controller.signal.aborted) return;
      setModels(catalog[device]?.[agent] ?? []);
      setLoad("ready");
    }).catch(() => { if (!controller.signal.aborted) setLoad("error"); });
    return () => controller.abort();
  }, [api, space, device, agent, revision]);

  return <ModelPicker task models={models} initialModel={value?.model ?? ""} initialEffort={value?.reasoningEffort}
    hasImage={false} steering={false} load={load} emptyMessage={label("暂无模型，请检查 Worker 和 Agent 后刷新")}
    refresh={() => refresh((n) => n + 1)} close={close}
    apply={(model, reasoningEffort) => apply(model ? { model, reasoningEffort } : undefined)} />;
}

export function ModelPicker({ task, models, initialModel, initialEffort, hasImage, steering, load, emptyMessage, problem, close, refresh, apply }: {
  task?: boolean; models: CodexModel[]; initialModel: string; initialEffort?: string; hasImage: boolean; steering: boolean;
  load: "loading" | "ready" | "error"; emptyMessage: string; problem?: string; refresh: () => void;
  close: () => void; apply: (model: string, effort?: string) => void;
}) {
  const [model, setModel] = useState(initialModel);
  const [effort, setEffort] = useState(initialEffort ?? "");
  const selected = models.find((item) => item.id === model);
  const options = selected?.reasoningEfforts ?? [];
  const effective = effort || selected?.defaultReasoningEffort || "";
  const unsupportedEffort = !!selected && !!effective && !options.includes(effective);
  const unavailable = !!model && (!selected || (hasImage && !selected.images) || unsupportedEffort);

  return <Dialog title={label("模型与思考级别")} close={close}
    footer={<View style={[common.row, styles.footer]}>
      <Action label={label("应用设置")} kind="primary" disabled={unavailable} onPress={() => apply(model, effective || undefined)} />
    </View>}>
    {!task && <Text style={common.muted}>{label(steering ? "当前插话沿用本回合的模型。这里的设置用于下一回合。" : "用于这条会话的下一回合")}</Text>}
    <View style={styles.toolbar}>
      <Text style={common.label}>{label("模型")}</Text>
      <Action label={label("刷新")} kind="quiet" compact disabled={load === "loading"} onPress={refresh} />
    </View>
    {load === "error" && <Notice message={label("读取模型失败，请刷新重试。")} danger />}
    {!!problem && <Notice message={label(problem)} danger />}
    {!!model && !selected && !!models.length && <Notice message={label(task ? "workflow_model_unavailable" : "请为这条消息选择可用的模型")} danger />}
    {unsupportedEffort && <Notice message={label("所选模型暂不支持这个思考级别")} danger />}
    {hasImage && models.some((item) => !item.images) && <Text style={common.muted}>{label("这条消息有图片，请选择支持图片的模型。")}</Text>}
    <View accessibilityRole="radiogroup" style={styles.choices}>
      <ModelRow name={label(task ? "Agent 默认" : "沿用会话模型")} selected={!model} choose={() => { setModel(""); setEffort(""); }} />
      {models.map((item) => <ModelRow key={item.id} name={item.name} selected={item.id === model}
        hint={!task && !item.images ? label("仅文本") : undefined} disabled={hasImage && !item.images}
        choose={() => { setModel(item.id); setEffort(item.id === model ? effort : ""); }} />)}
    </View>
    {!models.length && load !== "error" && <Text accessibilityLiveRegion="polite" style={common.muted}>
      {load === "loading" ? label("正在读取模型…") : emptyMessage}
    </Text>}
    {!!model && !!selected && (!task || options.length > 0) && <View style={styles.effortSection}>
      <Text style={common.label}>{label("思考级别")}</Text>
      {options.length ? <View accessibilityRole="radiogroup" style={common.row}>
        {!selected.defaultReasoningEffort && <Action label={label(task ? "Agent 默认" : "沿用会话级别")} role="radio" selected={!effective} onPress={() => setEffort("")} />}
        {options.map((level) => <Action key={level} role="radio" selected={effective === level} onPress={() => setEffort(level)}
          label={level === selected.defaultReasoningEffort ? label("{p0}（默认）", { p0: reasoningLabel(level) }) : reasoningLabel(level)} />)}
      </View> : <Text style={common.muted}>{label("本机未提供可选思考级别")}</Text>}
    </View>}
  </Dialog>;
}

function ModelRow({ name, hint, selected, disabled, choose }: { name: string; hint?: string; selected: boolean; disabled?: boolean; choose: () => void }) {
  return <Pressable accessibilityRole="radio" accessibilityLabel={name} aria-checked={selected}
    accessibilityState={{ checked: selected, disabled }} disabled={disabled} onPress={choose}
    style={({ pressed }) => [common.row, styles.row, selected && styles.selected, (pressed || disabled) && styles.inactive]}>
    <Text numberOfLines={2} style={[common.label, styles.rowName]}>{name}</Text>
    {!!hint && <Text style={common.muted}>{hint}</Text>}
    {selected && <Text style={styles.check}>✓</Text>}
  </Pressable>;
}

const styles = StyleSheet.create({
  trigger: { flexDirection: "row", alignItems: "center", gap: 5, minHeight: 44, paddingHorizontal: 10,
    borderWidth: 1, borderColor: colors.line, borderRadius: 10, backgroundColor: colors.raised, maxWidth: 220 },
  desktop: { minHeight: 32, flexShrink: 1, borderWidth: 0, backgroundColor: "transparent", paddingHorizontal: 6 },
  inline: { flexDirection: "row", alignItems: "center", gap: 6 },
  compact: { maxWidth: 90, paddingHorizontal: 6, gap: 3 },
  triggerText: { flexShrink: 1, minWidth: 0 },
  modelName: { ...common.label, lineHeight: 18 },
  level: { color: colors.accent, fontSize: 12, fontWeight: "600", lineHeight: 16 },
  inactive: { opacity: 0.55 },
  choices: { gap: 4 },
  toolbar: { ...common.row, justifyContent: "space-between" },
  row: { flexWrap: "nowrap", minHeight: 44, paddingHorizontal: 10, paddingVertical: 6, borderWidth: 1,
    borderColor: colors.line, borderRadius: 8 },
  rowName: { flex: 1, minWidth: 0 },
  selected: { backgroundColor: colors.greenWash, borderColor: colors.accent },
  check: { color: colors.accent, fontWeight: "700" },
  effortSection: { borderTopWidth: 1, borderColor: colors.line, paddingTop: 10, gap: 7 },
  footer: { justifyContent: "flex-end" },
});
