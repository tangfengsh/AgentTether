import assert from "node:assert/strict";
import { test } from "node:test";

import { parseGitDiff } from "./gitDiff.ts";

test("the selected diff lines preserve both source and destination numbers", () => {
  const files = parseGitDiff([
    "diff --git a/review target.ts b/review target.ts",
    "--- a/review target.ts\t", "+++ b/review target.ts\t",
    "@@ -2,2 +3,3 @@", " unchanged", "-before", "+after", "+new line",
    "@@ -60 +62 @@", "-one", "+two", "\\ No newline at end of file", "",
  ].join("\n"));
  assert.equal(files[0]?.path, "review target.ts");
  assert.deepEqual(files[0]?.lines.filter((line) => line.kind !== "meta"), [
    { kind: "context", before: 2, after: 3, text: "unchanged", hunk: 1 },
    { kind: "remove", before: 3, text: "before", hunk: 1 },
    { kind: "add", after: 4, text: "after", hunk: 1 },
    { kind: "add", after: 5, text: "new line", hunk: 1 },
    { kind: "remove", before: 60, text: "one", hunk: 2 },
    { kind: "add", after: 62, text: "two", hunk: 2 },
  ]);
});

test("deleted and binary files keep the original Git path", () => {
  const files = parseGitDiff([
    'diff --git "a/quotes\\\" file.txt" "b/quotes\\\" file.txt"',
    '--- "a/quotes\\\" file.txt"', "+++ /dev/null", "@@ -1 +0,0 @@", "-deleted content",
    "diff --git a/file a.bin b/file a.bin", "Binary files a/file a.bin and b/file a.bin differ",
  ].join("\n"));
  assert.deepEqual(files.map((file) => file.path), ['quotes" file.txt', "file a.bin"]);
  assert.deepEqual(files[0]?.lines[1], { kind: "remove", before: 1, text: "deleted content", hunk: 1 });
});
