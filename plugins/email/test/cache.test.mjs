import { test, expect, beforeEach } from "bun:test";
import { createFakeDex, installFakeDex } from "./fake-dex.mjs";
import {
  storeParsedMessage,
  searchMessages,
  readMessage,
  removeCachedMessage,
  getCachedMeta,
  READ_PAGE_CODE_POINTS,
} from "../mail/lib/cache.ts";

const NS_A = "11111111-1111-4111-8111-111111111111";
const NS_B = "22222222-2222-4222-8222-222222222222";
const scopeA = { account: "alice@example.test", namespace: NS_A };
const scopeB = { account: "bob@example.test", namespace: NS_B };

function parsed(id, overrides = {}) {
  return {
    id,
    threadId: `thread-${id}`,
    labelIds: ["INBOX"],
    from: "Sender <sender@example.test>",
    fromAddress: "sender@example.test",
    replyTo: "",
    replyToAddress: "",
    to: "alice@example.test",
    cc: "",
    subject: `Subject ${id}`,
    date: "Mon, 01 Jan 2024 00:00:00 +0000",
    internalDate: 1704067200000 + Number(id.replace(/\D/g, "") || 0),
    occurredAt: "2024-01-01T00:00:00.000Z",
    snippet: `Snippet ${id}`,
    messageId: `<${id}@example.test>`,
    references: "",
    inReplyTo: "",
    body: `Body ${id}`,
    ...overrides,
  };
}

let fake;
beforeEach(() => {
  fake = installFakeDex(createFakeDex());
});

test("search and paged read return untrusted cached messages through a synthetic scope", async () => {
  await storeParsedMessage(scopeA, parsed("m1", { subject: "Invoice", body: "Total due 42", internalDate: 3000 }));
  await storeParsedMessage(scopeA, parsed("m2", { subject: "Lunch", body: "Meet at noon", internalDate: 1000 }));
  await storeParsedMessage(scopeA, parsed("m3", { subject: "Report", body: "Quarterly numbers", internalDate: 2000 }));

  const all = await searchMessages(scopeA, { limit: 2, offset: 0 });
  expect(all.isError).toBe(false);
  const allData = JSON.parse(all.content);
  expect(allData.notice).toContain("untrusted");
  expect(allData.untrustedData.total).toBe(3);
  expect(allData.untrustedData.items.map((item) => item.message)).toEqual(["m1", "m3"]);

  const next = JSON.parse((await searchMessages(scopeA, { limit: 2, offset: 2 })).content);
  expect(next.untrustedData.items.map((item) => item.message)).toEqual(["m2"]);

  const byBody = JSON.parse((await searchMessages(scopeA, { query: "QUARTERLY" })).content);
  expect(byBody.untrustedData.total).toBe(1);
  expect(byBody.untrustedData.items[0].message).toBe("m3");

  const read = await readMessage(scopeA, { message: "m1" });
  expect(read.isError).toBe(false);
  const detail = JSON.parse(read.content).untrustedData;
  expect(detail.body).toBe("Total due 42");
  expect(detail.eof).toBe(true);
  expect(detail.subject).toBe("Invoice");
});

test("paged read uses Unicode characters and chunks bodies under the 1 MiB file read limit", async () => {
  const body = "🙂".repeat(300_000);
  await storeParsedMessage(scopeA, parsed("big", { body }));
  const meta = await getCachedMeta(scopeA, "big");
  expect(meta.bodyChars).toBe(300_000);
  expect(meta.bodyChunks).toBe(3);

  const first = JSON.parse((await readMessage(scopeA, { message: "big", offset: 0 })).content).untrustedData;
  expect([...first.body].length).toBe(READ_PAGE_CODE_POINTS);
  expect(first.body).toBe("🙂".repeat(READ_PAGE_CODE_POINTS));
  expect(first.nextOffset).toBe(READ_PAGE_CODE_POINTS);
  expect(first.eof).toBe(false);

  const nearEnd = JSON.parse((await readMessage(scopeA, { message: "big", offset: 299_998 })).content).untrustedData;
  expect(nearEnd.body).toBe("🙂🙂");
  expect(nearEnd.nextOffset).toBe(300_000);
  expect(nearEnd.eof).toBe(true);

  const past = JSON.parse((await readMessage(scopeA, { message: "big", offset: 400_000 })).content).untrustedData;
  expect(past.body).toBe("");
  expect(past.eof).toBe(true);
});

test("cache namespaces isolate accounts and deleted messages disappear", async () => {
  await storeParsedMessage(scopeA, parsed("only-a", { body: "Alice private body" }));
  await storeParsedMessage(scopeB, parsed("only-b", { body: "Bob private body" }));

  const searchA = JSON.parse((await searchMessages(scopeA, { query: "private" })).content).untrustedData;
  expect(searchA.items.map((item) => item.message)).toEqual(["only-a"]);
  const searchB = JSON.parse((await searchMessages(scopeB, { query: "private" })).content).untrustedData;
  expect(searchB.items.map((item) => item.message)).toEqual(["only-b"]);

  const crossed = await readMessage(scopeA, { message: "only-b" });
  expect(crossed.isError).toBe(true);
  expect(crossed.content).toContain("not in the authorized cache");

  await removeCachedMessage(scopeA, "only-a");
  expect((await searchMessages(scopeA, { query: "Alice" })).isError).toBe(false);
  const afterDelete = JSON.parse((await searchMessages(scopeA, { query: "Alice" })).content).untrustedData;
  expect(afterDelete.total).toBe(0);
  expect((await readMessage(scopeA, { message: "only-a" })).isError).toBe(true);

  const stillB = JSON.parse((await searchMessages(scopeB, { query: "Bob" })).content).untrustedData;
  expect(stillB.total).toBe(1);
});

test("search reports invalid scopes and arguments without reading another namespace", async () => {
  const injected = await searchMessages({ account: "alice@example.test", namespace: "../other" }, {});
  expect(injected.isError).toBe(true);
  expect(injected.content).toContain("namespace");
  const badLimit = await searchMessages(scopeA, { limit: 1000 });
  expect(badLimit.isError).toBe(true);
  const empty = await searchMessages(scopeA, {});
  expect(empty.isError).toBe(false);
  expect(JSON.parse(empty.content).untrustedData.total).toBe(0);
});
