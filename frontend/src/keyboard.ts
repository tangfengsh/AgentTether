import { useCallback, useEffect, useRef, useState } from "react";
import { Keyboard, Platform, type LayoutChangeEvent } from "react-native";
import { keyboardInset } from "./keyboardInset";

type Inset = { paddingBottom: number; onLayout: (event: LayoutChangeEvent) => void };

const listeners = new Set<(height: number) => void>();
let keyboardHeight = 0;
let started = false;

function listen() {
  if (started) return;
  started = true;
  Keyboard.addListener("keyboardDidShow", (event) => {
    keyboardHeight = event.endCoordinates.height;
    listeners.forEach((notify) => notify(keyboardHeight));
  });
  Keyboard.addListener("keyboardDidHide", () => {
    keyboardHeight = 0;
    listeners.forEach((notify) => notify(0));
  });
}

export function useKeyboardPadding(): Inset {
  const [paddingBottom, setPaddingBottom] = useState(0);
  const resting = useRef(0);
  const current = useRef(0);

  const sync = useCallback((height: number) => {
    setPaddingBottom(keyboardInset(height, resting.current, current.current));
  }, []);

  useEffect(() => {
    if (Platform.OS !== "android") return;
    listen();
    listeners.add(sync);
    sync(keyboardHeight);
    return () => { listeners.delete(sync); };
  }, [sync]);

  const onLayout = useCallback((event: LayoutChangeEvent) => {
    current.current = event.nativeEvent.layout.height;
    if (!keyboardHeight) resting.current = current.current;
    sync(keyboardHeight);
  }, [sync]);

  return { paddingBottom, onLayout };
}
