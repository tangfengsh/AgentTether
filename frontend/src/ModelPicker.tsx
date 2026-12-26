import React, { useEffect, useState } from "react";
import { ActivityIndicator, Keyboard, Pressable, StyleSheet, Text, TextInput, useWindowDimensions, View } from "react-native";

import type { API, CodexModel, WorkflowModel } from "./api";
import { label } from "./i18n";
import { ModelIcon, PickerIcon } from "./ModelIcon";
import { ReasoningLevels, reasoningLabel } from "./ReasoningLevels";
import { colors, common, Dialog, Notice } from "./ui";

const rowHeight = 46;
const rowGap = 2;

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

function RefreshButton({ refresh, loading }: { refresh: () => void; loading?: boolean }) {
  return <Pressable accessibilityRole="button" accessibilityLabel={label("刷新")}
    disabled={loading} accessibilityState={{ disabled: loading, busy: loading }} onPress={refresh}
    style={({ pressed }) => [styles.iconButton, pressed && styles.inactive]}>
    {loading ? <ActivityIndicator size="small" color={colors.accent} /> : <PickerIcon name="refresh" size={19} />}
  </Pressable>;
}

export function ModelSearch({ query, change, refresh, loading }: {
  query: string; change: (text: string) => void; refresh?: () => void; loading?: boolean;
}) {
  const [focused, setFocused] = useState(false);
  return <View testID="model-search" style={[styles.search, focused && styles.focused]}>
    <PickerIcon name="search" size={19} />
    <TextInput value={query} onChangeText={change} placeholder={label("搜索模型")} accessibilityLabel={label("搜索模型")}
      autoCapitalize="none" autoCorrect={false} returnKeyType="search" placeholderTextColor={colors.subtle}
      onFocus={() => setFocused(true)} onBlur={() => setFocused(false)}
      selectionColor={colors.accent} style={styles.searchInput} />
    {!!query && <Pressable accessibilityLabel={label("清空搜索")} accessibilityRole="button" onPress={() => change("")}
      style={({ pressed }) => [styles.iconButton, pressed && styles.inactive]}><PickerIcon name="close" /></Pressable>}
    {refresh && <>
      <View style={styles.searchDivider} />
      <RefreshButton refresh={refresh} loading={loading} />
    </>}
  </View>;
}

export function filterModels(models: CodexModel[], query: string) {
  const search = query.trim().toLowerCase();
  return search ? models.filter((item) => (item.name + " " + item.id).toLowerCase().includes(search)) : models;
}

