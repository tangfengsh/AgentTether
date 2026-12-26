import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Platform } from "react-native";

import { APIError, errorMessage, type API } from "./api";
import type { DraftFile } from "./attachmentTypes";
import { MissingReplyFile, pendingReply, settledReply, type ReplyDraft, type ReplyRecord } from "./replyRecords";
import { addReplyRecord, readReplyFile, readReplyRecords, updateReplyRecord } from "./replyStorage";
import { timedRequest } from "./requestTimeout";

async function checkStatus(api: API, record: ReplyRecord, signal: AbortSignal) {
  try {
    return await timedRequest(signal, 10_000, (request) => api.replyStatus(record.sessionId, record.id, request));
  } catch (error) {
    if (error instanceof APIError && error.status === 404) return undefined;
    throw error;
  }
}

async function syncReply(api: API, pending: ReplyRecord, signal: AbortSignal) {
  let record = pending;
  const status = await checkStatus(api, record, signal);
  if (status) {
    if (!signal.aborted) await updateReplyRecord(record.id, { status });
    return;
  }
  if (record.status || signal.aborted) return;

  try {
    for (const [index, file] of record.files.entries()) {
      if (record.uploaded[index]) continue;
      const body = await readReplyFile(record.id, index);
      const attachment = await timedRequest(signal, 90_000, (request) => api.upload(record.sessionId, file.name, body, request));
      if (signal.aborted) return;
      const saved = await updateReplyRecord(record.id, { upload: { index, id: attachment.id } });
      if (!saved || saved.status) return;
      record = saved;
    }
    const uploaded = record.uploaded.filter((id): id is string => !!id);
    if (uploaded.length !== record.files.length) return;
    const accepted = await timedRequest(signal, 12_000, (request) => api.reply(record.sessionId, record.id, record.text,
      uploaded, record.model, record.reasoningEffort, record.steerOnly, record.expectedTurnId, request));
    if (!signal.aborted) await updateReplyRecord(record.id, { status: accepted });
  } catch (error) {
    if (signal.aborted) return;
    if (!(error instanceof MissingReplyFile) && (!(error instanceof APIError) ||
        error.status === 401 || error.status === 408 || error.status === 429 || error.status >= 500 ||
        (error.status === 409 && error.message === "上一条回复正在等待接收"))) throw error;
    // Another browser tab or a lost POST response can leave the same ID stored.
    const known = await checkStatus(api, record, signal);
    if (signal.aborted) return;
    if (known) {
      await updateReplyRecord(record.id, { status: known });
    } else if (error instanceof APIError && error.status === 400 && error.message.startsWith("附件已过期") && !record.attachmentRetry) {
      await updateReplyRecord(record.id, { resetUploads: true, attachmentRetry: true });
    } else {
      await updateReplyRecord(record.id, { problem: errorMessage(error) });
    }
  }
}

