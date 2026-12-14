import React, { useEffect, useEffectEvent, useRef, useState, type CSSProperties } from "react";

import type { DictationButtonProps } from "./DictationButton";
import { label, language } from "./i18n";
import { colors } from "./ui";

type SpeechResult = { isFinal: boolean; 0: { transcript: string } };
type Recognition = {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  onresult: ((event: { results: ArrayLike<SpeechResult> }) => void) | null;
  onerror: ((event: { error: string }) => void) | null;
  onend: (() => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
};
type SpeechWindow = Window & {
  SpeechRecognition?: new () => Recognition;
  webkitSpeechRecognition?: new () => Recognition;
};
type Release = "send" | "edit" | "cancel";
type Gesture = { kind: "touch" | "pointer"; id: number; x: number; y: number };
type Capture = {
  recognizer: Recognition;
  target: string;
  gesture?: Gesture;
  choice: Release;
  released: boolean;
  ended: boolean;
  preview: string;
  final: string;
  timer?: ReturnType<typeof setTimeout>;
};

const unavailableErrors = new Set(["not-allowed", "service-not-allowed", "audio-capture", "language-not-supported", "network"]);
let browserRecognitionUnavailable = false;

function browserRecognition() {
  if (typeof window === "undefined" || !window.isSecureContext || browserRecognitionUnavailable) return;
  const { SpeechRecognition, webkitSpeechRecognition } = window as SpeechWindow;
  const recognizer = SpeechRecognition ?? webkitSpeechRecognition;
  return typeof recognizer === "function" ? recognizer : undefined;
}

function releaseChoice(capture: Capture, x: number, y: number): Release {
  const gesture = capture.gesture;
  if (gesture && gesture.y - y >= 32) return gesture.x - x >= 56 ? "cancel" : "edit";
  return capture.target ? "send" : "edit";
}

export default function DictationButton(props: DictationButtonProps) {
  const latest = useRef(props);
  latest.current = props;
  const current = useRef<Capture | undefined>(undefined);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const [blocked, setBlocked] = useState(false);
  const [overlay, setOverlay] = useState<{ choice: Release; processing: boolean; preview: string } | null>(null);
  const nativeVoice = props.desktop && typeof window !== "undefined" && !!window.AgentTetherVoiceTyping;
  const available = !nativeVoice && !blocked && !!browserRecognition();
  const windowsFallback = props.desktop && !available && !nativeVoice && typeof navigator !== "undefined" && /Windows/i.test(navigator.userAgent);

  function dispose(capture: Capture) {
    if (current.current !== capture) return false;
    current.current = undefined;
    clearTimeout(capture.timer);
    const { recognizer } = capture;
    recognizer.onresult = recognizer.onerror = recognizer.onend = null;
    if (!capture.ended) {
      try { recognizer.abort(); } catch { /* The browser may already have closed recognition. */ }
    }
    return true;
  }

  function cancel() {
    if (current.current && dispose(current.current)) setOverlay(null);
  }

  useEffect(() => {
    const leave = () => { if (document.hidden) cancel(); };
    window.addEventListener("pagehide", cancel);
    document.addEventListener("visibilitychange", leave);
    return () => {
      window.removeEventListener("pagehide", cancel);
      document.removeEventListener("visibilitychange", leave);
      if (current.current) dispose(current.current);
    };
  }, []);

  function show(capture: Capture) {
    setOverlay({ choice: capture.choice, processing: capture.released, preview: capture.preview });
  }

  function move(capture: Capture, x: number, y: number) {
    const choice = releaseChoice(capture, x, y);
    if (choice !== capture.choice) {
      capture.choice = choice;
      show(capture);
    }
  }

  function finish(capture: Capture) {
    if (!dispose(capture)) return;
    setOverlay(null);
    const text = capture.preview.trim();
    const { disabled, sendTarget, onDictated, onError } = latest.current;
    if (!text) {
      onError(label("未听到清晰语音，请重试"));
      return;
    }
    // A partial result can be kept for editing. Only the final result for the original target may be sent automatically.
    const send = capture.choice === "send" && capture.ended && text === capture.final.trim() &&
      !disabled && capture.target === sendTarget;
    onDictated(text, send);
  }

  function release(capture: Capture, choice: Release) {
    if (capture.released) return;
    if (choice === "cancel") { cancel(); return; }
    capture.choice = choice;
    capture.released = true;
    if (capture.ended) { finish(capture); return; }
    show(capture);
    capture.timer = setTimeout(() => finish(capture), 3500);
    try { capture.recognizer.stop(); } catch { finish(capture); }
  }

  function unavailable() {
    browserRecognitionUnavailable = true;
    setBlocked(true);
    latest.current.onError(label("当前浏览器无法语音识别"));
  }

  function start(gesture?: Gesture) {
    const Recognizer = browserRecognition();
    const { disabled, sendTarget, onError } = latest.current;
    if (!Recognizer || disabled || current.current) return false;
    let recognizer: Recognition;
    try { recognizer = new Recognizer(); } catch { unavailable(); return false; }
    const capture: Capture = {
      recognizer, target: sendTarget, gesture, choice: gesture && sendTarget ? "send" : "edit",
      released: false, ended: false, preview: "", final: "",
    };
    current.current = capture;
    recognizer.lang = language();
    recognizer.continuous = true;
    recognizer.interimResults = true;
    recognizer.onresult = ({ results }) => {
      if (current.current !== capture) return;
      const phrases = Array.from(results);
      capture.preview = phrases.map((item) => item[0]?.transcript ?? "").join("");
      capture.final = phrases.filter((item) => item.isFinal).map((item) => item[0]?.transcript ?? "").join("");
      show(capture);
    };
    recognizer.onend = () => {
      capture.ended = true;
      if (capture.released || !capture.gesture) finish(capture);
    };
    recognizer.onerror = ({ error }) => {
      if (!dispose(capture)) return;
      setOverlay(null);
      if (unavailableErrors.has(error)) unavailable();
      else latest.current.onError(label(error === "no-speech" ? "未听到清晰语音，请重试" : "语音识别中断，请重试"));
    };
    onError("");
    show(capture);
    try { recognizer.start(); } catch { cancel(); unavailable(); }
    return current.current === capture;
  }

  const beginTouch = useEffectEvent((event: TouchEvent) => {
    if (event.touches.length !== 1) return;
    const touch = event.changedTouches[0];
    if (!touch) return;
    if (event.cancelable) event.preventDefault();
    start({ kind: "touch", id: touch.identifier, x: touch.clientX, y: touch.clientY });
  });
  const trackTouch = useEffectEvent((event: TouchEvent) => {
    const capture = current.current;
    if (!capture || capture.released || capture.gesture?.kind !== "touch") return;
    const touch = Array.from(event.changedTouches).find((item) => item.identifier === capture.gesture?.id);
    if (!touch) return;
    if (event.cancelable) event.preventDefault();
    if (event.type === "touchcancel") cancel();
    else if (event.type === "touchend") release(capture, releaseChoice(capture, touch.clientX, touch.clientY));
    else move(capture, touch.clientX, touch.clientY);
  });
  useEffect(() => {
    const button = buttonRef.current;
    if (props.desktop || !available || !button) return;
    const begin = (event: TouchEvent) => beginTouch(event);
    const track = (event: TouchEvent) => trackTouch(event);
    // Touch events stay targeted at the pressed button as the finger leaves it.
    // Non-passive listeners keep the swipe from becoming a scroll in the WebView.
    button.addEventListener("touchstart", begin, { passive: false });
    button.addEventListener("touchmove", track, { passive: false });
    button.addEventListener("touchend", track);
    button.addEventListener("touchcancel", track);
    return () => {
      button.removeEventListener("touchstart", begin);
      button.removeEventListener("touchmove", track);
      button.removeEventListener("touchend", track);
      button.removeEventListener("touchcancel", track);
    };
  }, [available, props.desktop]);

  if (!available && !nativeVoice && !windowsFallback) return null;
  const buttonLabel = current.current && !current.current.gesture ? label("结束听写")
    : props.desktop ? label("语音输入") : label("按住说话");
  const hint = overlay?.processing ? label("正在等语音识别结果…")
    : overlay?.choice === "cancel" ? label("松手取消") : overlay?.choice === "send" ? label("松手发送") : label("松手改字");
  const disabled = (!overlay && props.disabled) || !!overlay?.processing;
  const tone = overlay?.choice === "cancel" ? colors.danger : overlay?.choice === "edit" ? colors.blue : colors.accent;

  return <span style={styles.holder}>
    <button ref={buttonRef} className="dictation-button" type="button"
      aria-label={buttonLabel} data-at-voice={nativeVoice ? "windows" : undefined}
      title={nativeVoice ? buttonLabel + " (Win + H)" : windowsFallback ? label("请按 Win + H 开始语音输入") : buttonLabel}
      disabled={disabled} aria-pressed={!!overlay}
      style={{ ...styles.button, ...(props.desktop && { width: 32, height: 32 }), ...(overlay && styles.pressed), ...(disabled && !overlay && styles.disabled) }}
      onContextMenu={(event) => event.preventDefault()}
      onPointerDown={(event) => {
        if (props.desktop || event.pointerType === "touch" || !event.isPrimary || event.button !== 0) return;
        event.preventDefault();
        if (!start({ kind: "pointer", id: event.pointerId, x: event.clientX, y: event.clientY })) return;
        try { event.currentTarget.setPointerCapture(event.pointerId); } catch { cancel(); }
      }}
      onPointerMove={(event) => {
        const capture = current.current;
        if (!capture || capture.released || capture.gesture?.kind !== "pointer" || capture.gesture.id !== event.pointerId) return;
        move(capture, event.clientX, event.clientY);
      }}
      onPointerUp={(event) => {
        const capture = current.current;
        if (!capture || capture.gesture?.kind !== "pointer" || capture.gesture.id !== event.pointerId) return;
        event.preventDefault();
        release(capture, releaseChoice(capture, event.clientX, event.clientY));
      }}
      onPointerCancel={(event) => {
        const gesture = current.current?.gesture;
        if (gesture?.kind === "pointer" && gesture.id === event.pointerId) cancel();
      }}
      onLostPointerCapture={(event) => {
        const capture = current.current;
        if (capture?.gesture?.kind === "pointer" && capture.gesture.id === event.pointerId && !capture.released) cancel();
      }}
      onClick={(event) => {
        if (nativeVoice) return; // The shell handles trusted clicks and focuses the reply field.
        if (windowsFallback) {
          buttonRef.current?.closest('[data-testid="reply-box"],[data-testid="dispatch-prompt"]')?.querySelector("textarea")?.focus();
          props.onError(label("请按 Win + H 开始语音输入"));
          return;
        }
        if (!props.desktop && event.detail !== 0) return;
        const capture = current.current;
        if (capture && !capture.gesture) release(capture, "edit");
        else if (!capture) start();
      }}
      onKeyDown={(event) => { if (event.key === "Escape") cancel(); }}>
      <span className="dictation-mic" aria-hidden="true"><span /></span>
    </button>
    {overlay && <span role="status" style={styles.hint}>
      <span style={{ ...styles.feedback, color: tone }}>
        <span className="dictation-wave" data-listening={!overlay.processing} aria-hidden="true"><i /><i /><i /></span>
        <strong>{current.current?.gesture || overlay.processing ? hint : label("再次点按结束听写")}</strong>
      </span>
      {!!overlay.preview.trim() && <span style={styles.preview}>{overlay.preview.trim()}</span>}
      {!!current.current?.gesture && !overlay.processing && <span style={styles.guides}>
        <span style={{ ...styles.guide, ...(overlay.choice === "cancel" && styles.cancelGuide) }}>
          <span aria-hidden="true">↖ </span>{label("左上滑取消")}
        </span>
        <span style={{ ...styles.guide, ...(overlay.choice === "edit" && styles.editGuide) }}>
          <span aria-hidden="true">↑ </span>{label("上滑改字")}
        </span>
      </span>}
    </span>}
  </span>;
}

const styles: Record<string, CSSProperties> = {
  holder: { display: "inline-flex", alignSelf: "flex-end", flexShrink: 0 },
  button: { display: "grid", placeItems: "center", width: 44, height: 44, boxSizing: "border-box", border: 0, borderRadius: "50%",
    background: "transparent", color: colors.subtle, padding: 0, touchAction: "none", userSelect: "none",
    WebkitTouchCallout: "none", WebkitTapHighlightColor: "transparent", cursor: "pointer" },
  pressed: { background: colors.greenWash, color: colors.accent },
  disabled: { opacity: 0.45, cursor: "default" },
  hint: { position: "absolute", zIndex: 2, left: 6, right: 6, bottom: "calc(100% + 8px)", boxSizing: "border-box",
    maxWidth: 344, marginInline: "auto", display: "grid", gap: 9, padding: "12px 14px", borderRadius: 16,
    boxShadow: "0 6px 22px " + colors.shadow,
    border: `1px solid ${colors.line}`, background: colors.panel, color: colors.text, fontSize: 14, pointerEvents: "none" },
  feedback: { display: "flex", alignItems: "center", gap: 8, minHeight: 19, lineHeight: "19px" },
  preview: { display: "-webkit-box", WebkitBoxOrient: "vertical", WebkitLineClamp: 2, overflow: "hidden",
    overflowWrap: "anywhere", lineHeight: "20px" },
  guides: { display: "grid", gridTemplateColumns: "1fr 1fr", gap: 7 },
  guide: { borderRadius: 8, padding: "7px 5px", textAlign: "center", color: colors.subtle, background: colors.raised, fontSize: 12 },
  cancelGuide: { color: colors.danger, background: colors.redWash },
  editGuide: { color: colors.blue, background: colors.blueWash },
};
