import type { TaskStatus, TaskSummary, TaskWorkState } from "../api/generated/types.gen";

export const statusLabel: Record<TaskStatus, string> = {
  backlog: "Backlog",
  ready: "Ready",
  in_progress: "In Progress",
  in_review: "In Review",
  done: "Done",
  cancelled: "Cancelled",
};

export const workLabel: Record<TaskWorkState, string> = {
  stopped: "Stopped",
  needs_attention: "Needs attention",
  review: "Review",
  needs_input: "Needs input",
  waiting: "Waiting",
  deciding: "Deciding",
  working: "Working",
  queued: "Queued",
};

export function nextStatuses(status: TaskStatus, hasReviewer: boolean): TaskStatus[] {
  switch (status) {
    case "done":
    case "cancelled":
      return ["in_progress"];
    case "in_review":
      return ["cancelled"];
    case "in_progress":
      return hasReviewer
        ? ["backlog", "ready", "in_review", "cancelled"]
        : ["backlog", "ready", "in_review", "done", "cancelled"];
    case "backlog":
      return ["ready", "in_progress", "cancelled"];
    case "ready":
      return ["backlog", "in_progress", "cancelled"];
  }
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

export function isTaskHalted(task: Pick<TaskSummary, "blocked" | "stopped" | "workState">): boolean {
  return Boolean(task.blocked || task.stopped || task.workState === "stopped");
}

export type BoardTaskGroups = {
  /** Open in_review tasks without an owner reviewer (owner reviews come from attention.taskReviews). */
  unassignedReviews: TaskSummary[];
  /** Open non-review tasks whose workState is needs_attention. */
  needsAttention: TaskSummary[];
  /** Active in_progress tasks, with blocked or stopped tasks pinned first. */
  inProgress: TaskSummary[];
  /** Blocked or stopped ready/backlog tasks, pinned at the top of Up Next (ready before backlog). */
  upNextPinned: TaskSummary[];
  /** Non-blocked, non-stopped ready tasks in Up Next. */
  upNextReady: TaskSummary[];
  /** Non-blocked, non-stopped backlog tasks in Up Next. */
  upNextBacklog: TaskSummary[];
  /** Closed (done or cancelled) tasks. */
  completed: TaskSummary[];
};

/**
 * Partition Board tasks into the 3-layer "ball in whose court" model without double-counting
 * owner-reviewed tasks already owned by `attention.taskReviews`.
 */
export function partitionBoardTasks(
  tasks: readonly TaskSummary[],
  ownerReviewKeys: ReadonlySet<string> = new Set(),
): BoardTaskGroups {
  const unassignedReviews: TaskSummary[] = [];
  const needsAttention: TaskSummary[] = [];
  const inProgressPinned: TaskSummary[] = [];
  const inProgressNormal: TaskSummary[] = [];
  const upNextPinnedReady: TaskSummary[] = [];
  const upNextPinnedBacklog: TaskSummary[] = [];
  const upNextReady: TaskSummary[] = [];
  const upNextBacklog: TaskSummary[] = [];
  const completed: TaskSummary[] = [];

  for (const task of tasks) {
    if (isClosed(task.status)) {
      completed.push(task);
    } else if (task.status === "in_review") {
      // Owner reviews are owned by attention.taskReviews (with Approve actions).
      if (task.reviewerKind !== "owner" && !ownerReviewKeys.has(task.key)) {
        unassignedReviews.push(task);
      }
    } else if (task.workState === "needs_attention") {
      needsAttention.push(task);
    } else if (task.status === "in_progress") {
      if (isTaskHalted(task)) inProgressPinned.push(task);
      else inProgressNormal.push(task);
    } else if (task.status === "ready") {
      if (isTaskHalted(task)) upNextPinnedReady.push(task);
      else upNextReady.push(task);
    } else if (task.status === "backlog") {
      if (isTaskHalted(task)) upNextPinnedBacklog.push(task);
      else upNextBacklog.push(task);
    }
  }

  return {
    unassignedReviews,
    needsAttention,
    inProgress: [...inProgressPinned, ...inProgressNormal],
    upNextPinned: [...upNextPinnedReady, ...upNextPinnedBacklog],
    upNextReady,
    upNextBacklog,
    completed,
  };
}
