import { ReviewPanel } from "../components/task-review";
import { isCommandKey } from "../lib/keyboard";
import { useRef, useState } from "react";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { formatDistanceToNow } from "date-fns";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, FileText, Link2, MessageSquare, MoreHorizontal, Plus } from "lucide-react";
import {
  getTaskOptions,
  listArtifactVersionsOptions,
  listBotsOptions,
  listSessionMonitorsOptions,
  removeTaskRunnerCollaboratorMutation,
  revokeTaskRunnerSessionMutation,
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
import { FramedPage, HeaderBreadcrumb, InsetCard, Panel } from "../components/page";
import { VersionCard } from "../components/bot/version-card";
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

export function TaskDetailPane({ taskKey, embedded = false }: { taskKey: string; embedded?: boolean }) {
  const client = useQueryClient();
  const detail = useQuery(getTaskOptions({ path: { taskKey } }));
  const bots = useQuery(listBotsOptions()).data?.bots ?? [];

  if (detail.isPending) {
    const preview = taskPreview(taskKey, client);

    const content = (
      <>
        {preview ? <TaskBriefCard task={preview} /> : null}
        <Loading />
      </>
    );

    return embedded ? (
      <div className="space-y-5 p-2">
        {preview ? <h2 className="text-2xl font-dex-display">{preview.title}</h2> : null}
        {content}
      </div>
    ) : (
      <FramedPage
        breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={taskKey} />}
        title={preview?.title ?? taskKey}
      >
        {content}
      </FramedPage>
    );
  }

  if (detail.isError || !detail.data) {
    return embedded ? (
      <Failure title="Could not load task" error={detail.error} retry={() => void detail.refetch()} />
    ) : (
      <FramedPage
        breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={taskKey} />}
        title={taskKey}
      >
        <Failure title="Could not load task" error={detail.error} retry={() => void detail.refetch()} />
      </FramedPage>
    );
  }

  return <TaskWorkspace key={taskKey} detail={detail.data} bots={bots} embedded={embedded} />;
}

