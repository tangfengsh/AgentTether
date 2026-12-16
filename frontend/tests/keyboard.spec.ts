import { expect, test } from "@playwright/test";
import { buildSync } from "esbuild";
import { resolve } from "node:path";

declare const fixture: typeof import("./keyboardFixture");

test.beforeEach(async ({ page }) => {
  const entry = resolve("tests/keyboardFixture.tsx");
  const bundle = buildSync({
    entryPoints: [entry], bundle: true, write: false, globalName: "fixture",
    alias: { "react-native": entry, "react-native-safe-area-context": entry },
  });
  await page.addScriptTag({ content: bundle.outputFiles[0]!.text });
});

test("Android resize and keyboard notifications can arrive in either order", async ({ page }) => {
  expect(await page.evaluate(() => {
    const { update } = fixture;
    return [
      update("frame", 500), update("keyboard", 300), // layout first, complete resize
      update("keyboard", 0), update("frame", 700), update("keyboard", 300), // partial resize
      update("keyboard", 0), update("frame", 800),
      update("keyboard", 300), update("frame", 500), // keyboard first
    ];
  })).toEqual([0, 0, 0, 0, 200, 0, 0, 300, 0]);
});

test("rotation, reopening and split screen use the current window bounds", async ({ page }) => {
  expect(await page.evaluate(() => {
    const { update } = fixture;
    const portrait = update("keyboard", 300);
    update("frame", 400);
    update("window", 400);
    const landscape = update("keyboard", 180);
    const dismissed = update("keyboard", 0);
    const reopened = update("keyboard", 180);
    update("window", 320);
    const split = update("frame", 320);
    const partial = update("frame", 250);
    return { portrait, landscape, dismissed, reopened, split, partial };
  })).toEqual({ portrait: 300, landscape: 180, dismissed: 0, reopened: 180, split: 180, partial: 110 });
});
