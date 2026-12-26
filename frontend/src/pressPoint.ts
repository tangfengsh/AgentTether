import { Platform, type GestureResponderEvent } from "react-native";

// Web's Pressable passes a DOM click, while native uses local touch coordinates.
export function pressPoint(event: GestureResponderEvent, scale: number, width: number, height: number) {
  let { locationX: x, locationY: y } = event.nativeEvent;
  if (Platform.OS === "web") {
    const mouse = event.nativeEvent as unknown as MouseEvent;
    const bounds = (event.currentTarget as unknown as HTMLElement).getBoundingClientRect();
    x = mouse.detail ? mouse.clientX - bounds.left : bounds.width / 2;
    y = mouse.detail ? mouse.clientY - bounds.top : bounds.height / 2;
  }
  if (!Number.isFinite(x) || !Number.isFinite(y) || !(scale > 0)) return;
  return { x: Math.max(0, Math.min(width - 1, x / scale)), y: Math.max(0, Math.min(height - 1, y / scale)) };
}
