import { projectBot } from "../lib/bot-scope";
import { ReviewPanel } from "../components/task-review";
import { isCommandKey } from "../lib/keyboard";
import { useRef, useState } from "react";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { formatDistanceToNow } from "date-fns";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  CheckCircle2,
  ChevronDown,
  FileText,
  Folder,
  Link2,
  ListChecks,
  MessageSquare,
  MoreHorizontal,
  Plus,
  Target,
} from "lucide-react";
import {
  getTaskOptions,
  listArtifactVersionsOptions,
  listBotsOptions,
  listProjectsOptions,
  listRunnersOptions,
  listSessionMonitorsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import {
  createSessionMonitor,
  updateSessionMonitor,
  createTaskEntry,
  sendMessage,
  stopSessionMonitor,
  updateTask,
} from "../api/generated/sdk.gen";
import type {
  Bot,
  TaskDetail,
  TaskEntry,
  TaskLink,
  TaskQuestion,
  TaskSession,
  TaskStatus,
  TaskSummary,
  TaskUpdate,
} from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { AdaptiveOverlay } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Field } from "../components/form";
import { DraftAttachment, MessageAttachments } from "../components/message-attachments";
import { MarkdownBody } from "../components/markdown-body";
import { FramedPage, HeaderBreadcrumb, InsetCard } from "../components/page";
import { VersionCard } from "../components/bot/version-card";
import { projectRunnerChoices, runnerName, WorkdirDialog } from "../components/workdir";
import { taskDeliverables, type VersionRef } from "../lib/tools";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { StatusBadge } from "../components/ui/status-badge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../components/ui/dropdown-menu";
import { Input } from "../components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { Textarea } from "../components/ui/textarea";
import { useAttachments } from "../lib/attachments";
import { BotContext } from "../lib/bot-scope";
import { taskPreview } from "../lib/prefetch";
import { invalidateTasks } from "../lib/change-stream";
import {
  taskPrimaryStatus,
  waitDescription,
  isClosed,
  isLongBrief,
  latestTaskSession,
  nextStatuses,
  sortTimelineNewestFirst,
  statusLabel,
} from "../lib/tasks";
import { errorText, refreshSessions } from "../lib/queries";
import { cn, newId } from "../lib/utils";

class TaskConflict extends Error {}

type ActiveDialog = "rename" | null;

export function TaskDetailPage({ taskKey }: { taskKey: string }) {
  return <TaskDetailPane taskKey={taskKey} />;
}

export function TaskDetailPane({ taskKey }: { taskKey: string }) {
  const client = useQueryClient();
  const detail = useQuery(getTaskOptions({ path: { taskKey } }));
  const bots = useQuery(listBotsOptions()).data?.bots ?? [];

  if (detail.isPending) {
    const preview = taskPreview(taskKey, client);

    return (
      <FramedPage
        breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={taskKey} />}
        title={preview?.title ?? taskKey}
      >
        {preview ? <TaskStructuredSections task={preview} /> : null}
        <Loading />
      </FramedPage>
    );
  }

  if (detail.isError || !detail.data) {
    return (
      <FramedPage
        breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={taskKey} />}
        title={taskKey}
      >
        <Failure title="Could not load task" error={detail.error} retry={() => void detail.refetch()} />
      </FramedPage>
    );
  }

  return <TaskWorkspace key={taskKey} detail={detail.data} bots={bots} />;
}

