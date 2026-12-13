import { Directory, File, Paths } from "expo-file-system";

import type { ComposerFile, DraftFileInfo, StoredComposerDraft } from "./composerDraft";
import { readDocument, writeDocument } from "./replyStorage.native";

const imageExtensions: Record<string, string> = { "image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp" };

function draftDirectory(key: string) {
  return new Directory(Paths.document, "agenttether-reply-drafts", key);
}

function draftFile(directory: Directory, { id, mediaType }: DraftFileInfo) {
  if (!/^file-[A-Za-z0-9_-]+$/.test(id)) throw new Error("草稿附件无效");
  return new File(directory, `${id}.${imageExtensions[mediaType ?? ""] ?? "bin"}`);
}

export function readComposerDraft(key: string) {
  return readDocument<StoredComposerDraft>(draftDirectory(key));
}

export function writeComposerDraft(key: string, draft?: StoredComposerDraft) {
  const directory = draftDirectory(key);
  if (draft) {
    directory.create({ intermediates: true, idempotent: true });
    writeDocument(directory, draft);
    return;
  }
  for (const name of ["previous.json", "record.json"]) {
    const file = new File(directory, name);
    if (file.exists) file.delete();
  }
}

export async function saveComposerFiles(key: string, files: ComposerFile[]) {
  const directory = draftDirectory(key);
  directory.create({ intermediates: true, idempotent: true });
  for (const file of files) {
    const body = await file.body();
    if (!(body instanceof ArrayBuffer)) throw new Error("无法保存草稿附件");
    await draftFile(directory, file).write(body);
  }
}

export function openComposerFile(key: string, info: DraftFileInfo): ComposerFile {
  const file = draftFile(draftDirectory(key), info);
  return { ...info, body: async () => {
    if (!file.exists) throw new Error(`草稿附件「${info.name}」已找不到，请重新添加`);
    return file.arrayBuffer();
  }, preview: info.image ? async () => file.exists ? file.uri : "" : undefined };
}

export async function removeComposerFiles(key: string, ids: string[]) {
  const directory = draftDirectory(key);
  if (!directory.exists) return;
  const removed = new Set(ids);
  for (const file of directory.list()) {
    if (file instanceof File && removed.has(file.name.split(".", 1)[0]!)) file.delete();
  }
}
