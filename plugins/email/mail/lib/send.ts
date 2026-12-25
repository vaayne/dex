import { errorMessage, getCachedMeta, validateScope, validMessageId, type AuthorizedMailScope } from "./cache";
import type { ToolResult } from "./dex";
import {
  buildMimeMessage,
  normalizeAddressList,
  rawBase64Url,
  validateOutgoingSubject,
} from "./mime";

export interface SendConfirmation {
  id: string;
  kind: "send" | "reply";
  account: string;
  namespace: string;
  digest: string;
  expiresAt: number;
}

export interface TrustedSendHost {
  sendEnabled: boolean;
  consumeConfirmation(id: string): Promise<boolean>;
  deliver(payload: {
    rawBase64Url: string;
    account: string;
    kind: "send" | "reply";
    threadId: string;
  }): Promise<void>;
}

export interface OutgoingMessage {
  kind: "send" | "reply";
  account: string;
  to: string[];
  cc: string[];
  bcc: string[];
  subject: string;
  body: string;
  threadId: string;
  inReplyTo: string;
  references: string;
}

function stringArg(value: unknown, name: string, maxLength: number): string {
  if (typeof value !== "string") throw new Error(`${name} must be text`);
  if (value.length > maxLength) throw new Error(`${name} is too long`);
  if (value.includes("\u0000")) throw new Error(`${name} contains an invalid character`);
  return value;
}

function rfcMessageId(value: string): string {
  const clean = value.replace(/[\r\n]+/g, " ").trim();
  if (!clean) throw new Error("The cached message has no Message-ID header for a threaded reply");
  if (/^<[^<>\s]+>$/.test(clean)) return clean;
  if (/^[^<>\s]+$/.test(clean)) return `<${clean}>`;
  throw new Error("The cached message has an invalid Message-ID header");
}

function sanitizeReplySubject(value: string): string {
  const clean = value.replace(/[\r\n\x00]+/g, " ").trim();
  const subject = /^re:/i.test(clean) ? clean : `Re: ${clean}`;
  return validateOutgoingSubject(subject);
}

export async function prepareOutgoing(
  scope: AuthorizedMailScope,
  kind: "send" | "reply",
  args: unknown,
): Promise<OutgoingMessage> {
  const safeScope = validateScope(scope);
  if (!args || typeof args !== "object" || Array.isArray(args)) throw new Error("Message arguments are required");
  const input = args as Record<string, unknown>;
  if (kind === "send") {
    const to = normalizeAddressList(input.to, "to", true);
    const cc = normalizeAddressList(input.cc, "cc", false);
    const bcc = normalizeAddressList(input.bcc, "bcc", false);
    if (to.length + cc.length + bcc.length > 100) throw new Error("Too many recipients");
    const subject = validateOutgoingSubject(stringArg(input.subject, "subject", 998));
    const body = stringArg(input.body, "body", 2_000_000);
    return {
      kind,
      account: safeScope.account,
      to,
      cc,
      bcc,
      subject,
      body,
      threadId: "",
      inReplyTo: "",
      references: "",
    };
  }
  if (kind === "reply") {
    if (!validMessageId(input.message)) throw new Error("message must be a cached message ID");
    const meta = await getCachedMeta(safeScope, input.message);
    if (!meta) throw new Error("Reply source is not in the authorized cache");
    const recipient = meta.replyToAddress || meta.fromAddress;
    if (!recipient) throw new Error("The cached message has no reply address");
    const to = normalizeAddressList([recipient], "to", true);
    const body = stringArg(input.body, "body", 2_000_000);
    if (!meta.threadId) throw new Error("The cached message has no thread ID");
    const messageId = rfcMessageId(meta.messageId);
    const prior = meta.references.replace(/[\r\n]+/g, " ").trim();
    const references = prior ? `${prior} ${messageId}` : messageId;
    if (references.length > 4000) throw new Error("Reply references are too long");
    return {
      kind,
      account: safeScope.account,
      to,
      cc: [],
      bcc: [],
      subject: sanitizeReplySubject(meta.subject),
      body,
      threadId: meta.threadId,
      inReplyTo: messageId,
      references,
    };
  }
  throw new Error("Unsupported outgoing message kind");
}

