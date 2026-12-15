import { useEffect, useState, type MouseEvent } from "react";
import { formatDistanceToNow } from "date-fns";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ChevronDown, ChevronRight, Plus, X } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import { createTask } from "../api/generated/sdk.gen";
import type { AutomationResultSummary, Bot, TaskSummary } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { QuestionRow, ResultGroupRow, TaskReviewRow, groupResults } from "../components/board-results";
import { Failure, Spinner } from "../components/feedback";
import { HeldEventRows } from "../components/held-events";
import { FramedPage } from "../components/page";
import { Button, buttonVariants } from "../components/ui/button";
import { ResultUpdateError, useBatchResults, useDismissResults } from "../lib/automation-results";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { isEditableTarget, nextBoardFocusIndex } from "../lib/board-keyboard";
import { invalidateTasks } from "../lib/change-stream";
import { briefPreview, isClosed, partitionBoardTasks, statusLabel, workLabel } from "../lib/tasks";

// Add a Bot filter control here when active tasks routinely exceed 30.
export function BoardPage({ bot, onBotChange }: { bot?: string; onBotChange: (bot?: string) => void }) {
  const [showCompleted, setShowCompleted] = useState(false);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.metaKey || event.ctrlKey || event.altKey || isEditableTarget(event.target)) return;

      const key = event.key.toLowerCase();

      if (key === "n") {
        const input = document.querySelector<HTMLInputElement>('input[aria-label="Task title"]');

        if (input) {
          event.preventDefault();
          input.focus();
        }

        return;
      }

      if (key !== "j" && key !== "k") return;

      const rows = [...document.querySelectorAll<HTMLElement>("[data-board-row]")];

      const active =
        document.activeElement instanceof HTMLElement ? rows.indexOf(document.activeElement) : -1;

      const next = nextBoardFocusIndex(active, rows.length, key === "j" ? 1 : -1);

      if (next >= 0) {
        event.preventDefault();
        rows[next]?.focus();
      }
    }

    document.addEventListener("keydown", onKeyDown);

    return () => document.removeEventListener("keydown", onKeyDown);
  }, []);
  const botList = useQuery(listBotsOptions());
  const summary = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const tasks = useQuery(listTasksOptions({ query: { botId: bot, includeClosed: true } }));

  const bots = botList.data?.bots ?? [];
  const botById = new Map<string | undefined, Bot>(bots.map((item) => [item.id, item]));

  const botOf = (id: string) => ({ id, name: botById.get(id)?.name ?? id });

  const {
    questions,
    interactions,
    results,
    setup,
    taskReviews,
    taskAttention,
    held: heldEvents,
    needsYouCount,
  } = attentionItems(summary.data, held.data, bot);

  const ownerReviewKeys = new Set(taskReviews.map((item) => item.key));
  const groups = partitionBoardTasks(tasks.data?.tasks ?? [], ownerReviewKeys);

  const boardNeedsYouCount = boardNeedsYouTotal(
    needsYouCount,
    taskAttention.length,
    groups.unassignedReviews.length,
    groups.needsAttention.length,
  );

  const upNextPrimary = [...groups.upNextPinned, ...groups.upNextReady];
  const upNextCount = upNextPrimary.length + groups.upNextBacklog.length;
  const openColumnCount = (groups.inProgress.length > 0 ? 1 : 0) + (upNextCount > 0 ? 1 : 0);

  const hasAnyContent =
    boardNeedsYouCount > 0 ||
    results.length > 0 ||
    groups.inProgress.length > 0 ||
    upNextCount > 0 ||
    groups.completed.length > 0;

  const loadingAttention = summary.isPending || held.isPending;

  return (
    <FramedPage
      wide
      headerTitle="Board"
      title="Board"
      actions={
        <div className="flex items-center gap-2">
          <span className="hidden font-mono text-xs text-muted-foreground lg:inline">
            J/K navigate · N new
          </span>
          {bot ? (
            <Button variant="secondary" size="sm" onClick={() => onBotChange(undefined)}>
              <span>{botOf(bot).name}</span>
              <X className="size-3.5" aria-hidden />
            </Button>
          ) : null}
        </div>
      }
    >
      <QuickAddTask key={bot ?? "all"} bot={bot} bots={bots} />

      {tasks.isError ? (
        <Failure title="Could not load tasks" error={tasks.error} retry={() => void tasks.refetch()} />
      ) : null}
      {summary.isError ? (
        <Failure
          title="Could not load attention items"
          error={summary.error}
          retry={() => void summary.refetch()}
        />
      ) : null}
      {held.isError ? (
        <Failure title="Could not load held events" error={held.error} retry={() => void held.refetch()} />
      ) : null}

      <div className="mt-6 space-y-7">
        {loadingAttention ? (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Spinner /> Loading attention items…
          </p>
        ) : null}
        {boardNeedsYouCount > 0 ? (
          <BoardSection title="Needs you" count={boardNeedsYouCount} emphasis="needs">
            <ul className="divide-y divide-border">
              {questions.map(({ session, question }) => (
                <QuestionRow
                  key={`${session.botId}:${session.id}:${question.id}`}
                  bot={botOf(session.botId)}
                  session={session}
                  questionId={question.id}
                  text={question.text}
                  options={question.options}
                />
              ))}
              {interactions.map(({ botId, id, main, title }) => (
                <li
                  key={`${botId}:${id}`}
                  className="flex flex-wrap items-center justify-between gap-3 py-3.5"
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <BotAvatar bot={botOf(botId)} className="size-5 text-xs" />
                    <div className="min-w-0">
                      <p className="truncate text-sm font-medium">
                        {main ? "Main Chat" : title || `Session #${id}`}
                      </p>
                      <p className="text-xs text-muted-foreground">
                        {botOf(botId).name} · CLI needs your input
                      </p>
                    </div>
                  </div>
                  <Link
                    className={buttonVariants({ variant: "secondary", size: "sm" })}
                    to={main ? "/b/$botId" : "/b/$botId/s/$sessionId"}
                    params={{ botId, sessionId: String(id) }}
                  >
                    Open session
                  </Link>
                </li>
              ))}
              {taskReviews.map((task) => (
                <TaskReviewRow key={task.key} task={task} bot={botOf(task.assigneeBotId)} />
              ))}
              {groups.unassignedReviews.map((task) => (
                <NeedsYouTaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} kind="review" />
              ))}
              {groups.needsAttention.map((task) => (
                <NeedsYouTaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} kind="attention" />
              ))}
              {setup.map(({ botId, id, name, targetSessionId }) => {
                const setupBot = botOf(botId);

                return (
                  <li key={id} className="flex flex-wrap items-center justify-between gap-3 py-3.5">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <AlertTriangle className="size-4 shrink-0 text-orange" aria-hidden />
                      <BotAvatar bot={setupBot} className="size-5 text-xs" />
                      <div className="min-w-0">
                        <p className="truncate text-sm font-medium text-foreground">{name}</p>
                        <p className="text-xs text-muted-foreground">{setupBot.name} · No available model</p>
                      </div>
                    </div>
                    {targetSessionId ? (
                      <Link
                        className={buttonVariants({ variant: "secondary", size: "sm" })}
                        to="/b/$botId/s/$sessionId"
                        params={{ botId, sessionId: String(targetSessionId) }}
                      >
                        Configure session model
                      </Link>
                    ) : (
                      <Link
                        className={buttonVariants({ variant: "secondary", size: "sm" })}
                        to="/b/$botId/bot"
                        params={{ botId }}
                      >
                        Configure model
                      </Link>
                    )}
                  </li>
                );
              })}
              {heldEvents ? <HeldEventRows {...heldEvents} /> : null}
            </ul>
          </BoardSection>
        ) : null}

        {tasks.isPending ? (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Spinner /> Loading tasks…
          </p>
        ) : null}

        {openColumnCount > 0 ? (
          <div className={openColumnCount === 1 ? openLaneGridClass[1] : openLaneGridClass[2]}>
            {groups.inProgress.length > 0 ? (
              <BoardSection
                title="In Progress"
                count={groups.inProgress.length}
                dotClass="size-2 shrink-0 rounded-full bg-green"
              >
                <ul className="mt-2.5 space-y-2.5">
                  {groups.inProgress.map((task) => (
                    <TaskCard key={task.id} task={task} bot={botOf(task.assigneeBotId)} />
                  ))}
                </ul>
              </BoardSection>
            ) : null}

            {upNextCount > 0 ? (
              <BoardSection
                title="Up Next"
                count={upNextCount}
                dotClass="size-2 shrink-0 rounded-full border-[1.5px] border-foreground/60"
              >
                {upNextPrimary.length > 0 ? (
                  <ul className="mt-2.5 space-y-2.5">
                    {upNextPrimary.map((task) => (
                      <TaskCard key={task.id} task={task} bot={botOf(task.assigneeBotId)} />
                    ))}
                  </ul>
                ) : null}
                {groups.upNextBacklog.length > 0 ? (
                  <>
                    {upNextPrimary.length > 0 ? (
                      <div className="mt-4 flex items-center gap-2 text-xs text-muted-foreground">
                        <span>Backlog</span>
                        <span aria-hidden className="h-px flex-1 bg-border" />
                      </div>
                    ) : null}
                    <ul className={upNextPrimary.length > 0 ? "mt-2 space-y-2.5" : "mt-2.5 space-y-2.5"}>
                      {groups.upNextBacklog.map((task) => (
                        <TaskCard key={task.id} task={task} bot={botOf(task.assigneeBotId)} />
                      ))}
                    </ul>
                  </>
                ) : null}
              </BoardSection>
            ) : null}
          </div>
        ) : null}

        <BoardUpdates key={bot ?? "all"} results={results} botOf={botOf} />

        {tasks.isSuccess && summary.isSuccess && held.isSuccess && !hasAnyContent ? (
          <p className="py-4 text-sm text-muted-foreground">All caught up.</p>
        ) : null}

        {groups.completed.length > 0 ? (
          <section aria-label="Completed">
            <button
              type="button"
              aria-expanded={showCompleted}
              onClick={() => setShowCompleted(!showCompleted)}
              className="flex items-center gap-1.5 py-1 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground"
            >
              {showCompleted ? (
                <ChevronDown className="size-4" aria-hidden />
              ) : (
                <ChevronRight className="size-4" aria-hidden />
              )}
              <span>Completed</span>
              <span className="font-mono text-xs">{groups.completed.length}</span>
            </button>
            {showCompleted ? (
              <ul className="mt-1 divide-y divide-border">
                {groups.completed.map((task) => (
                  <TaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} muted />
                ))}
              </ul>
            ) : null}
          </section>
        ) : null}
      </div>
    </FramedPage>
  );
}

