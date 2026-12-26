import React, { type ReactNode } from "react";
import { KeyboardAvoidingView, Modal, Platform, Pressable, ScrollView, StyleSheet, Text, TextInput, View, type StyleProp, type TextInputProps, type ViewStyle } from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";
import { label, useLanguage } from "./i18n";

const lightColors = {
  bg: "#f4f6f2",
  panel: "#ffffff",
  raised: "#edf1eb",
  line: "#d8e0d6",
  text: "#17241f",
  subtle: "#53685e",
  accent: "#126851",
  ink: "#ffffff",
  amber: "#805112",
  danger: "#ae3b35",
  blue: "#2a5f87",
  greenWash: "#e3f3e9",
  amberWash: "#fff1d5",
  blueWash: "#e8f0f8",
  redWash: "#feeceb",
  dangerBorder: "#edc1be",
  overlay: "#151e1980",
  shadow: "#17241f1f",
};

export const colors = Platform.OS === "web"
  ? Object.fromEntries(Object.keys(lightColors).map((name) => [name, "var(--at-" + name + ")"])) as typeof lightColors
  : lightColors;

export const common = StyleSheet.create({
  text: { color: colors.text, fontSize: 15, lineHeight: 22 },
  muted: { color: colors.subtle, fontSize: 13, lineHeight: 19 },
  title: { color: colors.text, fontSize: 32, lineHeight: 38, fontWeight: "700" },
  section: { color: colors.text, fontSize: 19, lineHeight: 24, fontWeight: "600" },
  label: { color: colors.text, fontSize: 14, fontWeight: "600" },
  block: { gap: 10 },
  row: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 8 },
  card: { backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 14, padding: 15, gap: 9 },
  code: { color: colors.text, fontSize: 13, lineHeight: 20, fontFamily: "monospace" },
});

type ActionKind = "primary" | "secondary" | "danger" | "quiet";

export function Action({ label, glyph, compact, dense, onPress, kind = "secondary", disabled = false, selected, role = "button" }: {
  label: string; glyph?: string; dense?: boolean; compact?: boolean; onPress: () => void; kind?: ActionKind; disabled?: boolean; selected?: boolean; role?: "button" | "radio" | "checkbox" | "tab";
}) {
  return (
    <Pressable
      accessibilityRole={role}
      accessibilityLabel={label}
      accessibilityState={{ disabled, ...(selected === undefined ? {} : { selected }) }}
      aria-checked={role === "radio" || role === "checkbox" ? !!selected : undefined}
      disabled={disabled}
      onPress={onPress}
      style={({ pressed }) => [styles.action, styles[kind], compact && styles.compactAction, !!glyph && styles.glyphAction, dense && styles.denseAction, dense && !!glyph && styles.denseGlyph, selected && styles.selected, pressed && styles.pressed, disabled && styles.disabled]}
    >
      <Text numberOfLines={compact ? 1 : undefined}
        style={[styles.actionLabel, !!glyph && styles.actionGlyph, dense && (glyph ? styles.smallIcon : styles.smallLabel), kind === "primary" && { color: colors.ink }, kind === "danger" && { color: colors.danger }]}>
        {glyph ?? label}
      </Text>
    </Pressable>
  );
}

export function Field({ label, multiline, style, ...props }: TextInputProps & { label: string }) {
  return (
    <View style={{ gap: 6, minWidth: 0 }}>
      <Text style={common.label}>{label}</Text>
      <TextInput
        {...props}
        accessibilityLabel={label}
        multiline={multiline}
        placeholderTextColor={colors.subtle}
        selectionColor={colors.accent}
        style={[styles.input, multiline && styles.multiline, style]}
      />
    </View>
  );
}

export function Chip({ children, tone = "neutral" }: { children: ReactNode; tone?: "neutral" | "good" | "warn" | "error" | "info" }) {
  const palette = {
    neutral: [colors.subtle, colors.raised], good: [colors.accent, colors.greenWash],
    warn: [colors.amber, colors.amberWash], error: [colors.danger, colors.redWash], info: [colors.blue, colors.blueWash],
  };
  const [color, backgroundColor] = palette[tone];
  return <Text style={[styles.chip, { color, backgroundColor }]}>{children}</Text>;
}

export function Notice({ message, danger = false }: { message: string; danger?: boolean }) {
  return <Text accessibilityRole={danger ? "alert" : "text"} accessibilityLiveRegion="polite"
    style={[styles.notice, { color: danger ? colors.danger : colors.subtle }]}>{message}</Text>;
}

