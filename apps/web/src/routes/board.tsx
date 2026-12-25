import { playHaptic } from "../lib/native-host";
import { lazy, Suspense, useContext, useEffect, useState, type MouseEvent } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, ListFilter, Plus, X } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import { createTask } from "../api/generated/sdk.gen";
import type { AutomationResultSummary, Bot, TaskSummary } from "../api/generated/types.gen";
import { NeedsYouRows, RowBot, RowTime, rowLinkClass } from "../components/board-rows";
import { BotAvatar, type RowBotIdentity } from "../components/bot-avatar";
import { ResultGroupRow, groupResults } from "../components/board-results";
import { Failure, Loading, Spinner } from "../components/feedback";
import { InsetCard, MainPane, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "../components/ui/dropdown-menu";
import { StatusBadge, type StatusBadgeStatus } from "../components/ui/status-badge";
import { ResultUpdateError, useBatchResults, useDismissResults } from "../lib/automation-results";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { isEditable, isPlainKey, hasOpenOverlay } from "../lib/keyboard";
import { nextBoardFocusIndex } from "../lib/board-keyboard";
import { invalidateTasks } from "../lib/change-stream";
import { cn } from "../lib/utils";
import {
  waitLabel,
  waitDescription,
  boardState,
  isClosed,
  partitionBoardTasks,
  statusLabel,
} from "../lib/tasks";

const LazyTaskDetailPane = lazy(() =>
  import("./task-detail").then((module) => ({ default: module.TaskDetailPane })),
);

// Add a Bot filter control here when active tasks routinely exceed 30.
export function BoardPage({
  bot,
  task,
  onBotChange,
  onTaskChange,
}: {
  bot?: string;
  task?: string;
  onBotChange: (bot?: string) => void;
  onTaskChange?: (taskKey?: string) => void;
}) {
  const { phone } = useContext(ShellContext);
  const [selectionActive, setSelectionActive] = useState(false);
  const [showCompleted, setShowCompleted] = useState(false);

  const [desktopSplit, setDesktopSplit] = useState(
    () => typeof window !== "undefined" && window.matchMedia("(width >= 64rem)").matches,
  );

  useEffect(() => {
    const media = window.matchMedia("(width >= 64rem)");
    const update = () => setDesktopSplit(media.matches);

    update();
    media.addEventListener("change", update);

    return () => media.removeEventListener("change", update);
  }, []);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (!isPlainKey(event) || isEditable(event.target) || hasOpenOverlay()) return;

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

  const botOf = (id: string): RowBotIdentity => {
    const found = botById.get(id);

    return { id, name: found?.name ?? id, avatar: found?.avatar };
  };

  const items = attentionItems(summary.data, held.data, bot);
  const { questions, results, setup, held: heldEvents } = items;

  const groups = partitionBoardTasks(tasks.data?.tasks ?? []);
  const completedDoneCount = groups.completed.filter((item) => item.status === "done").length;

  // The same items as attentionItems().count. Tasks come from the full list so each row can show
  // its state; the server counts the same Tasks in taskAttention.
  const boardNeedsYouCount =
    questions.length +
    groups.inReview.length +
    groups.needsAttention.length +
    setup.length +
    (heldEvents?.total ?? 0);

  const upNextPrimary = groups.upNextReady;
  const [waitFilter, setWaitFilter] = useState("");

  const waiting = groups.waiting.filter(
    (item) => !waitFilter || item.blockers?.some((b) => b.kind === waitFilter),
  );

  const upNextCount = upNextPrimary.length;
  const openColumnCount = (groups.inProgress.length > 0 ? 1 : 0) + (upNextCount > 0 ? 1 : 0);

  const allTasks = tasks.data?.tasks ?? [];

  const defaultTaskKey =
    groups.inReview[0]?.key ??
    groups.needsAttention[0]?.key ??
    groups.inProgress[0]?.key ??
    waiting[0]?.key ??
    upNextPrimary[0]?.key ??
    groups.completed[0]?.key;

  const selectedTaskKey = task && allTasks.some((item) => item.key === task) ? task : defaultTaskKey;

  const selectTaskOnDesktop = (taskKey: string, event: MouseEvent<HTMLAnchorElement>) => {
    if (
      !onTaskChange ||
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }

    if (typeof window !== "undefined" && window.matchMedia("(width >= 64rem)").matches) {
      event.preventDefault();
      onTaskChange(taskKey);
    }
  };

  const hasAnyContent =
    boardNeedsYouCount > 0 ||
    results.length > 0 ||
    groups.waiting.length > 0 ||
    groups.inProgress.length > 0 ||
    upNextCount > 0 ||
    groups.completed.length > 0;

  const loadingAttention = summary.isPending || held.isPending;

  const headerActions = (
    <div className="flex items-center gap-2">
      <span className="hidden font-mono text-xs text-muted-foreground xl:inline">J/K navigate · N new</span>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="Filter by Bot"
              className="dex-touch-row max-sm:min-w-11 pointer-coarse:min-w-11"
            >
              <ListFilter className="size-4" aria-hidden />
            </Button>
          }
        />
        <DropdownMenuContent align="end" className="w-56">
          <DropdownMenuLabel>Filter by Bot</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={bot ?? ""}
            onValueChange={(value) => onBotChange(value || undefined)}
          >
            <DropdownMenuRadioItem value="">All Bots</DropdownMenuRadioItem>
            {bots.map((item) => (
              <DropdownMenuRadioItem key={item.id} value={item.id}>
                <BotAvatar bot={item} className="size-5 text-xs" />
                <span className="min-w-0 flex-1 truncate">{item.name}</span>
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      {bot ? (
        <Button variant="secondary" size="sm" onClick={() => onBotChange(undefined)}>
          <span>{botOf(bot).name}</span>
          <X className="size-3.5" aria-hidden />
        </Button>
      ) : null}
    </div>
  );

  return (
    <MainPane
      headerTitle={
        phone ? <span className="truncate text-base font-semibold text-foreground">Board</span> : ""
      }
      headerActions={headerActions}
    >
      <div className="flex h-full min-h-0 flex-1 overflow-hidden">
        <div className="w-full overflow-y-auto overscroll-contain px-4 py-4 sm:px-6 sm:py-6 lg:w-[380px] lg:shrink-0 lg:border-r lg:border-border/60 lg:bg-card lg:p-4">
          <h1
            id="page-title"
            tabIndex={-1}
            className="mb-4 font-display text-3xl leading-tight font-semibold tracking-[-0.02em] text-foreground outline-none max-sm:sr-only max-sm:mb-0"
          >
            Board
          </h1>

          <div
            data-board-kpi-strip
            className="mb-4 flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground"
          >
            <BoardKpi
              name="needs-you"
              label="Needs you"
              count={tasks.isSuccess && summary.isSuccess && held.isSuccess ? boardNeedsYouCount : "—"}
            />
            <BoardKpi
              name="in-progress"
              label="In progress"
              count={tasks.isSuccess ? groups.inProgress.length : "—"}
            />
            <BoardKpi name="completed" label="Completed" count={tasks.isSuccess ? completedDoneCount : "—"} />
          </div>

          <QuickAddTask key={bot ?? "all"} bot={bot} bots={bots} selectionActive={selectionActive} />

          {tasks.isError ? (
            <div className="mt-4">
              <Failure title="Could not load tasks" error={tasks.error} retry={() => void tasks.refetch()} />
            </div>
          ) : null}
          {summary.isError ? (
            <div className="mt-4">
              <Failure
                title="Could not load attention items"
                error={summary.error}
                retry={() => void summary.refetch()}
              />
            </div>
          ) : null}
          {held.isError ? (
            <div className="mt-4">
              <Failure
                title="Could not load held events"
                error={held.error}
                retry={() => void held.refetch()}
              />
            </div>
          ) : null}

          <div className="mt-5 space-y-5">
            {loadingAttention ? (
              <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                <Spinner /> Loading attention items…
              </p>
            ) : null}
            {boardNeedsYouCount > 0 ? (
              <BoardSection title="Needs you" count={boardNeedsYouCount} dotClass="bg-orange-solid">
                <NeedsYouRows
                  items={items}
                  groups={groups}
                  botOf={botOf}
                  selectedTaskKey={selectedTaskKey}
                  onSelectTask={selectTaskOnDesktop}
                />
              </BoardSection>
            ) : null}

            {tasks.isPending ? (
              <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                <Spinner /> Loading tasks…
              </p>
            ) : null}

            {groups.waiting.length > 0 ? (
              <BoardSection title="Waiting" count={waiting.length}>
                <li>
                  <select
                    className="rounded-md border border-input bg-background p-2 text-sm dex-touch-row"
                    aria-label="Filter waiting tasks"
                    value={waitFilter}
                    onChange={(e) => setWaitFilter(e.target.value)}
                  >
                    <option value="">All waits</option>
                    <option value="external">External</option>
                    <option value="question">Owner</option>
                    <option value="wait">Event</option>
                  </select>
                </li>
                {waiting.map((item) => (
                  <TaskRow
                    key={item.id}
                    task={item}
                    bot={botOf(item.assigneeBotId)}
                    selected={selectedTaskKey === item.key}
                    onSelectTask={selectTaskOnDesktop}
                  />
                ))}
              </BoardSection>
            ) : null}
            {openColumnCount > 0 ? (
              <div className={openLaneGridClass}>
                {groups.inProgress.length > 0 ? (
                  <BoardSection
                    title="In Progress"
                    count={groups.inProgress.length}
                    dotClass="bg-green-solid"
                  >
                    {groups.inProgress.map((item) => (
                      <TaskRow
                        key={item.id}
                        task={item}
                        bot={botOf(item.assigneeBotId)}
                        selected={selectedTaskKey === item.key}
                        onSelectTask={selectTaskOnDesktop}
                      />
                    ))}
                  </BoardSection>
                ) : null}

                {upNextCount > 0 ? (
                  <BoardSection title="Up Next" count={upNextCount} dotClass="border border-foreground/60">
                    {upNextPrimary.map((item) => (
                      <TaskRow
                        key={item.id}
                        task={item}
                        bot={botOf(item.assigneeBotId)}
                        selected={selectedTaskKey === item.key}
                        onSelectTask={selectTaskOnDesktop}
                      />
                    ))}
                  </BoardSection>
                ) : null}
              </div>
            ) : null}

            <BoardUpdates
              key={bot ?? "all"}
              results={results}
              botOf={botOf}
              onSelectionActiveChange={setSelectionActive}
            />

            {tasks.isSuccess && summary.isSuccess && held.isSuccess && !hasAnyContent ? (
              <p className="py-4 text-sm text-muted-foreground">All caught up.</p>
            ) : null}

            {groups.completed.length > 0 ? (
              <BoardSection
                title="Completed"
                count={groups.completed.length}
                disclosure={{ expanded: showCompleted, toggle: () => setShowCompleted((open) => !open) }}
              >
                {groups.completed.map((item) => (
                  <TaskRow
                    key={item.id}
                    task={item}
                    bot={botOf(item.assigneeBotId)}
                    muted
                    selected={selectedTaskKey === item.key}
                    onSelectTask={selectTaskOnDesktop}
                  />
                ))}
              </BoardSection>
            ) : null}
          </div>
        </div>

        <aside
          aria-label="Selected task"
          className="hidden min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain bg-card p-6 lg:block"
        >
          {desktopSplit && selectedTaskKey ? (
            <Suspense fallback={<Loading className="p-4" />}>
              <LazyTaskDetailPane key={selectedTaskKey} taskKey={selectedTaskKey} embedded />
            </Suspense>
          ) : (
            <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
              Select a task
            </div>
          )}
        </aside>
      </div>
    </MainPane>
  );
}

function BoardUpdates({
  onSelectionActiveChange,
  results,
  botOf,
}: {
  results: AutomationResultSummary[];
  botOf: (id: string) => RowBotIdentity;
  onSelectionActiveChange?: (active: boolean) => void;
}) {
  const [selection, setSelection] = useState<ReadonlySet<string>>(new Set());
  const selected = new Set(results.filter((run) => selection.has(run.runId)).map((run) => run.runId));
  useEffect(() => {
    onSelectionActiveChange?.(selected.size > 0);
  }, [selected.size, onSelectionActiveChange]);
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
      footer={
        selected.size || results.length > 1 || batch.error || dismissAll.error ? (
          <>
            {selected.size ? (
              <div
                className="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap sm:items-center"
                role="group"
                aria-label="Selected updates"
              >
                <div className="col-span-2 flex items-center justify-between gap-2 sm:contents">
                  <span className="text-xs font-medium tabular-nums sm:mr-auto" role="status">
                    {selected.size} selected
                  </span>
                  <Button
                    size="xs"
                    variant="ghost"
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
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={pending}
                  onClick={(event) => void apply("read", event)}
                >
                  Mark selected read
                </Button>
                <Button size="sm" disabled={pending} onClick={(event) => void apply("done", event)}>
                  Mark selected done
                </Button>
              </div>
            ) : results.length > 1 ? (
              <Button
                variant="ghost"
                size="xs"
                disabled={pending}
                onClick={(event) => {
                  returnKeyboardFocus(event);
                  dismissAll.mutate(results.map((run) => run.runId));
                }}
              >
                Mark all done
              </Button>
            ) : null}
            {batch.error ? (
              <Failure
                title={`Could not mark ${failed} ${failed === 1 ? "update" : "updates"} ${failedAction}`}
                error={batch.error}
              />
            ) : null}
            {dismissAll.error ? <Failure title="Could not clear updates" error={dismissAll.error} /> : null}
          </>
        ) : null
      }
    >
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
    </BoardSection>
  );
}

const openLaneGridClass = "grid grid-cols-1 gap-5";

function BoardKpi({ name, label, count }: { name: string; label: string; count: number | "—" }) {
  return (
    <div data-board-kpi={name} className="flex items-baseline gap-1">
      <span>{label}</span>
      <strong className="font-medium text-foreground tabular-nums">{count}</strong>
    </div>
  );
}

function BoardSection({
  title,
  count,
  dotClass,
  disclosure,
  footer,
  children,
}: {
  title: string;
  count: number;
  dotClass?: string;
  disclosure?: { expanded: boolean; toggle: () => void };
  footer?: React.ReactNode;
  children: React.ReactNode;
}) {
  const countLabel = (
    <span className="font-sans text-sm font-medium text-muted-foreground tabular-nums">{count}</span>
  );

  return (
    <section aria-label={title} className="dex-section flex min-w-0 flex-col gap-2">
      <h2 className="dex-section-label font-display text-base font-semibold tracking-[-0.01em] text-foreground">
        {disclosure ? (
          <button
            type="button"
            aria-expanded={disclosure.expanded}
            onClick={disclosure.toggle}
            className="flex min-h-8 w-full items-center gap-2 rounded-lg px-1.5 text-left transition-colors hover:bg-muted dex-touch-row dex-touch:min-h-dex-target"
          >
            {disclosure.expanded ? (
              <ChevronDown className="size-4" aria-hidden />
            ) : (
              <ChevronRight className="size-4" aria-hidden />
            )}
            {title}
            {countLabel}
          </button>
        ) : (
          <span className="flex min-h-7 items-center gap-2 px-1">
            {dotClass ? <span aria-hidden className={cn("size-2 shrink-0 rounded-full", dotClass)} /> : null}
            {title}
            {countLabel}
          </span>
        )}
      </h2>
      {!disclosure || disclosure.expanded ? (
        <InsetCard className="dex-group">
          <ul className="divide-y divide-border px-2 dex-touch:px-3">{children}</ul>
          {footer ? <div className="border-t border-border px-3 py-2">{footer}</div> : null}
        </InsetCard>
      ) : null}
    </section>
  );
}

function QuickAddTask({
  bot,
  bots,
  selectionActive = false,
}: {
  bot?: string;
  bots: Bot[];
  selectionActive?: boolean;
}) {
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
        className="flex items-center gap-2 rounded-xl border border-border bg-popover shadow-inset-card px-3 py-1.5 transition-[border-color,box-shadow] hover:border-ring/50 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30"
        onSubmit={(event) => {
          event.preventDefault();

          if (canSubmit) {
            playHaptic("medium");
            create.mutate();
          }
        }}
      >
        <Plus className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        <input
          type="text"
          aria-label="Task title"
          placeholder="New task…"
          value={title}
          maxLength={160}
          disabled={create.isPending}
          onChange={(event) => setTitle(event.target.value)}
          className="h-8 dex-touch-row dex-touch:min-h-dex-target min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground"
        />
        {bots.length > 0 ? (
          <select
            aria-label="Assignee Bot"
            value={assigneeBotId}
            disabled={create.isPending}
            onChange={(event) => setSelected(event.target.value)}
            className="h-8 dex-touch-row dex-touch:min-h-dex-target max-w-36 shrink-0 truncate rounded-md border border-input bg-background px-2 text-xs text-muted-foreground transition-colors outline-none hover:border-ring/50 hover:text-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
          >
            {bots.map((choice) => (
              <option key={choice.id} value={choice.id}>
                {choice.name}
              </option>
            ))}
          </select>
        ) : null}
        {title.trim() ? (
          <Button
            type="submit"
            size="xs"
            variant={selectionActive ? "default" : "accent"}
            disabled={!canSubmit}
          >
            Add
          </Button>
        ) : null}
      </form>
      {create.error ? <Failure title="Could not create task" error={create.error} /> : null}
    </div>
  );
}

function TaskRow({
  task,
  bot,
  muted = false,
  selected = false,
  onSelectTask,
}: {
  task: TaskSummary;
  bot: RowBotIdentity;
  muted?: boolean;
  selected?: boolean;
  onSelectTask?: (taskKey: string, event: MouseEvent<HTMLAnchorElement>) => void;
}) {
  const hint = taskStatusHint(task);

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        aria-current={selected ? "page" : undefined}
        onClick={(event) => onSelectTask?.(task.key, event)}
        data-board-row
        className={cn(
          rowLinkClass,
          task.blocked && "flex-wrap",
          "max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2.5 dex-touch:flex-wrap dex-touch:gap-x-2 dex-touch:gap-y-1 lg:flex-wrap lg:gap-x-2 lg:gap-y-1 lg:py-2.5",
          selected && "lg:bg-sidebar-accent/70 lg:text-sidebar-accent-foreground lg:hover:bg-sidebar-accent",
        )}
      >
        <span
          aria-hidden
          className={cn(taskStatusDotClass(task), "max-sm:order-2 dex-touch:order-2 lg:order-2")}
        />
        <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground max-sm:order-2 dex-touch:order-2 lg:order-2">
          {task.key}
        </span>
        <span
          className={
            muted
              ? "min-w-0 flex-1 truncate text-sm text-muted-foreground max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal dex-touch:order-1 dex-touch:basis-full dex-touch:whitespace-normal dex-touch:line-clamp-2 lg:order-1 lg:basis-full lg:line-clamp-2 lg:whitespace-normal"
              : "min-w-0 flex-1 truncate text-sm font-medium text-foreground max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal dex-touch:order-1 dex-touch:basis-full dex-touch:whitespace-normal dex-touch:line-clamp-2 lg:order-1 lg:basis-full lg:line-clamp-2 lg:whitespace-normal"
          }
        >
          {task.title}
        </span>
        {/* The section already names the normal state. Show only what differs from it. */}
        {hint.urgent || isClosed(task.status) ? (
          <span className="max-sm:order-2 dex-touch:order-2 lg:order-2">
            <StatusBadge status={hint.status} label={hint.label} size="sm" />
          </span>
        ) : null}
        <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3 lg:order-3 lg:ml-auto">
          <RowBot bot={bot} />
          <RowTime at={task.updatedAt} />
        </span>
        {task.blockers?.map((b, i) => (
          <span
            key={b.questionId ?? b.monitorId ?? i}
            className="order-4 basis-full text-xs wrap-anywhere text-muted-foreground"
          >
            {waitDescription(b)}
          </span>
        ))}
      </Link>
    </li>
  );
}

