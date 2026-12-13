import React, { useRef } from "react";
import { label } from "./i18n";

import { imageType, type AttachmentPickerProps, type DraftFile } from "./attachmentTypes";
import type { API, Attachment } from "./api";

function picked(file: File): DraftFile {
  const image = imageType(file.type);
  return {
    name: file.name,
    size: file.size,
    image,
    mediaType: file.type,
    body: async () => file,
    preview: image ? () => new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = () => reject(reader.error);
      reader.readAsDataURL(file);
    }) : undefined,
  };
}

export default function AttachmentPicker({ children, disabled, onPick, onSend }: AttachmentPickerProps) {
  const input = useRef<HTMLInputElement>(null);
  return <div onKeyDownCapture={(event) => {
    if (!(event.target instanceof HTMLTextAreaElement) || event.key !== "Enter" || !event.ctrlKey ||
        event.altKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    if (!disabled && !event.repeat) onSend();
  }} onPaste={(event) => {
    if (disabled) return;
    const transfer = event.clipboardData;
    const files = transfer.files.length ? Array.from(transfer.files)
      : Array.from(transfer.items).flatMap((item) => item.getAsFile() ?? []);
    const images = files.filter((file) => imageType(file.type));
    if (!images.length) return;
    if (!event.clipboardData.getData("text/plain")) event.preventDefault();
    onPick(images.map(picked));
  }}>
    {children(() => { if (!disabled) input.current?.click(); })}
    <input ref={input} type="file" multiple hidden aria-label={label("选择附件")} onChange={(event) => {
      onPick(Array.from(event.target.files ?? [], picked));
      event.target.value = "";
    }} />
  </div>;
}

export async function downloadAttachment(api: API, sessionId: string, file: Attachment) {
  const link = document.createElement("a");
  link.href = api.attachmentSource(sessionId, file.id, true).uri;
  link.download = file.name;
  document.body.appendChild(link);
  link.click();
  link.remove();
}
