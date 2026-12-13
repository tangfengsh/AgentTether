import assert from "node:assert/strict";
import { test } from "node:test";

import { appLabels, messages } from "./messages.ts";

test("all UI locales contain each message and use the same placeholders", () => {
  const placeholders = (text: string) => [...text.matchAll(/\{\w+\}/g)].map(([value]) => value).sort();
  for (const [key, translations] of [...Object.entries(messages), ...Object.entries(appLabels)]) {
    assert.equal(translations.length, 5, key);
    for (const text of translations) {
      assert.ok(text.trim(), key);
      assert.deepEqual(placeholders(text), placeholders(translations[0]), key);
    }
  }
});
