import { useArtifactNavigation } from "../../lib/project-navigation";
import { ReviewPanel } from "../task-review";
import { createContext, useContext, useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight, Check, ChevronDown, FileText, GitPullRequest, Send, X } from "lucide-react";
import {
  getTaskOptions,
  listBotsOptions,
  listProjectsOptions,
  listTasksOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import { createTaskEntry, updateTask } from "../../api/generated/sdk.gen";
import type {
  Bot,
  TaskEntry,
  TaskStatus,
  TaskSummary,
  TaskUpdate,
  TaskWorkState,
} from "../../api/generated/types.gen";
import { projectBot, useBotId } from "../../lib/bot-scope";
import { invalidateTasks } from "../../lib/change-stream";
import { artifactVersionUrlsIn, playHaptic } from "../../lib/native-host";
import { errorText } from "../../lib/queries";
import { extractPrLink, summarizeTask, type PrLink, type TaskCardRef } from "../../lib/task-card";
import { boardState, latestTaskSession, statusLabel } from "../../lib/tasks";
import { cn } from "../../lib/utils";
import { BotAvatar } from "../bot-avatar";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import type { StatusBadgeStatus } from "../ui/status-badge";

export const TranscriptTaskKeys = createContext("");

class TaskConflict extends Error {}

const shortTime = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit" });
const shortDate = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short" });

function formatEntryTime(at: number) {
  const date = new Date(at);

  return date.toDateString() === new Date().toDateString() ? shortTime.format(date) : shortDate.format(date);
}

const touchTarget = "dex-touch-row min-w-11";

type StatusMeta = {
  label: string;
  status: StatusBadgeStatus;
  beaconTone: "running" | "review" | "blocked" | "done" | "neutral";
  textClass: string;
};

function statusMeta(status: TaskStatus, workState?: TaskWorkState, blocked?: boolean): StatusMeta {
  if (blocked) {
    return { label: "Blocked", status: "blocked", beaconTone: "blocked", textClass: "text-red" };
  }

  if (status === "in_progress") {
    const label = workState ? boardState(workState) : "In progress";

    if (label === "Blocked") {
      return { label, status: "blocked", beaconTone: "blocked", textClass: "text-red" };
    }

    if (label === "In progress" || label === "Running" || label === "Queued") {
      return { label, status: "in_progress", beaconTone: "running", textClass: "text-primary" };
    }

    return { label, status: "needs_attention", beaconTone: "review", textClass: "text-orange" };
  }

  if (status === "in_review") {
    return {
      label: statusLabel[status],
      status,
      beaconTone: "review",
      textClass: "text-orange",
    };
  }

  if (status === "done") {
    return {
      label: statusLabel[status],
      status,
      beaconTone: "done",
      textClass: "text-green",
    };
  }

  return {
    label: statusLabel[status],
    status,
    beaconTone: "neutral",
    textClass: "text-muted-foreground",
  };
}

function StatusLead({ status, beaconTone }: { status: TaskStatus; beaconTone: StatusMeta["beaconTone"] }) {
  if (status === "done") {
    return <Check aria-hidden className="size-3.5 shrink-0 text-green" />;
  }

  if (status === "cancelled") {
    return <X aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />;
  }

  return <span aria-hidden className="dex-beacon" data-tone={beaconTone} />;
}

function PrChip({ pr }: { pr: PrLink }) {
  const base =
    "inline-flex shrink-0 items-center gap-1 rounded-md border border-border/60 bg-muted px-1.5 py-0.5 font-mono text-xs font-medium text-muted-foreground";

  if (pr.url) {
    return (
      <a
        href={pr.url}
        target="_blank"
        rel="noreferrer"
        className={cn(base, "transition-colors hover:bg-accent hover:text-foreground dex-touch-row")}
      >
        <GitPullRequest aria-hidden className="size-3 shrink-0" />
        <span>{pr.label}</span>
      </a>
    );
  }

  return (
    <span className={base}>
      <GitPullRequest aria-hidden className="size-3 shrink-0" />
      <span>{pr.label}</span>
    </span>
  );
}

function SessionAction({
  botId,
  sessionId,
  label = "Open session",
  className,
}: {
  botId: string;
  sessionId: number;
  variant?: "outline" | "secondary" | "ghost";
  label?: string;
  className?: string;
}) {
  const currentBotId = useBotId();
  const targetBotId = botId || currentBotId;

  return (
    <Link
      to="/b/$botId/s/$sessionId"
      params={{ botId: targetBotId, sessionId: String(sessionId) }}
      className={cn(
        "dex-inline-link inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
        touchTarget,
        className,
      )}
    >
      <span>{label}</span>
      <ArrowUpRight aria-hidden className="dex-ext-arrow size-3.5 shrink-0" />
    </Link>
  );
}

function timelineDotClass(entry: TaskEntry, isNewest: boolean) {
  if (entry.decision === "approve") return "bg-green-solid";

  if (entry.decision || entry.status === "in_review") return "bg-orange-solid";

  if (entry.status === "done") return "bg-green-solid";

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

  if (entry.decision) {
    return entry.decision === "approve" ? `${actor} approved` : `${actor} requested changes`;
  }

  if (entry.kind === "status" && entry.status) {
    return `${actor} moved to ${statusLabel[entry.status]}`;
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

/** Live interactive Task rail embedded directly in the chat transcript. */
export function TaskCard({ taskRef }: { taskRef: TaskCardRef }) {
  const artifactLink = useArtifactNavigation();
  const client = useQueryClient();
  const currentBotId = useBotId();
  const [expanded, setExpanded] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [mounted, setMounted] = useState(false);

  if (expanded && !mounted) setMounted(true);
  const [noteText, setNoteText] = useState("");
  const [requestingChanges, setRequestingChanges] = useState(false);
  const [confirmForceApprove, setConfirmForceApprove] = useState(false);
  const [reviewFeedback, setReviewFeedback] = useState("");
  const drawerId = useId();

  // All cards in the same transcript share one scoped list query.
  const keys = useContext(TranscriptTaskKeys) || taskRef.key;
  const listQuery = useQuery(listTasksOptions({ query: { includeClosed: true, keys } }));
  const botsQuery = useQuery(listBotsOptions());

  // Expanded state fetches detail + timeline strictly on demand.
  const detailQuery = useQuery({
    ...getTaskOptions({ path: { taskKey: taskRef.key } }),
    enabled: expanded || dirty,
  });

  const listTask = listQuery.data?.tasks.find((item) => item.key === taskRef.key);
  const detail = expanded || dirty ? detailQuery.data : undefined;
  const detailTask = detail?.task;

  const liveTask: TaskSummary | undefined =
    detailTask && (!listTask || detailTask.revision >= listTask.revision) ? detailTask : listTask;

  const key = liveTask?.key ?? taskRef.key;
  const title = liveTask?.title ?? taskRef.title ?? key;
  const status: TaskStatus = liveTask?.status ?? taskRef.status ?? "ready";
  const workState = liveTask?.workState ?? taskRef.workState;

  const blocked =
    status === "in_progress" && workState
      ? workState === "waiting" || workState === "needs_input"
      : (liveTask?.blocked ?? taskRef.blocked ?? false);

  const assigneeBotId = liveTask?.assigneeBotId ?? taskRef.assigneeBotId ?? currentBotId;
  const responsibleSessionId = liveTask?.responsibleSessionId ?? taskRef.responsibleSessionId;
  const latestSession = latestTaskSession(detail?.sessions);

  const projects = useQuery({ ...listProjectsOptions(), enabled: !!liveTask?.projectId });

  const bots = (botsQuery.data?.bots ?? []).map((b) =>
    projectBot(b, projects.data?.projects, liveTask?.projectId),
  );

  const botById = new Map<string | undefined, Bot>(bots.map((bot) => [bot.id, bot]));
  const assigneeBot = botById.get(assigneeBotId) ?? { id: assigneeBotId, name: "Bot" };

  const entries = detail?.entries ?? [];
  const latestEntries = [...entries].sort((a, b) => b.seq - a.seq).slice(0, 5);
  const latestEntry = latestEntries[0];

  const summary = summarizeTask(liveTask, taskRef, latestEntry);
  const meta = statusMeta(status, workState, blocked);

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
    onSuccess: async (_, changes) => {
      if (changes.status === "done") playHaptic("success");
      setConfirmForceApprove(false);
      await invalidateTasks(client);
    },
  });

  function handleApprove() {
    if ((liveTask?.blocked ?? blocked) && !confirmForceApprove) {
      setConfirmForceApprove(true);

      return;
    }

    patchTask.mutate({ status: "done" });
  }

  const sendUpdate = useMutation({
    mutationFn: async (text: string) => {
      const trimmed = text.trim();

      if (!trimmed) return;

      await createTaskEntry({
        path: { taskKey: key },
        body: { content: trimmed },
        headers: { "If-Match": liveTask?.revision },
        throwOnError: true,
      });
    },
    onSuccess: async () => {
      setNoteText("");
      setRequestingChanges(false);
      setReviewFeedback("");
      await invalidateTasks(client);
    },
  });

  const busy = dirty || patchTask.isPending || sendUpdate.isPending;
  const mutationError = patchTask.error ?? sendUpdate.error;
  const canMessageDelivery = Boolean(liveTask && status === "in_progress" && responsibleSessionId);
  const canMutate = Boolean(liveTask);

  const toggleExpanded = () => setExpanded((prev) => !prev);

  const railTone = meta.beaconTone === "neutral" ? undefined : meta.beaconTone;

  const hasSoftWash = railTone === "review" || railTone === "blocked";

  return (
    <section
      aria-label={`Task ${key}: ${title}`}
      data-task-card={key}
      data-task-status={status}
      data-expanded={expanded ? "true" : "false"}
      data-tone={railTone}
      className={cn(
        "dex-rail my-2 flex min-w-0 flex-col gap-1.5 text-sm",
        hasSoftWash ? "py-2.5 pr-3" : "py-1.5",
      )}
    >
      {/* Row 1: Editorial Eyebrow (Live status · Key · Bot) + Compact Right Controls */}
      <div className="flex min-w-0 items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
          <span className={cn("inline-flex shrink-0 items-center gap-1.5 font-medium", meta.textClass)}>
            <StatusLead status={status} beaconTone={meta.beaconTone} />
            <span>{workState === "waiting" ? "Waiting" : meta.label}</span>
          </span>

          <span className="shrink-0 font-mono font-semibold text-muted-foreground tabular-nums">{key}</span>

          <span className="inline-flex min-w-0 items-center gap-1">
            <BotAvatar bot={assigneeBot} className="size-4 rounded-sm" />
            <span className="max-w-24 truncate sm:max-w-32">{assigneeBot.name}</span>
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <span className="hidden items-center gap-1 sm:inline-flex">
            {status === "ready" ? (
              <Button
                type="button"
                size="xs"
                disabled={!canMutate || busy}
                className="h-7 px-2.5"
                onClick={() => patchTask.mutate({ status: "in_progress" })}
              >
                Start
              </Button>
            ) : null}

            {status === "in_progress" && responsibleSessionId ? (
              <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} />
            ) : null}

            {status === "in_review" && !liveTask?.review ? (
              <Button
                type="button"
                size="xs"
                disabled={!canMutate || busy}
                className="h-7 px-2.5"
                onClick={handleApprove}
              >
                {confirmForceApprove ? "Approve anyway" : "Approve"}
              </Button>
            ) : null}
          </span>

          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={drawerId}
            aria-label={expanded ? `Collapse ${key} details` : `Expand ${key} details`}
            onClick={toggleExpanded}
            className={cn(
              "dex-inline-link inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
              touchTarget,
            )}
          >
            <ChevronDown
              aria-hidden
              className={cn("size-4 duration-200 motion-safe:transition-transform", expanded && "rotate-180")}
            />
          </button>
        </div>
      </div>

      {/* Row 2: Unobstructed Full-Width Title */}
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={drawerId}
        onClick={toggleExpanded}
        className={cn(
          "min-w-0 text-left text-sm leading-snug font-semibold text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring [overflow-wrap:anywhere]",
          status === "done" && "font-medium text-muted-foreground",
          status === "cancelled" && "font-medium text-muted-foreground line-through",
        )}
        title={title}
      >
        {title}
      </button>

      {liveTask && (liveTask.review || dirty) ? (
        <ReviewPanel
          mode="compact"
          task={liveTask}
          entries={entries}
          onDirty={setDirty}
          onOpen={() => setExpanded(true)}
        />
      ) : null}
      {!liveTask?.review ? (
        <>
          {/* Row 3: Live Progress Summary + Optional PR Chip */}
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
            <button
              type="button"
              onClick={toggleExpanded}
              className="min-w-0 flex-1 truncate text-left hover:text-foreground max-lg:line-clamp-2 max-lg:whitespace-normal"
              title={summary.text}
            >
              {summary.text}
            </button>
            {summary.pr ? <PrChip pr={summary.pr} /> : null}
          </div>
        </>
      ) : null}
      {/* Narrow-viewport primary action sits cleanly below summary so the eyebrow never collides */}
      {!expanded &&
      (status === "ready" ||
        status === "in_review" ||
        (status === "in_progress" && Boolean(responsibleSessionId))) ? (
        <div className="flex items-center gap-2 sm:hidden">
          {status === "ready" ? (
            <Button
              type="button"
              size="xs"
              disabled={!canMutate || busy}
              className="h-7 px-2.5"
              onClick={() => patchTask.mutate({ status: "in_progress" })}
            >
              Start
            </Button>
          ) : null}

          {status === "in_progress" && responsibleSessionId ? (
            <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} className="-ml-1.5" />
          ) : null}

          {status === "in_review" && !liveTask?.review ? (
            <Button
              type="button"
              size="xs"
              disabled={!canMutate || busy}
              className="h-7 px-2.5"
              onClick={handleApprove}
            >
              {confirmForceApprove ? "Approve anyway" : "Approve"}
            </Button>
          ) : null}
        </div>
      ) : null}

      {/* Force-close confirmation */}
      {confirmForceApprove ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-orange-tint/50 px-2.5 py-2 text-xs text-foreground"
        >
          <span>Approving closes this task with unresolved blockers.</span>
          <Button type="button" size="xs" variant="ghost" onClick={() => setConfirmForceApprove(false)}>
            Cancel
          </Button>
        </div>
      ) : null}

      {/* Inline error feedback when collapsed */}
      {!expanded && mutationError ? (
        <div role="alert" className="rounded-md bg-red-tint px-2.5 py-2 text-xs text-red">
          {mutationError instanceof Error ? mutationError.message : "Could not update task."}
        </div>
      ) : null}

      {/* Expanded In-Place Drawer continuing cleanly along the Editorial Rail */}
      <div id={drawerId} className="dex-collapse" data-open={expanded} inert={!expanded}>
        <div className="min-h-0 overflow-hidden">
          {mounted ? (
            <div className="dex-collapse-body space-y-3 border-t border-border/70 pt-3">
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
                      ? `${botById.get(latestSession.botId)?.name ?? "Bot"} / s/${latestSession.sessionId}`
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
                          <span aria-hidden className="absolute top-4 bottom-0 left-1 w-px bg-border" />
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
                                  {...artifactLink(art.id, art.version)}
                                  className="inline-flex items-center gap-1 rounded-sm bg-sidebar-accent px-1.5 py-0.5 font-mono text-xs text-sidebar-accent-foreground hover:underline dex-touch-row"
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
              <div className="space-y-2.5 border-t border-border/70 pt-2.5">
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
                        canMessageDelivery
                          ? `Send instruction to ${assigneeBot.name}…`
                          : "Add a timeline note…"
                      }
                      value={noteText}
                      disabled={busy}
                      onChange={(event) => setNoteText(event.target.value)}
                      className="h-8 flex-1 text-sm dex-touch-row max-lg:text-base"
                    />
                    <Button type="submit" size="xs" disabled={!noteText.trim() || busy} className="h-8 px-3">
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
                      sendUpdate.mutate(reviewFeedback);
                    }}
                  >
                    <Input
                      aria-label={`Change request for ${key}`}
                      placeholder="Describe what needs to change…"
                      value={reviewFeedback}
                      disabled={busy}
                      onChange={(event) => setReviewFeedback(event.target.value)}
                      className="h-8 flex-1 text-sm dex-touch-row max-lg:text-base"
                    />
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        type="submit"
                        size="xs"
                        disabled={!reviewFeedback.trim() || busy}
                        className="h-8 px-3"
                      >
                        Submit
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={busy}
                        className="h-8 px-2.5"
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
                        {responsibleSessionId ? (
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            disabled={!canMutate || busy}
                            className="h-7 px-2.5"
                            onClick={() => patchTask.mutate({ deliveryAction: "stop" })}
                          >
                            Stop
                          </Button>
                        ) : null}
                        {responsibleSessionId ? (
                          <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} />
                        ) : latestSession ? (
                          <SessionAction
                            botId={latestSession.botId}
                            sessionId={latestSession.sessionId}
                            label="Latest session"
                          />
                        ) : null}
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={!canMutate || busy}
                          className="h-7 px-2.5 text-red hover:bg-red-tint hover:text-red"
                          onClick={() => patchTask.mutate({ status: "cancelled" })}
                        >
                          Cancel
                        </Button>
                      </>
                    ) : null}

                    {status === "in_review" && !liveTask?.review ? (
                      <>
                        <Button
                          type="button"
                          size="xs"
                          disabled={!canMutate || busy}
                          className="h-7 px-2.5"
                          onClick={handleApprove}
                        >
                          {confirmForceApprove ? "Approve anyway" : "Approve"}
                        </Button>
                        {confirmForceApprove ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="h-7 px-2.5"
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
                            className="h-7 px-2.5"
                            onClick={() => setRequestingChanges(true)}
                          >
                            Request changes
                          </Button>
                        ) : null}
                        {responsibleSessionId ? (
                          <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} />
                        ) : latestSession ? (
                          <SessionAction
                            botId={latestSession.botId}
                            sessionId={latestSession.sessionId}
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
                          className="h-7 px-2.5"
                          onClick={() => patchTask.mutate({ status: "in_progress" })}
                        >
                          Start
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={!canMutate || busy}
                          className="h-7 px-2.5 text-red hover:bg-red-tint hover:text-red"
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
                          className="dex-touch-row h-7 px-2.5"
                          onClick={() => patchTask.mutate({ status: "ready" })}
                        >
                          Reopen
                        </Button>
                        {responsibleSessionId ? (
                          <SessionAction botId={assigneeBotId} sessionId={responsibleSessionId} />
                        ) : latestSession ? (
                          <SessionAction
                            botId={latestSession.botId}
                            sessionId={latestSession.sessionId}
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
                      "dex-inline-link ml-auto inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground",
                      touchTarget,
                    )}
                  >
                    <span>Open on Board</span>
                    <ArrowUpRight aria-hidden className="dex-ext-arrow size-3.5 shrink-0" />
                  </Link>
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </section>
  );
}
