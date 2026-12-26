import React, { useEffect, useRef, useState } from "react";
import { Platform, Text, View } from "react-native";
import { errorMessage, randomID, type API, type Session, type TimelineEvent } from "./api";
import { useLibrary } from "./Library";
import { label } from "./i18n";
import { maxMessage, mergePlanned, moveItem, projectKey, quoteMessage, type Planned, type Shortcut } from "./organizer";
import { Action, colors, common, Dialog, Field, Notice } from "./ui";

export function ShortcutDialog({
  api,
  device,
  project,
  agent,
  draft,
  insert,
  close,
  saveText,
}: {
  api: API;
  device: string;
  project: string;
  agent?: string;
  draft: string;
  insert: (text: string) => string | undefined;
  close: () => void;
  saveText?: string;
}) {
  const { data, change } = useLibrary();
  const key = projectKey(device, project);
  const [error, fail] = useState("");
  const [skills, list] = useState<string[]>([]);
  const [search, filter] = useState("");
  const [edit, set] = useState<Shortcut | undefined>(() =>
    saveText ? { name: "", id: randomID("shortcut"), text: saveText, project: key } : undefined
  );
  useEffect(() => {
    if (api.workspace || !device) return;
    const controller = new AbortController();
    api
      .skills(0, controller.signal)
      .then((page) => {
        const report = page.reports?.[device];
        if (controller.signal.aborted || !report) return;
        const available = [...(report.Local ?? []), ...(report.Installs?.filter((i) => i.Source !== "blocked") ?? [])];
        list(
          Array.from(
            new Set(
              available
                .filter(
                  (i) =>
                    !i.Error && (!i.Agent || !agent || i.Agent === agent || (i.Agent === "claude" && agent === "claude-code"))
                )
                .map((i) => i.Name)
            )
          ).sort()
        );
      })
      .catch(() => {
        /* Older Hubs and mobile-only accounts may not expose the Skill center. */
      });
    return () => controller.abort();
  }, [api, device, agent]);
  const use = (text: string) => {
    const message = insert(text);
    if (message) fail(message);
    else close();
  };
  const matches = (name: string) => name.toLowerCase().includes(search.trim().toLowerCase());
  const save = async (item: Shortcut) => {
    if (
      await change((d) => ({
        ...d,
        shortcuts: [
          ...d.shortcuts.filter((s) => s.id !== item.id),
          { ...item, name: item.name.trim(), text: item.text.trim() },
        ],
      }))
    )
      set(undefined);
  };
  return (
    <Dialog title={label("快捷指令")} close={close} bottom>
      {!!error && <Notice danger message={error} />}
      {edit ? (
        <>
          <Field label={label("指令名称")} maxLength={42} value={edit.name} onChangeText={(name) => set({ ...edit, name })} />
          <Field
            label={label("指令内容")}
            multiline
            maxLength={maxMessage}
            value={edit.text}
            onChangeText={(text) => set({ ...edit, text })}
          />
          <View style={common.row}>
            <Action selected={!edit.project} label={label("全局")} onPress={() => set({ ...edit, project: undefined })} />
            <Action selected={!!edit.project} label={label("当前项目")} onPress={() => set({ ...edit, project: key })} />
            <Action label={label("取消")} kind="quiet" onPress={() => set(undefined)} />
            <Action
              label={label("保存")}
              disabled={!edit.text.trim() || !edit.name.trim() || edit.text.length > maxMessage}
              kind="primary"
              onPress={() => void save(edit)}
            />
          </View>
        </>
      ) : (
        <>
          <Field label={label("查找指令或 Skill")} value={search} onChangeText={filter} />
          <View style={common.row}>
            {["继续执行", "汇报当前进度", "检查是否遗漏", "总结本次改动"].map(
              (text) => matches(label(text)) && <Action key={text} label={label(text)} onPress={() => use(label(text))} />
            )}
            <Action
              label={label("新建指令")}
              onPress={() => set({ id: randomID("shortcut"), name: "", text: draft, project: key })}
            />
          </View>
          {data.shortcuts
            .filter((i) => (!i.project || i.project === key) && matches(i.name))
            .map((item) => (
              <View key={item.id} style={common.card}>
                <View style={common.row}>
                  <Action label={item.name} onPress={() => use(item.text)} />
                  <Text style={common.muted}>{label(item.project ? "当前项目" : "全局")}</Text>
                  <Action label={label("编辑")} kind="quiet" onPress={() => set(item)} />
                  <Action
                    label={label("删除")}
                    kind="quiet"
                    onPress={() => void change((d) => ({ ...d, shortcuts: d.shortcuts.filter((s) => s.id !== item.id) }))}
                  />
                </View>
                <Text numberOfLines={3} style={common.muted}>
                  {item.text}
                </Text>
              </View>
            ))}
          {!!skills.length && <Text style={common.label}>{label("电脑已上报的 Skill")}</Text>}
          <View style={common.row}>
            {skills.filter(matches).map((name) => (
              <Action key={name} label={name} onPress={() => use(label("使用 {name} Skill", { name }))} />
            ))}
          </View>
        </>
      )}
    </Dialog>
  );
}

