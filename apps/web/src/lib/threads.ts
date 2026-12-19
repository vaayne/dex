import type { ChildEvent, Item, SessionResultItem, ToolItem } from "../api/generated/types.gen";
import { arg, resultPayloads, toolCalls, wrappedToolNames } from "./tools";

/** A child session. A missing botId means the bot of the open page. */
export type ThreadRef = { sessionId: number; botId?: string };

/**
 * A session tool call as the transcript shows it. A card is a child that the call created.
 * A send is a message to a child that already exists.
 */
export type ThreadCall = {
  kind: "card" | "send";
  title: string;
  /** The bot that owns the child. Set when the result names it. */
  bot?: { id: string; name: string };
  thread?: ThreadRef;
  status: ToolItem["status"];
};

const creates = ["session_new", "session_fork"];

// The fields of a session tool result (engine.SessionRef) that the transcript uses.
type SessionResult = { id?: string; title?: string; bot?: string; botId?: string };

function parse(output: string): SessionResult {
  const payload = resultPayloads<SessionResult>(output).find(
    (candidate) =>
      candidate.id !== undefined || candidate.title !== undefined || candidate.botId !== undefined,
  );

  return payload ?? {};
}

/** The thread entry of a tool call, or undefined for any other tool. */
export function threadCall(tool: ToolItem): ThreadCall | undefined {
  const wrapped = wrappedToolNames(tool);
  const send = wrapped.length ? wrapped.includes("session_send") : toolCalls(tool, "session_send");

  const create = wrapped.length
    ? creates.some((name) => wrapped.includes(name))
    : creates.some((name) => toolCalls(tool, name));

  if (!send && !create) return undefined;

  const done: SessionResult = tool.status === "done" ? parse(tool.output) : {};

  // session_new returns the new ID. session_send already holds the ID of its child in args;
  // a wrapped send holds it in the codemode code it ran.
  const wrappedId =
    send && wrapped.length
      ? (/tools\.session_send\s*\(\s*\{[^}]*\bid\s*:\s*["']?(\d+)/.exec(arg(tool, "code"))?.[1] ?? "")
      : "";

  const id = send ? arg(tool, "id") || wrappedId || (done.id ?? "") : (done.id ?? "");
  const sessionId = /^\d+$/.test(id) ? Number(id) : 0;
  const botId = done.botId ?? "";

  return {
    kind: send ? "send" : "card",
    title: done.title || arg(tool, "title") || (send ? "session" : "New session"),
    bot: botId ? { id: botId, name: done.bot || botId } : undefined,
    thread: sessionId ? { sessionId, botId: botId || undefined } : undefined,
    status: tool.status,
  };
}

export type ThreadState = ChildEvent["state"];

/** A card and a panel show current state, never the outcome of an old dispatch. */
export function threadState(state?: ThreadState, connected = true): ThreadState {
  return connected ? (state ?? "unavailable") : "unavailable";
}

export type ChildRound = {
  reports: SessionResultItem[];
};

export type ChildThread = {
  anchor: string;
  title: string;
  thread: ThreadRef;
  botName?: string;
  rounds: Map<string | undefined, ChildRound>;
};

export function isFoldedChildReport(item: SessionResultItem) {
  if (item.status === "failed" || item.status === "interrupted") return false;

  return item.reportKind === "progress";
}

/** Build display state without changing the position of any input or its answer. */
export function childThreads(items: Item[]) {
  const children = new Map<number, ChildThread>();

  for (const item of items) {
    const call = item.kind === "tool" && item.status === "done" ? threadCall(item) : undefined;
    const result = item.kind === "session_result" ? item : undefined;
    const id = call?.thread?.sessionId ?? result?.childSessionId;

    if (!id) continue;

    const child = children.get(id) ?? {
      anchor: item.id,
      title: call?.title ?? result?.title ?? "Child session",
      thread: { sessionId: id },
      rounds: new Map<string | undefined, ChildRound>(),
    };

    if (call?.thread?.botId) {
      child.thread = call.thread;
      child.botName = call.bot?.name;
    }

    if (result) {
      const key = result.childTurnId;
      const round = child.rounds.get(key) ?? { reports: [] };

      if (isFoldedChildReport(result)) round.reports.push(result);

      child.rounds.set(key, round);
    }

    children.set(id, child);
  }

  return children;
}

/** A successful turn outcome without a report. Failures and final reports are not quiet. */
export function isCompletedResult(item: SessionResultItem) {
  return !item.reportKind && !item.reason && (!item.status || item.status === "done");
}
