import { useEffect, useRef, useState } from "react";

import { randomID } from "./api";
import { hasComposerDraft, storeDraftInfo, type ComposerDraft, type ComposerFile, type StoredComposerDraft } from "./composerDraft";
import { openComposerFile, readComposerDraft, removeComposerFiles, saveComposerFiles, writeComposerDraft } from "./draftStorage";
import { isSecret, sessionRoute } from "./links";
import { hasReplyRecord } from "./replyStorage";

const empty: ComposerDraft = { id: "", text: "", model: "", files: [] };
const pendingFiles = new Map<string, Promise<void>>();

function openedDraft(key: string, draft?: StoredComposerDraft): ComposerDraft {
  if (!draft) return empty;
  return { ...draft, files: draft.files.map((file) => openComposerFile(key, file)) };
}

function forgetDraft(key: string, draft: StoredComposerDraft) {
  const stored = readComposerDraft(key);
  if (stored?.id === draft.id) {
    writeComposerDraft(key, stored.model ? { ...stored, id: randomID("reply"), text: "", files: [] } : undefined);
  }
  const used = stored?.id === draft.id ? [] : stored?.files ?? [];
  const removable = draft.files.filter((file) => !used.some((item) => item.id === file.id));
  void removeComposerFiles(key, removable.map((file) => file.id)).catch(() => {});
}

type DraftView = { key: string; draft: ComposerDraft; ready: boolean; saving: boolean; error: string };

export function useReplyDraft(scope: string | undefined, session: string) {
  const key = scope && isSecret(scope) && sessionRoute({ sessionId: session }) ? `${scope}_${session}` : "";
  const [view, setView] = useState<DraftView>({ key, ready: !key, saving: false, error: "", draft: empty });
  const current = useRef(view);
  const mounted = useRef(false);

  function show(next: DraftView) {
    current.current = next;
    if (mounted.current) setView(next);
  }

  useEffect(() => {
    mounted.current = true;
    let alive = true;
    show({ key, ready: !key, saving: false, error: "", draft: empty });
    if (key) void (async () => {
      try {
        await pendingFiles.get(key);
        const stored = readComposerDraft(key);
        // The composer metadata is readable even when the separate outbox
        // store is temporarily unavailable. A later send still uses its ID.
        if (stored && await hasReplyRecord(stored.id).catch(() => false)) forgetDraft(key, stored);
        if (alive) show({ key, ready: true, saving: false, error: "", draft: openedDraft(key, readComposerDraft(key)) });
      } catch {
        if (alive) show({ key, ready: true, saving: false, error: "无法恢复本机草稿", draft: empty });
      }
    })();
    return () => { alive = false; mounted.current = false; };
  }, [key]);

  function update(patch: Partial<Omit<ComposerDraft, "id">>, saving = current.current.saving) {
    const before = current.current;
    if (before.key !== key || !before.ready) return;
    const draft = { ...before.draft, ...patch, id: randomID("reply") };
    try {
      if (key) writeComposerDraft(key, hasComposerDraft(draft) || draft.model ? storeDraftInfo(draft) : undefined);
      show({ ...before, draft, saving, error: "" });
      return draft;
    } catch {
      show({ ...before, draft, saving, error: "草稿无法保存到本机" });
    }
  }

  function addFiles(files: ComposerFile[]) {
    if (!files.length || current.current.saving) return;
    if (!key) {
      update({ files: [...current.current.draft.files, ...files] });
      return;
    }
    show({ ...current.current, saving: true, error: "" });
    const pending = saveComposerFiles(key, files).then(() => {
      const saved = storeDraftInfo({ ...empty, files }).files.map((file) => openComposerFile(key, file));
      if (mounted.current && current.current.key === key) {
        update({ files: [...current.current.draft.files, ...saved] }, false);
        return;
      }
      const draft = openedDraft(key, readComposerDraft(key));
      writeComposerDraft(key, storeDraftInfo({ ...draft, id: randomID("reply"), files: [...draft.files, ...saved] }));
    }).catch(() => {
      if (mounted.current && current.current.key === key) show({ ...current.current, saving: false, error: "附件无法保存到本机草稿，请重新添加" });
      void removeComposerFiles(key, files.map((file) => file.id)).catch(() => {});
    });
    pendingFiles.set(key, pending);
    void pending.finally(() => { if (pendingFiles.get(key) === pending) pendingFiles.delete(key); });
  }

  function removeFile(id: string) {
    if (update({ files: current.current.draft.files.filter((file) => file.id !== id) }) && key) {
      void removeComposerFiles(key, [id]).catch(() => {});
    }
  }

  function clearDraft(draft: ComposerDraft) {
    try {
      if (key) forgetDraft(key, storeDraftInfo(draft));
      if (current.current.key === key && current.current.draft.id === draft.id) {
        const stored = key ? readComposerDraft(key) : undefined;
        show({ ...current.current, draft: stored ? openedDraft(key, stored) : { ...empty, model: draft.model, reasoningEffort: draft.reasoningEffort }, error: "" });
      }
    } catch {
      if (current.current.key === key && current.current.draft.id === draft.id) {
        show({ ...current.current, draft: empty, error: "本机草稿暂时无法清除" });
      }
    }
  }

  const visible = view.key === key ? view : { key, draft: empty, ready: false, saving: false, error: "" };
  return { ...visible, persisted: !!key && !visible.error && hasComposerDraft(visible.draft),
    setText: (text: string) => update({ text }), chooseModel: (model: string, reasoningEffort?: string) => update({ model, reasoningEffort }),
    addFiles, removeFile, clearDraft };
}
