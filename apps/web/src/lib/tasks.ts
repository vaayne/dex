import type { TaskSession, TaskStatus, TaskSummary, TaskWorkState } from "../api/generated/types.gen";

export const statusLabel: Record<TaskStatus, string> = {
  ready: "Ready",
  in_progress: "In Progress",
  in_review: "In Review",
  done: "Done",
  cancelled: "Cancelled",
};

export const workLabel: Record<TaskWorkState, string> = {
  needs_attention: "Needs attention",
  review: "Review",
  needs_input: "Needs input",
  waiting: "Waiting",
  deciding: "Deciding",
  working: "Working",
  queued: "Queued",
};

export type BoardState = "Running" | "Queued" | "Blocked" | "In review" | "Needs attention";

export function boardState(workState: TaskWorkState): BoardState {
  switch (workState) {
    case "working":
    case "deciding":
      return "Running";
    case "queued":
      return "Queued";
    case "needs_input":
    case "waiting":
      return "Blocked";
    case "review":
      return "In review";
    case "needs_attention":
      return "Needs attention";
  }
}

type TaskPrimaryStatus = {
  status: TaskStatus | "blocked" | "needs_attention";
  label: string;
};

export function taskPrimaryStatus(task: TaskSummary): TaskPrimaryStatus {
  if (isClosed(task.status) || !task.workState)
    return { status: task.status, label: statusLabel[task.status] };
  const label = boardState(task.workState);

  if (label === "Running" || label === "Queued") {
    return {
      status: "in_progress",
      label: task.attentionReason === "stalled" ? label + " · Stalled" : label,
    };
  }

  if (label === "Blocked") return { status: "blocked", label: waitLabel(task) };

  if (label === "In review") return { status: "in_review", label };

  return { status: "needs_attention", label };
}

export function nextStatuses(status: TaskStatus): TaskStatus[] {
  switch (status) {
    case "done":
    case "cancelled":
      return ["in_progress"];
    case "in_review":
      return ["done", "cancelled"];
    case "in_progress":
      return ["ready", "done", "cancelled"];
    case "ready":
      return ["in_progress", "done", "cancelled"];
  }
}

/** ListTaskSessions returns ascending linked_at order, so the last entry is the latest session. */
export function latestTaskSession(sessions?: readonly TaskSession[]): TaskSession | undefined {
  return sessions && sessions.length > 0 ? sessions.at(-1) : undefined;
}

export function isClosed(status: TaskStatus) {
  return status === "done" || status === "cancelled";
}

const BRIEF_COLLAPSE_CHARS = 240;
const BRIEF_COLLAPSE_LINES = 4;

/** First non-empty line with collapsed whitespace, for single-line Board card previews. */
export function briefPreview(text?: string | null): string {
  if (!text) return "";

  const firstLine = text
    .split(/\r?\n/)
    .map((line) => line.replaceAll(/\s+/g, " ").trim())
    .find(Boolean);

  return firstLine ?? "";
}

/** Whether combined brief fields exceed the compact threshold and should collapse by default. */
export function isLongBrief(parts: readonly (string | null | undefined)[]): boolean {
  const nonEmpty: string[] = [];

  for (const part of parts) {
    const trimmed = part?.trim();

    if (trimmed) nonEmpty.push(trimmed);
  }

  if (nonEmpty.length === 0) return false;

  const combined = nonEmpty.join("\n");

  if (combined.length > BRIEF_COLLAPSE_CHARS) return true;

  const lineCount = nonEmpty.reduce((count, part) => count + part.split(/\r?\n/).length, 0);

  return lineCount > BRIEF_COLLAPSE_LINES;
}

/** Returns a new array of timeline entries ordered newest-first by sequence number. */
export function sortTimelineNewestFirst<T extends { seq: number }>(entries: readonly T[]): T[] {
  return [...entries].sort((a, b) => b.seq - a.seq);
}

type Blocker = NonNullable<TaskSummary["blockers"]>[number];

export function waitKind(b: Blocker) {
  if (b.kind === "question") return "Owner";

  if (b.eventType) return "Event";

  return b.check ? "Check" : "Manual";
}

export function waitLabel(task: TaskSummary) {
  return [...new Set(task.blockers?.map(waitKind))].join(" + ") || "Waiting";
}

export function waitDescription(b: Blocker) {
  if (b.kind === "question") return b.question;
  const seconds = b.intervalSeconds;
  const frequency = seconds && seconds % 3600 === 0 ? `${seconds / 3600} h` : `${seconds} s`;

  const policy = b.eventType
    ? [b.eventType, b.objectType, b.objectKey, b.namespace].join(" ")
    : b.check
      ? seconds
        ? `Every ${frequency}`
        : "Checks off"
      : "Manual";

  return [
    b.reason,
    policy,
    b.nextCheckAt && "Next check " + new Date(b.nextCheckAt).toLocaleString(),
    b.checkError,
  ]
    .filter(Boolean)
    .join(" · ");
}

export type BoardTaskGroups = {
  /** Open in_review tasks waiting for Main or Owner acceptance. */
  inReview: TaskSummary[];
  /** Open non-review tasks whose workState is needs_attention. */
  needsAttention: TaskSummary[];
  /** Running and queued tasks, including those with dependencies. */
  inProgress: TaskSummary[];
  /** Idle deliveries with a dependency. */
  waiting: TaskSummary[];
  /** Non-blocked ready tasks in Up Next. */
  upNextReady: TaskSummary[];
  /** Closed (done or cancelled) tasks. */
  completed: TaskSummary[];
};

/**
 * Partition Board tasks into the 3-layer "ball in whose court" model.
 */
export function partitionBoardTasks(tasks: readonly TaskSummary[]): BoardTaskGroups {
  const inReview: TaskSummary[] = [];
  const needsAttention: TaskSummary[] = [];
  const inProgress: TaskSummary[] = [];
  const waiting: TaskSummary[] = [];
  const upNextReady: TaskSummary[] = [];
  const completed: TaskSummary[] = [];

  for (const task of tasks) {
    if (isClosed(task.status)) {
      completed.push(task);
    } else if (task.status === "in_review") {
      inReview.push(task);
    } else if (task.workState === "waiting") {
      waiting.push(task);
    } else if (task.workState === "needs_attention") {
      needsAttention.push(task);
    } else if (task.status === "in_progress" && task.workState !== "needs_input") {
      inProgress.push(task);
    } else if (task.status === "ready") {
      upNextReady.push(task);
    }
  }

  return {
    inReview,
    needsAttention,
    inProgress,
    waiting,
    upNextReady,
    completed,
  };
}
