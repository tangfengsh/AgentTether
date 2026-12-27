import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import type { Profile } from "./api";

type Fixture = typeof import("./hubSnapshot") & typeof import("./hubDirectory") & typeof import("./feedRows");

// Bundle the native client logic as shipped. Only device storage and network
// I/O are substituted so this can run without a phone or production logins.
async function nativeFixture(platform: "ios" | "web" = "ios"): Promise<Fixture> {
  const module = await build({
    stdin: {
      contents: 'export * from "./src/hubSnapshot"; export * from "./src/hubDirectory"; export * from "./src/feedRows";',
      resolveDir: process.cwd(),
    },
    write: false,
    bundle: true,
    platform: "node",
    format: "esm",
    plugins: [
      {
        name: "device",
        setup(b) {
          b.onResolve({ filter: /^(react-native|\.\/platform|\.\/transport)$/ }, (args) => ({
            namespace: "device",
            path: args.path,
          }));
          b.onLoad({ filter: /.*/, namespace: "device" }, () => ({
            contents: `
        export const Platform={OS:"${platform}"};
        const preferences=new Map();
        export const readClientPreference=async key=>preferences.get(key);
        export const writeClientPreference=async (key,value)=>preferences.set(key,value);
        export const migrateNotificationPreference=async()=>{};
        export const requestHTTPS=(url,options)=>fetch(url,options);
      `,
          }));
        },
      },
    ],
  });
  return import("data:text/javascript;base64," + Buffer.from(module.outputFiles[0]!.contents).toString("base64"));
}

test("WebView keeps the other route's shared login when the owner returns", async () => {
  const f = await nativeFixture("web");
  const pair = { home: "https://home.test", office: "https://office.test", id: "p".repeat(43), node: "home" as const };
  const owner = { replyScope: "a".repeat(43), hubPair: pair } as Profile;
  const member = { replyScope: "b".repeat(43), member: { Name: "fanson" }, hubPair: { ...pair, node: "office" } } as Profile;
  await f.rememberHub({ origin: pair.office }, member);
  await f.rememberHub({ origin: pair.home }, owner);
  const saved = await f.hubs();
  assert.equal(saved.length, 2);
  assert.deepEqual(f.directoryEntries(pair.home, owner, saved).map(h => h.role), ["所有者", "fanson"]);
  assert.deepEqual(f.directoryEntries(pair.office, member, saved).map(h => h.role), ["fanson", "所有者"]);
  assert.equal(f.directoryEntries(pair.home, owner, [{ origin: pair.office, scope: owner.replyScope }]).length, 1);
  assert.equal(f.directoryEntries(pair.home, owner, [{ origin: pair.office }]).length, 1);
});

test("native Hub snapshots isolate login tokens, scope member requests and fail over within a pair", async (t) => {
  const f = await nativeFixture();
  const pair = { home: "https://home.example", office: "https://office.example", id: "p".repeat(43), node: "home" as const };
  const owner = "o".repeat(43),
    member = "m".repeat(43);
  const personal = { origin: pair.home, token: "x".repeat(43), hubPair: pair };
  const shared = { origin: pair.home, token: "y".repeat(43) };
  await f.rememberHub(personal, { replyScope: owner, hubPair: pair } as Profile);
  await f.rememberHub(shared, { replyScope: member, member: { Name: "Teammate" } } as Profile);
  const list = await f.hubs();
  assert.equal(list.length, 2);
  const entries = f.directoryEntries(pair.office, { replyScope: owner, hubPair: { ...pair, node: "office" } } as Profile,
    [...list, { origin: pair.home }, { origin: pair.office }, { origin: "https://other.example" }]);
  assert.deepEqual(entries.map(h => [h.origin, h.scope]), [
    [pair.office, owner], [pair.home, member], ["https://other.example", undefined],
  ]);
  assert.deepEqual(await f.hubs(), list, "display grouping must not mutate saved logins");
  const paths: string[] = [];
  let revoked = false;
  t.mock.method(globalThis, "fetch", async (url: string, options: RequestInit) => {
    const { origin, pathname } = new URL(url);
    paths.push(origin + pathname);
    const auth = (options.headers as Headers).get("Authorization");
    const isOwner = auth === "Bearer " + personal.token;
    assert.equal(options.redirect, "error");
    assert.equal(options.credentials, "omit");
    if (!isOwner) {
      assert.equal(auth, "Bearer " + shared.token);
      assert.equal(origin, pair.home);
    }
    if (isOwner && origin === pair.home) return new Response("", { status: 503 });
    if (pathname === "/v1/app/me")
      return Response.json(
        isOwner
          ? { replyScope: owner, hubPair: { ...pair, node: "office" } }
          : { replyScope: revoked ? owner : member, memberWorkspace: true, member: { Name: "Teammate" } }
      );
    assert.equal(pathname.includes("/workspace/"), !isOwner);
    if (pathname.endsWith("/sessions"))
      return Response.json([{ id: "same", deviceId: "pc", title: isOwner ? "personal" : "shared" }]);
    if (pathname.endsWith("/devices")) return Response.json([{ id: "pc", name: "PC" }]);
    if (pathname.endsWith("/approvals")) return Response.json(isOwner ? [{ id: "a", sessionId: "same", deviceId: "pc" }] : []);
    throw Error(pathname);
  });
  const signal = new AbortController().signal;
  const pages = await Promise.all(list.map((h) => f.readHubSnapshot(h, signal)));
  assert.deepEqual(
    pages.map((p) => p.origin),
    [pair.office, pair.home]
  );
  const rows = f.feedRows(pages);
  assert.deepEqual(
    rows.map((r) => r.session?.title),
    ["personal", "shared"]
  );
  assert.equal(rows[0]?.approval?.id, "a");
  assert.equal(rows[1]?.hub.scope, member);
  revoked = true;
  const before = paths.length;
  await assert.rejects(f.readHubSnapshot(list[1]!, signal), /请重新连接/);
  assert.deepEqual(paths.slice(before), [pair.home + "/v1/app/me"]);
  await f.forgetHub(pair.home, member);
  await assert.rejects(f.storedLogin(list[1]!));
  assert.equal((await f.storedLogin(list[0]!)).token, personal.token);
});
