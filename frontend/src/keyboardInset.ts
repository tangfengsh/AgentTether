// Android 15 forces edge-to-edge, so `adjustResize` no longer shrinks the window and the
// keyboard event's `screenY` stays at the screen bottom. Compare the height measured before
// the keyboard opened with the current one: a window the system already resized only needs
// the leftover gap, an untouched window needs the full keyboard height.
export function keyboardInset(keyboardHeight: number, restingHeight: number, currentHeight: number) {
  if (!(keyboardHeight > 0)) return 0;
  const shrunk = Math.max(0, restingHeight - currentHeight);
  return Math.max(0, Math.round(keyboardHeight - shrunk));
}
