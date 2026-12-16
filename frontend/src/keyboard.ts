import { useSyncExternalStore } from "react";
import { Keyboard, useWindowDimensions } from "react-native";
import { useSafeAreaFrame } from "react-native-safe-area-context";
import { keyboardInset } from "./keyboardInset";

function subscribe(notify: () => void) {
  const show = Keyboard.addListener("keyboardDidShow", notify);
  const hide = Keyboard.addListener("keyboardDidHide", notify);
  return () => {
    show.remove();
    hide.remove();
  };
}

function keyboardHeight() {
  return Keyboard.metrics()?.height ?? 0;
}

export function useKeyboardPadding() {
  const height = useSyncExternalStore(subscribe, keyboardHeight);
  // Android window metrics follow rotation and split screen independently of the IME.
  // The root provider measures the actual layout before SafeAreaView adds its padding.
  const window = useWindowDimensions();
  const frame = useSafeAreaFrame();
  return keyboardInset(height, window.height, frame.height);
}