function BoardUpdates({
  results,
  botOf,
}: {
  results: AutomationResultSummary[];
  botOf: (id: string) => Pick<Bot, "id" | "name">;
}) {
  const [selection, setSelection] = useState<ReadonlySet<string>>(new Set());
  const selected = new Set(results.filter((run) => selection.has(run.runId)).map((run) => run.runId));
  const batch = useBatchResults();
  const dismissAll = useDismissResults();
  const pending = batch.isPending || dismissAll.isPending;

  function select(runId: string, checked: boolean) {
    batch.reset();
    const next = new Set(selected);

    if (checked) next.add(runId);
    else next.delete(runId);
    setSelection(next);
  }

  // The toolbar can disappear after the last selected result is handled.
  function returnKeyboardFocus(event: MouseEvent) {
    if (event.detail === 0) document.getElementById("main")?.focus({ preventScroll: true });
  }

  async function apply(action: "read" | "done", event: MouseEvent) {
    returnKeyboardFocus(event);

    try {
      await batch.mutateAsync({ action, ids: [...selected] });
      setSelection(new Set());
    } catch (error) {
      if (error instanceof ResultUpdateError) setSelection(new Set(error.runIds));
    }
  }

  if (!results.length) return null;
  const failed = batch.error instanceof ResultUpdateError ? batch.error.runIds.length : selected.size;
  const failedAction = batch.variables?.action === "read" ? "read" : "done";

  return (
    <BoardSection
      title="Updates"
      count={results.length}
      action={
        results.length > 1 && !selected.size ? (
          <Button
            variant="ghost"
            size="xs"
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            disabled={pending}
            onClick={() => dismissAll.mutate(results.map((run) => run.runId))}
          >
            Mark all done
          </Button>
        ) : null
      }
    >
      {selected.size ? (
        <div
          className="flex flex-wrap items-center gap-2 border-b border-border py-2"
          role="group"
          aria-label="Selected updates"
        >
          <span className="mr-auto text-xs font-medium tabular-nums" role="status">
            {selected.size} selected
          </span>
          <Button
            size="sm"
            variant="secondary"
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            disabled={pending}
            onClick={(event) => void apply("read", event)}
          >
            Mark selected read
          </Button>
          <Button
            size="sm"
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            disabled={pending}
            onClick={(event) => void apply("done", event)}
          >
            Mark selected done
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            disabled={pending}
            onClick={(event) => {
              returnKeyboardFocus(event);
              batch.reset();
              setSelection(new Set());
            }}
          >
            Clear selection
          </Button>
        </div>
      ) : null}
      {batch.error ? (
        <Failure
          title={`Could not mark ${failed} ${failed === 1 ? "update" : "updates"} ${failedAction}`}
          error={batch.error}
        />
      ) : null}
      {dismissAll.error ? <Failure title="Could not clear updates" error={dismissAll.error} /> : null}
      <ul className="divide-y divide-border">
        {groupResults(results).map((group) => (
          <ResultGroupRow
            key={group.automationId}
            group={group}
            bot={botOf(group.botId)}
            selected={selected}
            onSelect={select}
            pending={pending}
          />
        ))}
      </ul>
    </BoardSection>
  );
}

