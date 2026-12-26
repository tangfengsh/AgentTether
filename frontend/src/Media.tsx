import React, { useEffect, useState } from "react";
import { Image, Pressable, StyleSheet, Text, useWindowDimensions, View, type ImageSourcePropType } from "react-native";
import { imageData } from "./ImageNotes";
import { label } from "./i18n";

import { downloadAttachment } from "./AttachmentPicker";
import { imageType, sizeLabel, type DraftFile } from "./attachmentTypes";
import { errorMessage, type API, type Attachment } from "./api";
import { Action, colors, common, Dialog, Notice } from "./ui";

export function ImagePreview({ title, source, close }: {
  title: string; source: ImageSourcePropType; close: () => void;
}) {
  const [state, setState] = useState<"loading" | "loaded" | "failed">("loading");
  const { height } = useWindowDimensions();
  return <Dialog title={title} close={close} closeLabel={label("关闭预览")} maxWidth={1040}>
    {state === "failed" ? <View style={common.block}>
      <Notice message={label("图片加载失败")} danger />
      <Action label={label("重试")} onPress={() => setState("loading")} />
    </View> : <>
      {state === "loading" && <Text style={common.muted} accessibilityLiveRegion="polite">{label("正在加载图片…")}</Text>}
      <Image source={source} accessibilityLabel={title} resizeMode="contain"
        style={[styles.reportImage, { height: Math.min(680, Math.round(height * 0.66)) }]}
        onLoad={() => setState("loaded")} onError={() => setState("failed")} />
    </>}
  </Dialog>;
}

export function DraftPreview({ file, remove, disabled, dense, annotate }: { annotate?: (uri:string)=>void; dense?: boolean; file: DraftFile; remove: () => void; disabled: boolean }) {
  const [uri, setURI] = useState("");
  useEffect(() => {
    let active = true;
    void file.preview?.().then((value) => { if (active) setURI(value); }).catch(() => {});
    return () => { active = false; };
  }, [file]);
  return <View style={[styles.draft, dense && styles.desktopDraft]}>
    {!!uri && <Pressable accessibilityRole="button" accessibilityLabel={label("标注图片") + " " + file.name} disabled={!annotate} onPress={() => annotate?.(uri)}><Image source={{ uri }} style={styles.thumbnail} resizeMode="cover" /></Pressable>}
    <View style={styles.fileName}>
      <Text style={dense ? common.muted : common.label} numberOfLines={1}>{file.name}</Text>
      {!dense && <Text style={common.muted}>{sizeLabel(file.size)}</Text>}
    </View>
    <Pressable accessibilityRole="button" accessibilityLabel={label("移除 {p0}", { p0: file.name })} onPress={remove} disabled={disabled} style={[styles.remove, dense && styles.smallRemove]}>
      <Text style={styles.removeText}>×</Text>
    </Pressable>
  </View>;
}

export function MessageAttachment({ api, sessionId, file, annotate }: { annotate?: (uri:string)=>void; api: API; sessionId: string; file: Attachment }) {
  const [preview, setPreview] = useState(false);
  const [broken, setBroken] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const source = api.attachmentSource(sessionId, file.id);
  const save = async () => {
    if (busy) return;
    setError("");
    setBusy(true);
    try { await downloadAttachment(api, sessionId, file); }
    catch (err) { setError(errorMessage(err)); }
    finally { setBusy(false); }
  };
  return <View style={styles.media}>
    {imageType(file.mediaType) && !broken ? (
      <Pressable accessibilityRole="button" accessibilityLabel={label("查看 {p0}", { p0: file.name })} onPress={() => setPreview(true)}>
        <Image source={source} accessibilityLabel={file.name} style={styles.inlineImage} resizeMode="contain" onError={() => setBroken(true)} />
      </Pressable>
    ) : (
      <Pressable accessibilityRole="button" accessibilityLabel={label("下载 {p0}", { p0: file.name })} disabled={busy} onPress={() => void save()} style={styles.file}>
        <View style={styles.fileName}>
          <Text style={common.label} numberOfLines={1}>{file.name}</Text>
          <Text style={common.muted}>{sizeLabel(file.size)}</Text>
        </View>
        <Text style={styles.download}>{busy ? label("读取中") : label("下载")}</Text>
      </Pressable>
    )}
    {!!error && !preview && <Notice message={error} danger />}
    {preview && <Dialog title={file.name} close={() => setPreview(false)}>
      <Image source={source} accessibilityLabel={file.name} style={styles.largeImage} resizeMode="contain" />
      {!!error && <Notice message={error} danger />}
      {annotate && <Action label={label("标注图片")} disabled={busy} onPress={() => {
        setBusy(true);
        void api.attachmentBytes(sessionId,file.id).then(bytes => {
          setPreview(false); annotate(imageData(bytes,file.mediaType));
        }).catch(e => setError(errorMessage(e))).finally(() => setBusy(false));
      }} />}
      <Action label={label("保存图片")} disabled={busy} onPress={() => void save()} />
    </Dialog>}
  </View>;
}

const styles = StyleSheet.create({
  media: { width: 300, maxWidth: "100%", gap: 5 },
  inlineImage: { width: "100%", height: 178, borderRadius: 10, backgroundColor: colors.raised },
  largeImage: { width: "100%", height: 300, maxHeight: "100%" },
  reportImage: { width: "100%", backgroundColor: colors.raised, borderRadius: 8 },
  file: { minHeight: 50, paddingHorizontal: 10, paddingVertical: 6, flexDirection: "row", alignItems: "center", gap: 8, borderWidth: 1, borderColor: colors.line, borderRadius: 10, backgroundColor: colors.panel },
  fileName: { flex: 1, minWidth: 0 },
  download: { color: colors.accent, fontWeight: "700" },
  desktopDraft: { maxWidth: 232, backgroundColor: colors.raised },
  smallRemove: { minWidth: 32, minHeight: 32 },
  draft: { minWidth: 130, maxWidth: "100%", flex: 1, flexBasis: 180, flexDirection: "row", alignItems: "center", backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 9, paddingLeft: 8, gap: 6 },
  thumbnail: { width: 30, height: 30, borderRadius: 4 },
  remove: { minWidth: 44, minHeight: 44, alignItems: "center", justifyContent: "center" },
  removeText: { color: colors.subtle, fontSize: 22 },
});
