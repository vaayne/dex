// Session titles originate server-side from the first user message
// (internal/session title()). Machine envelopes — tool JSON, task briefs,
// code fences — are never readable titles. This mirrors isPayloadTitle in
// internal/session/session.go; keep the two in sync. Historical sessions
// titled before that guard existed fall back here at display time without
// rewriting stored data. User-typed readable titles pass through untouched.

function parsesAsJSONValue(text: string): boolean {
  const trimmed = text.trim();

  if (!trimmed.startsWith("{") && !trimmed.startsWith("[")) return false;

  try {
    JSON.parse(trimmed);

    return true;
  } catch {
    return false;
  }
}

function isToolName(text: string): boolean {
  return /^[A-Za-z_][A-Za-z0-9_.-]*$/.test(text);
}

// One whole JSON object/array, or a tool-input payload such as
// `bash {"command":"…"}`. Bracketed prose such as "[iOS] fix the settings
// page" is not an envelope, so readable titles starting with a bracket stay.
function isJSONEnvelope(text: string): boolean {
  if (parsesAsJSONValue(text)) return true;

  const space = text.indexOf(" ");

  return space > 0 && isToolName(text.slice(0, space)) && parsesAsJSONValue(text.slice(space + 1));
}

function isPayloadTitle(text: string): boolean {
  if (text === "") return true;

  if (text.startsWith("Dex Task: {")) return true;

  if (text.startsWith("<tool") || text.startsWith("<function") || text.startsWith("<invoke")) return true;

  if (text.startsWith("```")) return true;

  return isJSONEnvelope(text);
}

/** The trimmed readable title, or "" when the stored title is empty or a machine payload. */
export function readableSessionTitle(title: string): string {
  const text = title.trim().replace(/\s+/g, " ");

  return isPayloadTitle(text) ? "" : text;
}

/** Sidebar/activity display title: Main, else the readable title, else the numbered fallback. */
export function sessionDisplayTitle(row: { title: string; id: number; main?: boolean }): string {
  if (row.main) return "Main";

  return readableSessionTitle(row.title) || `Session #${row.id}`;
}

function normalizeTitle(value: string | undefined): string {
  return (value ?? "").trim().replace(/\s+/g, " ");
}

export type ChatHeaderTitles = {
  primary: string;
  taskCrumb?: string;
};

/**
 * Header titles for a chat route. Keeps a task title visible once while
 * preserving a distinct session title (e.g. a renamed or child session).
 */
export function chatHeaderTitles({
  isMain,
  sessionTitle,
  taskTitle,
  loaded,
}: {
  isMain: boolean;
  sessionTitle?: string;
  taskTitle?: string;
  loaded: boolean;
}): ChatHeaderTitles {
  if (isMain) return { primary: "Main chat" };

  const readable = readableSessionTitle(sessionTitle ?? "");
  const task = normalizeTitle(taskTitle);

  if (task && readable && task.toLowerCase() !== readable.toLowerCase()) {
    return { taskCrumb: task, primary: readable };
  }

  return { primary: readable || task || (loaded ? "New session" : "Session") };
}