const openLaneGridClass = {
  1: "grid grid-cols-1 gap-6",
  2: "grid grid-cols-1 gap-6 md:grid-cols-2",
} as const;

function BoardSection({
  title,
  count,
  emphasis,
  dotClass,
  action,
  children,
}: {
  title: string;
  count: number;
  emphasis?: "needs";
  dotClass?: string;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  const isNeeds = emphasis === "needs";

  return (
    <section aria-label={title} className="min-w-0">
      <div
        className={
          isNeeds
            ? "mb-2 flex items-center justify-between gap-2 pb-1"
            : "mb-1 flex items-center justify-between gap-2 border-b border-border pb-2"
        }
      >
        <div className="flex items-center gap-2">
          {dotClass ? <span aria-hidden className={dotClass} /> : null}
          <h2
            className={
              isNeeds ? "text-xs font-semibold text-primary" : "text-xs font-medium text-muted-foreground"
            }
          >
            {title}
          </h2>
          <span
            className={
              isNeeds
                ? "rounded-full bg-primary/10 px-1.5 font-mono text-xs font-semibold text-primary tabular-nums"
                : "font-mono text-xs text-muted-foreground tabular-nums"
            }
          >
            {count}
          </span>
        </div>
        {action}
      </div>
      {isNeeds ? (
        <div className="rounded-lg border border-primary/25 bg-card px-3.5 shadow-card">{children}</div>
      ) : (
        children
      )}
    </section>
  );
}

function QuickAddTask({ bot, bots }: { bot?: string; bots: Bot[] }) {
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState("");
  const client = useQueryClient();
  const assigneeBotId = selected || bots.find((item) => item.id === bot)?.id || bots[0]?.id || "";

  const create = useMutation({
    mutationFn: () =>
      createTask({
        body: { title: title.trim(), assigneeBotId, status: "ready" },
        throwOnError: true,
      }),
    onSuccess: async () => {
      setTitle("");
      await invalidateTasks(client);
    },
  });

  const canSubmit = Boolean(assigneeBotId && title.trim() && !create.isPending);

  return (
    <div className="space-y-2">
      <form
        className="flex items-center gap-2 rounded-lg border border-border bg-card px-3 py-1.5 transition-shadow focus-within:ring-1 focus-within:ring-ring"
        onSubmit={(event) => {
          event.preventDefault();

          if (canSubmit) create.mutate();
        }}
      >
        <Plus className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        <input
          type="text"
          aria-label="Task title"
          placeholder="New task, press Enter to create…"
          value={title}
          maxLength={160}
          disabled={create.isPending}
          onChange={(event) => setTitle(event.target.value)}
          className="h-8 min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
        />
        {bots.length > 0 ? (
          <select
            aria-label="Assignee Bot"
            value={assigneeBotId}
            disabled={create.isPending}
            onChange={(event) => setSelected(event.target.value)}
            className="h-7 max-w-36 shrink-0 truncate rounded-md bg-muted/60 px-2 text-xs text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus:outline-none"
          >
            {bots.map((choice) => (
              <option key={choice.id} value={choice.id}>
                {choice.name}
              </option>
            ))}
          </select>
        ) : null}
        {title.trim() ? (
          <Button type="submit" size="xs" disabled={!canSubmit}>
            Add
          </Button>
        ) : null}
      </form>
      {create.error ? <Failure title="Could not create task" error={create.error} /> : null}
    </div>
  );
}

function NeedsYouTaskRow({
  task,
  bot,
  kind,
}: {
  task: TaskSummary;
  bot: Pick<Bot, "id" | "name">;
  kind: "review" | "attention";
}) {
  const reason =
    kind === "attention" && task.attentionReason && task.attentionReason !== "delayed"
      ? task.attentionReason.replaceAll("_", " ")
      : "";

  const subtitle =
    kind === "review"
      ? `${bot.name} · Ready for review`
      : reason
        ? `${bot.name} · ${reason}`
        : `${bot.name} · Delivery needs attention`;

  const badgeLabel = kind === "review" ? "In Review" : "Needs attention";

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        data-board-row
        className="-mx-2 flex min-h-11 flex-wrap items-center justify-between gap-3 rounded-md px-2 py-3.5 transition-colors outline-none hover:bg-accent/40 focus-visible:ring-2 focus-visible:ring-ring"
      >
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <span aria-hidden className="mt-2 size-1.5 shrink-0 rounded-full bg-orange" />
          <BotAvatar bot={bot} className="mt-0.5 size-5 text-xs" />
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-foreground [overflow-wrap:anywhere]">
              <span className="mr-1.5 font-mono text-xs font-normal text-muted-foreground">{task.key}</span>
              {task.title}
            </p>
            <p className="mt-0.5 text-xs text-muted-foreground [overflow-wrap:anywhere]">{subtitle}</p>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2 pl-9 sm:pl-0">
          <span className="rounded-sm bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange">
            {badgeLabel}
          </span>
          <span className={buttonVariants({ variant: "secondary", size: "sm" })}>Open task</span>
        </div>
      </Link>
    </li>
  );
}

