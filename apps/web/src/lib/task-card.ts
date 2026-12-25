// Tool outputs arrive as untrusted JSON values of any type.
/* eslint-disable anti-slop/no-runtime-typeof */
import type { TaskEntry, TaskStatus, TaskSummary, TaskWorkState, ToolItem } from "../api/generated/types.gen";
import { waitDescription, boardState, statusLabel } from "./tasks";
import { arg, resultPayloads, toolCalls, wrappedToolNames, type Step } from "./tools";

export type TaskCardRef = {
  key: string;
  id?: string;
  title?: string;
  status?: TaskStatus;
  assigneeBotId?: string;
  responsibleSessionId?: number;
  workState?: TaskWorkState;
  blocked?: boolean;
  goal?: string;
  acceptanceResult?: string;
  note?: string;
  updatedAt?: number;
};

export type PrLink = {
  label: string;
  url?: string;
};

const statusByName = new Map<string, TaskStatus>([
  ["ready", "ready"],
  ["in_progress", "in_progress"],
  ["in_review", "in_review"],
  ["done", "done"],
  ["cancelled", "cancelled"],
]);

const workStateByName = new Map<string, TaskWorkState>([
  ["needs_attention", "needs_attention"],
  ["review", "review"],
  ["needs_input", "needs_input"],
  ["waiting", "waiting"],
  ["deciding", "deciding"],
  ["working", "working"],
  ["queued", "queued"],
]);

type RawTaskPayload = {
  id?: unknown;
  key?: unknown;
  title?: unknown;
  status?: unknown;
  assigneeBotId?: unknown;
  responsibleSessionId?: unknown;
  workState?: unknown;
  blocked?: unknown;
  goal?: unknown;
  acceptanceResult?: unknown;
  updatedAt?: unknown;
};

function nonEmptyString(value: string) {
  const trimmed = value.trim();

  return trimmed || undefined;
}

/**
 * Extracts a minimal TaskCard snapshot from a completed Dex task tool call.
 * Only triggers for task_new and status-changing task_update, directly or wrapped in a
 * codemode result. A status-changing wrapped task_update cannot be told from a rename in the
 * code it ran, so the result payload's own status decides there.
 */
export function taskCardRef(tool: ToolItem): TaskCardRef | undefined {
  if (tool.status !== "done") return undefined;

  const wrapped = wrappedToolNames(tool);
  const isUpdate = wrapped.length ? wrapped.includes("task_update") : toolCalls(tool, "task_update");
  const isNew = wrapped.length ? wrapped.includes("task_new") : toolCalls(tool, "task_new");

  if (!isNew && !isUpdate) return undefined;

  if (!wrapped.length && isUpdate && !arg(tool, "status").trim()) return undefined;

  const data = resultPayloads<RawTaskPayload>(tool.output).find(
    (payload) => typeof payload.key === "string" && payload.key.trim(),
  );

  if (!data) return undefined;

  if (wrapped.length && isUpdate && !isNew && typeof data.status !== "string") return undefined;

  const key = typeof data.key === "string" ? nonEmptyString(data.key) : undefined;

  if (!key) return undefined;

  const id = typeof data.id === "string" ? nonEmptyString(data.id) : undefined;

  const title =
    (typeof data.title === "string" ? nonEmptyString(data.title) : undefined) ??
    nonEmptyString(arg(tool, "title"));

  const status =
    (typeof data.status === "string" ? statusByName.get(data.status) : undefined) ??
    statusByName.get(arg(tool, "status").trim());

  const assigneeBotId =
    (typeof data.assigneeBotId === "string" ? nonEmptyString(data.assigneeBotId) : undefined) ??
    nonEmptyString(arg(tool, "assigneeBotId"));

  const responsibleSessionId =
    typeof data.responsibleSessionId === "number" &&
    Number.isFinite(data.responsibleSessionId) &&
    data.responsibleSessionId > 0
      ? data.responsibleSessionId
      : undefined;

  const workState = typeof data.workState === "string" ? workStateByName.get(data.workState) : undefined;
  const blocked = typeof data.blocked === "boolean" ? data.blocked : undefined;
  const goal = typeof data.goal === "string" ? nonEmptyString(data.goal) : undefined;

  const acceptanceResult =
    (typeof data.acceptanceResult === "string" ? nonEmptyString(data.acceptanceResult) : undefined) ??
    nonEmptyString(arg(tool, "result"));

  const note = nonEmptyString(arg(tool, "note"));

  const updatedAt =
    typeof data.updatedAt === "number" && Number.isFinite(data.updatedAt) && data.updatedAt > 0
      ? data.updatedAt
      : undefined;

  return {
    key,
    id,
    title,
    status,
    assigneeBotId,
    responsibleSessionId,
    workState,
    blocked,
    goal,
    acceptanceResult,
    note,
    updatedAt,
  };
}

