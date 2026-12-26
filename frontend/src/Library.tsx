import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { Text, View } from "react-native";
import { APIError, errorMessage, type API, type Session } from "./api";
import { label } from "./i18n";
import { isSecret } from "./links";
import { emptyLibrary, expired, queueDecision, type Library, type Mark, type Queue } from "./organizer";
import { readLocal, watchLocal, withStoreLock, writeLocal } from "./libraryStorage";
import { hasReplyRecord } from "./replyStorage";
import { pendingReply } from "./replyRecords";
import { timedRequest } from "./requestTimeout";
import type { ReplyOutbox } from "./replyOutbox";
import { Action, common, Dialog, Field, Notice } from "./ui";

type Change = (current: Library) => Library;
function useStore(scope?: string) {
  const key = scope && isSecret(scope) ? scope : "";
  const [error, setError] = useState("");
  const [data, setData] = useState(() => {
    try {
      return (key && readLocal<Library>(key)) || emptyLibrary();
    } catch {
      return emptyLibrary();
    }
  });
  const current = useRef(data);
  useEffect(
    () =>
      watchLocal(key, () => {
        try {
          current.current = readLocal<Library>(key) ?? emptyLibrary();
          setData(current.current);
        } catch (e) {
          setError(errorMessage(e));
        }
      }),
    [key]
  );
  const change = useCallback(
    async (apply: Change) => {
      let changed = false;
      try {
        await withStoreLock(key, () => {
          const before = (key && readLocal<Library>(key)) || current.current;
          const next = apply(before);
          if (before === next) return;
          if (key) writeLocal(key, next);
          current.current = next;
          setData(next);
          changed = true;
        });
        setError("");
      } catch (e) {
        setError(errorMessage(e));
      }
      return changed;
    },
    [key]
  );
  const mark = useCallback(
    (id: string, values: Mark) =>
      change((d) => ({
        ...d,
        marks: { ...d.marks, [id]: { ...d.marks[id], ...values } },
      })),
    [change]
  );
  const queue = useCallback(
    (id: string, apply: (queue: Queue) => Queue) =>
      change((d) => {
        const old = d.queues[id] ?? { items: [] };
        const next = apply(old);
        if (next === old) return d;
        const queues = { ...d.queues };
        if (!next.items.length) delete queues[id];
        else queues[id] = next;
        return { ...d, queues };
      }),
    [change]
  );
  return { data, change, mark, queue, error, persistent: !!key };
}
const Context = createContext<ReturnType<typeof useStore> | null>(null);
export function useLibrary() {
  const library = useContext(Context);
  if (!library) throw Error("Library provider missing");
  return library;
}

