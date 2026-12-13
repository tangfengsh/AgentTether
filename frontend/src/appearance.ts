import { useSyncExternalStore } from "react";

export const appearanceModes = ["system", "light", "dark"] as const;
export type AppearanceMode = typeof appearanceModes[number];

declare global {
  interface Window {
    AgentTetherAppearance?: { get(): string; set(mode: AppearanceMode): void };
  }
}

function subscribe(notify: () => void) {
  if (typeof window === "undefined") return () => {};
  window.addEventListener("agenttether-appearance-change", notify);
  return () => window.removeEventListener("agenttether-appearance-change", notify);
}

const appearance = () => typeof window === "undefined" ? undefined : window.AgentTetherAppearance;
const snapshot = () => appearance()?.get() ?? "";

export function useAppearancePreference() {
  const saved = useSyncExternalStore(subscribe, snapshot, () => "");
  const [preference, scheme] = (saved || "system:light").split(":") as [AppearanceMode, "light" | "dark"];
  return { available: !!saved, preference, scheme } as const;
}

export function setAppearancePreference(mode: AppearanceMode) {
  appearance()?.set(mode);
}
