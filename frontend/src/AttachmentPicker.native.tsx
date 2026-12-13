import React from "react";
import { label } from "./i18n";
import { getDocumentAsync } from "expo-document-picker";
import { Directory, File, Paths } from "expo-file-system";
import { isAvailableAsync, shareAsync } from "expo-sharing";

import { imageType, type AttachmentPickerProps } from "./attachmentTypes";
import type { API, Attachment } from "./api";

export default function AttachmentPicker({ children, disabled, onPick, onError }: AttachmentPickerProps) {
  async function pick() {
    if (disabled) return;
    try {
      const result = await getDocumentAsync({ multiple: true, copyToCacheDirectory: true, type: "*/*" });
      if (result.canceled) return;
      onPick(result.assets.map((asset) => {
        const file = new File(asset.uri);
        const image = imageType(asset.mimeType || file.type);
        return {
          name: asset.name,
          size: asset.size ?? file.size,
          image,
          mediaType: asset.mimeType || file.type,
          body: () => file.arrayBuffer(),
          preview: image ? async () => asset.uri : undefined,
        };
      }));
    } catch {
      onError(label("无法读取所选附件"));
    }
  }
  return <>{children(() => void pick())}</>;
}

export async function downloadAttachment(api: API, sessionId: string, attachment: Attachment) {
  if (!await isAvailableAsync()) throw new Error(label("当前设备无法打开附件"));
  const directory = new Directory(Paths.cache, "agenttether-attachments", attachment.id);
  directory.create({ intermediates: true, idempotent: true });
  const file = new File(directory, attachment.name);
  file.write(new Uint8Array(await api.attachmentBytes(sessionId, attachment.id)));
  await shareAsync(file.uri, { mimeType: attachment.mediaType, dialogTitle: attachment.name });
}
