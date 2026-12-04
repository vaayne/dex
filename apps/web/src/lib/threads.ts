import type { ChildEvent, Item, SessionResultItem, ToolItem } from "../api/generated/types.gen";
import { arg } from "./tools";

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
  /** What the failed call returned. */
  error?: string;
};

const creates = ["session_new", "session_fork"];

// The fields of a session tool result (engine.SessionRef) that the transcript uses.
type SessionResult = { id?: string; title?: string; bot?: string; botId?: string };

function parse(output: string): SessionResult {
  try {
    return JSON.parse(output) ?? {};
  } catch {
    return {};
  }
}

/** The thread entry of a tool call, or undefined for any other tool. */
export function threadCall(tool: ToolItem): ThreadCall | undefined {
  const send = tool.name === "session_send";

  if (!send && !creates.includes(tool.name)) return undefined;

  const done: SessionResult = tool.status === "done" ? parse(tool.output) : {};
  // session_new returns the new ID. session_send already holds the ID of its child in args.
  const id = send ? arg(tool, "id") : (done.id ?? "");
  const sessionId = /^\d+$/.test(id) ? Number(id) : 0;
  const botId = done.botId ?? "";

  return {
    kind: send ? "send" : "card",
    title: done.title || arg(tool, "title") || (send ? "session" : "New session"),
    bot: botId ? { id: botId, name: done.bot || botId } : undefined,
    thread: sessionId ? { sessionId, botId: botId || undefined } : undefined,
    status: tool.status,
    error: tool.status === "error" ? tool.output : undefined,
  };
}

export type ThreadState = ChildEvent["state"];

/** A card and a panel show current state, never the outcome of an old dispatch. */
export function threadState(state?: ThreadState, connected = true): ThreadState {
  return connected ? (state ?? "unavailable") : "unavailable";
}

export type ChildRound = {
  reports: SessionResultItem[];
  outcome?: SessionResultItem;
  hasFinalReport?: boolean;
};

export type ChildThread = {
  anchor: string;
  title: string;
  thread: ThreadRef;
  botName?: string;
  rounds: Map<string | undefined, ChildRound>;
};

export function isFoldedChildReport(item: SessionResultItem) {
  // Old tool receipts identify the sender, not whether the report ended its turn.
  if (item.alert || item.status === "failed" || item.status === "interrupted") return false;

  return item.reportKind === "progress" || (item.reportKind === "legacy" && !!item.text);
}

/** Build display state without changing the position of any input or its answer. */
export function childThreads(items: Item[]) {
  const children = new Map<number, ChildThread>();

  for (const item of items) {
    const call = item.kind === "tool" && item.status === "done" ? threadCall(item) : undefined;
    const result = item.kind === "session_result" && !item.alert ? item : undefined;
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
      else {
        if (!result.queued) round.outcome = result;

        if (result.reportKind === "final") round.hasFinalReport = true;
      }

      child.rounds.set(key, round);
    }

    children.set(id, child);
  }

  return children;
}

/** The final tool report already presents this successful completion. Keep failed outcomes and
 * keep the parent's reply to every event, including this acknowledgment. */
export function isFinalReportAcknowledgment(item: SessionResultItem, child?: ChildThread) {
  return (
    !item.alert &&
    !item.reportKind &&
    item.status === "done" &&
    !!item.childTurnId &&
    !!child?.rounds.get(item.childTurnId)?.hasFinalReport
  );
}