type TaskHint = { label: string; status: StatusBadgeStatus; urgent?: boolean };

function taskStatusHint(task: TaskSummary): TaskHint {
  if (isClosed(task.status)) {
    return { label: statusLabel[task.status], status: task.status };
  }

  if (task.blocked) {
    return { label: waitLabel(task), status: "blocked", urgent: true };
  }

  if (task.workState) {
    const label = boardState(task.workState);
    const urgent = label !== "In progress";

    const status: StatusBadgeStatus =
      label === "In progress"
        ? "in_progress"
        : label === "In review"
          ? "in_review"
          : label === "Blocked"
            ? "blocked"
            : "needs_attention";

    return { label, status, urgent };
  }

  if (task.status === "in_review") {
    return { label: "In review", status: "in_review", urgent: true };
  }

  return { label: statusLabel[task.status], status: task.status };
}

function taskStatusDotClass(task: TaskSummary) {
  if (isClosed(task.status)) {
    return task.status === "done"
      ? "size-2 shrink-0 rounded-full bg-green-solid"
      : "size-2 shrink-0 rounded-full bg-muted-foreground/35";
  }

  if (
    task.blocked ||
    task.workState === "needs_attention" ||
    task.workState === "needs_input" ||
    task.status === "in_review"
  ) {
    return "size-2 shrink-0 rounded-full bg-orange-solid";
  }

  if (task.workState === "deciding" || task.workState === "working") {
    return "size-2 shrink-0 rounded-full bg-green-solid";
  }

  if (task.status === "ready") {
    return "size-2 shrink-0 rounded-full border-[1.5px] border-foreground/60";
  }

  return "size-2 shrink-0 rounded-full bg-muted-foreground/35";
}
