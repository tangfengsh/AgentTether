// Only compensate for the part of the keyboard not covered by Android's window resize.
export function keyboardInset(keyboardHeight: number, windowHeight: number, frameHeight: number) {
  if (!(keyboardHeight > 0)) return 0;
  const shrunk = Math.max(0, windowHeight - frameHeight);
  return Math.max(0, Math.round(keyboardHeight - shrunk));
}
