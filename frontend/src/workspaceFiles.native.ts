import { Directory, File, Paths } from "expo-file-system";
import { isAvailableAsync, shareAsync } from "expo-sharing";
import { label } from "./i18n";
import { randomID } from "./api";
export async function downloadWorkspaceFile(name: string, body: Uint8Array<ArrayBuffer>, media: string) {
  if (!(await isAvailableAsync()) || !name || name.startsWith(".") || /[\\/:\0]/.test(name))
    throw Error(label("当前设备无法打开附件"));
  const dir = new Directory(Paths.cache, "agenttether-project-files", randomID("file"));
  dir.create({ intermediates: true });
  const file = new File(dir, name);
  try {
    file.write(body);
    await shareAsync(file.uri, { mimeType: media, dialogTitle: name });
  } finally {
    if (dir.exists) dir.delete();
  }
}
