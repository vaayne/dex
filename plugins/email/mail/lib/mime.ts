import { base64Encode, base64UrlEncode, utf8Encode } from "./base64";

export interface MimeInput {
  from: string;
  to: string[];
  cc: string[];
  bcc: string[];
  subject: string;
  body: string;
  inReplyTo?: string;
  references?: string;
}

export interface NormalizedMessage {
  from: string;
  to: string[];
  cc: string[];
  bcc: string[];
  subject: string;
  body: string;
  inReplyTo: string;
  references: string;
}

export function normalizeAddress(value: unknown, field: string): string {
  if (typeof value !== "string") throw new Error(`${field} must contain an email address`);
  const trim = value.trim().toLowerCase();
  if (!trim || trim.length > 254 || /[\r\n\x00-\x1f\x7f<>,;:\s]/.test(trim)) {
    throw new Error(`${field} contains an invalid email address`);
  }
  const parts = trim.split("@");
  if (parts.length !== 2 || !parts[0] || !parts[1] || parts[1].startsWith(".") || parts[1].endsWith(".")) {
    throw new Error(`${field} contains an invalid email address`);
  }
  return trim;
}

export function normalizeAddressList(value: unknown, field: string, required: boolean): string[] {
  if (value === undefined || value === null) {
    if (required) throw new Error(`${field} is required`);
    return [];
  }
  if (!Array.isArray(value) || value.length > 50) throw new Error(`${field} must contain 1 to 50 addresses`);
  if (required && value.length === 0) throw new Error(`${field} must contain at least one address`);
  const out: string[] = [];
  const seen = new Set<string>();
  for (const item of value) {
    const address = normalizeAddress(item, field);
    if (!seen.has(address)) {
      seen.add(address);
      out.push(address);
    }
  }
  return out;
}

function safeHeaderText(value: unknown, field: string, maxLength: number): string {
  if (typeof value !== "string") throw new Error(`${field} must be text`);
  if (value.length > maxLength) throw new Error(`${field} is too long`);
  if (/[\r\n\x00]/.test(value)) throw new Error(`${field} contains a line break`);
  return value;
}

function headerWordBytes(bytes: number[]): string {
  return `=?UTF-8?B?${base64Encode(bytes)}?=`;
}

export function encodeHeaderValue(value: string): string {
  const clean = safeHeaderText(value, "header", 998);
  if (/^[\x20-\x7e]*$/.test(clean) && clean.length <= 900) return clean;
  const words: string[] = [];
  let chunk: number[] = [];
  for (const ch of clean) {
    const bytes = utf8Encode(ch);
    if (chunk.length + bytes.length > 39 && chunk.length > 0) {
      words.push(headerWordBytes(chunk));
      chunk = [];
    }
    chunk.push(...bytes);
  }
  if (chunk.length > 0 || words.length === 0) words.push(headerWordBytes(chunk));
  return words.join("\r\n ");
}

function foldReferences(value: string): string {
  const clean = safeHeaderText(value, "references", 4000).trim();
  if (!clean) return "";
  const tokens = clean.split(/\s+/).filter(Boolean);
  let out = "";
  let line = "";
  for (const token of tokens) {
    if (!line) {
      line = token;
    } else if (line.length + 1 + token.length <= 900) {
      line += " " + token;
    } else {
      out += (out ? "\r\n " : "") + line;
      line = token;
    }
  }
  out += (out ? "\r\n " : "") + line;
  return out;
}

function encodeBodyBase64(body: string): string {
  const bytes = utf8Encode(body.replace(/\r\n/g, "\n").replace(/\r/g, "\n").replace(/\n/g, "\r\n"));
  const encoded = base64Encode(bytes);
  const lines: string[] = [];
  for (let i = 0; i < encoded.length; i += 76) lines.push(encoded.slice(i, i + 76));
  return lines.join("\r\n");
}

export function buildMimeMessage(input: MimeInput): string {
  const from = normalizeAddress(input.from, "from");
  const to = input.to.map((address) => normalizeAddress(address, "to"));
  const cc = input.cc.map((address) => normalizeAddress(address, "cc"));
  const bcc = input.bcc.map((address) => normalizeAddress(address, "bcc"));
  if (to.length === 0) throw new Error("to must contain at least one address");
  if (/[\r\n\x00]/.test(input.subject)) throw new Error("subject contains a line break");
  if (input.body.length > 2_000_000) throw new Error("body is too long");
  if (input.inReplyTo && /[\r\n\x00]/.test(input.inReplyTo)) throw new Error("invalid In-Reply-To");

  const lines: string[] = [];
  lines.push(`From: <${from}>`);
  lines.push(`To: ${to.map((address) => `<${address}>`).join(", ")}`);
  if (cc.length) lines.push(`Cc: ${cc.map((address) => `<${address}>`).join(", ")}`);
  if (bcc.length) lines.push(`Bcc: ${bcc.map((address) => `<${address}>`).join(", ")}`);
  lines.push(`Date: ${new Date().toUTCString()}`);
  lines.push(`Subject: ${encodeHeaderValue(input.subject)}`);
  if (input.inReplyTo) lines.push(`In-Reply-To: ${safeHeaderText(input.inReplyTo, "In-Reply-To", 998)}`);
  if (input.references) lines.push(`References: ${foldReferences(input.references)}`);
  lines.push("MIME-Version: 1.0");
  lines.push("Content-Type: text/plain; charset=UTF-8");
  lines.push("Content-Transfer-Encoding: base64");
  lines.push("");
  lines.push(encodeBodyBase64(input.body));
  return lines.join("\r\n") + "\r\n";
}

export function rawBase64Url(mime: string): string {
  return base64UrlEncode(utf8Encode(mime));
}

export function validateOutgoingSubject(subject: unknown): string {
  return safeHeaderText(subject, "subject", 998);
}
