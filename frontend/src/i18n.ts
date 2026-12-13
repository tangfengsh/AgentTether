import { useSyncExternalStore } from "react";

import { appLabels, messages, type Translation } from "./messages";
import { readClientPreference, writeClientPreference } from "./platform";

export const languages = [
  { id: "en", name: "English" },
  { id: "zh-CN", name: "简体中文" },
  { id: "zh-TW", name: "繁體中文" },
  { id: "ja", name: "日本語" },
  { id: "ko", name: "한국어" },
] as const;

type Language = typeof languages[number]["id"];
type Preference = "system" | Language;
type Values = Record<string, string | number>;
const languageKey = "agenttether.language.v1";
const subscribers = new Set<() => void>();
let preference: Preference = "system";

export function systemLanguage(): Language {
  const hints = typeof navigator !== "undefined" && navigator.languages?.length
    ? navigator.languages : [Intl.DateTimeFormat().resolvedOptions().locale];
  for (const hint of hints) {
    const tag = hint.toLowerCase();
    const code = tag.split("-", 1)[0];
    if (code === "zh") return /-(?:hant|tw|hk|mo)(?:-|$)/.test(tag) ? "zh-TW" : "zh-CN";
    if (code === "en" || code === "ja" || code === "ko") return code;
  }
  return "en";
}

export function language(): Language {
  return preference === "system" ? systemLanguage() : preference;
}

function chooseLanguage(value: Preference) {
  preference = value;
  if (typeof document !== "undefined") document.documentElement.lang = language();
  for (const notify of subscribers) notify();
}

export async function restoreLanguage() {
  const saved = await readClientPreference(languageKey).catch(() => null);
  const option = languages.find((item) => item.id === saved);
  if (preference === "system") chooseLanguage(option?.id ?? "system");
}

export function setLanguage(next: Preference) {
  chooseLanguage(next);
  void writeClientPreference(languageKey, next).catch(() => {});
}

function subscribe(notify: () => void) {
  subscribers.add(notify);
  return () => { subscribers.delete(notify); };
}

export function useLanguage() {
  return useSyncExternalStore(subscribe, () => preference);
}

function display(row: Translation | undefined, fallback: string, values?: Values): string {
  const index = languages.findIndex((entry) => entry.id === language());
  const text = row?.[index] ?? row?.[0] ?? fallback;
  return values ? text.replace(/\{(\w+)\}/g, (placeholder, key: string) => String(values[key] ?? placeholder)) : text;
}

export function t(key: keyof typeof messages, values?: Values): string {
  return display(messages[key], key, values);
}

export function label(text: string, values?: Values): string {
  return display(appLabels[text], text, values);
}