function TaskCard({ task, bot }: { task: TaskSummary; bot: Pick<Bot, "id" | "name"> }) {
  const hint = taskStatusHint(task);
  const preview = briefPreview(task.goal);

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        data-board-row
        className={
          hint.urgent
            ? "flex min-h-11 flex-col gap-2 rounded-lg border border-orange/40 bg-card p-3 transition-colors outline-none hover:border-foreground/25 focus-visible:ring-2 focus-visible:ring-ring"
            : "flex min-h-11 flex-col gap-2 rounded-lg border border-border bg-card p-3 transition-colors outline-none hover:border-foreground/25 focus-visible:ring-2 focus-visible:ring-ring"
        }
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <span aria-hidden className={taskStatusDotClass(task)} />
            <span className="font-mono text-xs text-muted-foreground">{task.key}</span>
          </div>
          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
            {formatDistanceToNow(task.updatedAt, { addSuffix: true })}
          </span>
        </div>

        <div className="space-y-1">
          <p className="line-clamp-2 text-sm font-medium text-foreground [overflow-wrap:anywhere]">
            {task.title}
          </p>
          {preview ? (
            <p className="line-clamp-1 text-xs text-muted-foreground [overflow-wrap:anywhere]">{preview}</p>
          ) : null}
        </div>

        <div className="flex items-center justify-between gap-2 pt-0.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <BotAvatar bot={bot} className="size-4 text-xs" />
            <span className="truncate text-xs text-muted-foreground">{bot.name}</span>
          </div>
          <span
            className={
              hint.urgent
                ? "shrink-0 rounded-sm bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange"
                : "shrink-0 rounded-sm bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
            }
          >
            {hint.label}
          </span>
        </div>
      </Link>
    </li>
  );
}

