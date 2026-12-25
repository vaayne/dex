import { test, expect } from "bun:test";
import { readFileSync } from "node:fs";
import { Transpiler } from "bun";
import { runInNewContext } from "node:vm";
import type { Plugin, PluginDeclaration } from "./sdk";

function load(name: string, dex: object): Plugin {
  const source = readFileSync(new URL(`./${name}.ts`, import.meta.url), "utf8");
  const script = new Transpiler({ loader: "ts" }).transformSync(source);
  const declaration: PluginDeclaration = runInNewContext(
    script.replace("export default ", ""), { dex, definePlugin: (value: PluginDeclaration) => value },
  );
  return declaration.handlers;
}

const time = "2026-12-23T09:00:00Z";
const signature = `sha256=${"ab".repeat(32)}`;
const handle = "credential-handle";

test("a signed webhook returns a receipt key and record-only event data", async () => {
  const body = JSON.stringify({
    type: "release",
    objects: [{ type: "repo", key: "sample" }],
    occurredAt: time,
    summary: "Released",
    url: "https://example.test/release",
    author: { login: "owner", association: "OWNER" },
  });
  const base64 = Buffer.from(body).toString("base64");
  const plugin = load("webhook", {
    verifyHmac: async (request: object) => {
      expect(request).toEqual({ credential: handle, base64, signature });
      return true;
    },
  });
  const input = {
    method: "POST",
    headers: { "x-dex-delivery": ["one"], "x-dex-signature": [signature] },
    body,
    bodyBase64: base64,
    config: {},
    credentials: { webhookSecret: handle },
  };
  expect(await plugin.webhook!(input)).toEqual({
    response: { status: 204 },
    receiptKey: "delivery:one",
    events: [{
      type: "release",
      changeKey: "delivery:one",
      objects: [{ type: "repo", key: "sample" }],
      occurredAt: time,
      summary: "Released",
      url: "https://example.test/release",
    }],
  });
  const invalid = load("webhook", { verifyHmac: async () => false });
  expect(await invalid.webhook!(input)).toMatchObject({ response: { status: 401 }, events: [] });
});

test("GitHub uses the same change key for a signed review and a polled review", async () => {
  const review = {
    id: 8,
    state: "APPROVED",
    body: "great",
    commit_id: "abc",
    submitted_at: time,
    user: { login: "maintainer" },
    author_association: "MEMBER",
  };
  const plugin = load("github", {
    verifyHmac: async () => true,
    fetch: async (request: object) => {
      expect(request).toMatchObject({
        url: "https://api.github.com/repos/example/demo/pulls/3/reviews?per_page=100&page=1",
        method: "GET",
        credential: handle,
      });
      expect(request).not.toHaveProperty("headers.authorization");
      return { status: 200, headers: {}, body: JSON.stringify([review]) };
    },
  });
  const config = { repository: "example/demo", pulls: [3] };
  const result = await plugin.webhook!({
    method: "POST",
    headers: {
      "x-github-delivery": ["review"],
      "x-github-event": ["pull_request_review"],
      "x-hub-signature-256": [signature],
    },
    body: JSON.stringify({ action: "submitted", repository: { full_name: config.repository }, pull_request: { number: 3 }, review }),
    bodyBase64: "e30=",
    config,
    credentials: { webhookSecret: handle },
  });
  const page = await plugin.poll!({ config, credentials: { token: handle }, cursor: null });
  expect(result.events).toEqual(page.events);
  expect(page.events[0]).toMatchObject({ changeKey: "review:8", revision: "abc", author: { login: "maintainer", association: "MEMBER" } });
  expect(plugin.tools).toBeUndefined();
});

test("GitHub distinguishes passing checks from other completed checks", async () => {
  const plugin = load("github", { verifyHmac: async () => true });
  for (const [conclusion, type] of [["failure", "check_suite.completed"], ["success", "check_suite.passed"]]) {
    const result = await plugin.webhook!({
      method: "POST",
      headers: {
        "x-github-delivery": [conclusion],
        "x-github-event": ["check_suite"],
        "x-hub-signature-256": [signature],
      },
      body: JSON.stringify({
        action: "completed",
        repository: { full_name: "example/demo", id: 1 },
        check_suite: {
          id: 9, conclusion, updated_at: time, head_sha: "abc",
          pull_requests: [{ number: 3, base: { repo: { id: 1 } } }],
        },
      }),
      bodyBase64: "e30=",
      config: { repository: "example/demo" },
      credentials: { webhookSecret: handle },
    });
    expect(result.events[0]).toMatchObject({ type, revision: "abc", objects: [{ type: "pull_request", key: "3" }] });
  }
});

