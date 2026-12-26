import type { Session, TimelineEvent } from "./api";
import type { ReplyRecord } from "./replyRecords";

export type Mark = {
  pin?: boolean;
  star?: boolean;
  unread?: boolean;
  alias?: string;
  hidden?: boolean;
  seen?: number;
  visited?: number;
  space?: string;
};
export type Shortcut = { id: string; name: string; text: string; project?: string };
export type Planned = { turnId?: string; id: string; text: string; model: string; reasoningEffort?: string; created: number };
export type Queue = { items: Planned[]; paused?: boolean; awaiting?: string; sending?: string; reason?: string };
export type Library = { marks: Record<string, Mark>; shortcuts: Shortcut[]; queues: Record<string, Queue> };
export const emptyLibrary = (): Library => ({ marks: {}, shortcuts: [], queues: {} });
export const maxMessage = 2600;
export const projectKey = (device: string, project: string) => JSON.stringify([device, project]);
export function unread(item: Session, mark?: Mark) {
  return (
    mark?.unread ||
    ((mark?.seen ?? 0) < item.updatedAt && ["idle", "completed", "ended", "failed", "interrupted"].includes(item.status))
  );
}
export function markedRows(items: Session[], marks: Library["marks"], mode: string) {
  return items
    .filter((item) => {
      const mark = marks[item.id];
      if (mode === "hidden") return mark?.hidden;
      if (mark?.hidden) return false;
      if (mode === "star") return mark?.star;
      if (mode === "unread") return unread(item, mark);
      if (mode === "recent") return mark?.visited;
      if (mode === "running") return item.status === "running";
      return true;
    })
    .sort((a, b) =>
      mode === "recent"
        ? (marks[b.id]?.visited ?? 0) - (marks[a.id]?.visited ?? 0)
        : Number(!!marks[b.id]?.pin) - Number(!!marks[a.id]?.pin)
    );
}
export function quoteMessage(event: Pick<TimelineEvent, "seq" | "text">, text = event.text ?? "") {
  return "> #" + event.seq + " " + text.trim().replace(/\n/g, "\n> ") + "\n\n";
}
export function moveItem<T>(list: T[], from: number, to: number) {
  const next = list.slice();
  if (from >= 0 && to >= 0 && from < next.length && to < next.length) next.splice(to, 0, next.splice(from, 1)[0]!);
  return next;
}
export function mergePlanned(items: Planned[]) {
  const first = items[0];
  if (!first || items.some((i) => i.model !== first.model || i.reasoningEffort !== first.reasoningEffort)) return;
  const text = items.map((i) => i.text).join("\n\n");
  return text.length <= maxMessage ? { ...first, text } : undefined;
}

// Only a confirmed successful turn can advance a chain. An ambiguous receipt
// must never cause an automatic duplicate submission.
export function expired(item: Planned, now: number) {
  return !Number.isFinite(item.created) || now - item.created > 86400000;
}

export function queueDecision(queue: Queue, status: string, previous?: ReplyRecord, now = Date.now()) {
  if (queue.paused || !queue.items.length) return "wait";
  if (expired(queue.items[0]!, now)) return "pause";
  if (queue.sending) return "recover";
  if (queue.awaiting && previous?.status?.state !== "completed") {
    if (
      previous?.problem ||
      ["failed", "cancelled", "expired", "interrupted", "unknown"].includes(previous?.status?.state ?? "")
    )
      return "pause";
    return "wait";
  }
  if (["failed", "interrupted", "stopped", "unknown"].includes(status)) return "pause";
  return ["idle", "completed", "ended"].includes(status) ? "send" : "wait";
}
