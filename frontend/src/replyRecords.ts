import type { ReplyStage, ReplyStatus } from "./api";

export type ReplyDraft = { sessionId: string; text: string; model: string; reasoningEffort?: string; steerOnly: boolean; expectedTurnId: string };

export type ReplyRecord = ReplyDraft & {
  id: string;
  scope: string;
  createdAt: number;
  files: { name: string; size: number }[];
  uploaded: (string | null)[];
  status?: ReplyStatus;
  problem?: string;
  attachmentRetry?: boolean;
};

export type ReplyUpdate = Pick<ReplyRecord, "status" | "problem" | "attachmentRetry"> & {
  upload?: { index: number; id: string };
  resetUploads?: boolean;
};

export class MissingReplyFile extends Error {
  constructor() { super("本机找不到这份待发附件"); }
}

const terminalStages = new Set<ReplyStage>(["completed", "interrupted", "failed", "expired", "cancelled"]);

export function mergeReplyRecord(current: ReplyRecord, update: ReplyUpdate): ReplyRecord {
  if (update.status) {
    const old = current.status;
    const next = update.status;
    if (old && (old.revision > next.revision || (old.revision === next.revision &&
        ((terminalStages.has(old.state) && !terminalStages.has(next.state)) || (old.state === "unknown" && next.state === "sending"))))) {
      return current;
    }
    if (old && JSON.stringify(old) === JSON.stringify(next)) return current;
    return { ...current, status: next, problem: undefined, uploaded: [] };
  }
  if (current.status) return current;
  const { upload, resetUploads, ...patch } = update;
  const uploaded = resetUploads ? current.files.map(() => null) : current.uploaded.slice();
  if (upload) uploaded[upload.index] = upload.id;
  return { ...current, ...patch, uploaded };
}

export function pendingReply(record: ReplyRecord) {
  const stage = record.status?.state;
  return !record.problem && (!stage || stage === "queued" || stage === "waiting_terminal" || stage === "sending" || stage === "received");
}

export function settledReply(record: ReplyRecord) {
  return !!record.problem || (!!record.status && terminalStages.has(record.status.state));
}

const labels: Record<ReplyStage, string> = {
  queued: "Hub 已保存",
  waiting_terminal: "等待原会话接续",
  sending: "正在送达执行机",
  received: "执行机已接收",
  accepted: "Agent 已接收",
  completed: "回合已完成",
  interrupted: "回合已中断",
  failed: "发送未完成",
  expired: "排队已过期",
  cancelled: "已取消",
  unknown: "送达待核对",
};

export function replyLabel(state?: ReplyStage, problem?: string) {
  if (state) return labels[state];
  return problem ? "发送待处理" : "已保存在本机";
}
