import assert from "node:assert/strict";
import { test } from "node:test";
import { desktopPairCode, hubOrigin, pairURL, parsePairURL, routeQuery, sessionRoute, webPairURL } from "./links.ts";

test("QR links carry only a trusted HTTPS origin and a one-time code", () => {
  const link = { origin: "https://hub.example.test:8443", code: "A".repeat(43) };
  assert.deepEqual(parsePairURL(pairURL(link)), link);
  assert.throws(() => hubOrigin("http://hub.example.test"));
  assert.throws(() => hubOrigin("https://user:secret@hub.example.test"));
  assert.throws(() => hubOrigin("https://hub.example.test/api"));
  assert.throws(() => parsePairURL(pairURL(link) + "&c=" + "B".repeat(43)));
  assert.throws(() => parsePairURL("https://fake.example.test/?q=pair"));
});

test("notification routes cannot pick an origin or pass arbitrary URLs", () => {
  const data = { sessionId: "t-task-abcd", approvalId: "approval-123", url: "https://other.example.test" };
  assert.deepEqual(sessionRoute(data), { sessionId: "t-task-abcd", approvalId: "approval-123" });
  assert.equal(routeQuery({ sessionId: "t-task-abcd", approvalId: "approval-123" }), "?session=t-task-abcd&approval=approval-123");
  assert.deepEqual(sessionRoute({ sessionId: "s-" + "A".repeat(43) }), { sessionId: "s-" + "A".repeat(43) });
  assert.equal(sessionRoute({ sessionId: "t-../../api", approvalId: "approval-123" }), null);
  assert.equal(sessionRoute({ sessionId: "https://other.example.test" }), null);
  assert.deepEqual(sessionRoute({ sessionId: "t-known", approvalId: "/admin" }), { sessionId: "t-known" });
});


test("a browser QR sends the one-time code in the URL fragment", () => {
  const origin = "https://hub.example.test:8443";
  const code = "A".repeat(43);
  const link = new URL(webPairURL({ origin, code }));
  assert.equal(link.origin, origin);
  assert.equal(link.pathname + link.search, "/");
  assert.equal(new URLSearchParams(link.hash.slice(1)).get("pair"), code);
  assert.throws(() => webPairURL({ origin, code: "bad" }));
});

test("desktop pairing accepts one copied code for the connected HTTPS Hub only", () => {
  const origin = "https://hub.example.test:8443";
  const code = "A".repeat(43);
  const link = webPairURL({ origin, code });
  assert.equal(desktopPairCode(` ${link}\r\n`, origin), code);
  assert.equal(desktopPairCode(link, "https://hub.example.test"), null);
  assert.equal(desktopPairCode(link + `&pair=${code}`, origin), null);
  assert.equal(desktopPairCode(`${origin}/?pair=${code}`, origin), null);
  assert.equal(desktopPairCode(`https://user@hub.example.test:8443/#pair=${code}`, origin), null);
});
test("a scoped notification cannot fall back to the active Hub when its scope is invalid", () => {
  const data = { sessionId: "t-member-" + "x".repeat(43), hubScope: "z".repeat(43) };
  assert.deepEqual(sessionRoute(data), data);
  assert.equal(sessionRoute({ ...data, hubScope: "https://untrusted.example.test" }), null);
  assert.equal(routeQuery(data).includes(data.hubScope), false);
});
