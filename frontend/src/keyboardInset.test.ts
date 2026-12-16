import assert from "node:assert/strict";
import { test } from "node:test";

import { keyboardInset } from "./keyboardInset.ts";

test("an untouched window is padded by the whole keyboard", () => {
  assert.equal(keyboardInset(900, 2000, 2000), 900);
});

test("a window the system already resized only needs the leftover gap", () => {
  assert.equal(keyboardInset(900, 2000, 1400), 300);
});

test("a fully resized window needs no padding", () => {
  assert.equal(keyboardInset(900, 2000, 1100), 0);
});

test("a hidden keyboard needs no padding", () => {
  assert.equal(keyboardInset(0, 2000, 2000), 0);
});

test("a window taller than its resting height is still padded by the keyboard", () => {
  assert.equal(keyboardInset(900, 2000, 2100), 900);
  assert.equal(keyboardInset(300, 2000, 2100), 300);
});