export function useReplyOutbox(api: API, replyScope: string | undefined, active: boolean, onExpired: () => void) {
  const scope = replyScope ? `${api.storageOrigin}\x00${replyScope}` : "";
  const [records, setRecords] = useState<ReplyRecord[]>([]);
  const [loaded, setLoaded] = useState("");
  const wake = useRef<() => void>(() => {});
  const expired = useRef(onExpired);
  expired.current = onExpired;

  useEffect(() => {
    if (!active || !scope) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let syncing = false;
    let immediate = false;
    let delay = 2000;
    const lastCheck = new Map<string, number>();

    const loop = async () => {
      if (request.signal.aborted || syncing) return;
      syncing = true;
      try {
        const items = await readReplyRecords(scope);
        if (request.signal.aborted) return;
        setRecords((current) => JSON.stringify(current) === JSON.stringify(items) ? current : items);
        setLoaded(scope);
        const now = Date.now();
        const waitingSessions = new Set<string>();
        const outstanding = [...items].sort((a, b) => a.createdAt - b.createdAt).filter((item) => {
          if (settledReply(item)) return false;
          if (pendingReply(item)) {
            if (waitingSessions.has(item.sessionId)) return false;
            waitingSessions.add(item.sessionId);
            return true;
          }
          const interval = now - item.createdAt < 10 * 60_000 ? 8000 : 60_000;
          return now - (lastCheck.get(item.id) ?? 0) >= interval;
        });
        // Different sessions can upload and check statuses independently.
        for (let offset = 0; offset < outstanding.length && !request.signal.aborted; offset += 4) {
          const batch = outstanding.slice(offset, offset + 4);
          const results = await Promise.allSettled(batch.map(async (item) => {
            // Multiple visible tabs share the same durable record. The Hub
            // also deduplicates the ID if a tab closes mid-request.
            if (Platform.OS === "web" && navigator.locks) {
              const acquired = await navigator.locks.request("agenttether.reply." + item.id, { ifAvailable: true }, async lock => {
                if (!lock || request.signal.aborted) return false;
                await syncReply(api, item, request.signal);
                return true;
              });
              if (!acquired) return;
            } else await syncReply(api, item, request.signal);
            lastCheck.set(item.id, Date.now());
          }));
          const rejected = results.find((entry) => entry.status === "rejected");
          if (rejected?.status === "rejected") throw rejected.reason;
        }
        if (outstanding.length && !request.signal.aborted) {
          const next = await readReplyRecords(scope);
          if (!request.signal.aborted) setRecords((current) => JSON.stringify(current) === JSON.stringify(next) ? current : next);
        }
        delay = 2000;
      } catch (error) {
        if (!request.signal.aborted && error instanceof APIError && error.status === 401) expired.current();
        delay = Math.min(delay * 2, 12_000);
      } finally {
        syncing = false;
        if (!request.signal.aborted) timer = setTimeout(() => void loop(), immediate ? 0 : delay);
        immediate = false;
      }
    };
    const refresh = () => {
      lastCheck.clear();
      if (syncing) { immediate = true; return; }
      clearTimeout(timer);
      void loop();
    };
    wake.current = refresh;
    if (Platform.OS === "web") window.addEventListener("online", refresh);
    void loop();
    return () => {
      wake.current = () => {};
      request.abort();
      clearTimeout(timer);
      if (Platform.OS === "web") window.removeEventListener("online", refresh);
    };
  }, [active, api, scope]);

  const enqueue = useCallback(async (id: string, draft: ReplyDraft, files: DraftFile[], problem?: string) => {
    if (!scope) throw new Error("Hub 需要更新以保存发送记录");
    const record: ReplyRecord = { ...draft, id, scope, problem, createdAt: Date.now(),
      files: files.map(({ name, size }) => ({ name, size })), uploaded: files.map(() => null) };
    await addReplyRecord(record, files);
    setRecords((current) => current.some((item) => item.id === id) ? current : [...current, record]);
    wake.current();
  }, [scope]);

  const retry = useCallback(async (id: string) => {
    const record = await updateReplyRecord(id, { problem: undefined });
    if (record) setRecords((current) => current.map((item) => item.id === id ? record : item));
    wake.current();
  }, []);

  const cancel = useCallback(async (sessionId: string, id: string) => {
    try {
      const status = await api.cancelReply(sessionId, id);
      const record = await updateReplyRecord(id, { status });
      if (record) setRecords((current) => current.map((item) => item.id === id ? record : item));
    } finally {
      wake.current();
    }
  }, [api]);

  const handoff = useCallback(async (sessionId: string, id: string) => {
    try {
      const status = await api.handoffReply(sessionId, id);
      const record = await updateReplyRecord(id, { status });
      if (record) setRecords((current) => current.map((item) => item.id === id ? record : item));
    } finally {
      wake.current();
    }
  }, [api]);

  const visible = useMemo(() => records.filter((item) => item.scope === scope), [records, scope]);
  return { records: visible, ready: !!scope && loaded === scope, draftScope: replyScope, enqueue, retry, cancel, handoff };
}

export type ReplyOutbox = ReturnType<typeof useReplyOutbox>;
