import { projectBot } from "../lib/bot-scope";
import { projectFromFilter } from "../lib/creation";
import { ProjectSelect } from "../components/project-nav";
import { useContext, useEffect, useLayoutEffect, useRef, useState, type MouseEvent } from "react";
import { Link, useLocation } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Search } from "lucide-react";
import {
  listBotsOptions,
  listProjectsOptions,
  listTasksOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { AutomationResultSummary, Bot, TaskSummary } from "../api/generated/types.gen";
import { NeedsYouRows, RowBot, RowTime, rowLinkClass } from "../components/board-rows";
import { ResultGroupRow, groupResults } from "../components/board-results";
import type { RowBotIdentity } from "../components/bot-avatar";
import { Failure, Spinner } from "../components/feedback";
import { InsetCard, MainPane, ShellContext } from "../components/page";
import { QuickAddTask } from "../components/quick-add-task";
import { ReviewSummary } from "../components/task-review";
import { Button } from "../components/ui/button";
import { Input, fieldClass } from "../components/ui/input";
import { StatusBadge } from "../components/ui/status-badge";
import { WorkContext, useListScroll } from "../components/work-state";
import { ResultUpdateError, useBatchResults, useDismissResults } from "../lib/automation-results";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { nextBoardFocusIndex } from "../lib/board-keyboard";
import { isEditable, isPlainKey, hasOpenOverlay } from "../lib/keyboard";
import { cancelHoverPrefetch, prefetchTask, scheduleHoverPrefetch } from "../lib/prefetch";
import { type WorkBot } from "../lib/session-rail";
import {
  briefPreview,
  taskPrimaryStatus,
  waitDescription,
  isClosed,
  partitionBoardTasks,
} from "../lib/tasks";
import { cn } from "../lib/utils";

type BoardSearchPatch = { project?: string; bot?: string; q?: string };

export function BoardPage({
  project,
  initialBot,
  initialQuery,
  onSearchChange,
}: {
  project?: string;
  initialBot?: string;
  initialQuery?: string;
  onSearchChange?: (patch: BoardSearchPatch) => void;
}) {
  const { isMobile } = useContext(ShellContext);
  const boardHref = useLocation({ select: (location) => location.href });

  const { boardCompleted, setBoardCompleted, filter, setFilter, searchRequest, consumedSearchRef } =
    useContext(WorkContext)!;

  const [selectionActive, setSelectionActive] = useState(false);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const [createSlot, setCreateSlot] = useState<HTMLDivElement | null>(null);

  useEffect(() => {
    setFilter((previous) => ({
      ...previous,
      bot: initialBot ?? "",
      query: initialQuery ?? "",
      limit: 5,
    }));
  }, [initialBot, initialQuery, setFilter]);

  useLayoutEffect(() => {
    if (searchRequest !== consumedSearchRef.current && searchInputRef.current) {
      consumedSearchRef.current = searchRequest;
      searchInputRef.current.focus();
    }
  }, [searchRequest, consumedSearchRef]);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (hasOpenOverlay() || !isPlainKey(event) || isEditable(event.target)) return;
      const key = event.key.toLowerCase();

      if (key === "n") {
        if (isMobile) {
          event.preventDefault();
          createSlot?.querySelector("button")?.click();
        } else document.querySelector<HTMLInputElement>('input[aria-label="Task title"]')?.focus();

        return;
      }

      if (key !== "j" && key !== "k") return;
      const rows = [...document.querySelectorAll<HTMLElement>("[data-board-row]")];

      const active =
        document.activeElement instanceof HTMLElement ? rows.indexOf(document.activeElement) : -1;

      const next = nextBoardFocusIndex(active, rows.length, key === "j" ? 1 : -1);

      if (next !== undefined && rows[next]) {
        event.preventDefault();
        rows[next].focus();
      }
    }

    document.addEventListener("keydown", onKeyDown);

    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isMobile, createSlot]);

  const bot = filter.bot || undefined;
  const term = filter.query.trim().toLowerCase();

  const projects = useQuery(listProjectsOptions());
  const botList = useQuery(listBotsOptions());
  const bots = botList.data?.bots.filter((candidate): candidate is WorkBot => !!candidate.id) ?? [];
  const botById = new Map<string | undefined, Bot>(bots.map((item) => [item.id, item]));

  const botOf = (id: string, projectId?: string): RowBotIdentity => {
    const found = botById.get(id);

    return {
      id,
      name: found ? projectBot(found, projects.data?.projects, projectId).name : "Bot",
      avatar: found?.avatar,
    };
  };

  const summary = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());

  const tasks = useQuery(
    listTasksOptions({ query: { includeClosed: true, projectId: project, botId: bot } }),
  );

  const viewKey = JSON.stringify([project, bot, term]);
  const completedOverride = boardCompleted[viewKey];

  const setCompletedOverride = (expanded: boolean) => {
    setBoardCompleted((previous) => ({ ...previous, [viewKey]: expanded }));
  };

  const boardContent = useListScroll(!tasks.isPending ? viewKey : undefined);
  const botTasks = tasks.data?.tasks ?? [];

  const filteredTasks = term
    ? botTasks.filter((item) => {
        const botName = botOf(item.assigneeBotId, item.projectId).name;

        return [item.key, item.title, item.goal ?? "", item.acceptanceResult ?? "", botName].some((value) =>
          value.toLowerCase().includes(term),
        );
      })
    : botTasks;

  const rawItems = attentionItems(project ? undefined : summary.data, project ? undefined : held.data, bot);

  const items = term
    ? {
        ...rawItems,
        questions: rawItems.questions.filter(({ session, question }) => {
          const botName = botOf(session.botId).name;

          return [session.title, session.taskKey ?? "", question.text, botName].some((value) =>
            value.toLowerCase().includes(term),
          );
        }),
        results: rawItems.results.filter((run) => {
          const botName = botOf(run.botId).name;

          return [run.automationName, run.summary, run.taskKey ?? "", botName].some((value) =>
            value.toLowerCase().includes(term),
          );
        }),
        setup: rawItems.setup.filter((item) => {
          const botName = botOf(item.botId).name;

          return [item.name, botName].some((value) => value.toLowerCase().includes(term));
        }),
        held: undefined,
      }
    : rawItems;

  const { questions, results, setup, held: heldEvents } = items;

  const groups = partitionBoardTasks(filteredTasks);
  const completedDoneCount = groups.completed.filter((item) => item.status === "done").length;
  const cancelledCount = groups.completed.length - completedDoneCount;

  const runningCount = groups.inProgress.filter(
    (item) => item.workState === "working" || item.workState === "deciding",
  ).length;

  const queuedCount = groups.inProgress.filter((item) => item.workState === "queued").length;

  const boardNeedsYouCount =
    questions.length +
    groups.inReview.length +
    groups.needsAttention.length +
    setup.length +
    (heldEvents?.total ?? 0);

  const hasOpenWork =
    boardNeedsYouCount > 0 ||
    groups.inProgress.length > 0 ||
    groups.waiting.length > 0 ||
    groups.upNextReady.length > 0 ||
    results.length > 0;

  const completedExpanded = completedOverride ?? !hasOpenWork;

  const hasAnyContent = hasOpenWork || groups.completed.length > 0;

  const loadingAttention = summary.isPending || held.isPending;
  const kpiReady = tasks.isSuccess;
  const needsReady = kpiReady && summary.isSuccess && held.isSuccess;

  const selectBotFilter = (nextBot: string) => {
    setFilter({ ...filter, bot: nextBot, limit: 5 });
    onSearchChange?.({ bot: nextBot || undefined });
  };

  const jumpTo = (title: string) => {
    if (title === "Completed") setCompletedOverride(true);
    requestAnimationFrame(() => {
      const section = boardContent.current?.querySelector<HTMLElement>(`section[aria-label="${title}"]`);

      if (isMobile) section?.focus({ preventScroll: true });
      section?.scrollIntoView({ behavior: isMobile ? "auto" : "smooth" });
    });
  };

  const quickAdd = (
    <QuickAddTask
      projectId={projectFromFilter(project)}
      key={`quick-add:${project}:${bot ?? "all"}`}
      bot={bot}
      bots={bots}
      withDialog
      header={isMobile}
      triggerContainer={isMobile ? createSlot : null}
      selectionActive={selectionActive}
    />
  );

  return (
    <MainPane
      headerTitle={isMobile ? "Board" : null}
      headerActions={isMobile ? <div ref={setCreateSlot} className="contents" /> : undefined}
    >
      <div
        ref={boardContent}
        className={cn(
          "mx-auto w-full max-w-[816px] px-4 lg:px-6 lg:py-6",
          isMobile ? "dex-compact-board space-y-1 pt-1 pb-5" : "space-y-5 py-5",
        )}
      >
        <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
          <h1
            id="page-title"
            tabIndex={-1}
            className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none max-lg:sr-only"
          >
            Board
          </h1>
          <div
            className={
              isMobile
                ? "grid grid-cols-2 gap-x-2 gap-y-1 [&>select]:max-w-full [&>select]:truncate"
                : "flex flex-col gap-2 lg:flex-row lg:items-center"
            }
          >
            <ProjectSelect filter value={project} onChange={(next) => onSearchChange?.({ project: next })} />
            <select
              aria-label="Filter Board by Bot"
              className={cn(fieldClass, "h-9 min-w-0 px-2.5 text-sm lg:w-44 max-lg:h-11 pointer-coarse:h-11")}
              value={filter.bot}
              onChange={(event) => selectBotFilter(event.target.value)}
            >
              <option value="">All bots</option>
              {bots.map((item) => (
                <option key={item.id} value={item.id}>
                  {projectBot(item).name}
                </option>
              ))}
            </select>
            <div className={isMobile ? "col-span-2 flex items-center gap-2" : "contents"}>
              <div className={cn("relative min-w-0 lg:w-64", isMobile && "flex-1")}>
                <Search
                  aria-hidden
                  className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
                />
                <Input
                  ref={searchInputRef}
                  data-board-search=""
                  type="search"
                  aria-label="Search tasks"
                  placeholder="Search tasks"
                  className="pl-8 max-lg:min-h-11 pointer-coarse:min-h-11"
                  value={filter.query}
                  onChange={(event) => {
                    const nextQuery = event.target.value;

                    setFilter({ ...filter, query: nextQuery });
                    onSearchChange?.({ q: nextQuery || undefined });
                  }}
                />
              </div>
            </div>
          </div>
        </div>

        <div
          data-board-kpi-strip
          className={cn(
            "grid grid-cols-2 lg:grid-cols-4",
            isMobile ? "gap-x-2 border-b border-border" : "gap-3",
          )}
        >
          <BoardKpiCard
            name="needs-you"
            compact={isMobile}
            onClick={isMobile && needsReady && boardNeedsYouCount > 0 ? () => jumpTo("Needs you") : undefined}
            label="Needs you"
            count={needsReady ? boardNeedsYouCount : "—"}
            dotClass={boardNeedsYouCount > 0 ? "bg-orange-solid" : "bg-muted-foreground/35"}
            highlight={boardNeedsYouCount > 0}
            caption={
              needsReady && boardNeedsYouCount > 0
                ? `${groups.inReview.length} review · ${questions.length} ${questions.length === 1 ? "question" : "questions"}`
                : undefined
            }
          />
          <BoardKpiCard
            name="in-progress"
            compact={isMobile}
            onClick={
              isMobile && kpiReady && groups.inProgress.length > 0 ? () => jumpTo("In progress") : undefined
            }
            label="In progress"
            count={kpiReady ? groups.inProgress.length : "—"}
            dotClass={groups.inProgress.length > 0 ? "bg-green-solid" : "bg-muted-foreground/35"}
            caption={
              kpiReady && groups.inProgress.length > 0
                ? `${runningCount} running · ${queuedCount} queued`
                : undefined
            }
          />
          <BoardKpiCard
            name="queue"
            compact={isMobile}
            onClick={
              isMobile && kpiReady && groups.waiting.length + groups.upNextReady.length > 0
                ? () => jumpTo(groups.waiting.length ? "Waiting" : "Up Next")
                : undefined
            }
            label="Queue"
            count={kpiReady ? groups.waiting.length + groups.upNextReady.length : "—"}
            dotClass="border-[1.5px] border-foreground/60"
            caption={
              kpiReady && groups.waiting.length + groups.upNextReady.length > 0
                ? `${groups.waiting.length} waiting · ${groups.upNextReady.length} up next`
                : undefined
            }
          />
          <BoardKpiCard
            name="completed"
            label="Completed"
            count={kpiReady ? completedDoneCount : "—"}
            dotClass="bg-green-solid"
            compact={isMobile}
            onClick={
              groups.completed.length > 0 && (!isMobile || kpiReady) ? () => jumpTo("Completed") : undefined
            }
            caption={
              kpiReady && cancelledCount > 0
                ? `${completedDoneCount} done · ${cancelledCount} cancelled`
                : undefined
            }
          />
        </div>

        <div className="min-w-0 space-y-5">
          {quickAdd}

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
            <Failure
              title="Could not load held events"
              error={held.error}
              retry={() => void held.refetch()}
            />
          ) : null}

          {loadingAttention ? (
            <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
              <Spinner /> Loading attention items…
            </p>
          ) : null}

          {boardNeedsYouCount > 0 ? (
            <BoardSection title="Needs you" count={boardNeedsYouCount} dotClass="bg-orange-solid">
              <NeedsYouRows
                tasks={botTasks}
                items={items}
                groups={groups}
                botOf={botOf}
                returnTo={boardHref}
              />
            </BoardSection>
          ) : null}

          <BoardUpdates
            key={`updates:${bot ?? "all"}`}
            results={results}
            botOf={botOf}
            onSelectionActiveChange={setSelectionActive}
          />

          {tasks.isPending ? (
            <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
              <Spinner /> Loading tasks…
            </p>
          ) : null}

          {groups.inProgress.length > 0 ? (
            <BoardSection title="In progress" count={groups.inProgress.length} dotClass="bg-green-solid">
              {groups.inProgress.map((item) => (
                <TaskRow
                  key={item.id}
                  task={item}
                  bot={botOf(item.assigneeBotId, item.projectId)}
                  returnTo={boardHref}
                />
              ))}
            </BoardSection>
          ) : null}

          {groups.waiting.length > 0 ? (
            <BoardSection title="Waiting" count={groups.waiting.length}>
              {groups.waiting.map((item) => (
                <TaskRow
                  key={item.id}
                  task={item}
                  bot={botOf(item.assigneeBotId, item.projectId)}
                  returnTo={boardHref}
                />
              ))}
            </BoardSection>
          ) : null}

          {groups.upNextReady.length > 0 ? (
            <BoardSection
              title="Up Next"
              count={groups.upNextReady.length}
              dotClass="border border-foreground/60"
            >
              {groups.upNextReady.map((item) => (
                <TaskRow
                  key={item.id}
                  task={item}
                  bot={botOf(item.assigneeBotId, item.projectId)}
                  returnTo={boardHref}
                />
              ))}
            </BoardSection>
          ) : null}

          {tasks.isSuccess && summary.isSuccess && held.isSuccess && !hasAnyContent ? (
            <p className="py-6 text-center text-sm text-muted-foreground">
              {term ? "No matching items." : "All caught up."}
            </p>
          ) : null}

          {groups.completed.length > 0 ? (
            <BoardSection
              title="Completed"
              count={groups.completed.length}
              disclosure={{
                expanded: completedExpanded,
                toggle: () => setCompletedOverride(!completedExpanded),
              }}
            >
              {groups.completed.map((item) => (
                <TaskRow
                  key={item.id}
                  task={item}
                  bot={botOf(item.assigneeBotId, item.projectId)}
                  returnTo={boardHref}
                  muted
                />
              ))}
            </BoardSection>
          ) : null}
        </div>
      </div>
    </MainPane>
  );
}

