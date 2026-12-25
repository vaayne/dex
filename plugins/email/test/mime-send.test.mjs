import { test, beforeEach, expect } from "bun:test";
import { createFakeDex, installFakeDex } from "./fake-dex.mjs";
import { storeParsedMessage } from "../mail/lib/cache.ts";
import { prepareOutgoing, outgoingDigest, sendWithConfirmation } from "../mail/lib/send.ts";

const NS = "33333333-3333-4333-8333-333333333333";
const scope = { account: "alice@example.test", namespace: NS };

function createHost(enabled = true) {
  const used = new Set();
  const captures = [];
  return {
    sendEnabled: enabled,
    used,
    captures,
    async consumeConfirmation(id) {
      if (used.has(id)) return false;
      used.add(id);
      return true;
    },
    async deliver(payload) {
      captures.push(payload);
    },
  };
}

async function approve(message, id, expiresAt = Date.now() + 60_000, namespace = NS) {
  return {
    id,
    kind: message.kind,
    account: message.account,
    namespace,
    digest: await outgoingDigest(message),
    expiresAt,
  };
}

function decodeRaw(base64url) {
  expect(base64url).toMatch(/^[A-Za-z0-9_-]+$/);
  const text = base64url.replace(/-/g, "+").replace(/_/g, "/");
  return Buffer.from(text + "=".repeat((4 - (text.length % 4)) % 4), "base64").toString("utf8");
}

function decodeMimeBody(raw) {
  const parts = raw.split("\r\n\r\n");
  const body = parts.slice(1).join("\r\n\r\n").replace(/\r\n/g, "");
  return Buffer.from(body, "base64").toString("utf8");
}

beforeEach(() => {
  installFakeDex(createFakeDex());
});

test("trusted confirmation sends one MIME message with bound account, recipients, and base64url body", async () => {
  const host = createHost(true);
  const args = {
    to: ["Bob@Example.test"],
    cc: ["carol@example.test"],
    bcc: ["dave@example.test"],
    subject: "Quarterly 报告",
    body: "Hello\nLine two — ✓",
  };
  const message = await prepareOutgoing(scope, "send", args);
  const confirmation = await approve(message, "confirm-1");
  const result = await sendWithConfirmation(scope, "send", args, confirmation, host);
  expect(result.isError).toBe(false);
  expect(JSON.parse(result.content).sent).toBe(true);
  expect(host.captures).toHaveLength(1);
  const captured = host.captures[0];
  expect(captured.kind).toBe("send");
  expect(captured.account).toBe("alice@example.test");
  const raw = decodeRaw(captured.rawBase64Url);
  expect(raw).toContain("From: <alice@example.test>\r\n");
  expect(raw).toContain("To: <bob@example.test>\r\n");
  expect(raw).toContain("Cc: <carol@example.test>\r\n");
  expect(raw).toContain("Bcc: <dave@example.test>\r\n");
  expect(raw).toMatch(/Subject: =\?UTF-8\?B\?/);
  expect(raw).toContain("MIME-Version: 1.0\r\n");
  expect(raw).toContain("Content-Type: text/plain; charset=UTF-8\r\n");
  expect(raw).toContain("Content-Transfer-Encoding: base64\r\n");
  expect(decodeMimeBody(raw)).toBe("Hello\r\nLine two — ✓");

  const plain = await prepareOutgoing(scope, "send", { to: ["bob@example.test"], subject: "Plain subject", body: "Plain" });
  const result2 = await sendWithConfirmation(scope, "send", { to: ["bob@example.test"], subject: "Plain subject", body: "Plain" }, await approve(plain, "confirm-2"), host);
  expect(result2.isError).toBe(false);
  expect(decodeRaw(host.captures[1].rawBase64Url)).toContain("Subject: Plain subject\r\n");
});

test("changing recipient, subject, or body after confirmation is refused without sending", async () => {
  const host = createHost(true);
  const intended = await prepareOutgoing(scope, "send", {
    to: ["bob@example.test"],
    subject: "Plan",
    body: "Original body",
  });
  const confirmation = await approve(intended, "confirm-bound");

  const changedRecipient = await sendWithConfirmation(
    scope,
    "send",
    { to: ["eve@example.test"], subject: "Plan", body: "Original body" },
    confirmation,
    host,
  );
  expect(changedRecipient.isError).toBe(true);
  expect(changedRecipient.content).toContain("does not match");

  const changedBody = await sendWithConfirmation(
    scope,
    "send",
    { to: ["bob@example.test"], subject: "Plan", body: "Changed body" },
    confirmation,
    host,
  );
  expect(changedBody.isError).toBe(true);

  const changedSubject = await sendWithConfirmation(
    scope,
    "send",
    { to: ["bob@example.test"], subject: "Other plan", body: "Original body" },
    confirmation,
    host,
  );
  expect(changedSubject.isError).toBe(true);
  expect(host.captures).toHaveLength(0);

  const correct = await sendWithConfirmation(
    scope,
    "send",
    { to: ["bob@example.test"], subject: "Plan", body: "Original body" },
    confirmation,
    host,
  );
  expect(correct.isError).toBe(false);
  expect(host.captures).toHaveLength(1);
});

test("a confirmation is single-use and cannot replay a send", async () => {
  const host = createHost(true);
  const args = { to: ["bob@example.test"], subject: "Once", body: "Only once" };
  const message = await prepareOutgoing(scope, "send", args);
  const confirmation = await approve(message, "confirm-once");
  expect((await sendWithConfirmation(scope, "send", args, confirmation, host)).isError).toBe(false);
  const replay = await sendWithConfirmation(scope, "send", args, confirmation, host);
  expect(replay.isError).toBe(true);
  expect(replay.content).toContain("already used");
  expect(host.captures).toHaveLength(1);
});

