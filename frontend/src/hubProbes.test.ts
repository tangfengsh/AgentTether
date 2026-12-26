import assert from "node:assert/strict";
import { test } from "node:test";
import { probeHubs } from "./hubProbes.ts";

test("a fast paired primary leaves standby untouched", async () => {
  const calls: string[] = [];
  const first = await probeHubs(
    ["home", "office"],
    async (origin) => {
      calls.push(origin);
      return origin;
    },
    (errors) => errors[0]
  );
  assert.equal(first, "home");
  assert.deepEqual(calls, ["home"]);
});

test("a stalled primary cannot block a healthy paired standby", async () => {
  let cancelled = false;
  const selected = await probeHubs(
    ["home", "office"],
    (origin, signal) => {
      if (origin === "office") return Promise.resolve(origin);
      return new Promise<string>((_, reject) =>
        signal.addEventListener("abort", () => {
          cancelled = true;
          reject(Error("cancelled"));
        })
      );
    },
    (errors) => errors[0],
    undefined,
    10
  );
  assert.equal(selected, "office");
  assert.ok(cancelled);
});

test("a caller cancellation prevents additional probes and failed logins are evaluated together", async () => {
  const request = new AbortController();
  const calls: string[] = [];
  const pending = probeHubs(
    ["a", "b"],
    async (origin) => {
      calls.push(origin);
      request.abort();
      return origin;
    },
    (errors) => errors[0],
    request.signal
  );
  await assert.rejects(pending, /cancelled/);
  assert.deepEqual(calls, ["a"]);
  await assert.rejects(
    probeHubs(
      ["a", "b"],
      async (origin) => {
        throw new Error(origin);
      },
      (errors) => new Error(errors.map((e) => (e as Error).message).join("-"))
    ),
    /a-b/
  );
});