export function QuoteDialog({
  event,
  insert,
  save,
  close,
}: {
  event: TimelineEvent;
  insert: (text: string) => string | undefined;
  save: (part: string) => void;
  close: () => void;
}) {
  const [text, set] = useState(event.text ?? "");
  const [error, fail] = useState("");
  const selection = useRef({ start: 0, end: 0 });
  function selected() {
    const { start, end } = selection.current;
    return end > start ? text.slice(start, end) : text;
  }
  function quote() {
    const part = selected();
    if (!part.trim()) return;
    const result = insert(quoteMessage(event, part));
    if (result) fail(result);
    else close();
  }
  return (
    <Dialog bottom title={label("引用消息")} close={close}>
      <Text style={common.muted}>{label("选择要引用的部分，未选中时引用全部。")}</Text>
      <Field
        label={label("消息原文")}
        multiline
        style={{ maxHeight: 240 }}
        value={text}
        onChangeText={set}
        onSelectionChange={(e) => {
          selection.current = e.nativeEvent.selection;
        }}
      />
      {!!error && <Notice danger message={error} />}
      <View style={common.row}>
        <Action label={label("加入草稿")} disabled={!text.trim()} kind="primary" onPress={quote} />
        <Action label={label("存为快捷指令")} disabled={!text.trim()} onPress={() => save(selected())} />
      </View>
    </Dialog>
  );
}