test("sending is disabled by default, expired confirmations fail, and header injection is rejected", async () => {
  const disabled = createHost(false);
  const args = { to: ["bob@example.test"], subject: "Off", body: "No sends" };
  const message = await prepareOutgoing(scope, "send", args);
  const confirmation = await approve(message, "confirm-disabled");
  const off = await sendWithConfirmation(scope, "send", args, confirmation, disabled);
  expect(off.isError).toBe(true);
  expect(off.content).toContain("disabled");
  expect(disabled.used.size).toBe(0);
  expect(disabled.captures).toHaveLength(0);

  const host = createHost(true);
  const expired = await approve(message, "confirm-expired", Date.now() - 1);
  expect((await sendWithConfirmation(scope, "send", args, expired, host)).isError).toBe(true);
  expect(host.captures).toHaveLength(0);

  const injection = await sendWithConfirmation(
    scope,
    "send",
    { to: ["bob@example.test"], subject: "Hello\r\nBcc: eve@example.test", body: "Body" },
    confirmation,
    host,
  );
  expect(injection.isError).toBe(true);
  expect(host.captures).toHaveLength(0);
});

test("reply binds threadId, recipient, reply headers, and target message", async () => {
  await storeParsedMessage(scope, {
    id: "m1",
    threadId: "thread-1",
    labelIds: ["INBOX"],
    from: "Bob <bob@example.test>",
    fromAddress: "bob@example.test",
    replyTo: "Reply Desk <reply@example.test>",
    replyToAddress: "reply@example.test",
    to: "alice@example.test",
    cc: "",
    subject: "Original topic",
    date: "Mon, 01 Jan 2024 00:00:00 +0000",
    internalDate: 1704067200000,
    occurredAt: "2024-01-01T00:00:00.000Z",
    snippet: "Original snippet",
    messageId: "<orig@example.test>",
    references: "<root@example.test>",
    inReplyTo: "<root@example.test>",
    body: "Original body",
  });
  await storeParsedMessage(scope, {
    id: "m2",
    threadId: "thread-2",
    labelIds: ["INBOX"],
    from: "Other <other@example.test>",
    fromAddress: "other@example.test",
    replyTo: "",
    replyToAddress: "",
    to: "alice@example.test",
    cc: "",
    subject: "Other topic",
    date: "Tue, 02 Jan 2024 00:00:00 +0000",
    internalDate: 1704153600000,
    occurredAt: "2024-01-02T00:00:00.000Z",
    snippet: "Other",
    messageId: "<other@example.test>",
    references: "",
    inReplyTo: "",
    body: "Other body",
  });

  const host = createHost(true);
  const args = { message: "m1", body: "Thanks!\nAlice" };
  const message = await prepareOutgoing(scope, "reply", args);
  expect(message.threadId).toBe("thread-1");
  expect(message.to).toEqual(["reply@example.test"]);
  expect(message.subject).toBe("Re: Original topic");
  const confirmation = await approve(message, "confirm-reply");
  const result = await sendWithConfirmation(scope, "reply", args, confirmation, host);
  expect(result.isError).toBe(false);
  expect(host.captures).toHaveLength(1);
  expect(host.captures[0].kind).toBe("reply");
  expect(host.captures[0].threadId).toBe("thread-1");
  const raw = decodeRaw(host.captures[0].rawBase64Url);
  expect(raw).toContain("To: <reply@example.test>\r\n");
  expect(raw).toContain("Subject: Re: Original topic\r\n");
  expect(raw).toContain("In-Reply-To: <orig@example.test>\r\n");
  expect(raw).toContain("References: <root@example.test> <orig@example.test>\r\n");
  expect(decodeMimeBody(raw)).toBe("Thanks!\r\nAlice");

  const otherTarget = await sendWithConfirmation(scope, "reply", { message: "m2", body: "Thanks!\nAlice" }, confirmation, host);
  expect(otherTarget.isError).toBe(true);
  const changedBody = await sendWithConfirmation(scope, "reply", { message: "m1", body: "Changed" }, confirmation, host);
  expect(changedBody.isError).toBe(true);
  expect(host.captures).toHaveLength(1);

  const otherScope = { account: "mallory@example.test", namespace: NS };
  const wrongAccount = await sendWithConfirmation(otherScope, "reply", args, confirmation, host);
  expect(wrongAccount.isError).toBe(true);
  expect(host.captures).toHaveLength(1);
});

test("an unknown delivery outcome is reported and is not retried automatically", async () => {
  const used = new Set();
  const captures = [];
  const host = {
    sendEnabled: true,
    async consumeConfirmation(id) {
      if (used.has(id)) return false;
      used.add(id);
      return true;
    },
    async deliver(payload) {
      captures.push(payload);
      throw new Error("connection dropped");
    },
  };
  const args = { to: ["bob@example.test"], subject: "Unknown", body: "May have sent" };
  const message = await prepareOutgoing(scope, "send", args);
  const confirmation = await approve(message, "confirm-unknown");
  const first = await sendWithConfirmation(scope, "send", args, confirmation, host);
  expect(first.isError).toBe(true);
  expect(first.content).toContain("unknown");
  expect(captures).toHaveLength(1);
  const second = await sendWithConfirmation(scope, "send", args, confirmation, host);
  expect(second.isError).toBe(true);
  expect(captures).toHaveLength(1);
});