function mergeTaskCardRef(previous: TaskCardRef, next: TaskCardRef): TaskCardRef {
  return {
    key: next.key,
    id: next.id ?? previous.id,
    title: next.title ?? previous.title,
    status: next.status ?? previous.status,
    assigneeBotId: next.assigneeBotId ?? previous.assigneeBotId,
    responsibleSessionId: next.responsibleSessionId ?? previous.responsibleSessionId,
    workState: next.workState ?? previous.workState,
    blocked: next.blocked ?? previous.blocked,
    goal: next.goal ?? previous.goal,
    acceptanceResult: next.acceptanceResult ?? previous.acceptanceResult,
    note: next.note ?? previous.note,
    updatedAt: next.updatedAt ?? previous.updatedAt,
  };
}

/**
 * Deduplicates TaskCardRefs by task key, preserving first appearance order
 * and keeping the latest snapshot fields for each key.
 */
export function dedupeTaskCards(refs: TaskCardRef[]): TaskCardRef[] {
  const byKey = new Map<string, TaskCardRef>();

  for (const ref of refs) {
    const existing = byKey.get(ref.key);

    byKey.set(ref.key, existing ? mergeTaskCardRef(existing, ref) : ref);
  }

  return Array.from(byKey.values());
}

/** Extracts deduplicated TaskCardRefs from a sequence of Steps (preserving first appearance order). */
export function extractTaskCards(steps: Step[]): TaskCardRef[] {
  const refs: TaskCardRef[] = [];

  for (const step of steps) {
    if (step.kind !== "tool") continue;

    const ref = taskCardRef(step);

    if (ref) refs.push(ref);
  }

  return dedupeTaskCards(refs);
}

const githubPrUrlPattern = /https:\/\/github\.com\/[^/\s]+\/[^/\s]+\/pull\/(\d+)/;
const prMentionPattern = /\bPR\s*#(\d+)\b/i;

/** Extracts a GitHub PR link or PR #NNN mention from text. */
export function extractPrLink(text: string): PrLink | undefined {
  if (!text) return undefined;

  const urlMatch = githubPrUrlPattern.exec(text);

  if (urlMatch) {
    return { label: `PR #${urlMatch[1]}`, url: urlMatch[0] };
  }

  const mentionMatch = prMentionPattern.exec(text);

  if (mentionMatch) {
    return { label: `PR #${mentionMatch[1]}` };
  }

  return undefined;
}

function collapseWhitespace(text: string): string {
  return text.replace(/\s+/g, " ").trim();
}

function fallbackStatusSummary(status: TaskStatus, workState?: TaskWorkState): string {
  if (workState) return boardState(workState);

  switch (status) {
    case "ready":
      return "Ready to start";
    case "in_progress":
      return "In progress";
    case "in_review":
      return "Waiting for review";
    case "done":
      return "Completed";
    case "cancelled":
      return "Cancelled";
    default:
      return statusLabel[status];
  }
}

/**
 * Produces the compact row-2 progress summary and optional PR chip for a TaskCard.
 */
export function summarizeTask(
  task: TaskSummary | undefined,
  ref: TaskCardRef,
  latestEntry?: TaskEntry,
): { text: string; pr?: PrLink } {
  const entryText = latestEntry?.content ? collapseWhitespace(latestEntry.content) : "";
  const acceptance = collapseWhitespace(task?.acceptanceResult ?? ref.acceptanceResult ?? "");
  const goal = collapseWhitespace(task?.goal ?? ref.goal ?? "");
  const note = collapseWhitespace(ref.note ?? "");
  const attention = task?.attentionReason ? task.attentionReason.replaceAll("_", " ") : "";

  const blockedText = task?.blocked
    ? attention
      ? `Blocked · ${attention}`
      : "Blocked"
    : attention
      ? `Needs attention · ${attention}`
      : "";

  const status: TaskStatus = task?.status ?? ref.status ?? "ready";
  const workState = task?.workState ?? ref.workState;

  const text =
    task?.blockers?.map(waitDescription).join(" · ") ||
    entryText ||
    blockedText ||
    acceptance ||
    goal ||
    note ||
    fallbackStatusSummary(status, workState);

  const pr =
    extractPrLink(text) ??
    extractPrLink(entryText) ??
    extractPrLink(acceptance) ??
    extractPrLink(goal) ??
    extractPrLink(note);

  return pr ? { text, pr } : { text };
}