export function QueueDialog({
  session,
  draft,
  clear,
  close,
  hasFiles,
  steering,
  steer,
}: {
  session: Session;
  draft: Pick<Planned, "text" | "model" | "reasoningEffort">;
  clear: () => void;
  close: () => void;
  hasFiles: boolean;
  steering: boolean;
  steer: () => void;
}) {
  const { data, queue, persistent } = useLibrary();
  const plan = data.queues[session.id] ?? { items: [] };
  const [editing, edit] = useState<Planned>();
  const [busy, setBusy] = useState(false);
  const [problem, fail] = useState("");
  const rowSizes = useRef(new Map<string, { y: number; height: number }>());
  const drag = useRef<{ from: number; y: number; items: Planned[]; to: number } | undefined>(undefined);
  const [target, highlight] = useState(-1);
  const disabled = busy || !!plan.sending || !persistent;
  const joined = mergePlanned(plan.items);
  async function update(items: Planned[], paused = true) {
    if (disabled) return false;
    setBusy(true);
    const ok = await queue(session.id, (q) => {
      if (JSON.stringify(plan) !== JSON.stringify(q)) return q;
      // A paused chain with a failure requires an explicit resume before sending.
      const resume = !paused && !!q.reason;
      return {
        items: resume ? items.map((i) => ({ ...i, turnId: undefined, created: Date.now() })) : items,
        paused,
        awaiting: resume ? undefined : q.awaiting,
        reason: paused ? q.reason : undefined,
      };
    });
    if (!ok) fail(label("队列已变化，请重试"));
    setBusy(false);
    return ok;
  }
  function move(from: number, to: number) {
    void update(moveItem(plan.items, from, to));
  }
  function aim(pageY: number) {
    const state = drag.current;
    if (!state || state.items !== plan.items) return;
    const row = rowSizes.current.get(state.items[state.from]!.id);
    if (!row) return;
    const center = row.y + row.height / 2 + pageY - state.y;
    let distance = Infinity;
    state.items.forEach((item, index) => {
      const frame = rowSizes.current.get(item.id);
      if (!frame) return;
      const delta = Math.abs(center - frame.y - frame.height / 2);
      if (delta < distance) {
        distance = delta;
        state.to = index;
      }
    });
    highlight(state.to);
  }
  function endDrag(save: boolean) {
    const state = drag.current;
    if (save && state && state.items === plan.items && state.from !== state.to) move(state.from, state.to);
    drag.current = undefined;
    highlight(-1);
  }
  return (
    <Dialog title={label("待发队列")} bottom close={close}>
      <Text style={common.muted}>{label("本机保存文字指令。开始后，在此 Hub 前台逐轮发送，修改队列会暂停。")}</Text>
      {!persistent && <Notice message={label("请升级 Hub 以保存待发队列")} danger />}
      {!!problem && <Notice message={problem} danger />}
      {!!plan.reason && <Notice message={label(plan.reason)} danger />}
      {editing ? (
        <>
          <Field
            label={label("修改待发消息")}
            multiline
            maxLength={maxMessage}
            value={editing.text}
            onChangeText={(text) => edit({ ...editing, text })}
          />
          <View style={common.row}>
            <Action label={label("取消")} onPress={() => edit(undefined)} />
            <Action
              label={label("保存")}
              disabled={disabled || !editing.text.trim()}
              onPress={() =>
                void update(plan.items.map((i) => (i.id === editing.id ? editing : i))).then((ok) => {
                  if (ok) edit(undefined);
                })
              }
            />
          </View>
        </>
      ) : (
        <>
          {plan.items.map((item, i) => {
            return (
              <View
                key={item.id}
                style={[common.card, target === i && { borderColor: colors.accent }]}
                onLayout={(e) => rowSizes.current.set(item.id, e.nativeEvent.layout)}
              >
                <View style={common.row}>
                  {plan.items.length > 1 && (
                    <View
                      testID={"queue-grip-" + i}
                      style={[{ padding: 9 }, Platform.OS === "web" && { touchAction: "none" }]}
                      onStartShouldSetResponder={() => !disabled}
                      onResponderGrant={(e) => {
                        drag.current = { from: i, to: i, y: e.nativeEvent.pageY, items: plan.items };
                        highlight(i);
                      }}
                      onResponderMove={(e) => aim(e.nativeEvent.pageY)}
                      onResponderTerminationRequest={() => false}
                      onResponderRelease={() => endDrag(true)}
                      onResponderTerminate={() => endDrag(false)}
                    >
                      <Text selectable={false} style={common.muted}>
                        ☰
                      </Text>
                    </View>
                  )}
                  <Text style={[common.text, { flex: 1 }]} numberOfLines={4}>
                    {i + 1}. {item.text}
                  </Text>
                </View>
                <View style={common.row}>
                  <Action dense glyph="↑" label={label("上移")} disabled={disabled || i === 0} onPress={() => move(i, i - 1)} />
                  <Action
                    dense
                    glyph="↓"
                    label={label("下移")}
                    disabled={disabled || i === plan.items.length - 1}
                    onPress={() => move(i, i + 1)}
                  />
                  <Action dense label={label("编辑")} disabled={disabled} onPress={() => edit(item)} />
                  <Action
                    dense
                    label={label("移除")}
                    disabled={disabled}
                    onPress={() => void update(plan.items.filter((a) => a !== item))}
                  />
                </View>
              </View>
            );
          })}
          {hasFiles && <Notice message={label("附件请使用原发送按钮提交。")} />}
          <View style={common.row}>
            <Action
              label={label("加入待发队列")}
              disabled={disabled || hasFiles || !draft.text.trim() || plan.items.length >= 30}
              onPress={() =>
                void update([
                  ...plan.items,
                  {
                    ...draft,
                    text: draft.text.trim(),
                    id: randomID("reply"),
                    turnId: session.activeTurnId,
                    created: Date.now(),
                  },
                ]).then((ok) => {
                  if (ok) clear();
                })
              }
            />
            {steering && <Action label={label("立即插话")} disabled={busy || !draft.text.trim()} onPress={steer} />}
            {plan.items.length >= 2 && (
              <Action
                label={label("合并为一条")}
                disabled={disabled || !joined}
                onPress={() => joined && void update([joined])}
              />
            )}
            {!!plan.items.length && (
              <Action
                kind="primary"
                disabled={disabled}
                label={label(plan.paused ? "开始逐条发送" : "暂停队列")}
                onPress={() => void update(plan.items, !plan.paused)}
              />
            )}
          </View>
          {!joined && plan.items.length > 1 && <Notice message={label("合并要求模型相同，且总长度不超过 2600 字。")} />}
        </>
      )}
    </Dialog>
  );
}