function TaskRow({
  task,
  bot,
  muted = false,
}: {
  task: TaskSummary;
  bot: Pick<Bot, "id" | "name">;
  muted?: boolean;
}) {
  const hint = taskStatusHint(task);

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        data-board-row
        className="flex min-h-11 items-center gap-3 rounded-md px-2 py-2.5 transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring active:bg-accent/70"
      >
        <span aria-hidden className={taskStatusDotClass(task)} />
        <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground">{task.key}</span>
        <span
          className={
            muted
              ? "min-w-0 flex-1 truncate text-sm text-muted-foreground"
              : "min-w-0 flex-1 truncate text-sm font-medium text-foreground"
          }
        >
          {task.title}
        </span>
        <div className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
          <span
            className={
              hint.urgent
                ? "rounded-sm bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange"
                : "rounded-sm bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
            }
          >
            {hint.label}
          </span>
          <BotAvatar bot={bot} className="size-5 text-xs" />
          <span className="hidden max-w-24 truncate sm:inline">{bot.name}</span>
          <span aria-hidden className="hidden md:inline">
            ·
          </span>
          <span className="hidden text-xs md:inline">
            {formatDistanceToNow(task.updatedAt, { addSuffix: true })}
          </span>
        </div>
      </Link>
    </li>
  );
}

