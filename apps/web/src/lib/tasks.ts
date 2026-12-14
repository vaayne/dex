import type { TaskWorkState, TaskStatus } from "../api/generated/types.gen";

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
