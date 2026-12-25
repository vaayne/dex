import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
globalThis.definePlugin = (p) => p;
const plugin = (await import("./fxembed.ts")).default;
assert.deepEqual(plugin.tools.fetch, [{ origin: "https://api.fxtwitter.com", methods: ["GET"] }]);
const id = "2010751592346030461";
const author = { screen_name: "demo", id: "9999999999999999999" };
const item = {
  id,
  author,
  text: "test",
  created_at: "2026-01-12",
  media: { all: [{ url: "https://pbs.twimg.com/example" }] },
};
let calls = 0;
async function run(name, args, data, error, status = 200) {
  globalThis.dex = {
    fetch: async (req) => {
      calls++;
      assert.deepEqual(Object.keys(req).sort(), ["headers", "method", "timeoutMs", "url"]);
      assert.equal(req.method, "GET");
      assert.deepEqual(req.headers, {
        "User-Agent": "Dex-FxEmbed/1.1.1",
        Accept: "application/json",
      });
      const path = {
        profile: "profile/" + args.handle?.replace(/^@/, ""),
        recent: "profile/" + args.handle?.replace(/^@/, "") + "/statuses?count=10",
        status: "status/" + id,
        thread: "thread/" + id,
      }[name];
      assert.equal(req.url, "https://api.fxtwitter.com/2/" + path);
      if (data instanceof Error) throw data;
      return {
        status,
        body: typeof data === "string" ? data : JSON.stringify({ code: 200, ...data }),
      };
    },
  };
  const r = await plugin.handlers.tools[name]({ args });
  assert.equal(!!r.isError, !!error, r.content.slice(0, 80));
  assert.ok(Buffer.byteLength(r.content) <= 15000);
  const out = JSON.parse(r.content);
  assert.equal(out.error, error);
  return out;
}
for (const post of [
  123,
  "0",
  "https://x.com.evil/a/status/1",
  "https://me@twitter.com/a/status/1",
  "http://x.com/a/status/1",
  "https://x.com/a/status/1/more",
])
  await run("status", { post }, null, "INVALID_INPUT");
await run("profile", { handle: "demo/../status" }, null, "INVALID_INPUT");
await run("recent", { handle: "id:12/../jack" }, null, "INVALID_INPUT");
assert.equal(calls, 0);
const args = { post: id };
const url = "https://twitter.com/demo/status/" + id;
const result = await run(
  "status",
  { post: url + "?s=123#share" },
  { status: { ...item, quote: item, likes: 5, article: { preview_text: "excerpt" } } },
);
assert.equal(result.original_url, url);
assert.equal(result.status.article.state, "no_body");
assert.equal(result.status.article.body, undefined);
assert.equal(result.status.quote.id, id);
assert.equal(result.status.likes, 5);
assert.equal(result.status.media[0], item.media.all[0].url);
assert.equal((await run("profile", { handle: "@demo" }, { user: author })).user.id, author.id);
assert.equal(
  (await run("recent", { handle: "demo" }, { results: Array(14).fill(item) })).omitted,
  4,
);
const byId = { handle: "id:" + author.id };
assert.equal((await run("profile", byId, { user: author })).user.screen_name, "demo");
await run("profile", { handle: "id:12" }, { user: author }, "INVALID_RESPONSE");
assert.equal((await run("recent", byId, { results: [item] })).items[0].id, id);
await run("recent", byId, { results: [] }, "NO_DATA");
await run("thread", args, { status: item, thread: [] }, "NO_DATA");
for (const [code, why] of [
  [401, "ACCESS_DENIED"],
  [403, "ACCESS_DENIED"],
  [404, "NOT_FOUND_OR_UNAVAILABLE"],
  [429, "RATE_LIMITED"],
  [500, "UPSTREAM_FAILURE"],
]) {
  await run("status", args, {}, "HTTP_" + code + "_" + why, code);
  await run("status", args, { code }, "API_" + code + "_" + why);
}
const conflict = await run("recent", byId, { code: 500 }, "HTTP_404_NOT_FOUND_OR_UNAVAILABLE", 404);
assert.equal(conflict.http_status, 404);
assert.equal(conflict.api_code, 500);
const apiFailure = await run("recent", byId, { code: 500 }, "API_500_UPSTREAM_FAILURE");
assert.equal(apiFailure.http_status, 200);
assert.equal(apiFailure.api_code, 500);
await run("profile", byId, "<html>", "HTTP_503_UNAVAILABLE", 503);
await run("recent", byId, { results: "unexpected" }, "INVALID_RESPONSE");
await run("recent", byId, "", "NO_DATA", 204);
await run("status", args, new Error("context deadline exceeded"), "TIMEOUT");
await run("status", args, "<html>", "INVALID_RESPONSE");
await run("status", args, { status: { ...item, id: 1 } }, "INVALID_RESPONSE");
const article = process.argv[2]
  ? JSON.parse(readFileSync(process.argv[2], "utf8"))
  : { status: { ...item, article: { content: { blocks: [{ text: "文章".repeat(15000) }] } } } };
