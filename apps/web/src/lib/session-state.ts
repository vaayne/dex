import type {
  SessionEvent,
  ChildEvent,
  CliTask,
  HistoryPage,
  Item,
  MessageInput,
  Retry,
  TimelineNotification,
  UserItem,
} from "../api/generated/types.gen";

import { isVisibleProcessStep } from "./tools";

export type CliRuntimeState = {
  running: boolean;
  phase?: string;
  tool?: string;
  tasks?: CliTask[];
  canStopTask?: boolean;
};

export type SessionState = {
  items: Item[];
  running: boolean;
  runTarget?: string;
  children?: Record<number, ChildEvent["state"]>;
  retry?: Retry;
  history?: Item[];
  historyBefore?: number;
  headBefore?: number;
  notifications?: {
    entries: TimelineNotification[];
    head?: string;
    before?: string;
  };
  cli?: CliRuntimeState;
  pendingQueue: UserItem[];
};

export const emptySessionState: SessionState = { items: [], running: false, pendingQueue: [] };

export type SystemInput = Extract<Item, { kind: "session_result" | "wake" | "task_wake" }>;

export function isSystemInput(item: Item): item is SystemInput {
  return item.kind === "session_result" || item.kind === "wake" || item.kind === "task_wake";
}

export function isTurnStart(item: Item): item is SystemInput | Extract<Item, { kind: "user" | "boundary" }> {
  return item.kind === "user" || item.kind === "boundary" || isSystemInput(item);
}

export function isQueued(item: Item) {
  return "queued" in item && !!item.queued;
}

export function runningStatusLabel(
  items: Item[],
  botName: string,
  cli?: CliRuntimeState,
): string | undefined {
  const hasPendingCompaction = items.some(
    (item) => item.kind === "boundary" && item.boundary === "compaction" && item.status === "pending",
  );

  if (cli?.phase === "compacting") return hasPendingCompaction ? undefined : "Compacting context…";

  if (hasPendingCompaction) return undefined;

  const lastStart = items.findLastIndex((item) => !isQueued(item) && isTurnStart(item));
  const live = items.slice(lastStart + 1).filter((item) => !isQueued(item));
  const lastLive = live.at(-1);

  if (lastLive?.kind === "assistant" && lastLive.text.trim()) return undefined;

  if (
    live.some(
      (item) => (item.kind === "tool" || item.kind === "thinking") && isVisibleProcessStep(item, lastLive),
    )
  )
    return undefined;

  if (cli?.phase) {
    switch (cli.phase) {
      case "thinking":
        return `${botName} is thinking…`;
      case "responding":
        return `${botName} is responding…`;
      case "tool":
        return cli.tool ? `Running ${cli.tool}…` : "Running tool…";
      case "waiting_model":
        return `Waiting for ${botName}…`;
    }
  }

  if (lastLive?.kind === "assistant") return `${botName} is responding…`;

  return `Waiting for ${botName}…`;
}

export function retryMessage(items: Item[], index: number) {
  const input = items.slice(0, index).findLast(isTurnStart);

  return input?.kind === "user" ? input : undefined;
}

// A transport retry of the same request keeps its ID. Any other request, such as a retry of a
// failed bot turn or the same text as an answer or in another mode, gets the new ID.
export function retryRequest(failed: MessageInput | undefined, request: MessageInput): MessageInput {
  if (!failed) return request;

  const attachments = failed.attachments ?? [];
  const next = request.attachments ?? [];

  const same =
    failed.text === request.text &&
    attachments.length === next.length &&
    attachments.every((id, index) => id === next[index]) &&
    failed.answersQuestionId === request.answersQuestionId &&
    (failed.mode ?? "followUp") === (request.mode ?? "followUp");

  return same ? failed : request;
}

