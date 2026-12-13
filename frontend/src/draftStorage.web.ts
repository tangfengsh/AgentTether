import type { ComposerFile, DraftFileInfo, StoredComposerDraft } from "./composerDraft";
import { completed, result } from "./replyStorage.web";

const prefix = "agenttether.composer-draft.";
let database: Promise<IDBDatabase> | undefined;

function draftFiles() {
  database ??= new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open("agenttether-reply-drafts", 1);
    request.onupgradeneeded = () => request.result.createObjectStore("files");
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  }).catch((error: unknown) => {
    database = undefined;
    throw error;
  });
  return database;
}

export function readComposerDraft(key: string): StoredComposerDraft | undefined {
  const raw = localStorage.getItem(prefix + key);
  return raw ? JSON.parse(raw) as StoredComposerDraft : undefined;
}

export function writeComposerDraft(key: string, draft?: StoredComposerDraft) {
  if (draft) localStorage.setItem(prefix + key, JSON.stringify(draft));
  else localStorage.removeItem(prefix + key);
}

export async function saveComposerFiles(key: string, files: ComposerFile[]) {
  const bodies = await Promise.all(files.map((file) => file.body()));
  const db = await draftFiles();
  const transaction = db.transaction("files", "readwrite");
  const committed = completed(transaction);
  files.forEach((file, index) => {
    const body = bodies[index];
    transaction.objectStore("files").put(body instanceof Blob ? body : new Blob([body as BlobPart], { type: file.mediaType }), [key, file.id]);
  });
  await committed;
}

export function openComposerFile(key: string, file: DraftFileInfo): ComposerFile {
  const body = async (): Promise<Blob> => {
    const db = await draftFiles();
    const saved = await result(db.transaction("files").objectStore("files").get([key, file.id]));
    if (!(saved instanceof Blob)) throw new Error(`草稿附件「${file.name}」已找不到，请重新添加`);
    return saved;
  };
  return { ...file, body, preview: file.image ? async () => {
    const blob = await body();
    return new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = () => reject(reader.error);
      reader.readAsDataURL(blob);
    });
  } : undefined };
}

export async function removeComposerFiles(key: string, ids: string[]) {
  if (!ids.length) return;
  const db = await draftFiles();
  const transaction = db.transaction("files", "readwrite");
  const committed = completed(transaction);
  for (const id of ids) transaction.objectStore("files").delete([key, id]);
  await committed;
}