export function Empty({ text }: { text: string }) {
  return <Text style={[common.muted, styles.empty]}>{text}</Text>;
}

export function Dialog({ title, close, closeLabel, headerActions, bodyKey, bodyHeight, toolbar, footer, bottom, maxWidth, panelStyle, children }: {
  title: string; close: () => void; closeLabel?: string; bodyKey?: string; toolbar?: ReactNode; footer?: ReactNode; children: ReactNode;
  bottom?: boolean; maxWidth?: number; bodyHeight?: number; headerActions?: ReactNode; panelStyle?: StyleProp<ViewStyle>;
}) {
  useLanguage();
  return (
    <Modal animationType="fade" transparent visible onRequestClose={close}>
      <SafeAreaView style={[styles.overlay, bottom && styles.sheetOverlay]}>
        <KeyboardAvoidingView style={[styles.dialogBounds, bottom && styles.sheetBounds]} behavior={Platform.OS === "ios" ? "padding" : undefined}>
        <View accessibilityViewIsModal style={[styles.dialog, maxWidth !== undefined && { maxWidth }, panelStyle]}>
          <View style={[common.row, { justifyContent: "space-between" }]}>
            <Text accessibilityRole="header" style={common.section}>{title}</Text>
            {headerActions ?? <Action label={closeLabel ?? label("关闭")} kind="quiet" onPress={close} />}
          </View>
          {toolbar}
          <ScrollView key={bodyKey} style={[styles.dialogBody, bodyHeight !== undefined && { height: bodyHeight }]}
            contentContainerStyle={common.block} keyboardShouldPersistTaps="handled">
            {children}
          </ScrollView>
          {footer}
        </View>
        </KeyboardAvoidingView>
      </SafeAreaView>
    </Modal>
  );
}

const styles = StyleSheet.create({
  action: { borderWidth: 1, borderColor: colors.line, borderRadius: 10, minHeight: 44, minWidth: 44, alignItems: "center", justifyContent: "center", paddingHorizontal: 12, paddingVertical: 7 },
  denseAction: { minWidth: 32, minHeight: 32, borderRadius: 8, paddingHorizontal: 9, paddingVertical: 4 },
  denseGlyph: { width: 32, height: 32, padding: 0, paddingHorizontal: 0, borderRadius: 16 },
  smallIcon: { fontSize: 20, lineHeight: 22 },
  smallLabel: { fontSize: 13, lineHeight: 18 },
  compactAction: { maxWidth: 90, paddingHorizontal: 8 },
  glyphAction: { width: 44, height: 44, paddingHorizontal: 0, paddingVertical: 0 },
  primary: { backgroundColor: colors.accent, borderColor: colors.accent },
  secondary: { backgroundColor: colors.raised },
  danger: { backgroundColor: colors.redWash, borderColor: colors.dangerBorder },
  quiet: { backgroundColor: "transparent", borderColor: "transparent" },
  selected: { borderColor: colors.accent, backgroundColor: colors.greenWash },
  pressed: { opacity: 0.78 },
  disabled: { opacity: 0.45 },
  actionLabel: { color: colors.text, fontWeight: "600", fontSize: 14 },
  actionGlyph: { fontSize: 24, lineHeight: 28 },
  input: { backgroundColor: colors.bg, borderColor: colors.line, borderWidth: 1, borderRadius: 10, color: colors.text, fontSize: 16, minHeight: 46, paddingHorizontal: 11, paddingVertical: 9 },
  multiline: { minHeight: 84, textAlignVertical: "top" },
  chip: { backgroundColor: colors.raised, paddingHorizontal: 8, paddingVertical: 4, borderRadius: 6, fontSize: 12, fontWeight: "600", alignSelf: "flex-start" },
  notice: { fontSize: 13, lineHeight: 19 },
  empty: { paddingVertical: 16 },
  overlay: { flex: 1, backgroundColor: colors.overlay, justifyContent: "center", alignItems: "center", padding: 16 },
  sheetOverlay: { padding: 10 },
  dialogBounds: { flex: 1, minHeight: 0, alignItems: "center", justifyContent: "center", width: "100%" },
  sheetBounds: { justifyContent: "flex-end" },
  dialogBody: { flexGrow: 0, flexShrink: 1, minHeight: 0 },
  dialog: { width: "100%", maxWidth: 440, maxHeight: "100%", padding: 18, backgroundColor: colors.panel, borderColor: colors.line, borderWidth: 1, borderRadius: 16, gap: 13 },
});
