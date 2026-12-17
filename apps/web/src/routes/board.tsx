import { useEffect, useState, type MouseEvent } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Plus, X } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import { createTask } from "../api/generated/sdk.gen";
import type { AutomationResultSummary, Bot, TaskSummary } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { QuestionRow, ResultGroupRow, groupResults } from "../components/board-results";
import { Failure, Spinner } from "../components/feedback";
import { HeldEventRows } from "../components/held-events";
import { FramedPage } from "../components/page";
import { Button, buttonVariants } from "../components/ui/button";
import { ResultUpdateError, useBatchResults, useDismissResults } from "../lib/automation-results";
import { attentionItems, boardAttentionOptions, compactAgo, heldEventsOptions } from "../lib/board-attention";
import { isEditableTarget, nextBoardFocusIndex } from "../lib/board-keyboard";
import { invalidateTasks } from "../lib/change-stream";
import { useNow } from "../lib/clock";
import { cn } from "../lib/utils";
import { boardState, isClosed, partitionBoardTasks, statusLabel } from "../lib/tasks";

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

  const { questions, results, setup, held: heldEvents } = attentionItems(summary.data, held.data, bot);

  const groups = partitionBoardTasks(tasks.data?.tasks ?? []);

  // The same items as attentionItems().count. Tasks come from the full list so each row can show
  // its state; the server counts the same Tasks in taskAttention.
  const boardNeedsYouCount =
    questions.length +
    groups.inReview.length +
    groups.needsAttention.length +
    setup.length +
    (heldEvents?.total ?? 0);

  const upNextPrimary = [...groups.upNextPinned, ...groups.upNextReady];
  const upNextCount = upNextPrimary.length;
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
      tabRoot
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
            <ul className={groupClass}>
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
              {groups.inReview.map((task) => (
                <NeedsYouTaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} kind="review" />
              ))}
              {groups.needsAttention.map((task) => (
                <NeedsYouTaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} kind="attention" />
              ))}
              {setup.map(({ botId, id, name, targetSessionId }) => (
                <li key={id} className={rowClass}>
                  <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange" />
                  <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
                    {name}
                    <span className="ml-2 font-normal text-muted-foreground">No available model</span>
                  </span>
                  <ReasonTag>Setup</ReasonTag>
                  <RowBot bot={botOf(botId)} />
                  {targetSessionId ? (
                    <Link
                      className={buttonVariants({ variant: "secondary", size: "xs" })}
                      to="/b/$botId/s/$sessionId"
                      params={{ botId, sessionId: String(targetSessionId) }}
                      aria-label="Configure session model"
                    >
                      Configure
                    </Link>
                  ) : (
                    <Link
                      className={buttonVariants({ variant: "secondary", size: "xs" })}
                      to="/b/$botId/bot"
                      params={{ botId }}
                      aria-label="Configure model"
                    >
                      Configure
                    </Link>
                  )}
                </li>
              ))}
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
                <ul className={groupClass}>
                  {groups.inProgress.map((task) => (
                    <TaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} />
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
                  <ul className={groupClass}>
                    {upNextPrimary.map((task) => (
                      <TaskRow key={task.id} task={task} bot={botOf(task.assigneeBotId)} />
                    ))}
                  </ul>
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
              <ul className={cn(groupClass, "mt-1")}>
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
      <ul className={groupClass}>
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
    <section aria-label={title} className="dex-section min-w-0">
      <div className="mb-1.5 flex min-h-7 items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          {isNeeds ? <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange" /> : null}
          {dotClass ? <span aria-hidden className={dotClass} /> : null}
          <h2
            className={cn(
              "dex-section-label text-xs font-semibold",
              isNeeds ? "text-orange" : "text-muted-foreground",
            )}
          >
            {title}
          </h2>
          <span
            className={cn(
              "font-mono text-xs tabular-nums",
              isNeeds ? "font-semibold text-orange" : "text-muted-foreground",
            )}
          >
            {count}
          </span>
        </div>
        {action}
      </div>
      {children}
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
        className="dex-group flex items-center gap-2 rounded-lg border border-border bg-card px-3 py-1.5 transition-shadow focus-within:ring-1 focus-within:ring-ring"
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
          className="h-8 dex-touch:min-h-dex-target min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
        />
        {bots.length > 0 ? (
          <select
            aria-label="Assignee Bot"
            value={assigneeBotId}
            disabled={create.isPending}
            onChange={(event) => setSelected(event.target.value)}
            className="h-7 dex-touch:min-h-dex-target max-w-36 shrink-0 truncate rounded-md bg-muted/60 px-2 text-xs text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus:outline-none"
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

/** Every Board row shares this shape: status, key, title, tag, Bot, time, then hover actions. */
const groupClass = "dex-group divide-y divide-border rounded-lg bg-card px-1.5 shadow-card dex-touch:px-3";

const rowClass = "flex min-h-11 items-center gap-3 px-2 py-1.5";

const rowLinkClass = cn(
  rowClass,
  "-mx-1.5 rounded-md px-3.5 transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring active:bg-accent/70",
);

function ReasonTag({ children, muted = false }: { children: React.ReactNode; muted?: boolean }) {
  return (
    <span
      className={
        muted
          ? "shrink-0 rounded-sm bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
          : "shrink-0 rounded-sm bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange"
      }
    >
      {children}
    </span>
  );
}

function RowBot({ bot }: { bot: Pick<Bot, "id" | "name"> }) {
  return (
    <span className="flex w-28 shrink-0 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto">
      <BotAvatar bot={bot} className="size-4 text-xs" />
      <span className="truncate max-sm:hidden">{bot.name}</span>
    </span>
  );
}

function RowTime({ at }: { at: number }) {
  const now = useNow();

  return (
    <span className="hidden w-8 shrink-0 text-right text-xs text-muted-foreground tabular-nums md:inline">
      {compactAgo(at, now)}
    </span>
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

  const tag =
    kind === "review" ? "Review" : reason ? reason[0]!.toUpperCase() + reason.slice(1) : "Check delivery";

  return (
    <li>
      <Link to="/board/$taskKey" params={{ taskKey: task.key }} data-board-row className={rowLinkClass}>
        <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange" />
        <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground">{task.key}</span>
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">{task.title}</span>
        <ReasonTag>{tag}</ReasonTag>
        <RowBot bot={bot} />
        <RowTime at={task.updatedAt} />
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
      <Link to="/board/$taskKey" params={{ taskKey: task.key }} data-board-row className={rowLinkClass}>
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
        {/* The section already names the normal state. Show only what differs from it. */}
        {hint.urgent || isClosed(task.status) ? (
          <ReasonTag muted={!hint.urgent}>{hint.label}</ReasonTag>
        ) : null}
        <RowBot bot={bot} />
        <RowTime at={task.updatedAt} />
      </Link>
    </li>
  );
}

type TaskHint = { label: string; urgent?: boolean };

function taskStatusHint(task: TaskSummary): TaskHint {
  if (isClosed(task.status)) {
    return { label: statusLabel[task.status] };
  }

  if (task.blocked) {
    return { label: "Blocked", urgent: true };
  }

  if (task.workState) {
    const label = boardState(task.workState);
    const urgent = label !== "In progress";

    return { label, urgent };
  }

  if (task.status === "in_review") {
    return { label: "In review", urgent: true };
  }

  return { label: statusLabel[task.status] };
}

function taskStatusDotClass(task: TaskSummary) {
  if (isClosed(task.status)) {
    return task.status === "done"
      ? "size-2 shrink-0 rounded-full bg-green"
      : "size-2 shrink-0 rounded-full bg-muted-foreground/35";
  }

  if (
    task.blocked ||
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
