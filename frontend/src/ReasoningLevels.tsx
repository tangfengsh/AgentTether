import React, { useRef, useState } from "react";
import { Pressable, StyleSheet, Text, useWindowDimensions, View, type KeyDownEvent, type PointerEvent } from "react-native";

import type { CodexModel } from "./api";
import { label } from "./i18n";
import { PickerIcon } from "./ModelIcon";
import { colors, common } from "./ui";

const effortLabels = new Map([
  ["none", "关闭思考"], ["minimal", "极低"], ["low", "低"], ["medium", "中"],
  ["high", "高"], ["xhigh", "很高"], ["max", "最高"], ["ultra", "极致"], ["persistent", "持续"],
]);

export function reasoningLabel(effort: string) {
  return label(effortLabels.get(effort) ?? effort);
}

// Only capture a horizontal drag. Ordinary taps, screen readers and vertical scrolling
// keep their normal Pressable behavior. In a workflow a single choice closes the picker.
function useLevelDrag(levels: string[], choose: (level: string) => void) {
  const start = useRef<{ id: number; x: number; y: number; left: number; width: number; moved: boolean } | null>(null);
  const [preview, setPreview] = useState<number>();
  const clear = () => { start.current = null; setPreview(undefined); };
  const indexAt = (x: number) => {
    const { left, width } = start.current!;
    return Math.max(0, Math.min(levels.length - 1, Math.floor((x - left) * levels.length / width)));
  };
  const handlers = {
    onPointerDown({ currentTarget, nativeEvent: e }: PointerEvent) {
      if (!e.isPrimary || e.button !== 0 || typeof currentTarget === "number") return;
      const { left, width } = currentTarget.getBoundingClientRect();
      start.current = { id: e.pointerId, x: e.clientX, y: e.clientY, left, width, moved: false };
    },
    onPointerMove({ currentTarget, nativeEvent: e }: PointerEvent) {
      const from = start.current;
      if (!from || from.id !== e.pointerId || typeof currentTarget === "number") return;
      if (!from.moved) {
        const dx = Math.abs(e.clientX - from.x), dy = Math.abs(e.clientY - from.y);
        if (dy > dx && dy > 6) return clear();
        if (dx < 6) return;
        currentTarget.setPointerCapture(e.pointerId);
        from.moved = true;
      }
      setPreview(indexAt(e.clientX));
    },
    onPointerUp({ nativeEvent: e }: PointerEvent) {
      if (start.current?.id !== e.pointerId) return;
      if (start.current.moved) choose(levels[indexAt(e.clientX)]!);
      clear();
    },
    onPointerCancel: clear,
    onPointerLeave: () => { if (!start.current?.moved) clear(); },
  };
  return { preview, handlers };
}

