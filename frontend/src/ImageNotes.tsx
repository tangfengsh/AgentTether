import { fromByteArray, toByteArray } from "base64-js";
import React, { useEffect, useRef, useState } from "react";
import { Image, Pressable, Text, View, useWindowDimensions } from "react-native";
import Svg, { Circle, Image as Picture, Line, Polygon, Rect, Text as Caption } from "react-native-svg";
import type { DraftFile } from "./attachmentTypes";
import { pressPoint } from "./pressPoint";
import { label } from "./i18n";
import { Action, common, Dialog, Field, Notice } from "./ui";

type Point = { x: number; y: number };
type Mode = "pin" | "box" | "arrow" | "crop";
type Shape = { mode: Mode; start: Point; end: Point; note: string };
const tools = { pin: "编号", box: "画框", arrow: "箭头", crop: "裁剪" };
const red = "#eb3d2d";
const white = "#ffffff";

export function imageData(bytes: ArrayBuffer, mime: string) {
  return "data:" + mime + ";base64," + fromByteArray(new Uint8Array(bytes));
}
export function markupDraft(encoded: string): DraftFile {
  const bytes = new Uint8Array(toByteArray(encoded));
  return {
    name: "feedback.png",
    image: true,
    size: bytes.length,
    mediaType: "image/png",
    body: async () => bytes.buffer,
    preview: async () => "data:image/png;base64," + encoded,
  };
}