test("RSS builds a first baseline and drains new entries across pages", async () => {
  const item = (key: string) => ({ key, title: key, occurredAt: time, summary: "News" });
  let items = [item("old")];
  const url = "https://example.test/feed.xml";
  const plugin = load("rss", {
    fetch: async (request: object) => {
      expect(request).toMatchObject({ url, method: "GET" });
      return { status: 200, headers: {}, body: "<feed/>" };
    },
    parseFeed: async (request: object) => {
      expect(request).toEqual({ body: "<feed/>", url });
      return items;
    },
  });
  const request = { config: { url }, credentials: {}, cursor: null };
  const baseline = await plugin.poll!(request);
  expect(baseline.events).toEqual([]);
  items = [...Array.from({ length: 101 }, (_, index) => item(String(index))), item("old")];
  const first = await plugin.poll!({ ...request, cursor: baseline.cursor ?? null });
  expect(first.events).toHaveLength(100);
  expect(first.again).toBe(true);
  const second = await plugin.poll!({ ...request, cursor: first.cursor ?? null });
  expect(second.events).toHaveLength(1);
  expect(second.events[0]).toMatchObject({ type: "item.published", changeKey: "100", summary: "News" });
  expect((await plugin.poll!({ ...request, cursor: second.cursor ?? null })).events).toEqual([]);
});

test("GitHub records signed review requests separately by recipient, revision, and delivery", async () => {
  const plugin = load("github", { verifyHmac: async () => true });
  const sha = "a".repeat(40);
  const payload = {
    action: "review_requested",
    repository: { full_name: "example/demo" },
    pull_request: {
      number: 3,
      head: { sha },
      html_url: "https://github.com/example/demo/pull/3",
      updated_at: time,
    },
    requested_reviewer: { id: 8, login: "reviewer" },
  };
  async function deliver(delivery: string, data: object) {
    const body = JSON.stringify(data);
    return plugin.webhook!({
      method: "POST",
      headers: {
        "x-github-delivery": [delivery],
        "x-github-event": ["pull_request"],
        "x-hub-signature-256": [signature],
      },
      body,
      bodyBase64: Buffer.from(body).toString("base64"),
      config: { repository: "example/demo" },
      credentials: { webhookSecret: handle },
    });
  }

  const result = await deliver("one", payload);
  expect(result).toMatchObject({
    response: { status: 204 },
    receiptKey: "webhook:one",
    events: [{
      type: "pull_request.review_requested",
      objects: [{ type: "pull_request", key: "3" }],
      revision: sha,
      occurredAt: time,
      url: "https://github.com/example/demo/pull/3",
    }],
  });
  const [event] = result.events;
  expect(event).not.toHaveProperty("author");
  expect((await deliver("one", payload)).events[0].changeKey).toBe(event.changeKey);
  const team = await deliver("one", { ...payload, requested_reviewer: null, requested_team: { id: 8, slug: "reviewers" } });
  const otherReviewer = await deliver("one", { ...payload, requested_reviewer: { id: 9, login: "other" } });
  const newRevision = await deliver("one", { ...payload, pull_request: { ...payload.pull_request, head: { sha: "b".repeat(40) } } });
  const newRequest = await deliver("two", payload);
  expect(new Set([event, team.events[0], otherReviewer.events[0], newRevision.events[0], newRequest.events[0]].map((item) => item.changeKey)).size).toBe(5);

  expect(await deliver("one", { ...payload, repository: { full_name: "other/demo" } })).toMatchObject({
    response: { status: 400 },
    events: [],
  });
  expect((await deliver("one", { ...payload, action: "review_request_removed" })).events).toEqual([]);
  expect(await deliver("one", { ...payload, pull_request: { ...payload.pull_request, head: {} } })).toMatchObject({
    response: { status: 400 },
    events: [],
  });
});

test("FxEmbed reads public X data, pages articles, and preserves upstream errors", async () => {
  const author = { id: "123", screen_name: "example" };
  const status = {
    id: "42", text: "Post", created_at: time, author,
    article: { content: { blocks: [{ text: "x".repeat(7999) + "📬end" }] } },
  };
  let code = 200;
  const paths: string[] = [];
  const { tools } = load("fxembed", {
    fetch: async (request: { url: string; method: string }) => {
      expect(request.method).toBe("GET");
      expect(request).not.toHaveProperty("credential");
      const url = new URL(request.url);
      expect(url.origin).toBe("https://api.fxtwitter.com");
      paths.push(url.pathname);
      return {
        status: code,
        body: JSON.stringify({ code, status, user: author, thread: [status], results: [status] }),
      };
    },
  });
  async function read(name: string, args: object) {
    const result = await tools![name]({ args, config: {}, credentials: {}, operationKey: name });
    return JSON.parse(result.content);
  }
  const first = await read("status", { post: "https://x.com/example/status/42" });
  expect(first.status.article.next_offset).toBe(7999);
  expect((await read("status", { post: "42", offset: 7999 })).status.article.body).toBe("📬end");
  expect((await read("thread", { post: "42" })).items).toHaveLength(1);
  expect((await read("profile", { handle: "@example" })).user.id).toBe("123");
  expect((await read("recent", { handle: "id:123" })).items).toHaveLength(1);
  expect(paths).toEqual(["/2/status/42", "/2/status/42", "/2/thread/42", "/2/profile/example", "/2/profile/id:123/statuses"]);
  code = 429;
  expect((await read("status", { post: "42" })).error).toBe("HTTP_429_RATE_LIMITED");
});