export function canonicalOutgoing(message: OutgoingMessage): string {
  return JSON.stringify({
    v: 1,
    kind: message.kind,
    account: message.account,
    to: message.to,
    cc: message.cc,
    bcc: message.bcc,
    subject: message.subject,
    body: message.body,
    threadId: message.threadId,
    inReplyTo: message.inReplyTo,
    references: message.references,
  });
}

export async function outgoingDigest(message: OutgoingMessage): Promise<string> {
  return await dex.crypto.hash("sha256", canonicalOutgoing(message));
}

export async function confirmOutgoing(
  message: OutgoingMessage,
  id: string,
  expiresAt: number,
  namespace: string,
): Promise<SendConfirmation> {
  return {
    id,
    kind: message.kind,
    account: message.account,
    namespace,
    digest: await outgoingDigest(message),
    expiresAt,
  };
}

function refusal(text: string): ToolResult {
  return { content: text, isError: true };
}

export async function sendWithConfirmation(
  scope: AuthorizedMailScope,
  kind: "send" | "reply",
  args: unknown,
  confirmation: SendConfirmation | null | undefined,
  host: TrustedSendHost,
): Promise<ToolResult> {
  try {
    const safeScope = validateScope(scope);
    if (!host || host.sendEnabled !== true) {
      return refusal("Sending and replies are disabled. The trusted host must grant separate send authorization first.");
    }
    const outgoing = await prepareOutgoing(safeScope, kind, args);
    if (!confirmation || typeof confirmation !== "object") {
      return refusal("Sending requires a trusted host confirmation for this exact message.");
    }
    if (typeof confirmation.id !== "string" || !confirmation.id || confirmation.id.length > 256) {
      return refusal("The trusted host confirmation is invalid.");
    }
    if (confirmation.kind !== outgoing.kind || confirmation.account !== safeScope.account ||
      confirmation.namespace !== safeScope.namespace) {
      return refusal("The trusted host confirmation is for another action, account, or cache scope.");
    }
    if (typeof confirmation.expiresAt !== "number" || !Number.isFinite(confirmation.expiresAt) ||
      confirmation.expiresAt < Date.now()) {
      return refusal("The trusted host confirmation has expired.");
    }
    const digest = await outgoingDigest(outgoing);
    if (confirmation.digest !== digest) {
      return refusal("The trusted host confirmation does not match the final account, recipients, body, or reply target.");
    }
    const consumed = await host.consumeConfirmation(confirmation.id);
    if (!consumed) {
      return refusal("This trusted host confirmation was already used or is not valid.");
    }
    const mime = buildMimeMessage({
      from: outgoing.account,
      to: outgoing.to,
      cc: outgoing.cc,
      bcc: outgoing.bcc,
      subject: outgoing.subject,
      body: outgoing.body,
      inReplyTo: outgoing.inReplyTo || undefined,
      references: outgoing.references || undefined,
    });
    try {
      await host.deliver({
        rawBase64Url: rawBase64Url(mime),
        account: outgoing.account,
        kind: outgoing.kind,
        threadId: outgoing.threadId,
      });
    } catch {
      return refusal("Delivery result is unknown. Do not retry without a new host confirmation.");
    }
    return {
      content: JSON.stringify({
        sent: true,
        kind: outgoing.kind,
        account: outgoing.account,
        to: outgoing.to,
        cc: outgoing.cc,
        bcc: outgoing.bcc,
        threadId: outgoing.threadId || undefined,
      }),
      isError: false,
    };
  } catch (error) {
    return refusal(errorMessage(error));
  }
}
