import { Directory, File, Paths } from "expo-file-system";

import type { DraftFile } from "./attachmentTypes";
import { mergeReplyRecord, MissingReplyFile, type ReplyRecord, type ReplyUpdate } from "./replyRecords";

function outboxDirectory() {
  return new Directory(Paths.document, "agenttether-send-records");
}

function recordDirectory(id: string) {
  return new Directory(outboxDirectory(), id);
}

function attachmentFile(directory: Directory, index: number) {
  return new File(directory, `${index}.bin`);
}

export function readDocument<T>(directory: Directory): T | undefined {
  for (const name of ["record.json", "previous.json"]) {
    const file = new File(directory, name);
    if (!file.exists) continue;
    try { return JSON.parse(file.textSync()) as T; } catch { /* Use the last complete copy. */ }
  }
  return undefined;
}

export function writeDocument(directory: Directory, record: unknown) {
  const next = new File(directory, "record.tmp");
  const previous = new File(directory, "record.json");
  next.writeSync(JSON.stringify(record));
  // The previous copy stays readable if the app is terminated between renames.
  if (previous.exists) previous.moveSync(new File(directory, "previous.json"), { overwrite: true });
  next.moveSync(new File(directory, "record.json"));
}

export async function addReplyRecord(record: ReplyRecord, drafts: DraftFile[]) {
  const directory = recordDirectory(record.id);
  directory.create({ intermediates: true });
  try {
    for (const [index, draft] of drafts.entries()) {
      const body = await draft.body();
      if (!(body instanceof ArrayBuffer)) throw new Error("无法保存待发附件");
      await attachmentFile(directory, index).write(body);
    }
    writeDocument(directory, record);
  } catch (error) {
    if (directory.exists) directory.delete();
    throw error;
  }
}

export async function readReplyRecords(scope: string): Promise<ReplyRecord[]> {
  const directory = outboxDirectory();
  if (!directory.exists) return [];
  return directory.list().flatMap((entry) => {
    if (!(entry instanceof Directory)) return [];
    const record = readDocument<ReplyRecord>(entry);
    return record?.scope === scope ? [record] : [];
  });
}

export async function hasReplyRecord(id: string): Promise<boolean> {
  return !!readDocument<ReplyRecord>(recordDirectory(id));
}

export async function updateReplyRecord(id: string, update: ReplyUpdate): Promise<ReplyRecord | undefined> {
  const directory = recordDirectory(id);
  const current = readDocument<ReplyRecord>(directory);
  if (!current) return undefined;
  const next = mergeReplyRecord(current, update);
  if (next !== current) writeDocument(directory, next);
  if (next.status && !current.status) {
    current.files.forEach((_file, index) => {
      const file = attachmentFile(directory, index);
      try { if (file.exists) file.delete(); } catch { /* The Hub already holds the attachment. */ }
    });
  }
  return next;
}

export async function readReplyFile(id: string, index: number): Promise<BodyInit> {
  const file = attachmentFile(recordDirectory(id), index);
  if (!file.exists) throw new MissingReplyFile();
  return file.arrayBuffer();
}
