import assert from "node:assert/strict";
import { test } from "node:test";
import { hasReportReference, isHarmonyPackage, isReportImage, messageImageParts, messageSpans, parseReportLink } from "./reportLinks.ts";

test("image links can select a preview while report documents keep their link behavior", () => {
  assert.equal(isReportImage({ localFile: "C:/Reports/Screen Shot.PNG" }), true);
  assert.equal(isReportImage({ url: "http://localhost:8080/latest.webp?size=large#view" }), true);
  assert.equal(isReportImage({ url: "http://localhost:8080/view?name=latest.png" }), false);
  assert.equal(isReportImage({ artifact: "/tmp/report.html" }), false);
});

test("conversation reports include local paths as individual links", () => {
  const message = String.raw`[五站复测与截图](/Users/test/artifacts/test-report.md) · [交付报告](<C:\Work Area\summary.md:12>)`;
  const links = message.split(messageSpans).map(parseReportLink).filter(Boolean);
  assert.deepEqual(links.map((link) => [link?.label, link?.localFile]), [
    ["五站复测与截图", "/Users/test/artifacts/test-report.md"],
    ["交付报告", String.raw`C:\Work Area\summary.md:12`],
  ]);
  assert.equal(hasReportReference(message), true);
  assert.equal(hasReportReference("Open https://example.test/report.pdf"), false);
});

test("file URLs, relative links, and loopback links remain distinct", () => {
  const message = "Files file:///Users/test/shot%201.png and [notes](./notes.md) or [server](http://localhost:8790/).";
  const links = message.split(messageSpans).map(parseReportLink).filter(Boolean);
  assert.deepEqual(links.map((link) => link?.localFile ?? link?.url), [
    "file:///Users/test/shot%201.png",
    "./notes.md",
    "http://localhost:8790/",
  ]);
});

test("LAN reports in a conversation keep their label, query and fragment", () => {
  const lan = "http://192.168.1.20:60284/run?id=fixture#results";
  const message = "测试通过。[局域网测试报告与截图](" + lan + ") · <http://[fd12::4]:8787/view>";
  assert.deepEqual(message.split(messageSpans).map(parseReportLink).filter(Boolean), [
    { label: "局域网测试报告与截图", url: lan },
    { label: "http://[fd12::4]:8787/view", url: "http://[fd12::4]:8787/view" },
  ]);
  assert.equal(hasReportReference(message), true);
  for (const address of ["http://8.8.8.8:80/run", "http://169.254.169.254:80/run", "http://192.168.1.2:0/run", "http://192.168.1.012:80/run"]) {
    assert.equal(hasReportReference("[报告](" + address + ")"), false, address);
  }
});

test("inline images use the local reference from an assistant message", () => {
  const image = "C:/Users/test/.codex/visualizations/2026/12/03/thread/requirement.png";
  const rest = "\n[原图](" + image + ")\n`![代码](./fixture.png)`\n![远程](https://example.test/image.png)";
  const parts = messageImageParts("需求图\n![箱位容量](" + image + ")" + rest);
  assert.deepEqual(parts, ["需求图\n", { label: "箱位容量", localFile: image, leading: undefined }, rest]);
});

test("local Harmony installers are distinct from documents and report URLs", () => {
  for (const localFile of ["/build/app.hap", "file:///build/app%2EHAP", "./v1.hap#info", "C:/work/test.HAP:3"]) {
    assert.equal(isHarmonyPackage({ localFile }), true);
  }
  assert.equal(isHarmonyPackage({ localFile: "./app.hap.md" }), false);
  assert.equal(isHarmonyPackage({ url: "http://localhost:8080/index?name=test.hap" }), false);
});