export function ModelPicker({ task, models, initialModel, initialEffort, inherited, hasImage, steering, load, emptyMessage, problem, close, refresh, apply }: {
  task?: boolean; models: CodexModel[]; initialModel: string; initialEffort?: string; inherited?: Partial<WorkflowModel>; hasImage: boolean; steering: boolean;
  load: "loading" | "ready" | "error"; emptyMessage: string; problem?: string; refresh: () => void;
  close: () => void; apply: (model: string, effort?: string) => void;
}) {
  const { width, height } = useWindowDimensions();
  const [model, setModel] = useState(initialModel);
  const [promoted, setPromoted] = useState(initialModel);
  const [effort, setEffort] = useState(initialEffort ?? "");
  const [query, setQuery] = useState("");
  const inherit = label(task ? "Agent 默认" : "沿用会话模型");
  // An inherited setting is only a preview. Applying without an explicit choice must keep it inherited.
  const fallback = task ? models.find((item) => item.default)?.id : inherited?.model;
  const selected = models.find((item) => item.id === (model || fallback));
  const options = selected?.reasoningEfforts ?? [];
  const effective = (model ? effort : inherited?.reasoningEffort) || selected?.defaultReasoningEffort || "";
  const unsupportedEffort = !!model && !!selected && !!effective && !options.includes(effective);
  const unavailable = !!model && (!selected || (hasImage && !selected.images) || unsupportedEffort);
  const matching = filterModels(models, query);
  // Keep a search result in view when clearing the filter. Don't move rows while browsing.
  const first = matching.find((item) => item.id === (promoted || fallback));
  const rows = first ? [first, ...matching.filter((item) => item !== first)] : matching;

  function choose(item?: CodexModel) {
    Keyboard.dismiss();
    if (query && item) setPromoted(item.id);
    setQuery("");
    setModel(item?.id ?? "");
    setEffort(item?.reasoningEfforts?.includes(effort) ? effort : "");
  }

  const levels = !!selected && (!hasImage || selected.images) && (options.length ?
    <ReasoningLevels key={selected.id} model={selected} value={effective} inherit={task ? inherit : label("沿用会话级别")}
      choose={(level) => { Keyboard.dismiss(); setModel(selected.id); setEffort(level); }} /> :
    !task && !!model && <Text style={common.muted}>{label("本机未提供可选思考级别")}</Text>);
  // Leave the search box mounted as the keyboard changes the available height.
  const pin = height >= 500;
  const searchable = models.length > 5 || !!query;
  const toolbar = (searchable || (pin && levels)) && <View style={styles.toolbar}>
    {pin && levels}
    {searchable && <ModelSearch query={query} change={setQuery} refresh={refresh} loading={load === "loading"} />}
  </View>;
  return <Dialog title={label("选择模型")} close={close} bottom={width < 600} maxWidth={480}
    panelStyle={[styles.panel, height >= 620 && styles.tall, width < 360 && styles.narrow]}
    headerActions={<View style={styles.headerActions}>
      {!searchable && <RefreshButton refresh={refresh} loading={load === "loading"} />}
      <Pressable accessibilityRole="button" accessibilityLabel={label("关闭")} onPress={close}
        style={({ pressed }) => [styles.iconButton, pressed && styles.inactive]}>
        <View style={styles.closeCircle}><PickerIcon name="close" size={19} color={colors.text} /></View>
      </Pressable>
    </View>}
    toolbar={toolbar} bodyKey={pin ? query : model + ":" + query}
    bodyHeight={searchable ? Math.min(models.length + 1, 10) * (rowHeight + rowGap) - rowGap : undefined}
    footer={<View style={styles.footer}>
      <View style={styles.summary} accessibilityLiveRegion="polite">
        <Text numberOfLines={1} style={styles.currentModel}>{selected?.name || model || inherit}</Text>
        {(!model && !!selected) ? <Text style={styles.hint}>{inherit}</Text> :
          !!effective && <Text style={styles.hint}>{label("思考级别")} · {reasoningLabel(effective)}</Text>}
      </View>
      <Pressable accessibilityRole="button" accessibilityLabel={label("应用设置")} disabled={unavailable}
        accessibilityState={{ disabled: unavailable }} onPress={() => apply(model, model ? effective || undefined : undefined)}
        style={({ pressed }) => [styles.apply, (pressed || unavailable) && styles.inactive]}>
        <Text style={[styles.currentModel, styles.ink]}>{label("应用设置")}</Text>
      </Pressable>
    </View>}>
    {!pin && !query && levels}
    {!task && steering && <Text style={common.muted}>{label("当前插话沿用本回合的模型。这里的设置用于下一回合。")}</Text>}
    {load === "error" && <Notice message={label("读取模型失败，请刷新重试。")} danger />}
    {!!problem && <Notice message={label(problem)} danger />}
    {!!model && !selected && !!models.length && <Notice message={label(task ? "workflow_model_unavailable" : "请为这条消息选择可用的模型")} danger />}
    {unsupportedEffort && <Notice message={label("所选模型暂不支持这个思考级别")} danger />}
    {hasImage && models.some((item) => !item.images) && <Text style={common.muted}>{label("这条消息有图片，请选择支持图片的模型。")}</Text>}
    <View accessibilityRole="radiogroup" accessibilityLabel={label("模型")} style={styles.choices} testID="model-list">
      {!query.trim() && <ModelRow name={inherit} inherited selected={!model} choose={() => choose()} />}
      {rows.map((item) => <ModelRow key={item.id} name={item.name || item.id} selected={item.id === model}
        hint={!task && !item.images ? label("仅文本") : undefined} disabled={hasImage && !item.images}
        choose={() => choose(item)} />)}
    </View>
    {!rows.length && load !== "error" && <View style={styles.empty}>
      {!!models.length && <PickerIcon name="search" size={24} />}
      <Text accessibilityLiveRegion="polite" style={common.muted}>
        {load === "loading" ? label("正在读取模型…") : models.length ? label("没有匹配的模型") : emptyMessage}
      </Text>
    </View>}
  </Dialog>;
}