type TaskHint = { label: string; urgent?: boolean };

function taskStatusHint(task: TaskSummary): TaskHint {
  if (isClosed(task.status)) {
    return { label: statusLabel[task.status] };
  }

  const stopped = Boolean(task.stopped || task.workState === "stopped");

  if (task.blocked && stopped) {
    return { label: "Blocked · Stopped", urgent: true };
  }

  if (task.blocked) {
    if (task.workState) {
      return { label: `Blocked · ${workLabel[task.workState]}`, urgent: true };
    }

    return { label: task.status === "backlog" ? "Blocked · Backlog" : "Blocked", urgent: true };
  }

  if (stopped) {
    return { label: "Stopped", urgent: true };
  }

  if (task.workState === "needs_attention" || task.workState === "needs_input") {
    return { label: workLabel[task.workState], urgent: true };
  }

  if (task.status === "in_review") {
    return { label: "In Review", urgent: true };
  }

  return { label: task.workState ? workLabel[task.workState] : statusLabel[task.status] };
}

function taskStatusDotClass(task: TaskSummary) {
  if (isClosed(task.status)) {
    return task.status === "done"
      ? "size-2 shrink-0 rounded-full bg-green"
      : "size-2 shrink-0 rounded-full bg-muted-foreground/35";
  }

  if (
    task.blocked ||
    task.stopped ||
    task.workState === "stopped" ||
    task.workState === "needs_attention" ||
    task.workState === "needs_input" ||
    task.status === "in_review"
  ) {
    return "size-2 shrink-0 rounded-full bg-orange";
  }

  if (task.workState === "deciding" || task.workState === "working") {
    return "size-2 shrink-0 rounded-full bg-green";
  }

  if (task.status === "ready") {
    return "size-2 shrink-0 rounded-full border-[1.5px] border-foreground/60";
  }

  return "size-2 shrink-0 rounded-full bg-muted-foreground/35";
}

/**
 * Compute the Board "Needs you" section count without double-counting tasks that
 * appear in both `attention.taskAttention` (counted in `needsYouCount`) and
 * `groups.needsAttention` (rendered in the Board list).
 */
export function boardNeedsYouTotal(
  needsYouCount: number,
  taskAttentionCount: number,
  unassignedReviewsCount: number,
  needsAttentionCount: number,
): number {
  return needsYouCount - taskAttentionCount + unassignedReviewsCount + needsAttentionCount;
}