function BoardKpiCard({
  name,
  label,
  count,
  dotClass,
  caption,
  compact,
  highlight = false,
  onClick,
}: {
  name: string;
  label: string;
  count: number | "—";
  dotClass: string;
  caption?: string;
  compact: boolean;
  highlight?: boolean;
  onClick?: () => void;
}) {
  if (compact) {
    return (
      <button
        type="button"
        data-board-kpi={name}
        disabled={!onClick}
        onClick={onClick}
        className={cn(
          "flex min-h-11 min-w-0 flex-col justify-center rounded-dex-row px-1 text-left text-xs text-muted-foreground tabular-nums outline-none enabled:hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring",
          highlight && "bg-orange-tint/15",
        )}
      >
        <span className="flex w-full flex-wrap items-center gap-x-1.5 font-medium">
          <span aria-hidden className={cn("size-2 shrink-0 rounded-full", dotClass)} />
          {label}
          {onClick ? <ChevronRight className="size-3 shrink-0" aria-hidden /> : null}
          <span className="ml-auto font-display text-2xl leading-none font-dex-display text-foreground">
            {count}
          </span>
        </span>
        {caption ? <span>{caption}</span> : null}
      </button>
    );
  }

  const inner = (
    <>
      <div className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
        <span>{label}</span>
        <span aria-hidden className={cn("size-2 shrink-0 rounded-full", dotClass)} />
      </div>
      <div className="font-display text-2xl leading-none font-dex-display text-foreground tabular-nums">
        {count}
      </div>
      {caption ? <p className="truncate text-xs text-muted-foreground tabular-nums">{caption}</p> : null}
    </>
  );

  const cardClass = cn(
    "flex flex-col gap-1 px-3.5 py-2.5 text-left transition-colors",
    highlight && "border-orange/30 bg-orange-tint/15",
    onClick && "cursor-pointer hover:bg-accent/50",
  );

  if (onClick) {
    return (
      <InsetCard data-board-kpi={name} className={cardClass}>
        <button
          type="button"
          onClick={onClick}
          className="flex flex-col gap-1 rounded-dex-row text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {inner}
        </button>
      </InsetCard>
    );
  }

  return (
    <InsetCard data-board-kpi={name} className={cardClass}>
      {inner}
    </InsetCard>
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
                className="grid grid-cols-2 gap-2 lg:flex lg:flex-wrap lg:items-center"
                role="group"
                aria-label="Selected updates"
              >
                <div className="col-span-2 flex items-center justify-between gap-2 lg:contents">
                  <span className="text-xs font-medium tabular-nums lg:mr-auto" role="status">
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
  const { isMobile } = useContext(ShellContext);

  const countLabel = (
    <span className="font-sans text-sm font-medium text-muted-foreground tabular-nums">{count}</span>
  );

  return (
    <section
      aria-label={title}
      tabIndex={isMobile ? -1 : undefined}
      className={cn("dex-section flex min-w-0 flex-col", !isMobile && "gap-2")}
    >
      <h2 className="dex-section-label font-display text-lg font-dex-display tracking-[-0.015em] text-foreground">
        {disclosure ? (
          <button
            type="button"
            aria-expanded={disclosure.expanded}
            onClick={disclosure.toggle}
            className="flex min-h-8 w-full items-center gap-2 rounded-dex-field px-1.5 text-left transition-colors hover:bg-muted dex-touch-row pointer-coarse:min-h-dex-target"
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
          <ul className="divide-y divide-border px-2 pointer-coarse:px-3">{children}</ul>
          {footer ? <div className="border-t border-border px-3 py-2">{footer}</div> : null}
        </InsetCard>
      ) : null}
    </section>
  );
}

function workChips(task: TaskSummary): string[] {
  if (task.status !== "in_progress" || !task.work) return [];
  const chips: string[] = [];

  if (task.work.workers > 0)
    chips.push(`${task.work.workers} ${task.work.workers === 1 ? "worker" : "workers"}`);

  if (task.work.processes > 0)
    chips.push(`${task.work.processes} ${task.work.processes === 1 ? "process" : "processes"}`);

  if (task.work.monitors > 0)
    chips.push(`${task.work.monitors} ${task.work.monitors === 1 ? "monitor" : "monitors"}`);

  if (task.work.queued > 0) chips.push(`${task.work.queued} queued`);

  return chips;
}

function TaskRow({
  task,
  bot,
  returnTo,
  muted = false,
}: {
  task: TaskSummary;
  bot: RowBotIdentity;
  returnTo: string;
  muted?: boolean;
}) {
  const hint = taskPrimaryStatus(task);
  const waits = task.blockers?.filter((b) => b.kind === "wait") ?? [];

  const preview =
    !task.review && waits.length === 0
      ? task.status === "done"
        ? briefPreview(task.acceptanceResult)
        : briefPreview(task.goal)
      : "";

  const chips = workChips(task);

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        state={{ returnTo }}
        onPointerEnter={() => scheduleHoverPrefetch(`task:${task.key}`, () => prefetchTask(task.key))}
        onPointerLeave={() => cancelHoverPrefetch(`task:${task.key}`)}
        onPointerDown={() => prefetchTask(task.key)}
        data-board-row
        className={cn(
          rowLinkClass,
          (task.blocked || task.review || task.status === "in_review" || preview || chips.length > 0) &&
            "flex-wrap py-2.5",
          "max-lg:flex-wrap max-lg:gap-x-2 max-lg:gap-y-1 max-lg:py-2.5",
        )}
      >
        <span aria-hidden className={cn(taskStatusDotClass(task), "max-lg:order-2")} />
        <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground max-lg:order-2">
          {task.key}
        </span>
        <span
          className={cn(
            "min-w-0 flex-1 truncate text-sm font-medium max-lg:order-1 max-lg:basis-full max-lg:line-clamp-2 max-lg:whitespace-normal",
            muted ? "text-foreground/85" : "text-foreground",
          )}
        >
          {task.title}
        </span>
        {/* The section already names the normal state. Show only what differs from it. */}
        {task.status !== "ready" && task.workState !== "waiting" ? (
          <span className="max-lg:order-2">
            <StatusBadge status={hint.status} label={hint.label} size="sm" />
          </span>
        ) : null}
        <span className="flex shrink-0 items-center gap-2 max-lg:order-3 max-lg:ml-auto">
          <RowBot bot={bot} />
          <RowTime at={task.updatedAt} />
        </span>
        {task.review ? (
          <span className="order-4 basis-full">
            <ReviewSummary task={task} />
          </span>
        ) : null}
        {preview ? (
          <span className="order-4 basis-full line-clamp-1 text-xs text-muted-foreground">{preview}</span>
        ) : null}
        {chips.length > 0 ? (
          <span className="order-5 flex basis-full flex-wrap items-center gap-1.5">
            {chips.map((chip) => (
              <span
                key={chip}
                className="rounded-sm bg-muted px-1.5 py-0.5 font-mono text-dex-micro text-muted-foreground tabular-nums"
              >
                {chip}
              </span>
            ))}
          </span>
        ) : null}
        {waits.map((b, i) => (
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

function taskStatusDotClass(task: TaskSummary) {
  if (isClosed(task.status)) {
    return task.status === "done"
      ? "size-2 shrink-0 rounded-full bg-green-solid"
      : "size-2 shrink-0 rounded-full bg-muted-foreground/35";
  }

  if (
    task.workState === "waiting" ||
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