export function ImageNotes({ uri, submit, close }: { uri: string; submit: (file: DraftFile) => void; close: () => void }) {
  const svg = useRef<Svg>(null);
  const [mode, setMode] = useState<Mode>("pin");
  const [items, setItems] = useState<Shape[]>([]);
  const [note, setNote] = useState("");
  const [start, setStart] = useState<Point>();
  const [width, measure] = useState(0);
  const [source, loaded] = useState<{ width: number; height: number }>();
  const [error, fail] = useState("");
  const [busy, wait] = useState(false);
  const viewport = useWindowDimensions();
  const timeout = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => {
    Image.getSize(
      uri,
      (width, height) => loaded({ width, height }),
      () => fail(label("图片加载失败"))
    );
    return () => {
      clearTimeout(timeout.current);
      timeout.current = undefined;
    };
  }, [uri]);
  const crop = items.filter((i) => i.mode === "crop").at(-1);
  const left = crop ? Math.min(crop.start.x, crop.end.x) : 0,
    top = crop ? Math.min(crop.start.y, crop.end.y) : 0;
  const w = crop ? Math.abs(crop.start.x - crop.end.x) : (source?.width ?? 1);
  const h = crop ? Math.abs(crop.start.y - crop.end.y) : (source?.height ?? 1);
  const scale = Math.min(width / w, (viewport.height * 0.48) / h);
  const unit = Math.max(w, h) / 420;
  const exportScale = Math.min(2048 / Math.max(w, h), Math.max(1, 480 / Math.max(w, h)));
  function tap(x: number, y: number) {
    if (busy || !scale) return;
    const point = { x: left + x, y: top + y };
    if (mode !== "pin" && !start) {
      setStart(point);
      return;
    }
    if (mode === "crop" && start && (Math.abs(point.x - start.x) < 3 || Math.abs(point.y - start.y) < 3)) return;
    setItems([...items, { mode, start: start ?? point, end: point, note: note.trim() }]);
    setStart(undefined);
    setNote("");
  }
  function save() {
    if (!svg.current || !source || busy) return;
    wait(true);
    fail("");
    timeout.current = setTimeout(() => {
      timeout.current = undefined;
      wait(false);
      fail(label("图片导出失败"));
    }, 10000);
    svg.current.toDataURL(
      (raw) => {
        if (!timeout.current) return;
        clearTimeout(timeout.current);
        timeout.current = undefined;
        wait(false);
        try {
          submit(markupDraft(raw));
        } catch {
          fail(label("图片导出失败"));
        }
      },
      { width: Math.max(1, Math.round(w * exportScale)), height: Math.max(1, Math.round(h * exportScale)) }
    );
  }
  let pinNumber = 0;
  return (
    <Dialog bottom title={label("图片标注")} close={close} maxWidth={880}>
      <View style={common.row}>
        {(Object.keys(tools) as Mode[]).map((m) => (
          <Action
            key={m}
            dense
            selected={mode === m}
            label={label(tools[m])}
            onPress={() => {
              setMode(m);
              setStart(undefined);
            }}
          />
        ))}
        <Action
          dense
          kind="quiet"
          label={label("撤销")}
          disabled={!items.length && !start}
          onPress={() => (start ? setStart(undefined) : setItems(items.slice(0, -1)))}
        />
      </View>
      <Text style={common.muted}>
        {label(mode === "pin" ? "点按图片添加编号和说明" : start ? "再点一次确定终点" : "依次点按起点和终点")}
      </Text>
      <View onLayout={(e) => measure(e.nativeEvent.layout.width)} style={{ alignItems: "center", minHeight: 40 }}>
        {!!source && scale > 0 && (
          <Pressable
            accessibilityLabel={label("标注画布")}
            testID="notes-surface"
            onPress={(e) => {
              const point = pressPoint(e, scale, w, h);
              if (point) tap(point.x, point.y);
            }}
          >
            <View pointerEvents="none">
              <Svg width={w * scale} height={h * scale} viewBox={[left, top, w, h].join(" ")} ref={svg}>
                <Picture href={{ uri }} width={source.width} height={source.height} />
                {items.map(({ mode, start: a, end: b, note }, i) => {
                  const angle = Math.atan2(b.y - a.y, b.x - a.x);
                  const edge = (offset: number) =>
                    [b.x - Math.cos(angle + offset) * 15 * unit, b.y - Math.sin(angle + offset) * 15 * unit].join(",");
                  return (
                    mode !== "crop" && (
                      <React.Fragment key={i}>
                        {mode === "box" && (
                          <Rect
                            x={Math.min(a.x, b.x)}
                            y={Math.min(a.y, b.y)}
                            width={Math.abs(a.x - b.x)}
                            height={Math.abs(a.y - b.y)}
                            fill="none"
                            stroke={red}
                            strokeWidth={3 * unit}
                          />
                        )}
                        {mode === "arrow" && (
                          <>
                            <Line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke={red} strokeWidth={3 * unit} />
                            <Polygon points={[b.x + "," + b.y, edge(-0.45), edge(0.45)].join(" ")} fill={red} />
                          </>
                        )}
                        {mode === "pin" && (
                          <>
                            <Circle cx={a.x} cy={a.y} r={12 * unit} fill={red} stroke={white} strokeWidth={unit} />
                            <Caption
                              x={a.x}
                              y={a.y + 5 * unit}
                              fontSize={14 * unit}
                              fontWeight="bold"
                              textAnchor="middle"
                              fill={white}
                            >
                              {String(++pinNumber)}
                            </Caption>
                          </>
                        )}
                        {!!note && (
                          <Caption
                            x={Math.max(left + unit * 2, Math.min(a.x, left + w - unit * note.length * 13))}
                            y={a.y - top > 26 * unit ? a.y - 16 * unit : a.y + 27 * unit}
                            fontSize={14 * unit}
                            fill={red}
                            stroke={white}
                            strokeWidth={0.36 * unit}
                            fontWeight="bold"
                          >
                            {note}
                          </Caption>
                        )}
                      </React.Fragment>
                    )
                  );
                })}
                {start && <Circle cx={start.x} cy={start.y} r={5 * unit} fill={red} />}
              </Svg>
            </View>
          </Pressable>
        )}
      </View>
      {mode !== "crop" && <Field label={label("标注说明（可选）")} value={note} onChangeText={setNote} maxLength={26} />}
      {!!error && <Notice message={error} danger />}
      <Action label={label("添加到回复")} kind="primary" disabled={!source || busy || !!start} onPress={save} />
    </Dialog>
  );
}