function ModelRow({ name, hint, selected, disabled, inherited, choose }: {
  name: string; hint?: string; selected: boolean; disabled?: boolean; inherited?: boolean; choose: () => void;
}) {
  const [hovered, hover] = useState(false);
  return <Pressable accessibilityRole="radio" accessibilityLabel={name} aria-checked={selected}
    accessibilityState={{ checked: selected, disabled }} disabled={disabled} onPress={choose}
    onHoverIn={() => hover(true)} onHoverOut={() => hover(false)}
    style={({ pressed }) => [styles.row, hovered && !disabled && styles.hovered,
      selected && styles.selected, (pressed || disabled) && styles.inactive]}>
    <ModelIcon name={inherited ? undefined : name} selected={selected} />
    <Text numberOfLines={2} style={[styles.rowName, selected && styles.selectedName]}>{name}</Text>
    {!!hint && <Text style={styles.hint}>{hint}</Text>}
    {selected && <View style={styles.check}><PickerIcon name="check" color={colors.ink} size={15} /></View>}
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
  panel: { gap: 10, borderWidth: 0, paddingHorizontal: 18, paddingTop: 12, paddingBottom: 16, borderRadius: 24,
    boxShadow: [{ offsetX: 0, offsetY: 8, blurRadius: 36, color: colors.shadow }] },
  tall: { maxHeight: "96%" },
  narrow: { paddingHorizontal: 14, paddingBottom: 12 },
  iconButton: { height: 44, width: 44, alignItems: "center", justifyContent: "center" },
  headerActions: { flexDirection: "row", marginRight: -6 },
  closeCircle: { width: 32, height: 32, borderRadius: 16, alignItems: "center", justifyContent: "center", backgroundColor: colors.raised },
  toolbar: { gap: 12 },
  empty: { paddingVertical: 18, alignItems: "center", gap: 8 },
  hint: { ...common.muted, fontSize: 12, lineHeight: 17 },
  ink: { color: colors.ink },
  search: { flexDirection: "row", alignItems: "center", minWidth: 0, paddingLeft: 13, backgroundColor: colors.bg,
    borderRadius: 14, borderWidth: 1, borderColor: "transparent" },
  searchInput: { flex: 1, minWidth: 0, minHeight: 44, paddingHorizontal: 9, fontSize: 16, color: colors.text },
  focused: { borderColor: colors.accent, backgroundColor: colors.panel },
  searchDivider: { height: 18, width: 1, backgroundColor: colors.line },
  choices: { gap: rowGap },
  row: { flexDirection: "row", alignItems: "center", gap: 12, minHeight: rowHeight, paddingHorizontal: 10, paddingVertical: 7, borderRadius: 14 },
  rowName: { color: colors.text, fontSize: 15, lineHeight: 21, flex: 1, minWidth: 0, fontWeight: "500" },
  hovered: { backgroundColor: colors.bg },
  selected: { backgroundColor: colors.greenWash },
  selectedName: { color: colors.accent, fontWeight: "600" },
  check: { width: 20, height: 20, borderRadius: 10, backgroundColor: colors.accent, alignItems: "center", justifyContent: "center" },
  summary: { flex: 1, minWidth: 0, gap: 2 },
  currentModel: { color: colors.text, fontSize: 15, fontWeight: "600", lineHeight: 21 },
  apply: { backgroundColor: colors.accent, minHeight: 46, alignItems: "center", justifyContent: "center", paddingHorizontal: 23, borderRadius: 15 },
  footer: { ...common.row, flexWrap: "nowrap", borderTopWidth: 1, borderColor: colors.line, paddingTop: 14 },
});
