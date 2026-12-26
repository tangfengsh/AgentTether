import assert from "node:assert/strict";
import { test } from "node:test";
import type { Session, ReplyStage } from "./api";
import type { ReplyRecord } from "./replyRecords";
import {
  markedRows,
  mergePlanned,
  moveItem,
  projectKey,
  queueDecision,
  quoteMessage,
  unread,
  type Queue,
} from "./organizer.ts";
import { feedRows, hubList, type HubSnapshot } from "./feedRows.ts";

function row(id: string, status = "idle"): Session {
  return {
    id,
    deviceId: "pc",
    projectId: "demo",
    source: "manual",
    agent: "codex",
    reference: id,
    updatedAt: 100,
    status,
    online: true,
  };
}

test("session marks keep stable order, hide locally and restore unread state", () => {
  const rows = [row("a"), row("b"), row("c", "running"), row("d")];
  const marks = {
    b: { pin: true, seen: 100, visited: 5 },
    c: { star: true, visited: 7 },
    d: { hidden: true, pin: true, star: true },
  };
  const ids = (mode: string) => markedRows(rows, marks, mode).map((r) => r.id);
  assert.deepEqual(ids("all"), ["b", "a", "c"]);
  assert.deepEqual(ids("star"), ["c"]);
  assert.deepEqual(ids("recent"), ["c", "b"]);
  assert.deepEqual(ids("running"), ["c"]);
  assert.deepEqual(ids("unread"), ["a"]);
  assert.deepEqual(ids("hidden"), ["d"]);
  assert.equal(unread(rows[1]!, { unread: true, seen: 100 }), true);
  assert.equal(unread({ ...rows[1]!, updatedAt: 101 }, marks.b), true);
  assert.notEqual(projectKey("A-B", "C"), projectKey("A", "B-C"));
  assert.equal(quoteMessage({ seq: 8, text: "one\ntwo" }), "> #8 one\n> two\n\n");
});

test("reordering and merging preserve model, effort and length bounds", () => {
  const a = { id: "a", model: "test", created: 1, text: "first" };
  const b = { ...a, id: "b", text: "second" };
  const items = [a, b];
  assert.deepEqual(moveItem(items, 1, 0), [b, a]);
  assert.deepEqual(items, [a, b]);
  assert.deepEqual(moveItem(items, 1, 5), items);
  assert.equal(mergePlanned([b, a])?.text, "second\n\nfirst");
  assert.equal(mergePlanned([a, { ...b, reasoningEffort: "high" }]), undefined);
  assert.equal(mergePlanned([a, { ...b, model: "other" }]), undefined);
  assert.equal(mergePlanned([a, { ...b, text: "x".repeat(2594) }]), undefined);
});

test("only idle sessions with confirmed receipts are advanced", () => {
  const next: Queue = { items: [{ id: "n", created: 500, text: "next", model: "m" }], awaiting: "p" };
  const receipt = (state: ReplyStage) => ({ id: "p", status: { state, revision: 2, id: "p" } }) as ReplyRecord;
  const decide = (state: ReplyStage, status = "idle", queue = next) => queueDecision(queue, status, receipt(state), 1000);
  for (const stage of ["accepted", "sending", "queued", "waiting_terminal", "received"] as const)
    assert.equal(decide(stage), "wait");
  for (const stage of ["unknown", "interrupted", "failed", "cancelled", "expired"] as const)
    assert.equal(decide(stage), "pause");
  assert.equal(queueDecision(next, "idle", undefined, 1000), "wait");
  assert.equal(queueDecision(next, "idle", { problem: "unconfirmed" } as ReplyRecord, 1000), "pause");
  assert.equal(decide("completed", "running"), "wait");
  assert.equal(decide("completed", "idle", { ...next, paused: true }), "wait");
  assert.equal(decide("completed", "idle", { ...next, sending: "n" }), "recover");
  assert.equal(decide("completed"), "send");
  assert.equal(queueDecision(next, "idle", receipt("completed"), 86401000), "pause");
  assert.equal(queueDecision({ ...next, sending: "n" }, "idle", receipt("completed"), 86401000), "pause");
});

test("the multi-Hub list deduplicates pairs, keeps distinct logins and prioritizes pending decisions", () => {
  const a = { origin: "https://home.example", scope: "A" },
    b = { origin: "https://office.example", scope: "A" };
  const c = { origin: a.origin, scope: "B" };
  assert.deepEqual(hubList(b, [a, b, c]), [b, c]);
  const snapshot: HubSnapshot = {
    hub: a,
    checked: 100,
    sessions: [row("one"), row("two", "running")],
    devices: [],
    approvals: [
      {
        sessionId: "one",
        id: "approval",
        deviceId: "pc",
        projectId: "demo",
        source: "manual",
        canApprove: true,
        remoteDecision: true,
        expiresAt: 300,
      },
    ],
  };
  const entries = feedRows([
    snapshot,
    { ...snapshot, hub: c, approvals: [] },
    { ...snapshot, error: "down" },
    {
      ...snapshot,
      hub: { origin: "https://revoked.example" },
      devices: [{ id: "pc", revoked: true, name: "old", online: false, platform: "linux", projects: [] }],
    },
  ]);
  assert.deepEqual(
    entries.map((r) => r.sessionId),
    ["one", "two", "two", "one"]
  );
  assert.equal(entries[0]!.approval?.id, "approval");
  assert.equal(new Set(entries.map((r) => r.key)).size, 4);
});
