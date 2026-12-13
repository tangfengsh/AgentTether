import assert from "node:assert/strict";
import { test } from "node:test";
import { messageBlocks } from "./messageMarkup.ts";

test("recognizes a table and preserves escaped pipes, alignment and inline Markdown", () => {
  const source = "环节 | `master` | 说明\n:--- | :---: | ---:\n取消 | `a\\|b` | **先核对**\n";
  const blocks = messageBlocks("## 规则\n\n" + source + "\n\n[报告](/tmp/report.md)");
  assert.deepEqual(blocks.map((block) => block.kind), ["text", "table", "text"]);
  assert.deepEqual(blocks[1], {
    kind: "table", source: source.trimEnd(), headers: ["环节", "`master`", "说明"],
    rows: [["取消", "`a|b`", "**先核对**"]], align: ["left", "center", "right"],
  });
  const last = blocks[2];
  assert.ok(last?.kind === "text");
  assert.match(last.text, /\[报告\]\(\/tmp\/report.md\)/);
});

test("code retains its whitespace and does not render contained Markdown as a table", () => {
  const text = "  |a|b|  \n  |---|---|\n  |1|2|  ";
  assert.deepEqual(messageBlocks("````java extra\n" + text + "\n````\n"), [{ kind: "code", language: "java", text }]);
  assert.deepEqual(messageBlocks("~~~diff\n- old\n+ new"), [{ kind: "code", language: "diff", text: "- old\n+ new" }]);
});