function TaskWorkspace({ detail, bots: allBots }: { detail: TaskDetail; bots: Bot[] }) {
  const { task } = detail;
  const open = !isClosed(task.status);
  const client = useQueryClient();
  const [dialog, setDialog] = useState<ActiveDialog>(null);
  const [actionsOpen, setActionsOpen] = useState(false);
  useNativeBackOverlay(actionsOpen, () => setActionsOpen(false));

  const projects = useQuery({ ...listProjectsOptions(), enabled: !!task.projectId });
  const bots = allBots.map((b) => projectBot(b, projects.data?.projects, task.projectId));
  const botById = new Map<string | undefined, Bot>(bots.map((bot) => [bot.id, bot]));

  const botOf = (id: string) => {
    const found = botById.get(id);

    return { id, name: found?.name ?? "Deleted bot" };
  };

  const project = projects.data?.projects.find((p) => p.id === task.projectId);
  const assignee = botOf(task.assigneeBotId);
  const deliverables = taskDeliverables(detail.entries);
  const latestSession = latestTaskSession(detail.sessions);

  const sessionTarget = task.responsibleSessionId
    ? { botId: task.assigneeBotId, sessionId: String(task.responsibleSessionId) }
    : latestSession
      ? { botId: latestSession.botId, sessionId: String(latestSession.sessionId) }
      : undefined;

  const hasContext = detail.sessions.length > 0 || detail.links.length > 0 || deliverables.length > 0;

  const [dirty, setDirty] = useState(false);

  const patchTask = useMutation({
    mutationFn: async ({ changes, revision }: { changes: TaskUpdate; revision?: number }) => {
      const { error, response } = await updateTask({
        path: { taskKey: task.key },
        headers: { "If-Match": revision ?? task.revision },
        body: changes,
      });

      if (response?.status === 412) {
        await invalidateTasks(client);
        throw new TaskConflict("This task changed before your update. Please try again.");
      }

      if (error) throw new Error(errorText(error));
    },
    onSuccess: (_, { changes: { status } }) => {
      if (status === "in_progress") playHaptic("medium");

      if (status === "done") playHaptic("success");

      return invalidateTasks(client);
    },
  });

  const actionsMenu = (
    <DropdownMenu open={actionsOpen} onOpenChange={setActionsOpen}>
      <DropdownMenuTrigger
        render={
          <Button variant="ghost" size="icon-sm" aria-label="Task actions">
            <MoreHorizontal className="size-4" />
          </Button>
        }
      />
      <DropdownMenuContent align="end" className="w-48">
        <DropdownMenuItem onClick={() => setDialog("rename")}>Rename task</DropdownMenuItem>
        <DropdownMenuSeparator />
        {open ? (
          <DropdownMenuItem
            variant="destructive"
            disabled={patchTask.isPending}
            onClick={() => patchTask.mutate({ changes: { status: "cancelled" } })}
          >
            Cancel task
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem
            disabled={patchTask.isPending}
            onClick={() => patchTask.mutate({ changes: { status: "in_progress" } })}
          >
            Reopen task
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );

  const renameDialog =
    dialog === "rename" ? (
      <RenameDialog
        task={task}
        pending={patchTask.isPending}
        onClose={() => setDialog(null)}
        onSave={async (nextTitle) => {
          await patchTask.mutateAsync({ changes: { title: nextTitle } });
          setDialog(null);
        }}
      />
    ) : null;

  const body = (
    <div className="space-y-4 sm:space-y-6">
      <TaskPropertyStrip
        task={task}
        assignee={assignee}
        ownerName={task.projectId ? "Project Main" : `${botOf(task.ownerBotId).name} Main`}
        bots={bots}
        latestSession={latestSession}
        sessions={detail.sessions}
        projectWorkdir={project?.workdir}
        pending={dirty || patchTask.isPending}
        onPatch={(changes, revision) => patchTask.mutateAsync({ changes, revision })}
      />

      {patchTask.error ? <Failure title="Could not update task" error={patchTask.error} /> : null}

      <div
        className={cn(
          "space-y-4 sm:space-y-6",
          hasContext &&
            "lg:grid lg:grid-cols-[minmax(0,1fr)_20rem] lg:items-start lg:gap-x-8 lg:gap-y-6 lg:space-y-0",
        )}
      >
        <div className={cn("min-w-0 space-y-4 sm:space-y-6", hasContext && "lg:col-start-1")}>
          <BlockerActionCard key={task.key} detail={detail} />
          <ReviewPanel task={task} entries={detail.entries} onDirty={setDirty} />
          <TaskStructuredSections task={task} />
        </div>

        {hasContext ? (
          <aside
            aria-label="Task context"
            className="min-w-0 space-y-3.5 sm:space-y-5 lg:sticky lg:top-6 lg:col-start-2 lg:row-start-1 lg:row-span-2"
          >
            <TaskContextCards detail={detail} deliverables={deliverables} botOf={botOf} />
          </aside>
        ) : null}

        <div className={cn("min-w-0", hasContext && "lg:col-start-1")}>
          <TaskTimeline task={task} entries={detail.entries} assigneeName={assignee.name} botOf={botOf} />
        </div>
      </div>

      {sessionTarget ? (
        <div className="sticky bottom-0 -mx-3.5 border-t border-border bg-sidebar px-3.5 py-2 lg:hidden">
          <Link
            to="/b/$botId/s/$sessionId"
            params={sessionTarget}
            className="dex-primary-surface flex min-h-11 w-full items-center justify-center rounded-dex-field px-4 text-sm font-medium"
          >
            Open session
          </Link>
        </div>
      ) : null}

      {renameDialog}
    </div>
  );

  return (
    <FramedPage
      wide={hasContext}
      breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={task.key} />}
      title={task.title}
      description={
        <span className="flex items-start gap-1.5 text-sm">
          <Folder className="mt-0.5 size-4 shrink-0" aria-hidden />
          {task.projectId ? <span className="sr-only">Project</span> : null}
          <span className="wrap-anywhere">
            {task.projectId ? (project?.name ?? task.projectId) : "No project"}
          </span>
        </span>
      }
      actions={actionsMenu}
    >
      {body}
    </FramedPage>
  );
}

function statusDotClass(status: TaskStatus) {
  if (status === "in_review") return "size-2 shrink-0 rounded-full bg-orange-solid";

  if (status === "in_progress" || status === "done") return "size-2 shrink-0 rounded-full bg-green-solid";

  if (status === "ready") return "size-2 shrink-0 rounded-full border-[1.5px] border-foreground/65";

  return "size-2 shrink-0 rounded-full bg-muted-foreground/40";
}

export function taskWorkdirAvailability(task: TaskSummary, sessions: TaskSession[]) {
  const activeWork =
    sessions.some((session) => session.state === "running") ||
    task.workState === "working" ||
    task.workState === "deciding" ||
    task.workState === "queued" ||
    Boolean(
      task.work &&
      (task.work.decisions > 0 || task.work.workers > 0 || task.work.queued > 0 || task.work.processes > 0),
    );

  const closed = isClosed(task.status);

  const reason = closed
    ? "Closed Tasks keep their working environment read-only."
    : activeWork
      ? "Stop running work before changing the Task working environment."
      : undefined;

  return {
    disabled: closed || activeWork,
    reason,
    clearable: task.status === "ready" && !task.responsibleSessionId && sessions.length === 0,
  };
}

export function TaskPropertyStrip({
  task,
  assignee,
  ownerName,
  bots,
  latestSession,
  sessions,
  projectWorkdir,
  pending,
  onPatch,
}: {
  task: TaskSummary;
  assignee: Pick<Bot, "id" | "name">;
  ownerName: string;
  bots: Bot[];
  latestSession?: TaskSession;
  sessions: TaskSession[];
  projectWorkdir?: TaskSummary["workdir"];
  pending: boolean;
  onPatch: (changes: TaskUpdate, revision?: number) => Promise<void>;
}) {
  const client = useQueryClient();
  const [assigneeOpen, setAssigneeOpen] = useState(false);
  const [statusOpen, setStatusOpen] = useState(false);
  const [confirmForceClose, setConfirmForceClose] = useState(false);
  const [workdirRevision, setWorkdirRevision] = useState<number | null>(null);
  const workdirTrigger = useRef<HTMLButtonElement>(null);
  const runners = useQuery(listRunnersOptions());
  const runnerChoices = projectRunnerChoices(runners.data?.runners);
  const workdirAvailability = taskWorkdirAvailability(task, sessions);

  const workdirLabel = task.workdir
    ? `${runnerName(task.workdir.runnerId, runnerChoices)}${task.workdir.path ? ` · ${task.workdir.path}` : ""}`
    : task.projectId
      ? "Project default"
      : "Not pinned yet";

  useNativeBackOverlay(statusOpen, () => setStatusOpen(false));
  useNativeBackOverlay(assigneeOpen, () => setAssigneeOpen(false));
  const validNext = nextStatuses(task.status);
  const statusOptions: TaskStatus[] = [task.status, ...validNext];
  const primaryStatus = taskPrimaryStatus(task);

  const pillClass =
    "dex-hit relative inline-flex h-8 items-center gap-1.5 rounded-dex-field border border-border bg-card px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:opacity-50 sm:text-sm";

  return (
    <div className="space-y-2 border-b border-border/60 pb-3 sm:space-y-2.5 sm:pb-4">
      <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
        <Popover open={statusOpen} onOpenChange={setStatusOpen}>
          <PopoverTrigger disabled={pending} className={pillClass} aria-label="Status">
            <StatusBadge status={primaryStatus.status} label={primaryStatus.label} size="sm" />
            <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-44 p-1">
            {statusOptions.map((option) => (
              <button
                key={option}
                type="button"
                onClick={() => {
                  setStatusOpen(false);

                  if (option === "done" && task.blocked) {
                    setConfirmForceClose(true);

                    return;
                  }

                  setConfirmForceClose(false);

                  if (option !== task.status && option !== "in_review") onPatch({ status: option });
                }}
                className="flex w-full dex-touch-row items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-accent"
              >
                <span className="inline-flex items-center gap-2">
                  <span aria-hidden className={statusDotClass(option)} />
                  <span>{statusLabel[option]}</span>
                </span>
                {option === task.status ? <Check className="size-3.5 text-foreground" /> : null}
              </button>
            ))}
          </PopoverContent>
        </Popover>

        <span className="inline-flex max-w-full items-center gap-1.5 text-xs sm:text-sm">
          <span className="text-muted-foreground">Owner</span>
          <span className="truncate font-medium">{ownerName}</span>
        </span>
        <Popover open={assigneeOpen} onOpenChange={setAssigneeOpen}>
          <PopoverTrigger
            disabled={pending}
            className={cn(pillClass, "max-w-full")}
            aria-label="Executor Bot"
          >
            <span className="text-muted-foreground">Executor</span>
            <BotAvatar bot={assignee} className="size-4 text-xs sm:size-5" />
            <span className="truncate">{assignee.name}</span>
            <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-48 p-1">
            {bots
              .filter((b) => !b.settingsReadOnly || task.projectId)
              .map((bot) => (
                <button
                  key={bot.id}
                  type="button"
                  onClick={() => {
                    setAssigneeOpen(false);

                    if (bot.id !== task.assigneeBotId) onPatch({ assigneeBotId: bot.id });
                  }}
                  className="flex w-full dex-touch-row items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-accent"
                >
                  <BotAvatar bot={bot} className="size-5 text-xs" />
                  <span className="min-w-0 flex-1 truncate">{bot.name}</span>
                  {bot.id === task.assigneeBotId ? <Check className="size-3.5 text-foreground" /> : null}
                </button>
              ))}
          </PopoverContent>
        </Popover>

        <Button
          ref={workdirTrigger}
          type="button"
          variant="outline"
          size="sm"
          className={cn(pillClass, "min-w-0 max-w-full")}
          aria-label={`Task working environment: ${workdirLabel}`}
          aria-describedby={workdirAvailability.reason ? `task-workdir-hint-${task.key}` : undefined}
          title={workdirAvailability.reason ?? workdirLabel}
          disabled={pending || workdirAvailability.disabled}
          onClick={() => setWorkdirRevision(task.revision)}
        >
          <Folder className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="text-muted-foreground">Environment</span>
          <span className="min-w-0 truncate">{workdirLabel}</span>
        </Button>

        {task.responsibleSessionId ? (
          <>
            <span aria-hidden className="mx-0.5 hidden h-4 w-px bg-border sm:inline-block" />
            <Link
              to="/b/$botId/s/$sessionId"
              params={{ botId: task.assigneeBotId, sessionId: String(task.responsibleSessionId) }}
              className={pillClass}
            >
              <MessageSquare className="size-3.5 text-muted-foreground" aria-hidden />
              <span>Delivery session</span>
            </Link>
          </>
        ) : latestSession ? (
          <>
            <span aria-hidden className="mx-0.5 hidden h-4 w-px bg-border sm:inline-block" />
            <Link
              to="/b/$botId/s/$sessionId"
              params={{ botId: latestSession.botId, sessionId: String(latestSession.sessionId) }}
              className={pillClass}
            >
              <MessageSquare className="size-3.5 text-muted-foreground" aria-hidden />
              <span>Latest session</span>
            </Link>
          </>
        ) : null}
        {!isClosed(task.status) && task.responsibleSessionId ? (
          <button
            type="button"
            disabled={pending}
            className={cn(
              pillClass,
              "text-muted-foreground hover:border-destructive/40 hover:text-destructive",
            )}
            onClick={() => onPatch({ deliveryAction: "stop" })}
          >
            Stop delivery
          </button>
        ) : null}

        <span
          className="ml-auto text-dex-micro text-muted-foreground tabular-nums sm:text-xs"
          title={`Created ${new Date(task.createdAt).toLocaleString()} · Updated ${new Date(task.updatedAt).toLocaleString()}`}
        >
          Updated {formatDistanceToNow(task.updatedAt, { addSuffix: true })}
        </span>
      </div>

      {workdirAvailability.reason ? (
        <p id={`task-workdir-hint-${task.key}`} className="text-xs text-muted-foreground">
          {workdirAvailability.reason}
        </p>
      ) : null}

      {confirmForceClose ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-orange/30 bg-orange-tint/40 px-3 py-2 text-xs text-foreground"
        >
          <span>
            This task still has {task.blockerCount || 1} unresolved{" "}
            {(task.blockerCount || 1) === 1 ? "blocker" : "blockers"}. Force close anyway?
          </span>
          <div className="flex items-center gap-2">
            <Button
              size="xs"
              variant="destructive"
              disabled={pending}
              onClick={() => {
                setConfirmForceClose(false);
                onPatch({ status: "done" });
              }}
            >
              Force close
            </Button>
            <Button size="xs" variant="ghost" onClick={() => setConfirmForceClose(false)}>
              Cancel
            </Button>
          </div>
        </div>
      ) : null}

      {task.attentionReason || task.nextCheckAt ? (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 pt-1 text-xs text-muted-foreground">
          {task.attentionReason ? <span>Attention: {task.attentionReason.replaceAll("_", " ")}</span> : null}
          {task.nextCheckAt ? (
            <span className="tabular-nums">Next check: {new Date(task.nextCheckAt).toLocaleString()}</span>
          ) : null}
        </div>
      ) : null}

      {workdirRevision !== null ? (
        <WorkdirDialog
          mode="task"
          botId={task.assigneeBotId}
          workdir={task.workdir ?? { runnerId: "", path: "" }}
          projectWorkdir={projectWorkdir}
          locked={Boolean(task.responsibleSessionId)}
          clearable={workdirAvailability.clearable}
          mutationKey={["updateTaskWorkdir", task.key]}
          finalFocus={() => workdirTrigger.current}
          onSave={async (next) => {
            try {
              await onPatch({ workdir: next }, workdirRevision);
            } catch (err) {
              if (err instanceof TaskConflict) {
                const fresh = await client.fetchQuery({
                  ...getTaskOptions({ path: { taskKey: task.key } }),
                  staleTime: 0,
                });

                setWorkdirRevision(fresh.task.revision);

                const latest = fresh.task.workdir
                  ? `${runnerName(fresh.task.workdir.runnerId, runnerChoices)}${fresh.task.workdir.path ? ` · ${fresh.task.workdir.path}` : ""}`
                  : fresh.task.projectId
                    ? "Project default"
                    : "Not pinned yet";

                throw new TaskConflict(
                  `This task changed before your update (latest: ${latest}). Review your selection and click Apply again to confirm.`,
                );
              }

              throw err;
            }
          }}
          onClose={() => setWorkdirRevision(null)}
        />
      ) : null}
    </div>
  );
}

