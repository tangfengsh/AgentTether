import React, { useEffect, useRef, useState } from "react";
import { Pressable, StyleSheet, Text, useWindowDimensions, View } from "react-native";
import { type API, type SkillAction, type SkillPage, errorMessage } from "./api";
import { common, colors, Action, Field, Dialog, Notice, Chip } from "./ui";
import AttachmentPicker from "./AttachmentPicker";
import type { DraftFile } from "./attachmentTypes";
import { boundedRequest, editSource, enabledWorkers, latestRevision, skillNames } from "./skillCenter";
import SkillAssignments from "./SkillAssignments";
import SkillDevices from "./SkillDevices";
import SkillHistory from "./SkillHistory";

const panels = ["Worker 管理", "共享技能库", "版本历史"] as const;
type Panel = typeof panels[number] | "分配管理";
type Editor = { name: string; base: number; text: string; path?: string; zip?: string; editing: boolean };
type Confirmation = { title: string; summary: string; command: SkillAction; submit: string; success: string };

function base64(bytes: Uint8Array) {
  let data = "";
  for (let i = 0; i < bytes.length; i += 8192) data += String.fromCharCode(...bytes.subarray(i, i + 8192));
  return btoa(data);
}

export default function Skills({ api, close }: { api: API; close: () => void }) {
  const [page, setPage] = useState<SkillPage>();
  const [panel, setPanel] = useState<Panel>("Worker 管理");
  const [selected, select] = useState("");
  const [expanded, expand] = useState("");
  const [search, setSearch] = useState("");
  const [editor, edit] = useState<Editor>();
  const [confirmation, ask] = useState<Confirmation>();
  const [tick, refresh] = useState(0);
  const [loadError, showLoadError] = useState("");
  const [error, showError] = useState("");
  const [message, notify] = useState("");
  const [busy, wait] = useState(false);
  const cursor = useRef(0);
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);
  const narrow = useWindowDimensions().width < 530;
  const latest = page ? latestRevision(page) : 0;
  const syncing = latest < cursor.current;
  const names = page ? skillNames(page) : [];

  useEffect(() => {
    if (busy) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const result = await boundedRequest(signal => api.skills(0, signal), abort.signal);
        if (abort.signal.aborted) return;
        if (!result.history || !result.devices) throw new Error("当前 Hub 尚未升级到技能中心。");
        setPage(result);
        showLoadError("");
      } catch (e) {
        if (!abort.signal.aborted) showLoadError(errorMessage(e));
      }
      if (!abort.signal.aborted) timer = setTimeout(load, 5000);
    }
    void load();
    return () => { abort.abort(); clearTimeout(timer); };
  }, [api, tick, busy]);

  function open(tab: Panel, name = "") {
    setPanel(tab); select(name); showError(""); notify(""); expand("");
  }
  function assign(name: string) { open("分配管理", name); }
  // The Hub acknowledges queuing before the Worker has seen the request.
  // Wait for this exact receipt, including when the phone uses the standby.
  async function receipt(id: string, device: string) {
    const controller = new AbortController();
    pending.current = controller;
    const deadline = Date.now() + 70_000;
    while (Date.now() < deadline) {
      await new Promise(resolve => setTimeout(resolve, 1200));
      if (controller.signal.aborted) return;
      const data = await boundedRequest(signal => api.skills(0, signal), controller.signal);
      const status = data.reports[device];
      setPage(data);
      if (status?.Ack !== id) continue;
      if (status.SetupError) throw new Error(status.SetupError);
      return;
    }
    throw new Error("尚未收到这台 Worker 的回执，请刷新核对目录和分配后再操作。");
  }
  async function run(command: SkillAction, success: string) {
    if (busy || syncing) return false;
    wait(true); showError(""); notify("");
    try {
      const result = await boundedRequest(signal => api.manageSkills({ Base: latest, ...command }, signal), undefined, 45_000);
      if (result?.revision) cursor.current = result.revision;
      if (result?.ID && command.Device && ["compare", "confirm", "dismiss"].includes(command.Action)) {
        await receipt(result.ID, command.Device);
      }
      notify(success);
      refresh(i => i + 1);
      return true;
    } catch (e) {
      showError(errorMessage(e));
      refresh(i => i + 1);
      return false;
    } finally { wait(false); }
  }
  async function read(name: string, path: string, revision = latest) {
    wait(true); showError("");
    try {
      const text = await boundedRequest(signal => api.skillFile(revision, path, signal));
      edit({ name, text, path, base: revision, editing: false });
    } catch (e) { showError(errorMessage(e)); }
    finally { wait(false); }
  }
  async function upload(files: DraftFile[]) {
    showError("");
    const f = files[0];
    if (!f || files.length !== 1 || !/\.(md|zip)$/i.test(f.name) || f.size > 16 * 1024 * 1024) {
      showError("选择一个 Markdown 文件或单个 Skill 的 ZIP，最大 16 MB。"); return;
    }
    wait(true);
    try {
      const body = await f.body();
      const bytes = new Uint8Array(body instanceof ArrayBuffer ? body : await (body as Blob).arrayBuffer());
      const name = f.name.replace(/\.(md|zip)$/i, "");
      if (/\.zip$/i.test(f.name)) edit({ name, base: latest, zip: base64(bytes), text: "", editing: true });
      else edit({ name: /^skill$/i.test(name) ? "" : name, base: latest, text: new TextDecoder("utf-8", { fatal: true }).decode(bytes), editing: true });
    } catch { showError("无法读取所选文件，请检查文件格式。"); }
    finally { wait(false); }
  }
  async function save() {
    if (!editor) return;
    const name = editor.name.trim();
    const command: SkillAction = { Base: editor.base, Name: name, Action: editor.zip ? "archive" : editor.path ? "edit" : "create",
      Text: editor.text, Path: editor.path, Archive: editor.zip };
    if (await run(command, "已发布 " + name + "。可在分配管理中选择电脑和 Agent。")) {
      edit(undefined); setSearch(""); expand(name);
    }
  }

  const controls = page && { api, page, busy: busy || syncing, problem: error, run, assign };
  const active = panel === "分配管理" ? "共享技能库" : panel;
  const warning = !!error && <Notice danger message={error} />;
  const visible = names.filter(name => Object.keys(page?.files ?? {}).some(path => path.startsWith(name + "/") && path.toLowerCase().includes(search.trim().toLowerCase())));
  return <Dialog title="技能中心" maxWidth={860} close={close} bodyKey={panel + selected}>
    <View style={styles.tabs} accessibilityRole="tablist">
      {panels.map((key, i) => <Pressable key={key} accessibilityRole="tab" accessibilityLabel={key}
        accessibilityState={{ selected: active === key }} aria-selected={active === key} style={[styles.tab, active === key && styles.active]}
        onPress={() => { if (panel !== key) open(key); }}>
        <Text style={[common.label, { color: active === key ? colors.accent : colors.subtle }]}>{narrow ? ["Worker", "技能库", "历史"][i] : key}</Text>
      </Pressable>)}
    </View>
    <View style={[common.row, { justifyContent: "space-between" }]}>
      <View style={[common.row, { flex: 1 }]}>
        {page ? <>
          <Text style={common.label}>{names.length} 个 Skill · {enabledWorkers(page).length} 台已启用</Text>
          <Chip tone={syncing ? "warn" : "info"}>{syncing ? "等待主备同步" : "跨空间共享"}</Chip>
        </> : <Text style={common.muted}>{loadError ? "未能读取技能库" : "正在读取技能库…"}</Text>}
      </View>
      <Action compact label={loadError ? "重试" : "刷新"} onPress={() => refresh(i => i + 1)} />
    </View>
    {!!loadError && <Notice danger message={loadError} />}
    {!!message && <Notice message={message} />}
    {!editor && !confirmation && warning}
    {page && controls && panel === "共享技能库" && <>
      <Field label="搜索技能或文件" value={search} placeholder="名称或文件路径" onChangeText={setSearch} autoCapitalize="none" autoCorrect={false} />
      <View style={common.row}>
        <Action label="新建 Skill" kind="primary" disabled={controls.busy} onPress={() => { showError(""); edit({ name: "", text: "", base: latest, editing: true }); }} />
        <Action label="批量分配" disabled={!names.length} onPress={() => assign("")} />
        <AttachmentPicker disabled={controls.busy} onPick={upload} onError={showError} onSend={() => {}}>
          {pick => <Action label="上传文件" disabled={controls.busy} onPress={pick} />}
        </AttachmentPicker>
      </View>
      {!visible.length && <Notice message={search ? "没有匹配的技能或文件。" : "在 Worker 管理里对比目录并选择上传，也可以在这里创建或上传 Skill。"} />}
      {visible.map(name => {
        const paths = Object.keys(page.files).filter(path => path.startsWith(name + "/")).sort();
        const history = page.history[name]!;
        const targets = page.targets[name] ?? [];
        const count = new Set(targets.map(t => t.device)).size;
        return <View key={name} style={common.card} testID={"skill-" + name}>
          <View style={common.row}>
            <Text style={[common.label, styles.name]}>{name}</Text>
            <Chip tone="info">v{history.length}</Chip>
            <Chip tone={count ? "good" : "neutral"}>{count ? count + " 台电脑" : "未分配"}</Chip>
          </View>
          <Text style={common.muted}>{paths.length} 个文件 · {editSource(page, history[history.length - 1]!)}</Text>
          <View style={common.row}>
            <Action compact label="查看" disabled={busy} onPress={() => read(name, name + "/SKILL.md")} />
            <Action compact label="分配" onPress={() => assign(name)} />
            <Action compact label="历史" onPress={() => open("版本历史", name)} />
            <Action compact kind="quiet" label={expanded === name ? "收起" : "更多"} onPress={() => expand(expanded === name ? "" : name)} />
          </View>
          {expanded === name && <>
            {paths.map(path => <Pressable accessibilityRole="button" key={path} onPress={() => read(name, path)} disabled={busy} style={styles.path}>
              <Text style={common.code}>{path.slice(name.length + 1)}</Text>
            </Pressable>)}
            <Action label="从技能库移除" kind="danger" disabled={controls.busy} onPress={() => ask({
              title: "移除 Skill", summary: "停止向 " + count + " 台电脑分发 " + name + "，保留历史版本与本机原有文件和入口。",
              command: { Action: "delete", Name: name, Base: latest }, submit: "确认移除", success: "已停止分发 " + name,
            })} />
          </>}
        </View>;
      })}
    </>}
    {controls && panel === "分配管理" && <>
      <View style={common.row}><Action label="返回共享技能库" kind="quiet" onPress={() => open("共享技能库")} /></View>
      <SkillAssignments {...controls} initial={selected} devices={() => open("Worker 管理")} />
    </>}
    {controls && panel === "Worker 管理" && <SkillDevices {...controls} />}
    {controls && panel === "版本历史" && <SkillHistory {...controls} initial={selected} />}
    {editor && <Dialog title={editor.path ? editor.editing ? "编辑文件" : "查看文件" : editor.zip ? "上传 Skill" : "新建 Skill"}
      maxWidth={800} close={() => { edit(undefined); showError(""); }} footer={editor.editing
        ? <Action kind="primary" disabled={busy || syncing || !editor.name.trim() || (!editor.zip && !editor.text && !editor.path)}
          label={busy ? "正在发布…" : editor.zip && names.includes(editor.name.trim()) ? "发布替换版本" : "发布版本"} onPress={save} />
        : <Action kind="primary" disabled={busy} label="编辑文件" onPress={() => edit({ ...editor, editing: true })} />}>
      {warning}
      {editor.path ? <Text selectable style={common.label}>{editor.path}</Text> :
        <Field label="Skill 名称" placeholder="例如 project-review" autoCapitalize="none" autoCorrect={false} value={editor.name} onChangeText={name => edit({ ...editor, name })} />}
      {editor.zip ? <Notice message={names.includes(editor.name.trim()) ? "将用 ZIP 中的完整文件替换当前版本，保留历史版本并更新已分配的电脑。" : "ZIP 中应包含一个完整 Skill，根目录或单个文件夹下需有 SKILL.md。"} /> :
        editor.editing ? <Field label={editor.path ? "文件内容" : "SKILL.md"} multiline value={editor.text} autoCorrect={false} autoCapitalize="none"
          style={[common.code, { minHeight: 230 }]} onChangeText={text => edit({ ...editor, text })} /> :
          <Text selectable style={common.code}>{editor.text || "空文件"}</Text>}
    </Dialog>}
    {confirmation && <Dialog title={confirmation.title} close={() => { ask(undefined); showError(""); }}>
      <Text style={common.text}>{confirmation.summary}</Text>{warning}
      <Action label={confirmation.submit} kind="danger" disabled={busy || syncing} onPress={async () => { if (await run(confirmation.command, confirmation.success)) ask(undefined); }} />
    </Dialog>}
  </Dialog>;
}

const styles = StyleSheet.create({
  tabs: { flexDirection: "row", backgroundColor: colors.raised, borderRadius: 12, padding: 3, gap: 2 },
  tab: { flex: 1, minHeight: 44, justifyContent: "center", alignItems: "center", borderRadius: 10, borderWidth: 1, borderColor: "transparent" },
  active: { backgroundColor: colors.panel, borderColor: colors.line },
  name: { flexGrow: 1, flexShrink: 1, fontSize: 16 },
  path: { minHeight: 44, justifyContent: "center", borderTopWidth: 1, borderTopColor: colors.line },
});