export function LibraryProvider({
  scope,
  api,
  outbox,
  active,
  children,
}: {
  scope?: string;
  api: API;
  outbox: ReplyOutbox;
  active: boolean;
  children: React.ReactNode;
}) {
  const store = useStore(scope);
  const {
    queue,
    data: { queues },
  } = store;
  const { records, enqueue, ready } = outbox;
  // Keep the scheduler alive across navigation. Each item gets a durable,
  // immutable ID before handoff. The append and the outbox both deduplicate it.
  useEffect(() => {
    if (!active || !ready || !store.persistent || !Object.values(queues).some((q) => !q.paused)) return;
    const request = new AbortController();
    const { signal } = request;
    let timer: ReturnType<typeof setTimeout>;
    async function advance(id: string, plan: Queue) {
      const item = plan.items[0];
      if (plan.paused || !item || signal.aborted) return;
      const same = (q: Queue) => JSON.stringify(q) === JSON.stringify(plan);
      const pause = (reason: string) => queue(id, (q) => (same(q) ? { ...q, sending: undefined, paused: true, reason } : q));
      if (!plan.sending) {
        const previous = records.find((r) => r.id === plan.awaiting);
        if (records.some((r) => r.sessionId === id && pendingReply(r))) return;
        if (plan.awaiting && !previous) {
          // Another tab may have written the outbox just before the storage
          // event. The next outbox read will pick it up.
          if (!(await hasReplyRecord(plan.awaiting))) return pause("请检查发送记录");
          return;
        }
        const session = await timedRequest(signal, 12000, (request) => api.summary(id, request));
        if (signal.aborted || !session.online) return;
        if (!session.canReply || session.replyNeedsUpdate || session.deletion) return pause("会话暂不可回复");
        const decision = queueDecision(plan, session.status, previous);
        if (decision === "pause") return pause("请核对上轮结果或过期指令");
        if (decision !== "send") return;
        if (item.turnId && !plan.awaiting) {
          const page = await timedRequest(signal, 12000, (request) => api.timeline(id, undefined, request));
          if (signal.aborted) return;
          if (!page.events.some((e) => e.turnId === item.turnId && e.kind === "turn_completed"))
            return pause("请核对上轮结果或过期指令");
        }
        return queue(id, (q) => (same(q) ? { ...q, sending: item.id } : q));
      }
      if (plan.sending !== item.id) return pause("请检查发送记录");
      if (!(await hasReplyRecord(item.id))) {
        if (signal.aborted) return;
        if (expired(item, Date.now())) return pause("请核对上轮结果或过期指令");
        try {
          await enqueue(
            item.id,
            {
              sessionId: id,
              text: item.text,
              model: item.model,
              reasoningEffort: item.reasoningEffort,
              steerOnly: false,
              expectedTurnId: "",
            },
            []
          );
        } catch (error) {
          if (!(await hasReplyRecord(item.id))) throw error;
        }
      }
      return queue(id, (q) => (q.sending === item.id ? { items: q.items.slice(1), awaiting: item.id, paused: q.paused } : q));
    }
    async function tick() {
      const jobs = Object.entries(queues);
      for (let i = 0; i < jobs.length && !signal.aborted; i += 4)
        await Promise.allSettled(
          jobs.slice(i, i + 4).map(async ([id, plan]) => {
            try {
              await advance(id, plan);
            } catch (error) {
              if (signal.aborted) return;
              // Transient reads can retry. A deleted session or failed local
              // handoff must be visible and cannot block editing indefinitely.
              if (plan.sending || (error instanceof APIError && [400, 403, 404, 409].includes(error.status)))
                await queue(id, (q) =>
                  JSON.stringify(q) === JSON.stringify(plan)
                    ? { ...q, paused: true, sending: undefined, reason: plan.sending ? "请检查发送记录" : "会话暂不可回复" }
                    : q
                );
            }
          })
        );
      if (!signal.aborted) timer = setTimeout(tick, 4500);
    }
    void tick();
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [active, api, records, enqueue, queue, queues, store.persistent, ready]);
  return (
    <Context.Provider value={store}>
      {!!store.error && <Notice danger message={store.error} />}
      {children}
    </Context.Provider>
  );
}

export function MarkDialog({ item, close, api, refresh }: { item: Session; close: () => void; api: API; refresh: () => void }) {
  const [muted, mute] = useState<boolean>();
  const [error, fail] = useState("");
  const rule = "mute-" + item.id;
  useEffect(() => {
    if (api.workspace) return;
    const request = new AbortController();
    void api
      .spaces(undefined, request.signal)
      .then((list) => mute(list.notifications?.[rule] === "off"))
      .catch(() => {});
    return () => request.abort();
  }, [api, rule]);
  const { data, mark } = useLibrary();
  const state = data.marks[item.id] ?? {};
  const [alias, setAlias] = useState(state.alias ?? "");
  const save = (patch: Mark) =>
    void mark(item.id, { ...patch, space: item.spaceId }).then((ok) => {
      if (ok) close();
    });
  return (
    <Dialog bottom title={label("整理会话")} close={close}>
      <Text style={common.muted} numberOfLines={2}>
        {item.title || item.preview || item.id}
      </Text>
      <View style={common.row}>
        <Action label={label(state.pin ? "取消置顶" : "置顶")} onPress={() => save({ pin: !state.pin })} />
        <Action label={label(state.star ? "取消收藏" : "收藏")} onPress={() => save({ star: !state.star })} />
        <Action
          label={label(state.unread ? "标为已读" : "标为未读")}
          onPress={() => save({ unread: !state.unread, seen: item.updatedAt })}
        />
        <Action label={label(state.hidden ? "移回列表" : "从本机列表隐藏")} onPress={() => save({ hidden: !state.hidden })} />
      </View>
      {muted !== undefined && (
        <Action
          label={label(muted ? "恢复会话通知" : "会话静音")}
          onPress={() => {
            void api
              .notificationRule(rule, muted ? "on" : "off")
              .then(() => {
                refresh();
                close();
              })
              .catch((e) => fail(errorMessage(e)));
          }}
        />
      )}
      {!!error && <Notice danger message={error} />}
      <Field label={label("本机别名")} maxLength={80} value={alias} onChangeText={setAlias} />
      <Action label={label("保存别名")} onPress={() => save({ alias: alias.trim() })} />
    </Dialog>
  );
}