function parseCriteriaItems(text: string): { number: number; text: string }[] | null {
  const lines = text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);

  if (lines.length < 2) return null;
  const marker = /^(?:\d+[.)、]\s*|[-*•]\s+)/;

  if (!lines.every((line) => marker.test(line))) return null;

  return lines.map((line, offset) => ({ number: offset + 1, text: line.replace(marker, "").trim() }));
}

function TaskStructuredSections({ task }: { task: TaskSummary }) {
  const [expanded, setExpanded] = useState(false);

  const hasResult = Boolean(task.acceptanceResult && !task.review);
  const hasGoal = Boolean(task.goal);
  const hasCriteria = Boolean(task.acceptanceCriteria);

  if (!hasResult && !hasGoal && !hasCriteria) return null;

  const collapsible =
    (hasResult && isLongBrief([task.acceptanceResult])) ||
    (hasGoal && isLongBrief([task.goal])) ||
    (hasCriteria && isLongBrief([task.acceptanceCriteria]));

  const criteriaItems = hasCriteria ? parseCriteriaItems(task.acceptanceCriteria!) : null;

  return (
    <div className="space-y-3 sm:space-y-4">
      {hasResult ? (
        <section
          aria-label="Result"
          className="space-y-2 rounded-dex-group border border-green/35 bg-green-tint/30 p-3.5 shadow-2xs sm:space-y-2.5 sm:p-4"
        >
          <div className="flex items-center gap-2">
            <span className="inline-flex size-6 items-center justify-center rounded-dex-row bg-green-solid/15 text-green">
              <CheckCircle2 className="size-3.5 shrink-0" aria-hidden />
            </span>
            <h3 className="text-xs font-semibold tracking-wider text-foreground uppercase">Result</h3>
          </div>
          <p
            className={cn(
              "text-sm leading-relaxed whitespace-pre-wrap break-words text-foreground",
              collapsible && !expanded && "line-clamp-4",
            )}
          >
            {task.acceptanceResult}
          </p>
        </section>
      ) : null}

      {hasGoal || hasCriteria ? (
        <div className={cn("grid grid-cols-1 gap-3 lg:gap-4", hasGoal && hasCriteria && "lg:grid-cols-2")}>
          {hasGoal ? (
            <section
              aria-label="Goal"
              className="min-w-0 space-y-2 rounded-dex-group border border-border bg-card p-3.5 shadow-2xs sm:space-y-2.5 sm:p-4"
            >
              <div className="flex items-center gap-2">
                <span className="inline-flex size-6 items-center justify-center rounded-dex-row bg-muted text-foreground">
                  <Target className="size-3.5 shrink-0" aria-hidden />
                </span>
                <h3 className="text-xs font-semibold tracking-wider text-foreground uppercase">Goal</h3>
              </div>
              <p
                className={cn(
                  "text-sm leading-relaxed whitespace-pre-wrap break-words text-foreground/90",
                  collapsible && !expanded && "line-clamp-4",
                )}
              >
                {task.goal}
              </p>
            </section>
          ) : null}

          {hasCriteria ? (
            <section
              aria-label="Acceptance criteria"
              className="min-w-0 space-y-2 rounded-dex-group border border-border bg-card p-3.5 shadow-2xs sm:space-y-2.5 sm:p-4"
            >
              <div className="flex items-center gap-2">
                <span className="inline-flex size-6 items-center justify-center rounded-dex-row bg-green-tint/60 text-green">
                  <ListChecks className="size-3.5 shrink-0" aria-hidden />
                </span>
                <h3 className="text-xs font-semibold tracking-wider text-foreground uppercase">
                  Acceptance criteria
                </h3>
              </div>
              {criteriaItems ? (
                <ul
                  className={cn(
                    "space-y-1.5 text-sm leading-relaxed text-foreground/90",
                    collapsible && !expanded && "line-clamp-4",
                  )}
                >
                  {criteriaItems.map((item) => (
                    <li key={`${item.number}:${item.text}`} className="flex items-start gap-2">
                      <span
                        aria-hidden
                        className="mt-1 inline-flex size-4 shrink-0 items-center justify-center rounded-dex-row border border-green/40 bg-green-tint/30 font-mono text-dex-micro font-medium text-green"
                      >
                        {item.number}
                      </span>
                      <span className="min-w-0 break-words">{item.text}</span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p
                  className={cn(
                    "text-sm leading-relaxed whitespace-pre-wrap break-words text-foreground/90",
                    collapsible && !expanded && "line-clamp-4",
                  )}
                >
                  {task.acceptanceCriteria}
                </p>
              )}
            </section>
          ) : null}
        </div>
      ) : null}

      {collapsible ? (
        <div className="flex justify-start">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            aria-expanded={expanded}
            className="-ml-2 text-muted-foreground hover:text-foreground"
            onClick={() => setExpanded(!expanded)}
          >
            {expanded ? "Collapse brief" : "Show full brief"}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

function BlockerActionCard({ detail }: { detail: TaskDetail }) {
  const client = useQueryClient();

  const answer = useMutation({
    mutationFn: async ({ question, text }: { question: TaskQuestion; text: string }) => {
      if (question.action) {
        await sendMessage({
          path: { botId: question.botId, sessionId: question.sessionId },
          body: { id: newId(), text, answersQuestionId: question.id },
          throwOnError: true,
        });

        return;
      }

      await createTaskEntry({
        path: { taskKey: detail.task.key },
        body: { content: text, answersQuestionId: question.id },
        throwOnError: true,
      });
    },
    onSuccess: (_, { question }) => {
      playHaptic("success");

      return Promise.all([invalidateTasks(client), refreshSessions(question.botId)]);
    },
  });

  const [editing, setEditing] = useState(false);
  const [custom, setCustom] = useState<string>();
  const sessionId = detail.task.responsibleSessionId;
  const botId = detail.task.assigneeBotId;

  const save = useMutation({
    mutationFn: async ({
      monitorId,
      action,
      intervalSeconds,
      form,
    }: {
      monitorId?: string;
      action?: "resume" | "frequency" | "check";
      intervalSeconds?: number;
      form?: FormData;
    }) => {
      if (!sessionId) throw new Error("Delivery ended");
      const path = { botId, sessionId };

      if (form) {
        await createSessionMonitor({
          path,
          body: { taskId: detail.task.key, wait: true, prompt: String(form.get("reason") ?? "").trim() },
          throwOnError: true,
        });
      } else if (monitorId && action) {
        await updateSessionMonitor({
          path: { ...path, monitorId },
          body: { action, intervalSeconds },
          throwOnError: true,
        });
      } else if (monitorId) {
        await stopSessionMonitor({ path: { ...path, monitorId }, throwOnError: true });
      }
    },
    onSuccess: () => {
      setCustom(undefined);
      setEditing(false);
      playHaptic("success");
    },
    onSettled: () =>
      Promise.all([
        invalidateTasks(client),
        refreshSessions(botId),
        client.invalidateQueries({
          queryKey: listSessionMonitorsOptions({ path: { botId, sessionId: sessionId ?? 0 } }).queryKey,
        }),
      ]),
  });

  const canCreate = detail.task.status === "in_progress" && sessionId;
  const waits = detail.blockers.filter((b) => b.kind === "wait");

  if (!canCreate && !detail.questions.length && !waits.length) return null;

  return (
    <div className="space-y-3 text-sm">
      {canCreate && !editing ? (
        <Button variant="secondary" disabled={save.isPending} onClick={() => setEditing(true)}>
          Add wait
        </Button>
      ) : null}
      {canCreate && editing ? (
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            save.mutate({ form: new FormData(e.currentTarget) });
          }}
        >
          <label>
            Reason
            <Input name="reason" required maxLength={1024} />
          </label>
          <div className="flex gap-2">
            <Button type="submit" disabled={save.isPending}>
              Save wait
            </Button>
            <Button type="button" variant="ghost" disabled={save.isPending} onClick={() => setEditing(false)}>
              Cancel
            </Button>
          </div>
        </form>
      ) : null}
      {save.error ? <Failure title="Could not update wait" error={save.error} /> : null}
      {waits.length || detail.questions.length ? (
        <section
          aria-label="Dependencies"
          className="space-y-3 rounded-dex-group border border-orange/30 bg-orange-tint/40 p-4"
        >
          {waits.map((wait) => {
            const monitorId = wait.monitorId;

            return (
              <div key={monitorId} className="space-y-2">
                <p className="wrap-anywhere">{waitDescription(wait)}</p>
                {monitorId && sessionId ? (
                  <>
                    <div className="flex items-center gap-2">
                      <Button
                        size="sm"
                        disabled={save.isPending}
                        onClick={() => save.mutate({ monitorId, action: "resume" })}
                      >
                        Resume
                      </Button>
                      <DropdownMenu>
                        <DropdownMenuTrigger
                          render={
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              disabled={save.isPending}
                              aria-label="More wait actions"
                            >
                              <MoreHorizontal className="size-4" />
                            </Button>
                          }
                        />
                        <DropdownMenuContent align="start">
                          {wait.check ? (
                            <>
                              <DropdownMenuItem onClick={() => save.mutate({ monitorId, action: "check" })}>
                                Check now
                              </DropdownMenuItem>
                              <DropdownMenuSeparator />
                              {[
                                { label: "Check hourly", seconds: 3600 },
                                { label: "Check daily", seconds: 86400 },
                                { label: "Check weekly", seconds: 604800 },
                                { label: "Turn checks off", seconds: 0 },
                              ].map(({ label, seconds }) => (
                                <DropdownMenuItem
                                  key={seconds}
                                  disabled={seconds === wait.intervalSeconds}
                                  onClick={() =>
                                    save.mutate({ monitorId, action: "frequency", intervalSeconds: seconds })
                                  }
                                >
                                  {label}
                                </DropdownMenuItem>
                              ))}
                              <DropdownMenuItem onClick={() => setCustom(monitorId)}>
                                Custom frequency
                              </DropdownMenuItem>
                              <DropdownMenuSeparator />
                            </>
                          ) : null}
                          <DropdownMenuItem onClick={() => save.mutate({ monitorId })}>
                            Stop waiting without resuming
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                    {custom === monitorId ? (
                      <form
                        className="flex flex-wrap items-end gap-2"
                        onSubmit={(e) => {
                          e.preventDefault();
                          save.mutate({
                            monitorId,
                            action: "frequency",
                            intervalSeconds: Number(new FormData(e.currentTarget).get("minutes")) * 60,
                          });
                        }}
                      >
                        <label>
                          Check every (minutes)
                          <Input
                            name="minutes"
                            type="number"
                            min={1}
                            max={10080}
                            required
                            defaultValue={Math.ceil((wait.intervalSeconds || 86400) / 60)}
                          />
                        </label>
                        <Button size="sm" type="submit" disabled={save.isPending}>
                          Save frequency
                        </Button>
                        <Button size="sm" type="button" variant="ghost" onClick={() => setCustom(undefined)}>
                          Cancel
                        </Button>
                      </form>
                    ) : null}
                  </>
                ) : null}
              </div>
            );
          })}
          {waits.length ? (
            <p className="text-xs text-muted-foreground">
              Resume clears this wait and continues the delivery session. Stop waiting only clears this wait.
            </p>
          ) : null}
          {detail.questions.map((question) => (
            <div key={question.id} className="space-y-2.5">
              <p className="whitespace-pre-wrap text-sm font-medium text-foreground">{question.text}</p>
              <div className="flex flex-wrap gap-2">
                {Array.from(new Set(question.options)).map((text) => (
                  <Button
                    key={text}
                    variant="secondary"
                    size="sm"
                    disabled={answer.isPending}
                    onClick={() => answer.mutate({ question, text })}
                  >
                    {text}
                  </Button>
                ))}
              </div>
            </div>
          ))}

          {answer.error ? <Failure title="Could not answer question" error={answer.error} /> : null}
        </section>
      ) : null}
    </div>
  );
}

function TaskContextCards({
  detail,
  deliverables,
  botOf,
}: {
  detail: TaskDetail;
  deliverables: VersionRef[];
  botOf: (id: string) => Pick<Bot, "id" | "name">;
}) {
  const hasRuns = detail.sessions.length > 0;
  const hasLinks = detail.links.length > 0;

  if (!hasRuns && !hasLinks && deliverables.length === 0) return null;

  const responsibleId = detail.task.responsibleSessionId;

  const orderedSessions = [...detail.sessions].sort((a, b) => {
    const aPrimary = a.sessionId === responsibleId ? 0 : 1;
    const bPrimary = b.sessionId === responsibleId ? 0 : 1;

    return aPrimary - bPrimary;
  });

  return (
    <div className="space-y-3.5 sm:space-y-5">
      {hasRuns ? (
        <section aria-label="Sessions" className="space-y-2">
          <div className="flex items-center gap-1.5 px-1">
            <MessageSquare className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <h3 className="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Sessions</h3>
            <span className="font-mono text-dex-micro text-muted-foreground tabular-nums">
              {detail.sessions.length}
            </span>
          </div>
          <ul className="divide-y divide-border/70 overflow-hidden rounded-dex-group border border-border bg-card shadow-2xs">
            {orderedSessions.map((session) => {
              const isDelivery = session.sessionId === responsibleId;
              const secondaryLabel = responsibleId ? "Sub-session" : "Prior";

              return (
                <li
                  key={session.sessionId}
                  className={cn(
                    "space-y-1.5 px-3.5 py-2.5 text-sm",
                    isDelivery && "border-l-2 border-primary bg-primary/[0.03]",
                  )}
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="relative shrink-0">
                      <BotAvatar bot={botOf(session.botId)} size={16} className="size-4 text-xs" />
                      {session.state === "running" ? (
                        <span
                          aria-hidden
                          className="absolute -right-0.5 -bottom-0.5 size-2 rounded-full bg-green-solid ring-2 ring-card"
                        />
                      ) : null}
                    </span>
                    <Link
                      to="/b/$botId/s/$sessionId"
                      params={{ botId: session.botId, sessionId: String(session.sessionId) }}
                      className={cn(
                        "min-w-0 flex-1 truncate text-foreground hover:underline",
                        isDelivery ? "font-semibold" : "font-medium",
                      )}
                    >
                      {session.title || "Untitled session"}
                    </Link>
                    <span
                      className={cn(
                        "shrink-0 rounded-dex-row px-1.5 py-0.5 text-dex-micro font-medium",
                        isDelivery
                          ? "bg-primary/12 font-semibold text-primary"
                          : "bg-muted text-muted-foreground",
                      )}
                    >
                      {isDelivery ? "Delivery" : secondaryLabel}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 pl-6 text-xs text-muted-foreground">
                    {isDelivery ? (
                      <>
                        <span>Primary execution</span>
                        <span aria-hidden>·</span>
                      </>
                    ) : null}
                    <span>{botOf(session.botId).name}</span>
                    <span aria-hidden>·</span>
                    <span className="capitalize">{session.state}</span>
                  </div>
                </li>
              );
            })}
          </ul>
        </section>
      ) : null}

      {deliverables.length > 0 ? (
        <section aria-label="Deliverables" className="space-y-2">
          <div className="flex items-center gap-1.5 px-1">
            <FileText className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <h3 className="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
              Deliverables
            </h3>
            <span className="font-mono text-dex-micro text-muted-foreground tabular-nums">
              {deliverables.length}
            </span>
          </div>
          <div className="divide-y divide-border/70 overflow-hidden rounded-dex-group border border-border bg-card px-3.5 py-1 text-sm shadow-2xs">
            {deliverables.map((deliverable) => (
              <DeliverableCard key={deliverable.id} deliverable={deliverable} />
            ))}
          </div>
        </section>
      ) : null}

      {hasLinks ? (
        <section aria-label="Links" className="space-y-2">
          <div className="flex items-center gap-1.5 px-1">
            <Link2 className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <h3 className="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Links</h3>
            <span className="font-mono text-dex-micro text-muted-foreground tabular-nums">
              {detail.links.length}
            </span>
          </div>
          <ul className="divide-y divide-border/70 overflow-hidden rounded-dex-group border border-border bg-card px-3.5 text-sm shadow-2xs">
            {detail.links.map((link) => (
              <RelatedLinkItem key={`${link.namespace}:${link.type}:${link.key}`} link={link} />
            ))}
          </ul>
        </section>
      ) : null}
    </div>
  );
}

/** The card shows the current name of the Artifact once its Versions load. */
function DeliverableCard({ deliverable }: { deliverable: VersionRef }) {
  const history = useQuery(listArtifactVersionsOptions({ path: { artifactId: deliverable.id } }));
  const name = history.data?.artifact.name ?? deliverable.name;

  return <VersionCard version={{ ...deliverable, name }} />;
}

function RelatedLinkItem({ link }: { link: TaskLink }) {
  return (
    <li className="space-y-1 py-2 first:pt-0 last:pb-0">
      <p className="break-words font-medium text-foreground">
        {link.type} {link.key} · <span className="font-normal text-muted-foreground">{link.namespace}</span>
      </p>
    </li>
  );
}

const entryKindLabel: Record<TaskEntry["kind"], string> = {
  note: "Note",
  brief: "Brief",
  decision: "Decision",
  handoff: "Handoff",
  update: "Update",
  artifact: "Artifact",
  status: "Status",
  assign: "Assignment",
  execution: "Session",
  external: "External",
  tombstone: "Retracted",
};

function milestoneDotClass(entry: TaskEntry) {
  if (entry.decision === "approve" || entry.status === "done") return "bg-green-solid";

  if (entry.decision === "request_changes" || entry.status === "in_review") return "bg-orange-solid";

  if (entry.status === "in_progress") return "bg-blue-solid";

  return "border border-muted-foreground/50 bg-card";
}

function entryDotClass(entry: TaskEntry) {
  if (entry.decision === "approve") return "bg-green-solid";

  if (entry.decision === "request_changes") return "bg-orange-solid";

  if (entry.kind === "decision") return "bg-primary";

  if (entry.kind === "artifact") return "bg-blue-solid";

  if (entry.kind === "external") return "bg-orange-solid";

  return "bg-foreground/60";
}

function entryKindBadgeClass(entry: TaskEntry) {
  if (entry.kind === "decision") return "bg-orange-tint/60 text-orange";

  if (entry.kind === "artifact") return "bg-blue-subtle text-blue";

  if (entry.kind === "brief") return "bg-muted text-muted-foreground";

  return "bg-muted text-muted-foreground";
}

function TaskTimeline({
  task,
  entries,
  assigneeName,
  botOf,
}: {
  task: TaskSummary;
  entries: TaskEntry[];
  assigneeName: string;
  botOf: (id: string) => Pick<Bot, "id" | "name">;
}) {
  const ordered = sortTimelineNewestFirst(entries);

  return (
    <section aria-label="Timeline" className="space-y-4">
      <div className="flex items-center gap-2 border-b border-border pb-2">
        <h2 className="font-display text-lg font-dex-display tracking-[-0.015em] text-foreground">
          Timeline
        </h2>
        <span className="rounded-full bg-muted px-2 py-0.5 font-mono text-xs text-muted-foreground tabular-nums">
          {entries.length}
        </span>
      </div>

      <ThreadComposer key={task.key} task={task} assigneeName={assigneeName} />

      {ordered.length === 0 ? (
        <p className="py-2 text-sm text-muted-foreground">No activity yet.</p>
      ) : (
        <ol className="relative space-y-3 pt-1 before:absolute before:top-3 before:bottom-3 before:left-2.5 before:w-px before:bg-border">
          {ordered.map((entry) => {
            const at = formatDistanceToNow(entry.createdAt, { addSuffix: true });
            const exactTime = new Date(entry.createdAt).toLocaleString();
            const compact = isCompactSystemEntry(entry);
            const attachments = entry.attachments;
            const attachmentBotId = entry.attachmentBotId;

            if (compact) {
              return (
                <li
                  key={entry.id}
                  className="relative flex items-baseline justify-between gap-3 py-1 pl-8 text-xs text-muted-foreground"
                >
                  <span
                    aria-hidden
                    className={cn(
                      "absolute top-2.5 left-1.5 size-2 rounded-full ring-2 ring-card",
                      milestoneDotClass(entry),
                    )}
                  />
                  <span className="min-w-0 [overflow-wrap:anywhere]">
                    {compactEntrySummary(entry, botOf)}
                  </span>
                  <time
                    dateTime={new Date(entry.createdAt).toISOString()}
                    title={exactTime}
                    className="shrink-0 text-xs tabular-nums"
                  >
                    {at}
                  </time>
                </li>
              );
            }

            const isExternal = entry.trust === "external";
            const bot = entry.trust === "agent" && entry.actorBotId ? botOf(entry.actorBotId) : null;

            const authorLabel = isExternal
              ? "External"
              : bot
                ? bot.name
                : entry.actorKind === "system"
                  ? "System"
                  : entry.actorKind === "unknown"
                    ? "Unknown"
                    : "You";

            const isKeyCard =
              entry.kind === "decision" || entry.kind === "artifact" || Boolean(entry.decision);

            const entryHeader = (
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <div className="flex flex-wrap items-center gap-1.5">
                  {bot ? <BotAvatar bot={bot} className="size-5 text-xs" /> : null}
                  {isExternal ? (
                    <Badge variant="outline" className="text-xs">
                      External
                    </Badge>
                  ) : (
                    <span className="font-semibold text-foreground">{authorLabel}</span>
                  )}
                  {entry.kind !== "external" && entry.kind !== "note" && !entry.decision ? (
                    <span
                      className={cn("rounded-dex-row px-1.5 py-0.5 font-medium", entryKindBadgeClass(entry))}
                    >
                      {entryKindLabel[entry.kind]}
                    </span>
                  ) : null}
                  {entry.decision ? (
                    <span
                      className={
                        entry.decision === "approve"
                          ? "rounded-dex-row bg-green-tint px-1.5 py-0.5 font-medium text-green"
                          : "rounded-dex-row bg-orange-tint px-1.5 py-0.5 font-medium text-orange"
                      }
                    >
                      {entry.decision === "approve" ? "Approved" : "Requested changes"}
                    </span>
                  ) : null}
                </div>
                <time
                  dateTime={new Date(entry.createdAt).toISOString()}
                  title={exactTime}
                  className="shrink-0 text-xs text-muted-foreground tabular-nums"
                >
                  {at}
                </time>
              </div>
            );

            const entryBody =
              entry.content || attachments?.length ? (
                <div className="min-w-0 space-y-3">
                  {entry.content ? <MarkdownBody content={entry.content} /> : null}
                  {attachments?.length && attachmentBotId ? (
                    <MessageAttachments files={attachments} botId={attachmentBotId} />
                  ) : null}
                </div>
              ) : null;

            return (
              <li key={entry.id} className="relative pl-8">
                <span
                  aria-hidden
                  className={cn(
                    "absolute left-1 size-3 rounded-full ring-2 ring-card",
                    isKeyCard ? "top-4" : "top-2.5",
                    entryDotClass(entry),
                  )}
                />
                {isKeyCard ? (
                  <InsetCard className="space-y-2.5 px-4 py-3">
                    {entryHeader}
                    {entryBody}
                  </InsetCard>
                ) : (
                  <div className="space-y-2 py-1.5">
                    {entryHeader}
                    {entryBody}
                  </div>
                )}
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

function isCompactSystemEntry(entry: TaskEntry) {
  if (entry.attachments?.length) return false;

  if (entry.kind === "artifact") return !entry.content.trim();

  // A review decision with feedback is a status entry that keeps its text.
  if (entry.kind === "status") return !(entry.decision && entry.content.trim());

  return entry.kind === "assign" || entry.kind === "execution" || entry.kind === "tombstone";
}

function compactEntrySummary(entry: TaskEntry, botOf: (id: string) => Pick<Bot, "id" | "name">) {
  const actor =
    entry.trust === "agent" && entry.actorBotId
      ? botOf(entry.actorBotId).name
      : entry.actorKind === "system"
        ? "System"
        : "You";

  if (entry.decision) {
    return entry.decision === "approve" ? `${actor} approved` : `${actor} requested changes`;
  }

  if (entry.kind === "status" && entry.status) {
    return `${actor} moved to ${statusLabel[entry.status]}`;
  }

  if (entry.content.trim()) return `${actor}: ${entry.content.trim()}`;

  if (entry.kind === "assign") return `${actor} updated assignee`;

  if (entry.kind === "execution") return `${actor} linked a session`;

  return `${actor} updated task`;
}

export function submitTaskEntry(taskKey: string, text: string, attachments: string[] = []) {
  const content = text.trim() || undefined;

  return createTaskEntry({
    path: { taskKey },
    body: { content, attachments: attachments.length ? attachments : undefined },
    throwOnError: true,
  });
}

export function ThreadComposer({ task, assigneeName }: { task: TaskSummary; assigneeName: string }) {
  const [text, setText] = useState("");

  return (
    <BotContext.Provider value={task.assigneeBotId}>
      <TaskNoteForm
        key={task.assigneeBotId}
        task={task}
        assigneeName={assigneeName}
        text={text}
        setText={setText}
      />
    </BotContext.Provider>
  );
}

function TaskNoteForm({
  task,
  assigneeName,
  text,
  setText,
}: {
  task: TaskSummary;
  assigneeName: string;
  text: string;
  setText: (text: string) => void;
}) {
  const client = useQueryClient();
  const files = useAttachments(false, 16);
  const picker = useRef<HTMLInputElement>(null);
  const [dropping, setDropping] = useState(false);

  const active =
    (task.status === "in_progress" || task.status === "in_review") && Boolean(task.responsibleSessionId);

  const sendEntry = useMutation({
    mutationFn: (ids: string[]) => submitTaskEntry(task.key, text, ids),
    onSuccess: async (_, ids) => {
      files.sent(ids);
      await invalidateTasks(client);
    },
  });

  const busy = sendEntry.isPending;

  const canSend = !busy && !files.uploading && !files.failed && Boolean(text.trim() || files.ready.length);

  const submit = () => {
    if (!canSend) return;

    sendEntry.mutate(
      files.ready.map((upload) => upload.id),
      {
        onSuccess: () => setText(""),
      },
    );
  };

  return (
    <div className="space-y-2">
      <InsetCard
        className={cn(
          "dex-group transition-shadow focus-within:ring-1 focus-within:ring-ring",
          dropping && "ring-1 ring-primary",
        )}
      >
        <form
          className="space-y-2.5 p-3.5"
          onDragOver={(event) => {
            if (!event.dataTransfer.types.includes("Files")) return;
            event.preventDefault();

            if (!busy) setDropping(true);
          }}
          onDragLeave={(event) => {
            if (!(event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)))
              setDropping(false);
          }}
          onDrop={(event) => {
            setDropping(false);

            if (!event.dataTransfer.files.length) return;
            event.preventDefault();

            if (!busy) files.add([...event.dataTransfer.files]);
          }}
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <Textarea
            aria-label="Task note"
            aria-keyshortcuts="Meta+Enter Control+Enter"
            placeholder={active ? `Message ${assigneeName}…` : "Add a note…"}
            value={text}
            maxLength={32000}
            disabled={busy}
            onChange={(event) => setText(event.target.value)}
            onPaste={(event) => {
              const pasted = [...event.clipboardData.files];

              if (busy || !pasted.length) return;
              event.preventDefault();
              files.add(pasted);
            }}
            onKeyDown={(event) => {
              if (isCommandKey(event.nativeEvent) && event.key === "Enter") {
                event.preventDefault();
                submit();
              }
            }}
            className="dex-composer-textarea min-h-20 rounded-none border-0 bg-transparent p-0 text-sm shadow-none focus-visible:ring-0"
          />
          {files.files.length ? (
            <ul
              aria-label="Files to send"
              className="flex max-h-36 flex-wrap gap-1.5 overflow-y-auto overscroll-contain"
            >
              {files.files.map((file) => (
                <DraftAttachment
                  key={file.key}
                  file={file}
                  disabled={busy}
                  onRemove={() => files.remove(file.key)}
                />
              ))}
            </ul>
          ) : null}
          {files.notice ? (
            <p role="alert" className="text-xs text-red">
              {files.notice}
            </p>
          ) : null}
          <div className="flex items-center justify-between gap-2 border-t border-border/60 pt-2.5">
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="Attach files"
                title="Attach files"
                disabled={busy}
                onClick={() => picker.current?.click()}
                className="text-muted-foreground max-lg:size-11 pointer-coarse:size-11"
              >
                <Plus className="size-4" />
              </Button>
              <input
                ref={picker}
                type="file"
                multiple
                hidden
                disabled={busy}
                onChange={(event) => {
                  files.add([...(event.target.files ?? [])]);
                  event.target.value = "";
                }}
              />
            </div>
            <Button
              type="submit"
              size="sm"
              disabled={!canSend}
              className="max-lg:min-h-11 pointer-coarse:min-h-11"
            >
              Send
            </Button>
          </div>
        </form>
      </InsetCard>
      {sendEntry.error ? <Failure title="Could not send note" error={sendEntry.error} /> : null}
    </div>
  );
}

function RenameDialog({
  task,
  pending,
  onClose,
  onSave,
}: {
  task: TaskSummary;
  pending: boolean;
  onClose: () => void;
  onSave: (title: string) => Promise<void>;
}) {
  const [title, setTitle] = useState(task.title);

  return (
    <AdaptiveOverlay
      title="Rename task"
      pending={pending}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" disabled={pending} onClick={onClose}>
            Cancel
          </Button>
          <Button
            disabled={!title.trim() || title.trim() === task.title || pending}
            onClick={() => void onSave(title.trim())}
          >
            Save
          </Button>
        </>
      }
    >
      <Field label="Title">
        {({ id }) => (
          <Input
            id={id}
            value={title}
            maxLength={160}
            autoFocus
            onChange={(event) => setTitle(event.target.value)}
          />
        )}
      </Field>
    </AdaptiveOverlay>
  );
}