export function ReasoningLevels({ model, value, choose, inherit, inline }: {
  model: CodexModel; value?: string; choose: (level: string) => void; inherit?: string; inline?: boolean;
}) {
  const choices = model.reasoningEfforts ?? [];
  const fallback = model.defaultReasoningEffort;
  const levels = !fallback && inherit ? ["", ...choices] : choices;
  const titles = levels.map(level => level ? reasoningLabel(level) : inherit!);
  const { handlers, preview } = useLevelDrag(levels, choose);
  const buttons = useRef<(React.ComponentRef<typeof View> | null)[]>([]);
  const { width, fontScale } = useWindowDimensions();
  const [measured, setMeasured] = useState(0);
  // A scale is only meaningful for ordered levels. Longer translations and custom levels
  // need more room, and an inherited value isn't a point on a numeric scale.
  const cell = (measured || Math.min(width - 56, 440)) / levels.length;
  const scale = levels.length > 2 && cell >= 36 && levels.every((level, i) =>
    effortLabels.has(level) && titles[i]!.replace(/[^\x00-\x7f]/g, "xx").length * 7 * fontScale + 6 <= cell);
  const selected = (scale ? preview : undefined) ?? levels.indexOf(value ?? "");
  const basis = levels.length > 6 ? "22%" : levels.length > 4 ? "30%" : "20%";
  const reset = !!fallback && choices.includes(fallback) && value !== fallback;
  const defaultText = fallback && (reset
    ? label("恢复默认") + " · " + reasoningLabel(fallback)
    : label("默认 {p0}", { p0: reasoningLabel(fallback) }));
  function keyDown(event: KeyDownEvent, i: number) {
    if (inline) return;
    const key = event.nativeEvent.key;
    const step = key === "ArrowRight" || key === "ArrowDown" ? 1 : key === "ArrowLeft" || key === "ArrowUp" ? -1 : 0;
    if (!step) return;
    event.preventDefault();
    const next = (i + step + levels.length) % levels.length;
    buttons.current[next]?.focus();
    choose(levels[next]!);
  }
  return <View testID="model-efforts" onLayout={e => setMeasured(e.nativeEvent.layout.width)}>
    <View style={styles.levelHeader}>
      <Text style={styles.caption}>{label("思考级别")}</Text>
      {!!fallback && <Pressable accessibilityRole="button" accessibilityLabel={defaultText}
        disabled={!reset} accessibilityState={{ disabled: !reset }} onPress={() => choose(fallback)}
        style={({ pressed }) => [styles.reset, pressed && styles.inactive]}>
        {reset && <PickerIcon name="reset" size={15} color={colors.accent} />}
        <Text style={[styles.hint, reset && styles.accent]}>{defaultText}</Text>
      </Pressable>}
    </View>
    <View accessibilityRole={inline ? undefined : "radiogroup"} accessibilityLabel={label("思考级别")}
      testID={scale ? "model-effort-scale" : "model-effort-options"} {...(scale && handlers)}
      style={scale ? styles.track : styles.segments}>
      {levels.map((level, i) => {
        const title = titles[i]!;
        const checked = i === selected;
        return <Pressable key={level} accessibilityRole={inline ? "button" : "radio"}
          accessibilityLabel={!inline && level === fallback ? label("{p0}（默认）", { p0: title }) : title}
          accessibilityState={inline ? { selected: checked } : { checked }} aria-checked={inline ? undefined : checked}
          ref={element => { buttons.current[i] = element; }}
          tabIndex={inline || checked || (selected < 0 && i === 0) ? 0 : -1}
          onKeyDown={event => keyDown(event, i)} onPress={() => choose(level)}
          style={({ pressed }) => scale ? styles.tick :
            [styles.segment, { flexBasis: basis }, checked && styles.segmentPicked, pressed && styles.inactive]}>
          {scale && <View style={styles.step}>
            {i > 0 && <View style={[styles.line, { left: 0 }, i <= selected && styles.filled]} />}
            {i < levels.length - 1 && <View style={[styles.line, { right: 0 }, i < selected && styles.filled]} />}
            {checked ? <View style={styles.halo}><View style={styles.knob} /></View> :
              <View style={[styles.dot, i < selected && styles.filled]} />}
          </View>}
          <Text style={[styles.optionText, checked && styles.pickedText, !scale && checked && styles.ink]}>{title}</Text>
        </Pressable>;
      })}
    </View>
  </View>;
}

const styles = StyleSheet.create({
  caption: { ...common.label, lineHeight: 20, flexShrink: 1 },
  hint: { ...common.muted, fontSize: 12, lineHeight: 17, flexShrink: 1 },
  accent: { color: colors.accent },
  inactive: { opacity: 0.55 },
  ink: { color: colors.ink },
  levelHeader: { ...common.row, flexWrap: "nowrap", justifyContent: "space-between", minHeight: 44, marginTop: -8 },
  reset: { flexDirection: "row", alignItems: "center", gap: 5, paddingLeft: 8, minHeight: 44, maxWidth: "60%" },
  track: { flexDirection: "row" },
  tick: { flex: 1, minWidth: 0, minHeight: 52, alignItems: "center", gap: 4 },
  step: { width: "100%", height: 24, justifyContent: "center", alignItems: "center" },
  line: { position: "absolute", width: "51%", height: 2, backgroundColor: colors.line },
  dot: { width: 7, height: 7, borderRadius: 4, backgroundColor: colors.line },
  filled: { backgroundColor: colors.accent },
  halo: { alignItems: "center", justifyContent: "center", width: 24, height: 24, borderRadius: 12, backgroundColor: colors.greenWash },
  knob: { width: 16, height: 16, borderRadius: 8, borderWidth: 5, borderColor: colors.accent, backgroundColor: colors.panel },
  segments: { flexDirection: "row", flexWrap: "wrap", gap: 4, backgroundColor: colors.bg, borderRadius: 14, padding: 4 },
  segment: { flexGrow: 1, minWidth: 60, minHeight: 44, paddingHorizontal: 3, paddingVertical: 4, alignItems: "center", justifyContent: "center", borderRadius: 11 },
  segmentPicked: { backgroundColor: colors.accent },
  optionText: { color: colors.subtle, fontSize: 13, lineHeight: 18, textAlign: "center", fontWeight: "500", maxWidth: "100%" },
  pickedText: { color: colors.accent, fontWeight: "700" },
});
