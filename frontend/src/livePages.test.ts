import assert from "node:assert/strict";
import { test } from "node:test";

import { LivePages } from "./livePages.ts";

const tick = () => new Promise<void>(resolve => setTimeout(resolve, 5));
function socket() {
  const frames: Array<{ id: number; kind: string; session?: string; space?: string }> = [];
  return { frames, send: (value: unknown) => { frames.push(JSON.parse(String(value)).page); } };
}

test("a stalled read can use a late live socket without touching the subscription", async () => {
  const pages = new LivePages(), live = socket(), parent = new AbortController();
  let stopped = false;
  const result = pages.read({ kind: "timeline", session: "s-current" }, parent.signal, signal =>
    new Promise<never>((_, reject) => signal!.addEventListener("abort", () => {
      stopped = true;
      reject(signal!.reason);
    })), 1);
  await tick();
  pages.connect(live);
  assert.deepEqual(live.frames, [{ id: 1, kind: "timeline", session: "s-current" }]);
  const request = live.frames[0]!;
  const data = { events: [], through: 8 };
  pages.receive(socket(), { ...request, data });
  pages.receive(live, { ...request, kind: "recent", data: [] });
  pages.receive(live, { ...request, data: {} });
  assert.equal(stopped, false);
  pages.receive(live, { ...request, data });
  assert.deepEqual(await result, data);
  assert.ok(stopped);
  assert.equal(parent.signal.aborted, false);
});

test("a fast response and authentication failure never start a second read", async () => {
  const pages = new LivePages(), live = socket(), parent = new AbortController();
  pages.connect(live);
  assert.deepEqual(await pages.read({ kind: "recent" }, parent.signal, async () => ["one"], 1), ["one"]);
  await assert.rejects(pages.read({ kind: "recent" }, parent.signal, async () => { throw new Error("401"); }, 1), /401/);
  await tick();
  assert.deepEqual(live.frames, []);
});

test("aborting or losing a socket discards late data and preserves the GET's own error", async () => {
  const pages = new LivePages(), live = socket(), parent = new AbortController();
  pages.connect(live);
  let deny!: () => void;
  const result = pages.read({ kind: "summary", session: "s-1" }, parent.signal, () =>
    new Promise<string>((_, reject) => { deny = () => reject(new Error("403")); }), 1);
  await tick();
  const frame = live.frames[0]!;
  pages.receive(live, { ...frame, data: { id: "s-other" } });
  pages.disconnect(live);
  const replacement = socket();
  pages.connect(replacement);
  assert.equal(replacement.frames.length, 0);
  pages.receive(live, { ...frame, data: { id: "s-1" } });
  deny();
  await assert.rejects(result, /403/);
  const request = pages.read({ kind: "acceptances", space: "default" }, parent.signal, () => new Promise(() => {}), 1);
  await tick();
  assert.equal(replacement.frames[0]?.space, "default");
  parent.abort();
  await assert.rejects(request, { name: "AbortError" });
  pages.receive(replacement, { ...replacement.frames[0]!, data: [] });
});

test("independent calls with different spaces can complete out of order; HTTP can still win", async () => {
  const pages = new LivePages(), live = socket(), parent = new AbortController();
  pages.connect(live);
  let finish!: () => void;
  const first = pages.read({ kind: "recent", space: "space-1" }, parent.signal, () =>
    new Promise<string[]>(resolve => { finish = () => resolve(["first"]); }), 1);
  const second = pages.read({ kind: "recent", space: "space-2" }, parent.signal, () => new Promise(() => {}), 1);
  await tick();
  pages.receive(live, { ...live.frames[1]!, data: ["second"] });
  finish();
  assert.deepEqual(await Promise.all([first, second]), [["first"], ["second"]]);
  pages.receive(live, { ...live.frames[0]!, data: ["old"] });
});
