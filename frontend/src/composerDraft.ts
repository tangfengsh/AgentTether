import type { DraftFile } from "./attachmentTypes";

export type ComposerFile = DraftFile & { id: string };
export type ComposerDraft = { id: string; text: string; model: string; reasoningEffort?: string; files: ComposerFile[] };
export type DraftFileInfo = Pick<ComposerFile, "id" | "name" | "size" | "image" | "mediaType">;
export type StoredComposerDraft = Omit<ComposerDraft, "files"> & { files: DraftFileInfo[] };

export function storeDraftInfo(draft: ComposerDraft): StoredComposerDraft {
  return { ...draft, files: draft.files.map(({ id, name, size, image, mediaType }) => ({ id, name, size, image, mediaType })) };
}

export function hasComposerDraft(draft: ComposerDraft) {
  return !!(draft.text || draft.files.length);
}