function TaskWorkspace({
  detail,
  bots,
  embedded = false,
}: {
  detail: TaskDetail;
  bots: Bot[];
  embedded?: boolean;
}) {
  const { task } = detail;
  const open = !isClosed(task.status);
  const client = useQueryClient();
  const [dialog, setDialog] = useState<ActiveDialog>(null);
  const [actionsOpen, setActionsOpen] = useState(false);
  useNativeBackOverlay(actionsOpen, () => setActionsOpen(false));

  const botById = new Map<string | undefined, Bot>(bots.map((bot) => [bot.id, bot]));

  const botOf = (id: string) => {
    const found = botById.get(id);

    return { id, name: found?.name ?? "Deleted bot" };
  };

  const assignee = botOf(task.assigneeBotId);
  const deliverables = taskDeliverables(detail.entries);
  const latestSession = latestTaskSession(detail.sessions);

  const sessionTarget = task.responsibleSessionId
    ? { botId: task.assigneeBotId, sessionId: String(task.responsibleSessionId) }
    : latestSession
      ? { botId: latestSession.botId, sessionId: String(latestSession.sessionId) }
      : undefined;

  const hasContext =
    detail.sessions.length > 0 ||
    detail.links.length > 0 ||
    deliverables.length > 0 ||
    Boolean(detail.runner);

  const [dirty, setDirty] = useState(false);

  const patchTask = useMutation({
    mutationFn: async (changes: TaskUpdate) => {
      const { error, response } = await updateTask({
        path: { taskKey: task.key },
        headers: { "If-Match": task.revision },
        body: changes,
      });

      if (response?.status === 412 || response?.status === 409) {
        await invalidateTasks(client);
        throw new TaskConflict("This task changed before your update. Please try again.");
      }

      if (error) throw new Error(errorText(error));
    },
    onSuccess: (_, { status }) => {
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
            onClick={() => patchTask.mutate({ status: "cancelled" })}
          >
            Cancel task
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem
            disabled={patchTask.isPending}
            onClick={() => patchTask.mutate({ status: "in_progress" })}
          >
            Reopen task
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );

  const mainColumn = (
    <div className="min-w-0 space-y-6">
      <BlockerActionCard key={task.key} detail={detail} />
      <ReviewPanel task={task} entries={detail.entries} onDirty={setDirty} />
      <TaskBriefCard task={task} />

      <TaskTimeline task={task} entries={detail.entries} assigneeName={assignee.name} botOf={botOf} />
    </div>
  );

  const body = (
    <div className="space-y-6">
      <TaskPropertyStrip
        task={task}
        assignee={assignee}
        bots={bots}
        latestSession={latestSession}
        pending={dirty || patchTask.isPending}
        onPatch={(changes) => patchTask.mutate(changes)}
      />

      {patchTask.error ? <Failure title="Could not update task" error={patchTask.error} /> : null}

      {hasContext ? (
        <div
          className={cn(
            "space-y-6",
            !embedded && "xl:grid xl:grid-cols-[minmax(0,1fr)_20rem] xl:items-start xl:gap-6 xl:space-y-0",
          )}
        >
          {mainColumn}
          <aside aria-label="Task context" className="min-w-0 space-y-3">
            {detail.runner ? (
              <TaskRunnerCard taskKey={task.key} workspace={detail.runner} bots={bots} />
            ) : null}
            <TaskContextCards detail={detail} deliverables={deliverables} />
          </aside>
        </div>
      ) : (
        mainColumn
      )}

      {!embedded && sessionTarget ? (
        <div className="sticky bottom-0 -mx-4 border-t border-border bg-sidebar px-4 py-3 sm:hidden">
          <Link
            to="/b/$botId/s/$sessionId"
            params={sessionTarget}
            className="dex-primary-surface flex min-h-11 w-full items-center justify-center rounded-xl px-4 text-sm font-medium"
          >
            Open session
          </Link>
        </div>
      ) : null}

      {dialog === "rename" ? (
        <RenameDialog
          task={task}
          pending={patchTask.isPending}
          onClose={() => setDialog(null)}
          onSave={async (nextTitle) => {
            await patchTask.mutateAsync({ title: nextTitle });
            setDialog(null);
          }}
        />
      ) : null}
    </div>
  );

  if (embedded) {
    return (
      <div className="mx-auto w-full max-w-[760px] space-y-5">
        <header className="flex items-start justify-between gap-4">
          <div className="min-w-0 flex-1 space-y-1.5">
            <span className="font-mono text-xs text-muted-foreground">{task.key}</span>
            <h2 className="text-2xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground [overflow-wrap:anywhere]">
              {task.title}
            </h2>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {sessionTarget ? (
              <Link
                to="/b/$botId/s/$sessionId"
                params={sessionTarget}
                className="dex-primary-surface inline-flex h-8 items-center justify-center rounded-lg px-3 text-xs font-medium"
              >
                Open session
              </Link>
            ) : null}
            {actionsMenu}
          </div>
        </header>
        {body}
      </div>
    );
  }

  return (
    <FramedPage
      wide={hasContext}
      breadcrumb={<HeaderBreadcrumb items={[{ label: "Board", to: "/board" }]} current={task.key} />}
      title={task.title}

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

function TaskPropertyStrip({
  task,
  assignee,
  bots,
  latestSession,
  pending,
  onPatch,
}: {
  task: TaskSummary;
  assignee: Pick<Bot, "id" | "name">;
  bots: Bot[];
  latestSession?: TaskSession;
  pending: boolean;
  onPatch: (changes: TaskUpdate) => void;
}) {
  const [assigneeOpen, setAssigneeOpen] = useState(false);
  const [statusOpen, setStatusOpen] = useState(false);
  const [confirmForceClose, setConfirmForceClose] = useState(false);
  useNativeBackOverlay(statusOpen, () => setStatusOpen(false));
  useNativeBackOverlay(assigneeOpen, () => setAssigneeOpen(false));
  const validNext = nextStatuses(task.status);
  const statusOptions: TaskStatus[] = [task.status, ...validNext];
  const primaryStatus = taskPrimaryStatus(task);

  const pillClass =
    "inline-flex h-8 dex-touch-row items-center gap-1.5 rounded-md border border-border bg-card px-2.5 text-sm text-foreground transition-colors hover:bg-accent disabled:opacity-50";

  return (
    <Panel className="space-y-2.5 p-3.5">
      <div className="flex flex-wrap items-center gap-2">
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

        <Popover open={assigneeOpen} onOpenChange={setAssigneeOpen}>
          <PopoverTrigger disabled={pending} className={pillClass} aria-label="Assignee Bot">
            <BotAvatar bot={assignee} className="size-5 text-xs" />
            <span className="font-medium">{assignee.name}</span>
            <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-48 p-1">
            {bots.map((bot) => (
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

        {task.responsibleSessionId ? (
          <Link
            to="/b/$botId/s/$sessionId"
            params={{ botId: task.assigneeBotId, sessionId: String(task.responsibleSessionId) }}
            className={pillClass}
          >
            Delivery session
          </Link>
        ) : latestSession ? (
          <Link
            to="/b/$botId/s/$sessionId"
            params={{ botId: latestSession.botId, sessionId: String(latestSession.sessionId) }}
            className={pillClass}
          >
            Latest session
          </Link>
        ) : null}
        {!isClosed(task.status) && task.responsibleSessionId ? (
          <Button
            variant="outline"
            size="xs"
            disabled={pending}
            onClick={() => onPatch({ deliveryAction: "stop" })}
          >
            Stop delivery
          </Button>
        ) : null}

        <span
          className="ml-auto text-xs text-muted-foreground tabular-nums"
          title={`Created ${new Date(task.createdAt).toLocaleString()} · Updated ${new Date(task.updatedAt).toLocaleString()}`}
        >
          Updated {formatDistanceToNow(task.updatedAt, { addSuffix: true })}
        </span>
      </div>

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
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-border/70 pt-2 text-xs text-muted-foreground">
          {task.attentionReason ? <span>Attention: {task.attentionReason.replaceAll("_", " ")}</span> : null}
          {task.nextCheckAt ? (
            <span className="tabular-nums">Next check: {new Date(task.nextCheckAt).toLocaleString()}</span>
          ) : null}
        </div>
      ) : null}
    </Panel>
  );
}

function TaskBriefCard({ task }: { task: TaskSummary }) {
  const [expanded, setExpanded] = useState(false);

  if ((!task.acceptanceResult || task.review) && !task.goal && !task.acceptanceCriteria) return null;

  const collapsible = isLongBrief([task.acceptanceResult, task.goal, task.acceptanceCriteria]);

  return (
    <section aria-label="Brief">
      <Panel className="p-3.5">
        <dl className="space-y-3 text-sm">
          {task.acceptanceResult && !task.review ? (
            <div>
              <dt className="mb-1 text-xs font-medium text-muted-foreground">Result</dt>
              <dd
                className={cn(
                  "whitespace-pre-wrap break-words text-foreground",
                  collapsible && !expanded && "line-clamp-4",
                )}
              >
                {task.acceptanceResult}
              </dd>
            </div>
          ) : null}
          {task.goal ? (
            <div>
              <dt className="mb-1 text-xs font-medium text-muted-foreground">Goal</dt>
              <dd
                className={cn(
                  "whitespace-pre-wrap break-words text-foreground",
                  collapsible && !expanded && "line-clamp-4",
                )}
              >
                {task.goal}
              </dd>
            </div>
          ) : null}
          {task.acceptanceCriteria ? (
            <div>
              <dt className="mb-1 text-xs font-medium text-muted-foreground">Acceptance criteria</dt>
              <dd
                className={cn(
                  "whitespace-pre-wrap break-words text-foreground",
                  collapsible && !expanded && "line-clamp-4",
                )}
              >
                {task.acceptanceCriteria}
              </dd>
            </div>
          ) : null}
        </dl>
        {collapsible ? (
          <div className="mt-2 border-t border-border/60 pt-2">
            <Button
              type="button"
              variant="ghost"
              size="xs"
              aria-expanded={expanded}
              className="-ml-2"
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? "Collapse brief" : "Show full brief"}
            </Button>
          </div>
        ) : null}
      </Panel>
    </section>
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
          className="space-y-3 rounded-2xl border border-orange/30 bg-orange-tint/40 p-4 dex-touch:rounded-dex-group"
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

function TaskRunnerCard({
  taskKey,
  workspace,
  bots,
}: {
  taskKey: string;
  workspace: NonNullable<TaskDetail["runner"]>;
  bots: Bot[];
}) {
  const client = useQueryClient();
  const refresh = () => client.invalidateQueries(getTaskOptions({ path: { taskKey } }));
  const remove = useMutation({ ...removeTaskRunnerCollaboratorMutation(), onSuccess: refresh });
  const revoke = useMutation({ ...revokeTaskRunnerSessionMutation(), onSuccess: refresh });
  const pending = remove.isPending || revoke.isPending;
  const name = (id: string) => bots.find((bot) => bot.id === id)?.name ?? id;

  return (
    <section aria-label="Task Docker Runner">
      <Panel className="space-y-3 p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-semibold">Docker Runner</h3>
          <StatusBadge
            size="sm"
            status={workspace.state === "running" ? "in_progress" : "idle"}
            tone={workspace.state === "running" ? "positive" : "neutral"}
            label={
              workspace.stopReason && workspace.state === "exited"
                ? `Stopped (${workspace.stopReason})`
                : workspace.state
            }
          />
        </div>
        <p className="wrap-anywhere font-mono text-xs">{workspace.workdir}</p>
        <p className="text-xs text-muted-foreground">
          Collaborators share read and write access as UID 10001.
        </p>
        {workspace.collaboratorBotIds.length > 0 ? (
          <ul aria-label="Collaborators" className="divide-y divide-border">
            {workspace.collaboratorBotIds.map((botId) => (
              <li key={botId} className="flex flex-wrap items-center justify-between gap-2 py-1 text-sm">
                <span className="wrap-anywhere">{name(botId)}</span>
                <Button
                  variant="outline"
                  type="button"
                  disabled={pending}
                  aria-label={`Remove collaborator ${name(botId)}`}
                  onClick={() => remove.mutate({ path: { taskKey, botId } })}
                >
                  Remove
                </Button>
              </li>
            ))}
          </ul>
        ) : null}
        {workspace.sessions.length > 0 ? (
          <ul aria-label="Runner Session grants" className="divide-y divide-border">
            {workspace.sessions.map(({ sessionId, botId, revokedAt }) => (
              <li key={sessionId} className="flex flex-wrap items-center justify-between gap-2 py-1 text-sm">
                <Link
                  to="/b/$botId/s/$sessionId"
                  params={{ botId, sessionId: String(sessionId) }}
                  className="wrap-anywhere hover:underline"
                >
                  {name(botId)} · Session {sessionId}
                </Link>
                {revokedAt ? (
                  <span className="text-muted-foreground">Revoked</span>
                ) : (
                  <Button
                    variant="outline"
                    type="button"
                    disabled={pending}
                    aria-label={`Revoke Session ${sessionId} access`}
                    onClick={() => revoke.mutate({ path: { taskKey, sessionId } })}
                  >
                    Revoke
                  </Button>
                )}
              </li>
            ))}
          </ul>
        ) : null}
        {remove.error || revoke.error ? (
          <Failure title="Could not revoke Runner access" error={remove.error ?? revoke.error} />
        ) : null}
      </Panel>
    </section>
  );
}

function TaskContextCards({ detail, deliverables }: { detail: TaskDetail; deliverables: VersionRef[] }) {
  const hasRuns = detail.sessions.length > 0;
  const hasLinks = detail.links.length > 0;

  if (!hasRuns && !hasLinks && deliverables.length === 0) return null;

  return (
    <div className="space-y-3">
      {hasRuns ? (
        <section aria-label="Sessions">
          <Panel className="p-3.5">
            <div className="mb-2 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <MessageSquare className="size-3.5" aria-hidden />
              <span>Sessions</span>
              <span className="font-mono">{detail.sessions.length}</span>
            </div>
            <ul className="divide-y divide-border/70">
              {detail.sessions.map((session) => (
                <li
                  key={session.sessionId}
                  className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm first:pt-0 last:pb-0"
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <span
                      aria-hidden
                      className={
                        session.state === "running"
                          ? "size-2 shrink-0 rounded-full bg-green-solid"
                          : "size-2 shrink-0 rounded-full bg-muted-foreground/35"
                      }
                    />
                    <Link
                      to="/b/$botId/s/$sessionId"
                      params={{ botId: session.botId, sessionId: String(session.sessionId) }}
                      className="truncate font-medium text-foreground hover:underline"
                    >
                      {session.title || "Untitled session"}
                    </Link>
                  </div>
                  <div className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
                    <span>{session.botName}</span>
                    <span aria-hidden>·</span>
                    <span className="capitalize">{session.state}</span>
                  </div>
                </li>
              ))}
            </ul>
          </Panel>
        </section>
      ) : null}

      {deliverables.length > 0 ? (
        <section aria-label="Deliverables">
          <Panel className="p-3.5 text-sm">
            <div className="mb-2 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <FileText className="size-3.5" aria-hidden />
              <span>Deliverables</span>
              <span className="font-mono">{deliverables.length}</span>
            </div>
            {deliverables.map((deliverable) => (
              <DeliverableCard key={deliverable.id} deliverable={deliverable} />
            ))}
          </Panel>
        </section>
      ) : null}

      {hasLinks ? (
        <section aria-label="Links">
          <Panel className="p-3.5 text-sm">
            <div className="mb-2 flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <Link2 className="size-3.5" aria-hidden />
                <span>Links</span>
                <span className="font-mono">{detail.links.length}</span>
              </div>
            </div>
            <ul className="divide-y divide-border/70">
              {detail.links.map((link) => (
                <RelatedLinkItem key={`${link.namespace}:${link.type}:${link.key}`} link={link} />
              ))}
            </ul>
          </Panel>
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
        <h2 className="text-xs font-medium text-muted-foreground">Timeline</h2>
        <span className="font-mono text-xs text-muted-foreground tabular-nums">{entries.length}</span>
      </div>

      <ThreadComposer key={task.key} task={task} assigneeName={assigneeName} />

      {ordered.length === 0 ? (
        <p className="py-2 text-sm text-muted-foreground">No activity yet.</p>
      ) : (
        <ol className="divide-y divide-border">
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
                  className="relative flex items-baseline justify-between gap-3 py-1 text-xs text-muted-foreground"
                >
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

            return (
              <li key={entry.id} className="py-3">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {bot ? <BotAvatar bot={bot} className="size-5 text-xs" /> : null}
                    {isExternal ? (
                      <Badge variant="outline" className="text-xs">
                        External
                      </Badge>
                    ) : (
                      <span className="font-medium text-foreground">{authorLabel}</span>
                    )}
                    {entry.kind !== "external" && entry.kind !== "note" && !entry.decision ? (
                      <span className="rounded-sm bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                        {entryKindLabel[entry.kind]}
                      </span>
                    ) : null}
                    {entry.decision ? (
                      <span
                        className={
                          entry.decision === "approve"
                            ? "rounded-sm bg-green-tint px-1.5 py-0.5 text-xs font-medium text-green"
                            : "rounded-sm bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange"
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
                {entry.content || attachments?.length ? (
                  <div className="min-w-0 space-y-3 pt-2">
                    {entry.content ? <MarkdownBody content={entry.content} /> : null}
                    {attachments?.length && attachmentBotId ? (
                      <MessageAttachments files={attachments} botId={attachmentBotId} />
                    ) : null}
                  </div>
                ) : null}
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
                className="text-muted-foreground max-sm:size-11 pointer-coarse:size-11"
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
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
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
