import React from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { useKeyboardPadding } from "../src/keyboard";

// Stand in for the two native modules. Window, layout and IME events arrive independently.
const heights = { window: 800, frame: 800, keyboard: 0 };
export const useWindowDimensions = () => ({ height: heights.window });
export const useSafeAreaFrame = () => ({ height: heights.frame });
export const Keyboard = {
  metrics: () => heights.keyboard ? { height: heights.keyboard } : undefined,
  addListener(event: string, notify: () => void) {
    window.addEventListener(event, notify);
    return { remove: () => window.removeEventListener(event, notify) };
  },
};

function Probe() {
  return <output>{useKeyboardPadding()}</output>;
}

const root = createRoot(document.body);
flushSync(() => root.render(<Probe />));

export function update(source: keyof typeof heights, height: number) {
  heights[source] = height;
  flushSync(() => {
    if (source === "keyboard") {
      window.dispatchEvent(new Event(height ? "keyboardDidShow" : "keyboardDidHide"));
    } else {
      root.render(<Probe />);
    }
  });
  return Number(document.querySelector("output")!.textContent);
}
