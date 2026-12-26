import { Directory, Paths } from "expo-file-system";
import { readDocument, writeDocument } from "./replyStorage.native";

function directory(key: string) {
  if (!/^[\w-]{1,180}$/.test(key)) throw Error("Invalid library key");
  return new Directory(Paths.document, "agenttether-library", key);
}
export function readLocal<T>(key: string): T | undefined {
  return readDocument<T>(directory(key));
}
export function writeLocal(key: string, value: unknown) {
  const dir = directory(key);
  if (value === undefined) {
    if (dir.exists) dir.delete();
    return;
  }
  dir.create({ intermediates: true, idempotent: true });
  writeDocument(dir, value);
}
export function watchLocal(_key: string, _reload: () => void) {
  return () => {};
}
export async function withStoreLock(_key: string, run: () => void) {
  run();
}
