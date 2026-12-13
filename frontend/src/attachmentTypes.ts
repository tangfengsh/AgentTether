import type { ReactNode } from "react";

export type DraftFile = {
  name: string;
  size: number;
  image: boolean;
  mediaType?: string;
  body: () => Promise<BodyInit>;
  preview?: () => Promise<string>;
};

export type AttachmentPickerProps = {
  disabled: boolean;
  children: (pick: () => void) => ReactNode;
  onPick: (files: DraftFile[]) => void;
  onSend: () => void;
  onError: (message: string) => void;
};

export function imageType(type: string) {
  return ["image/png", "image/jpeg", "image/webp", "image/gif"].includes(type.toLowerCase());
}

export function sizeLabel(bytes: number) {
  return bytes < 1024 * 1024 ? `${Math.max(1, Math.ceil(bytes / 1024))} KB` : `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