export function applySessionEvent(state: SessionState, event: SessionEvent): SessionState {
  switch (event.type) {
    case "notifications": {
      const head = event.notifications[0]?.id;
      const previous = state.notifications;

      return {
        ...state,
        notifications: {
          entries: mergeNotifications(previous?.entries, event.notifications),
          head: head ?? previous?.head,
          before: event.initial && head !== previous?.head ? event.nextBeforeNotification : previous?.before,
        },
      };
    }

    case "child": {
      const children = { ...state.children };

      if (event.state === "unavailable") delete children[event.sessionId];
      else children[event.sessionId] = event.state;

      return { ...state, children };
    }

    case "cli":
      return {
        ...state,
        cli:
          event.running || event.tasks?.length
            ? {
                running: event.running,
                phase: event.phase,
                tool: event.tool,
                tasks: event.tasks,
                canStopTask: event.canStopTask,
              }
            : undefined,
      };

    case "queue":
      return {
        ...state,
        pendingQueue: event.items.filter((item): item is UserItem => item.kind === "user"),
      };

    case "snapshot": {
      const remote = new Set(event.items.map((item) => item.id));
      const archived = state.items.filter((item) => item.entryId !== undefined && !remote.has(item.id));
      const history = mergeItems(state.history ?? [], archived).filter((item) => !remote.has(item.id));

      return {
        items: mergeItems(history, event.items),
        running: event.running,
        runTarget: event.running ? event.runTarget : undefined,
        children: state.children,
        notifications: state.notifications,
        cli: state.cli,
        pendingQueue: state.pendingQueue,
        retry: event.retry,
        history,
        headBefore: event.historyBefore,
        historyBefore: state.headBefore === event.historyBefore ? state.historyBefore : event.historyBefore,
      };
    }

    case "item": {
      const index = state.items.findIndex((item) => item.id === event.item.id);

      const queued = state.items.findIndex(isQueued);

      if (index >= 0) {
        const items = state.items.map((item, i) => (i === index ? event.item : item));

        if (isTurnStart(event.item) && !isQueued(event.item) && queued >= 0 && index > queued)
          items.splice(queued, 0, ...items.splice(index, 1));

        return { ...state, items, history: state.history?.filter((item) => item.id !== event.item.id) };
      }

      const at = !isQueued(event.item) && queued >= 0 ? queued : state.items.length;

      const items = [...state.items];
      items.splice(at, 0, event.item);

      return { ...state, items };
    }

    case "append":
      return applyPendingAppends(state, new Map([[event.id, event.text]]));
    case "run":
      return {
        ...state,
        running: event.running,
        runTarget: event.running ? event.runTarget : undefined,
        retry: event.retry,
      };
  }
}

/** Merge a frame's accumulated append deltas into the item list in one pass. */
export function applyPendingAppends(state: SessionState, pending: ReadonlyMap<string, string>): SessionState {
  if (pending.size === 0) return state;

  let changed = false;

  const items = state.items.map((item) => {
    const delta = pending.get(item.id);

    if (delta === undefined || !("text" in item)) return item;
    changed = true;

    return { ...item, text: item.text + delta };
  });

  return changed ? { ...state, items } : state;
}

// Live items win overlaps. Worker entries keep entry order; queued inputs stay last.
function mergeItems(earlier: Item[], current: Item[]): Item[] {
  const ids = new Set(current.map((item) => item.id));
  const missing = earlier.filter((item) => !ids.has(item.id));
  const items = [...current];

  for (const item of missing.sort((a, b) => (a.entryId ?? 0) - (b.entryId ?? 0))) {
    const at = items.findIndex(
      (other) => other.entryId !== undefined && item.entryId !== undefined && other.entryId > item.entryId,
    );

    const queued = items.findIndex(isQueued);
    items.splice(at >= 0 ? at : queued >= 0 ? queued : items.length, 0, item);
  }

  // A control-only input has no entry order. Keep its error with it, before the next
  // newer input or reset, as the server does when it builds the snapshot.
  for (const input of current) {
    if (input.kind !== "user" || input.entryId !== undefined || input.queued || input.at === undefined)
      continue;

    const from = items.findIndex((item) => item.id === input.id);
    const group = items.splice(from, items[from + 1]?.id === `${input.id}:error` ? 2 : 1);
    const inputAt = input.at;

    const at = items.findIndex(
      (item) => isQueued(item) || (isTurnStart(item) && item.at !== undefined && item.at > inputAt),
    );

    items.splice(at >= 0 ? at : items.length, 0, ...group);
  }

  return items;
}

function mergeNotifications(earlier: TimelineNotification[] = [], current: TimelineNotification[]) {
  const byId = new Map(earlier.map((notice) => [notice.id, notice]));

  for (const notice of current) byId.set(notice.id, notice);

  return [...byId.values()].sort((a, b) => a.at - b.at || a.id.localeCompare(b.id));
}

export function mergeHistory(
  state: SessionState,
  page: HistoryPage,
  beforeNotification?: string,
): SessionState {
  const archived = new Set(state.history?.map((item) => item.id));
  const live = state.items.filter((item) => !archived.has(item.id));
  const liveIDs = new Set(live.map((item) => item.id));
  const history = mergeItems(state.history ?? [], page.items).filter((item) => !liveIDs.has(item.id));

  const notifications = state.notifications;

  return {
    ...state,
    history,
    items: mergeItems(history, live),
    historyBefore: page.nextBefore,
    notifications:
      notifications && page.notifications
        ? {
            ...notifications,
            entries: mergeNotifications(notifications.entries, page.notifications),
            before:
              notifications.before === beforeNotification
                ? page.nextBeforeNotification
                : notifications.before,
          }
        : notifications,
  };
}
