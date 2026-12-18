// Session titles originate server-side from the first user message
// (internal/session title()). Machine envelopes — tool JSON, task briefs,
// code fences — are never readable titles. This mirrors isPayloadTitle in
// internal/session/session.go; keep the two in sync. Historical sessions
// titled before that guard existed fall back here at display time without
// rewriting stored data. User-typed readable titles pass through untouched.

const payloadPrefixes = ["{", "[", "```", "Dex Task: {", "<tool", "<function", "<invoke"];

/** The trimmed readable title, or "" when the stored title is empty or a machine payload. */
export function readableSessionTitle(title: string): string {
  const text = title.trim().replace(/\s+/g, " ");

  if (payloadPrefixes.some((prefix) => text.startsWith(prefix))) return "";

  return text;
}

/** Sidebar/activity display title: Main, else the readable title, else the numbered fallback. */
export function sessionDisplayTitle(row: { title: string; id: number; main?: boolean }): string {
  if (row.main) return "Main";

  return readableSessionTitle(row.title) || `Session #${row.id}`;
}