let offset = 0,
  body = "",
  pages = 0;
do {
  const a = (await run("status", { ...args, offset }, article)).status.article;
  body += a.body;
  offset = a.next_offset;
  assert.ok(++pages < 100);
} while (offset);
assert.equal(body, article.status.article.content.blocks.map((b) => b.text).join("\n"));
console.log(
  "PASS fixtures and article reassembly",
  process.argv[2] ? "captured API" : "synthetic",
  pages,
  body.length,
);
const foreign = { ...author, id: "123", screen_name: "unrelated" };
await run("recent", byId, { results: [{ ...item, author: foreign }] }, "IDENTITY_MISMATCH");
await run(
  "recent",
  { handle: "demo" },
  { results: [{ ...item, author: foreign }] },
  "IDENTITY_MISMATCH",
);
const repost = { ...item, author: foreign, reposted_by: author };
assert.equal((await run("recent", byId, { results: [repost] })).items[0].reposted_by.id, author.id);
await run("profile", { handle: "demo" }, { user: foreign }, "INVALID_RESPONSE");
await run("status", args, { status: { ...item, id: "12" } }, "INVALID_RESPONSE");
await run("thread", args, { status: { ...item, id: "12" }, thread: [item] }, "INVALID_RESPONSE");
await run("status", args, { status: null }, "NO_DATA");
await run("profile", byId, { user: null }, "NO_DATA");
await run(
  "status",
  args,
  { status: { ...item, article: { content: { blocks: [{}] } } } },
  "INVALID_RESPONSE",
);
for (const text of [
  "a".repeat(7999) + "😀尾",
  "中".repeat(3999) + "😀" + "中".repeat(6000),
  "a".repeat(8000),
]) {
  const data = { status: { ...item, text: "", article: { content: { blocks: [{ text }] } } } };
  let pos = 0,
    joined = "";
  do {
    const a = (await run("status", { ...args, offset: pos }, data)).status.article;
    assert.ok(a.body.isWellFormed());
    joined += a.body;
    pos = a.next_offset;
    if (pos) assert.equal(pos, joined.length);
  } while (pos);
  assert.equal(joined, text);
  await run("status", { ...args, offset: text.length }, data, "OFFSET_OUT_OF_RANGE");
}
await run("status", args, {}, "HTTP_429_RATE_LIMITED", 429);
assert.equal((await run("status", args, { status: item })).status.id, id);
console.log(
  "PASS identities, reposts, empty data, malformed blocks, UTF-16 boundaries and recovery",
);
const mixed = await run("recent", byId, { results: [{ ...item, author: foreign }, item] });
assert.equal(mixed.items.length, 1);
assert.equal(mixed.items[0].author.id, author.id);
assert.equal(mixed.omitted, 1);
await run(
  "status",
  { ...args, offset: 1 },
  { status: { ...item, article: { content: { blocks: [{ text: "😀x" }] } } } },
  "OFFSET_OUT_OF_RANGE",
);
await run("status", { ...args, offset: -1 }, {}, "INVALID_INPUT");
await run("status", args, { status: { ...item, media: { all: "bad" } } }, "INVALID_RESPONSE");
const huge = await run("status", args, {
  status: { ...item, text: "中".repeat(3999) + "😀" + "中".repeat(8000) },
});
assert.ok(huge.status.text_truncated && huge.status.text.isWellFormed());
const longList = await run("thread", args, {
  status: item,
  thread: Array(10).fill({ ...item, text: "中".repeat(1400) }),
});
assert.ok(longList.omitted > 0 && longList.items.length + longList.omitted === 10);
console.log("PASS mixed owners, invalid offset, malformed media, byte budget");
