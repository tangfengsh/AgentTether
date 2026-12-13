import type { DraftFile } from "./attachmentTypes";
import { mergeReplyRecord, MissingReplyFile, type ReplyRecord, type ReplyUpdate } from "./replyRecords";

let database: Promise<IDBDatabase> | undefined;

function openDatabase() {
  database ??= new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open("agenttether-send-records", 1);
    request.onupgradeneeded = () => {
      request.result.createObjectStore("replies", { keyPath: "id" }).createIndex("scope", "scope");
      request.result.createObjectStore("files");
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  }).catch((error: unknown) => {
    database = undefined;
    throw error;
  });
  return database;
}

export function completed(transaction: IDBTransaction) {
  return new Promise<void>((resolve, reject) => {
    transaction.oncomplete = () => resolve();
    transaction.onabort = () => reject(transaction.error ?? new Error("保存发送记录失败"));
  });
}

export function result<T>(request: IDBRequest<T>) {
  return new Promise<T>((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

export async function addReplyRecord(record: ReplyRecord, drafts: DraftFile[]) {
  const bodies = await Promise.all(drafts.map((draft) => draft.body()));
  const db = await openDatabase();
  const transaction = db.transaction(["replies", "files"], "readwrite");
  const committed = completed(transaction);
  transaction.objectStore("replies").add(record);
  const files = transaction.objectStore("files");
  bodies.forEach((body, index) => files.add(body, [record.id, index]));
  await committed;
}

export async function readReplyRecords(scope: string): Promise<ReplyRecord[]> {
  const db = await openDatabase();
  return result(db.transaction("replies").objectStore("replies").index("scope").getAll(scope));
}

export async function hasReplyRecord(id: string): Promise<boolean> {
  const db = await openDatabase();
  return (await result(db.transaction("replies").objectStore("replies").getKey(id))) !== undefined;
}

export async function updateReplyRecord(id: string, update: ReplyUpdate): Promise<ReplyRecord | undefined> {
  const db = await openDatabase();
  const transaction = db.transaction(["replies", "files"], "readwrite");
  const committed = completed(transaction);
  const records = transaction.objectStore("replies");
  const read = records.get(id);
  let next: ReplyRecord | undefined;
  read.onsuccess = () => {
    const current: ReplyRecord | undefined = read.result;
    if (!current) return;
    next = mergeReplyRecord(current, update);
    if (next !== current) records.put(next);
    if (next.status && !current.status) {
      const files = transaction.objectStore("files");
      current.files.forEach((_file, index) => files.delete([id, index]));
    }
  };
  await committed;
  return next;
}

export async function readReplyFile(id: string, index: number): Promise<BodyInit> {
  const db = await openDatabase();
  const body = await result(db.transaction("files").objectStore("files").get([id, index]));
  if (body === undefined) throw new MissingReplyFile();
  return body;
}
