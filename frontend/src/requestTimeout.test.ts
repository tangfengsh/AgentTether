import assert from "node:assert/strict";
import { test } from "node:test";

import { RequestTimeoutError, timedRequest } from "./requestTimeout.ts";

function waitForAbort(signal: AbortSignal): Promise<never> {
  return new Promise((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), { once: true });
  });
}

test("a request deadline reports a timeout instead of the browser abort message", async () => {
  await assert.rejects(timedRequest(new AbortController().signal, 1, waitForAbort), RequestTimeoutError);
});

test("cancelling the caller leaves the cancellation distinct from a timeout", async () => {
  const caller = new AbortController();
  const result = timedRequest(caller.signal, 1000, waitForAbort);
  caller.abort();
  await assert.rejects(result, { name: "AbortError" });
});
