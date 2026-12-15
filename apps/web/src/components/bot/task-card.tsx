import { useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight, Check, ChevronDown, FileText, GitPullRequest, Send, X } from "lucide-react";
import {
  getTaskOptions,
  listBotsOptions,
  listTasksOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import { createTaskEntry, reviewTask, sendMessage, updateTask } from "../../api/generated/sdk.gen";
import type {
  Bot,
  TaskEntry,
  TaskReview,
  TaskStatus,
  TaskSummary,
  TaskUpdate,
  TaskWorkState,
} from "../../api/generated/types.gen";
import { useBotId } from "../../lib/bot-scope";
import { invalidateTasks } from "../../lib/change-stream";
import { artifactVersionUrlsIn, playHaptic } from "../../lib/native-host";
import { errorText } from "../../lib/queries";
import { extractPrLink, summarizeTask, type PrLink, type TaskCardRef } from "../../lib/task-card";
import { latestTaskSession, statusLabel, workLabel } from "../../lib/tasks";
import { cn, newId } from "../../lib/utils";
import { BotAvatar } from "../bot-avatar";
import { Button } from "../ui/button";
import { Input } from "../ui/input";

class TaskConflict extends Error {}

const shortTime = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit" });
const shortDate = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short" });

function formatEntryTime(at: number) {
  const date = new Date(at);

  return date.toDateString() === new Date().toDateString() ? shortTime.format(date) : shortDate.format(date);
}

const touchTarget = "max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11";

function StatusGlyph({ status }: { status: TaskStatus }) {
  return (
    <span aria-hidden className="inline-flex size-4 shrink-0 items-center justify-center">
      {status === "done" ? (
        <Check className="size-3.5 text-green" />
      ) : status === "cancelled" ? (
        <X className="size-3.5 text-muted-foreground" />
      ) : status === "in_review" ? (
        <span className="size-2 rounded-full bg-orange" />
      ) : status === "in_progress" ? (
        <span className="size-2 rounded-full bg-primary motion-safe:animate-pulse" />
      ) : (
        <span className="size-2 rounded-full border-2 border-muted-foreground" />
      )}
    </span>
  );
}

function statusPillMeta(status: TaskStatus, workState?: TaskWorkState, blocked?: boolean) {
  if (blocked) {
    return { label: "Blocked", className: "bg-orange-tint text-orange" };
  }

  if (status === "in_progress") {
    return {
      label: workState ? workLabel[workState] : "Working",
      className: "bg-primary/10 text-primary",
    };
  }

  if (status === "in_review") {
    return { label: "In Review", className: "bg-orange-tint text-orange" };
  }

  if (status === "done") {
    return { label: "Done", className: "bg-green-tint text-green" };
  }

  if (status === "cancelled") {
    return { label: "Cancelled", className: "bg-secondary text-muted-foreground" };
  }

  return { label: statusLabel[status], className: "bg-secondary text-muted-foreground" };
}

function PrChip({ pr }: { pr: PrLink }) {
  const base =
    "inline-flex shrink-0 items-center gap-1 rounded-full border border-border bg-secondary px-2 py-0.5 font-mono text-xs font-medium text-foreground";

  if (pr.url) {
    return (
      <a
        href={pr.url}
        target="_blank"
        rel="noreferrer"
        className={cn(base, "transition-colors hover:bg-accent max-sm:min-h-11 pointer-coarse:min-h-11")}
      >
        <GitPullRequest aria-hidden className="size-3 text-muted-foreground" />
        <span>{pr.label}</span>
      </a>
    );
  }

  return (
    <span className={base}>
      <GitPullRequest aria-hidden className="size-3 text-muted-foreground" />
      <span>{pr.label}</span>
    </span>
  );
}

function SessionAction({
  botId,
  sessionId,
  label = "Open session",
}: {
  botId: string;
  sessionId: number;
  variant?: "outline" | "secondary" | "ghost";
  label?: string;
}) {
  const currentBotId = useBotId();
  const targetBotId = botId || currentBotId;

  return (
    <Link
      to="/b/$botId/s/$sessionId"
      params={{ botId: targetBotId, sessionId: String(sessionId) }}
      className={cn(
        "inline-flex h-7 shrink-0 items-center justify-center rounded-full border border-border bg-background px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-muted",
        touchTarget,
      )}
    >
      {label}
    </Link>
  );
}

function timelineDotClass(entry: TaskEntry, isNewest: boolean) {
  if (entry.kind === "review" && entry.decision === "approve") return "bg-green";

  if (entry.kind === "review" || entry.status === "in_review") return "bg-orange";

  if (entry.status === "done") return "bg-green";

  if (entry.trust === "owner") return "bg-foreground";

  if (isNewest) return "bg-primary";

  return "bg-muted-foreground/45";
}

function entrySummaryText(entry: TaskEntry, botById: ReadonlyMap<string | undefined, Bot>) {
  if (entry.content.trim()) return entry.content.trim();

  const actor =
    entry.trust === "agent" && entry.actorBotId
      ? (botById.get(entry.actorBotId)?.name ?? "Bot")
      : entry.actorKind === "system"
        ? "System"
        : "You";

  if (entry.kind === "status" && entry.status) {
    return `${actor} moved to ${statusLabel[entry.status]}`;
  }

  if (entry.kind === "review") {
    return entry.decision === "approve" ? `${actor} approved` : `${actor} requested changes`;
  }

  if (entry.kind === "assign") return `${actor} updated assignee`;

  if (entry.kind === "execution") return `${actor} linked a session`;

  return `${actor} updated task`;
}

function extractArtifactRefs(content: string): { id: string; version: number }[] {
  const seen = new Set<string>();
  const out: { id: string; version: number }[] = [];

  for (const match of content.matchAll(artifactVersionUrlsIn())) {
    const id = match[1];
    const version = Number(match[2]);

    if (!id || !Number.isFinite(version)) continue;

    const key = `${id}:${version}`;

    if (seen.has(key)) continue;
    seen.add(key);
    out.push({ id, version });
  }

  return out;
}

/** Live interactive Task card embedded directly in the chat transcript. */
export function TaskCard({ taskRef }: { taskRef: TaskCardRef }) {
  const client = useQueryClient();
  const currentBotId = useBotId();
  const [expanded, setExpanded] = useState(false);
  const [noteText, setNoteText] = useState("");
  const [requestingChanges, setRequestingChanges] = useState(false);
  const [confirmForceApprove, setConfirmForceApprove] = useState(false);
  const [reviewFeedback, setReviewFeedback] = useState("");
  const pendingMessage = useRef<{ id: string; text: string; sessionId: number } | null>(null);
  const drawerId = useId();

  // Collapsed state shares the Board list cache (zero N+1 fetches).
  const listQuery = useQuery(listTasksOptions({ query: { includeClosed: true } }));
  const botsQuery = useQuery(listBotsOptions());

  // Expanded state fetches detail + timeline strictly on demand.
  const detailQuery = useQuery({
    ...getTaskOptions({ path: { taskKey: taskRef.key } }),
    enabled: expanded,
  });

  const listTask = listQuery.data?.tasks.find((item) => item.key === taskRef.key);
  const detail = expanded ? detailQuery.data : undefined;
  const detailTask = detail?.task;

  const liveTask: TaskSummary | undefined =
    detailTask && (!listTask || detailTask.revision >= listTask.revision) ? detailTask : listTask;

  const key = liveTask?.key ?? taskRef.key;
  const title = liveTask?.title ?? taskRef.title ?? key;
  const status: TaskStatus = liveTask?.status ?? taskRef.status ?? "ready";
  const workState = liveTask?.workState ?? taskRef.workState;
  const held = Boolean(liveTask?.attentionReason && liveTask.attentionReason !== "delayed");
  const blocked = liveTask?.blocked ?? taskRef.blocked ?? false;
  const assigneeBotId = liveTask?.assigneeBotId ?? taskRef.assigneeBotId ?? currentBotId;
  const responsibleSessionId = liveTask?.responsibleSessionId ?? taskRef.responsibleSessionId;
  const latestSession = latestTaskSession(detail?.sessions);

  const bots = botsQuery.data?.bots ?? [];
  const botById = new Map<string | undefined, Bot>(bots.map((bot) => [bot.id, bot]));
  const assigneeBot = botById.get(assigneeBotId) ?? { id: assigneeBotId, name: assigneeBotId || "Bot" };

  const entries = detail?.entries ?? [];
  const latestEntries = [...entries].sort((a, b) => b.seq - a.seq).slice(0, 5);
  const latestEntry = latestEntries[0];

  const summary = summarizeTask(liveTask, taskRef, latestEntry);
  const pill = statusPillMeta(status, workState, blocked);

  const patchTask = useMutation({
    mutationFn: async (changes: TaskUpdate) => {
      if (!liveTask) {
        await invalidateTasks(client);
        throw new TaskConflict("Task details are still loading. Please try again.");
      }

      const { error, response } = await updateTask({
        path: { taskKey: liveTask.key },
        headers: { "If-Match": liveTask.revision },
        body: changes,
      });

      if (response?.status === 409 || response?.status === 412) {
        await invalidateTasks(client);
        throw new TaskConflict("This task changed before your update. Refreshed — please try again.");
      }

      if (error) throw new Error(errorText(error));
    },
    onSuccess: () => invalidateTasks(client),
  });

  const submitReview = useMutation({
    mutationFn: async ({ decision, note }: { decision: TaskReview["decision"]; note?: string }) => {
      if (!liveTask) {
        await invalidateTasks(client);
        throw new TaskConflict("Task details are still loading. Please try again.");
      }

      const { error, response } = await reviewTask({
        path: { taskKey: liveTask.key },
        headers: { "If-Match": liveTask.revision },
        body: {
          decision,
          note: note?.trim() || undefined,
        },
      });

      if (response?.status === 409 || response?.status === 412) {
        await invalidateTasks(client);
        throw new TaskConflict("The review state changed. Refreshed — please check and try again.");
      }

      if (error) throw new Error(errorText(error));
    },
    onSuccess: async (_, { decision }) => {
      if (decision === "approve") playHaptic("success");
      setRequestingChanges(false);
      setConfirmForceApprove(false);
      setReviewFeedback("");
      await invalidateTasks(client);
    },
  });

  function handleApprove() {
    if (blocked && !confirmForceApprove) {
      setConfirmForceApprove(true);

      return;
    }

    submitReview.mutate({ decision: "approve" });
  }

  const sendUpdate = useMutation({
    mutationFn: async (text: string) => {
      const trimmed = text.trim();

      if (!trimmed) return;

      if (liveTask && status === "in_progress" && liveTask.responsibleSessionId) {
        const sessionId = liveTask.responsibleSessionId;

        const id =
          pendingMessage.current?.text === trimmed && pendingMessage.current.sessionId === sessionId
            ? pendingMessage.current.id
            : newId();

        pendingMessage.current = { id, text: trimmed, sessionId };
        await sendMessage({
          path: { botId: liveTask.assigneeBotId, sessionId },
          body: { id, text: trimmed, taskId: liveTask.id },
          throwOnError: true,
        });

        return;
      }

      await createTaskEntry({
        path: { taskKey: key },
        body: { content: trimmed },
        throwOnError: true,
      });
    },
    onSuccess: async () => {
      pendingMessage.current = null;
      setNoteText("");
      await invalidateTasks(client);
    },
  });

  const busy = patchTask.isPending || submitReview.isPending || sendUpdate.isPending;
  const mutationError = patchTask.error ?? submitReview.error ?? sendUpdate.error;

  const canMessageDelivery = Boolean(liveTask && status === "in_progress" && responsibleSessionId);

  const canMutate = Boolean(liveTask);

  const toggleExpanded = () => setExpanded((prev) => !prev);

  const cardToneClass =
    status === "in_progress"
      ? "border-primary/35"
      : status === "in_review"
        ? "border-orange/35"
        : status === "done" || status === "cancelled"
          ? "border-border bg-card/75"
          : "border-border";

  const hasCollapsedPrimaryAction =
    status === "ready" ||
    status === "in_review" ||
    (status === "in_progress" && (held || Boolean(responsibleSessionId)));

  return (
    <section
      aria-label={`Task ${key}: ${title}`}
      data-task-card={key}
      data-task-status={status}
      data-expanded={expanded ? "true" : "false"}
      className={cn(
        "my-2 min-w-0 overflow-hidden rounded-lg border bg-card text-sm shadow-card transition-colors",
        cardToneClass,
      )}
    >
      {/* Compact ~2-row Header */}
      <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-2 px-3 py-2.5 sm:flex-nowrap sm:px-3.5">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          {/* Row 1: Status glyph + Key + Title + Bot tag + Live status pill */}
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={drawerId}
            onClick={toggleExpanded}
            className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-ring sm:flex-nowrap"
          >
            <StatusGlyph status={status} />
            <span className="shrink-0 font-mono text-xs font-semibold text-muted-foreground tabular-nums">
              {key}
            </span>
            <span
              className={cn(
                "min-w-0 truncate text-sm font-semibold text-foreground max-sm:line-clamp-2 max-sm:whitespace-normal",
                status === "done" && "font-medium text-muted-foreground",
                status === "cancelled" && "font-medium text-muted-foreground line-through",
              )}
              title={title}
            >
              {title}
            </span>
            <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-secondary px-2 py-0.5 text-xs text-muted-foreground">
              <BotAvatar bot={assigneeBot} className="size-3.5 rounded-sm" />
              <span className="max-w-24 truncate">{assigneeBot.name}</span>
            </span>
            <span
              className={cn(
                "shrink-0 rounded-full px-2 py-0.5 text-xs font-semibold whitespace-nowrap",
                pill.className,
              )}
            >
              {pill.label}
            </span>
          </button>

          {/* Row 2: Progress summary + optional PR chip */}
          <div className="flex min-w-0 flex-wrap items-center gap-1.5 pl-5 text-xs text-muted-foreground sm:flex-nowrap">
            <button
              type="button"
              onClick={toggleExpanded}
              className="min-w-0 flex-1 truncate text-left hover:text-foreground max-sm:line-clamp-2 max-sm:whitespace-normal"
              title={summary.text}
            >
              {summary.text}
            </button>
            {summary.pr ? <PrChip pr={summary.pr} /> : null}
          </div>
        </div>

        {/* Right Actions: 1 adaptive primary action + expand chevron */}
        <div
          className={cn(
            "flex shrink-0 items-center gap-1.5",
            hasCollapsedPrimaryAction
              ? "max-sm:w-full max-sm:justify-between max-sm:border-t max-sm:border-border max-sm:pt-2 max-sm:pl-5"
              : "max-sm:ml-auto",
          )}
        >
          {status === "ready" ? (
            <Button
              type="button"
              size="xs"
              disabled={!canMutate || busy}
              className={cn("h-7 px-2.5", touchTarget)}
              onClick={() => patchTask.mutate({ status: "in_progress" })}
            >
              Start
            </Button>
          ) : null}

          {status === "in_progress" && held ? (
            <Button
              type="button"
              size="xs"
              disabled={!canMutate || busy}
              className={cn("h-7 px-2.5", touchTarget)}
              onClick={() => patchTask.mutate({ deliveryAction: "resume" })}
            >
              Resume
            </Button>
          ) : null}

          {status === "in_progress" && !held && responsibleSessionId ? (
            <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} />
          ) : null}

          {status === "in_review" ? (
            <Button
              type="button"
              size="xs"
              disabled={!canMutate || busy}
              className={cn("h-7 px-2.5", touchTarget)}
              onClick={handleApprove}
            >
              {confirmForceApprove ? "Approve anyway" : "Approve"}
            </Button>
          ) : null}

          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={drawerId}
            aria-label={expanded ? `Collapse ${key} details` : `Expand ${key} details`}
            onClick={toggleExpanded}
            className={cn(
              "inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
              touchTarget,
            )}
          >
            <ChevronDown
              aria-hidden
              className={cn("size-4 motion-safe:transition-transform", expanded && "rotate-180")}
            />
          </button>
        </div>
      </div>

      {/* Force-close confirmation when collapsed */}
      {!expanded && confirmForceApprove ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border-t border-border bg-orange-tint/40 px-3.5 py-2 text-xs text-foreground"
        >
          <span>Unresolved blockers remain. Click Approve anyway to force close.</span>
          <Button type="button" size="xs" variant="ghost" onClick={() => setConfirmForceApprove(false)}>
            Cancel
          </Button>
        </div>
      ) : null}

      {/* Inline error feedback when collapsed */}
      {!expanded && mutationError ? (
        <div role="alert" className="border-t border-border bg-red-tint px-3.5 py-2 text-xs text-red">
          {mutationError instanceof Error ? mutationError.message : "Could not update task."}
        </div>
      ) : null}

      {/* Expanded In-Place Drawer (1px border-t only, no nested cards) */}
      {expanded ? (
        <div id={drawerId} className="space-y-3 border-t border-border px-3.5 py-3">
          {/* Top metadata bar */}
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
            <span>
              {detailQuery.isPending
                ? "Loading updates…"
                : detailQuery.isError
                  ? "Could not load timeline"
                  : entries.length === 0
                    ? "No updates yet"
                    : entries.length > 5
                      ? `Latest 5 of ${entries.length} updates`
                      : `${entries.length} ${entries.length === 1 ? "update" : "updates"}`}
            </span>
            <span className="font-mono tabular-nums">
              {responsibleSessionId
                ? `${assigneeBot.name} / s/${responsibleSessionId}`
                : latestSession
                  ? `${latestSession.botName} / s/${latestSession.sessionId}`
                  : "No session yet"}
            </span>
          </div>

          {/* Reverse-chronological latest 5 Timeline entries */}
          {latestEntries.length > 0 ? (
            <ol aria-label={`Timeline for ${key}`} className="flex flex-col">
              {latestEntries.map((entry, idx) => {
                const isNewest = idx === 0;
                const isLast = idx === latestEntries.length - 1;
                const text = entrySummaryText(entry, botById);
                const pr = extractPrLink(entry.content);
                const artifacts = extractArtifactRefs(entry.content);

                return (
                  <li key={entry.id} className="relative flex items-start gap-2.5 py-1.5 text-xs">
                    {!isLast ? (
                      <span aria-hidden className="absolute top-4 bottom-0 left-[3.5px] w-px bg-border" />
                    ) : null}
                    <span
                      aria-hidden
                      className={cn(
                        "relative z-1 mt-1 size-2 shrink-0 rounded-full",
                        timelineDotClass(entry, isNewest),
                      )}
                    />
                    <time
                      dateTime={new Date(entry.createdAt).toISOString()}
                      title={new Date(entry.createdAt).toLocaleString()}
                      className="w-11 shrink-0 font-mono text-xs text-muted-foreground tabular-nums"
                    >
                      {formatEntryTime(entry.createdAt)}
                    </time>
                    <div
                      className={cn(
                        "min-w-0 flex-1 [overflow-wrap:anywhere]",
                        isNewest ? "text-foreground" : "text-muted-foreground",
                      )}
                    >
                      <span>{text}</span>
                      {pr || artifacts.length > 0 ? (
                        <span className="ml-1.5 inline-flex flex-wrap items-center gap-1 align-baseline">
                          {pr ? <PrChip pr={pr} /> : null}
                          {artifacts.map((art) => (
                            <Link
                              key={`${art.id}:${art.version}`}
                              to="/artifacts"
                              search={{ artifact: art.id, version: art.version }}
                              className="inline-flex items-center gap-1 rounded-sm bg-primary/10 px-1.5 py-0.5 font-mono text-xs text-primary hover:underline max-sm:min-h-11 pointer-coarse:min-h-11"
                            >
                              <FileText aria-hidden className="size-3" />
                              <span>v{art.version}</span>
                            </Link>
                          ))}
                        </span>
                      ) : null}
                    </div>
                  </li>
                );
              })}
            </ol>
          ) : null}

          {mutationError ? (
            <div role="alert" className="rounded-md bg-red-tint px-2.5 py-1.5 text-xs text-red">
              {mutationError instanceof Error ? mutationError.message : "Could not update task."}
            </div>
          ) : null}

          {/* In-Place Action Bar */}
          <div className="space-y-2.5 border-t border-border pt-2.5">
            {status === "in_progress" ? (
              <form
                className="flex items-center gap-2"
                onSubmit={(event) => {
                  event.preventDefault();

                  if (!noteText.trim() || busy) return;
                  sendUpdate.mutate(noteText);
                }}
              >
                <Input
                  aria-label={`Instruction for ${key}`}
                  placeholder={
                    canMessageDelivery ? `Send instruction to ${assigneeBot.name}…` : "Add a timeline note…"
                  }
                  value={noteText}
                  disabled={busy}
                  onChange={(event) => setNoteText(event.target.value)}
                  className="h-8 flex-1 text-sm max-sm:min-h-11 max-sm:text-base"
                />
                <Button
                  type="submit"
                  size="xs"
                  disabled={!noteText.trim() || busy}
                  className={cn("h-8 px-3", touchTarget)}
                >
                  <Send aria-hidden className="size-3.5" />
                  <span>Send</span>
                </Button>
              </form>
            ) : null}

            {status === "in_review" && requestingChanges ? (
              <form
                className="flex flex-wrap items-center gap-2 sm:flex-nowrap"
                onSubmit={(event) => {
                  event.preventDefault();

                  if (!reviewFeedback.trim() || busy) return;
                  submitReview.mutate({ decision: "request_changes", note: reviewFeedback });
                }}
              >
                <Input
                  aria-label={`Change request for ${key}`}
                  placeholder="Describe what needs to change…"
                  value={reviewFeedback}
                  disabled={busy}
                  onChange={(event) => setReviewFeedback(event.target.value)}
                  className="h-8 flex-1 text-sm max-sm:min-h-11 max-sm:text-base"
                />
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button
                    type="submit"
                    size="xs"
                    disabled={!reviewFeedback.trim() || busy}
                    className={cn("h-8 px-3", touchTarget)}
                  >
                    Submit
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    disabled={busy}
                    className={cn("h-8 px-2.5", touchTarget)}
                    onClick={() => {
                      setRequestingChanges(false);
                      setReviewFeedback("");
                    }}
                  >
                    Cancel
                  </Button>
                </div>
              </form>
            ) : null}

            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {status === "in_progress" ? (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5", touchTarget)}
                      onClick={() => patchTask.mutate({ deliveryAction: held ? "resume" : "stop" })}
                    >
                      {held ? "Resume" : "Stop"}
                    </Button>
                    {responsibleSessionId ? (
                      <SessionAction
                        botId={assigneeBotId}
                        sessionId={responsibleSessionId}
                        variant="secondary"
                      />
                    ) : latestSession ? (
                      <SessionAction
                        botId={latestSession.botId}
                        sessionId={latestSession.sessionId}
                        variant="secondary"
                        label="Latest session"
                      />
                    ) : null}
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5 text-red hover:bg-red-tint hover:text-red", touchTarget)}
                      onClick={() => patchTask.mutate({ status: "cancelled" })}
                    >
                      Cancel
                    </Button>
                  </>
                ) : null}

                {status === "in_review" ? (
                  <>
                    <Button
                      type="button"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5", touchTarget)}
                      onClick={handleApprove}
                    >
                      {confirmForceApprove ? "Approve anyway" : "Approve"}
                    </Button>
                    {confirmForceApprove ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className={cn("h-7 px-2.5", touchTarget)}
                        onClick={() => setConfirmForceApprove(false)}
                      >
                        Cancel
                      </Button>
                    ) : null}
                    {!requestingChanges ? (
                      <Button
                        type="button"
                        variant="secondary"
                        size="xs"
                        disabled={!canMutate || busy}
                        className={cn("h-7 px-2.5", touchTarget)}
                        onClick={() => setRequestingChanges(true)}
                      >
                        Request changes
                      </Button>
                    ) : null}
                    {responsibleSessionId ? (
                      <SessionAction
                        botId={assigneeBotId}
                        sessionId={responsibleSessionId}
                        variant="outline"
                      />
                    ) : latestSession ? (
                      <SessionAction
                        botId={latestSession.botId}
                        sessionId={latestSession.sessionId}
                        variant="outline"
                        label="Latest session"
                      />
                    ) : null}
                  </>
                ) : null}

                {status === "ready" ? (
                  <>
                    <Button
                      type="button"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5", touchTarget)}
                      onClick={() => patchTask.mutate({ status: "in_progress" })}
                    >
                      Start
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5 text-red hover:bg-red-tint hover:text-red", touchTarget)}
                      onClick={() => patchTask.mutate({ status: "cancelled" })}
                    >
                      Cancel
                    </Button>
                  </>
                ) : null}

                {status === "done" || status === "cancelled" ? (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={!canMutate || busy}
                      className={cn("h-7 px-2.5", touchTarget)}
                      onClick={() => patchTask.mutate({ status: "ready" })}
                    >
                      Reopen
                    </Button>
                    {responsibleSessionId ? (
                      <SessionAction
                        botId={assigneeBotId}
                        sessionId={responsibleSessionId}
                        variant="secondary"
                      />
                    ) : latestSession ? (
                      <SessionAction
                        botId={latestSession.botId}
                        sessionId={latestSession.sessionId}
                        variant="secondary"
                        label="Latest session"
                      />
                    ) : null}
                  </>
                ) : null}
              </div>

              <Link
                to="/board/$taskKey"
                params={{ taskKey: key }}
                className={cn(
                  "ml-auto inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
                  touchTarget,
                )}
              >
                <span>Open on Board</span>
                <ArrowUpRight aria-hidden className="size-3.5" />
              </Link>
            </div>
          </div>
        </div>
      ) : null}
    </section>
  );
}
