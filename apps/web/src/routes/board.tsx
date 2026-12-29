import {
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type UIEvent,
} from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, GitBranch, Search } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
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
import { WorkContext, useWorkQuery } from "../components/work-state";
import { ResultUpdateError, useBatchResults, useDismissResults } from "../lib/automation-results";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { nextBoardFocusIndex } from "../lib/board-keyboard";
import { useNow } from "../lib/clock";
import { isEditable, isPlainKey, hasOpenOverlay } from "../lib/keyboard";
import { cancelHoverPrefetch, prefetchSession, prefetchTask, scheduleHoverPrefetch } from "../lib/prefetch";
import { workLink, workView, type WorkBot, type WorkBranchView, type WorkRow } from "../lib/session-rail";
import {
  briefPreview,
  taskPrimaryStatus,
  waitDescription,
  isClosed,
  partitionBoardTasks,
} from "../lib/tasks";
import { cn } from "../lib/utils";

type BoardSearchPatch = {
  bot?: string;
  q?: string;
};

export function BoardPage({
  initialBot,
  initialQuery,
  onSearchChange,
}: {
  initialBot?: string;
  initialQuery?: string;
  onSearchChange?: (patch: BoardSearchPatch) => void;
}) {
  const { phone } = useContext(ShellContext);

  const { filter, setFilter, boardScroll, saveBoardScroll, searchRequest, consumedSearchRef } =
    useContext(WorkContext)!;

  const [completedOverride, setCompletedOverride] = useState<boolean | null>(null);
  const [selectionActive, setSelectionActive] = useState(false);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const scrollerRef = useRef<HTMLDivElement>(null);
  const restoredScrollRef = useRef(false);
  const currentScopeKey = `${filter.bot}\0${filter.query}`;

  useEffect(() => {
    if (initialBot !== undefined || initialQuery !== undefined) {
      const nextBot = initialBot ?? "";
      const nextQuery = initialQuery ?? "";

      setFilter((previous) => {
        if (previous.bot === nextBot && previous.query === nextQuery) {
          return previous;
        }

        return {
          ...previous,
          bot: nextBot,
          query: nextQuery,
          limit: previous.bot !== nextBot ? 5 : previous.limit,
        };
      });
    }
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
        document.querySelector<HTMLInputElement>('input[aria-label="Task title"]')?.focus();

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
  }, []);

  const bot = filter.bot || undefined;
  const term = filter.query.trim().toLowerCase();
  const now = useNow();

  const botList = useQuery(listBotsOptions());

  const bots = useMemo(
    () => botList.data?.bots.filter((candidate): candidate is WorkBot => !!candidate.id) ?? [],
    [botList.data?.bots],
  );

  const botById = new Map<string | undefined, Bot>(bots.map((item) => [item.id, item]));

  const botOf = (id: string): RowBotIdentity => {
    const found = botById.get(id);

    return { id, name: found?.name ?? id, avatar: found?.avatar };
  };

  const summary = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const tasks = useQuery(listTasksOptions({ query: { includeClosed: true } }));

  const { page: workPage, loading: workLoading, error: workError, refetch: refetchWork } = useWorkQuery(true);

  const work = useMemo(() => workView(bots, workPage, now), [bots, workPage, now]);

  const { standaloneSessions, matchedTaskKeys, matchedTaskChildSessions } = useMemo(() => {
    const seenRoots = new Set<string>();
    const seenChildren = new Set<string>();
    const standalone: WorkBranchView[] = [];
    const taskKeys = new Set<string>();
    const taskChildren: Array<{ child: WorkRow; taskKey: string }> = [];

    for (const group of Object.values(work.groups)) {
      for (const branch of group) {
        if (branch.root.task) {
          if (term) {
            taskKeys.add(branch.root.task.key);

            for (const child of branch.children) {
              if (!child.session || seenChildren.has(child.key)) continue;

              if ([child.title, child.bot.name].some((value) => value.toLowerCase().includes(term))) {
                seenChildren.add(child.key);
                taskChildren.push({ child, taskKey: branch.root.task.key });
              }
            }
          }

          continue;
        }

        if (!branch.root.session || seenRoots.has(branch.root.key)) continue;
        seenRoots.add(branch.root.key);
        standalone.push(branch);
      }
    }

    return {
      standaloneSessions: standalone,
      matchedTaskKeys: taskKeys,
      matchedTaskChildSessions: taskChildren,
    };
  }, [work.groups, term]);

  const allWorkspaceTasks = tasks.data?.tasks ?? [];
  const botTasks = bot ? allWorkspaceTasks.filter((item) => item.assigneeBotId === bot) : allWorkspaceTasks;

  const filteredTasks = term
    ? botTasks.filter((item) => {
        if (matchedTaskKeys.has(item.key)) return true;
        const botName = botOf(item.assigneeBotId).name;

        return [item.key, item.title, item.goal ?? "", item.acceptanceResult ?? "", botName].some((value) =>
          value.toLowerCase().includes(term),
        );
      })
    : botTasks;

  const rawItems = attentionItems(summary.data, held.data, bot);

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

  const sessionCount = standaloneSessions.length + matchedTaskChildSessions.length;
  const canLoadMoreSessions = !term && work.extra > 0;
  const showSessionsSection = sessionCount > 0 || canLoadMoreSessions || (!term && filter.limit > 5);

  const completedExpanded = completedOverride ?? (!hasOpenWork && sessionCount === 0);

  const hasAnyContent = hasOpenWork || groups.completed.length > 0 || sessionCount > 0 || canLoadMoreSessions;

  const loadingAttention = summary.isPending || held.isPending;
  const kpiReady = tasks.isSuccess;
  const needsReady = kpiReady && summary.isSuccess && held.isSuccess;

  useLayoutEffect(() => {
    const scroller = scrollerRef.current;

    if (restoredScrollRef.current || !scroller || tasks.isPending || workLoading || loadingAttention) return;

    const saved = boardScroll.current;

    if (saved.key === currentScopeKey && saved.top > 0) {
      scroller.scrollTop = saved.top;
    }

    restoredScrollRef.current = true;
  }, [boardScroll, currentScopeKey, tasks.isPending, workLoading, loadingAttention]);

  const handleBoardScroll = (event: UIEvent<HTMLDivElement>) => {
    if (!restoredScrollRef.current) return;

    saveBoardScroll(currentScopeKey, event.currentTarget.scrollTop);
  };

  const selectBotFilter = (nextBot: string) => {
    restoredScrollRef.current = true;
    saveBoardScroll(`${nextBot}\0${filter.query}`, 0);

    if (scrollerRef.current) scrollerRef.current.scrollTop = 0;

    setFilter({ ...filter, bot: nextBot, limit: 5 });
    onSearchChange?.({ bot: nextBot || undefined });
  };

  const scrollToCompleted = () => {
    setCompletedOverride(true);
    requestAnimationFrame(() => {
      document.querySelector('section[aria-label="Completed"]')?.scrollIntoView({ behavior: "smooth" });
    });
  };

  return (
    <MainPane headerTitle={phone ? "Board" : null} scrollRef={scrollerRef} onScroll={handleBoardScroll}>
      <div className="mx-auto w-full max-w-[816px] space-y-5 px-4 py-5 sm:px-6 sm:py-6">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <h1
            id="page-title"
            tabIndex={-1}
            className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none max-sm:sr-only"
          >
            Board
          </h1>
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <select
              aria-label="Filter Board by Bot"
              className={cn(fieldClass, "h-9 min-w-0 px-2.5 text-sm sm:w-44 max-sm:h-11 pointer-coarse:h-11")}
              value={filter.bot}
              onChange={(event) => selectBotFilter(event.target.value)}
            >
              <option value="">All bots</option>
              {bots.map((item) => (
                <option key={item.id} value={item.id}>
                  {item.name}
                </option>
              ))}
            </select>
            <div className="relative min-w-0 sm:w-64">
              <Search
                aria-hidden
                className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
              />
              <Input
                ref={searchInputRef}
                data-board-search=""
                type="search"
                aria-label="Search tasks and sessions"
                placeholder="Search tasks and sessions"
                className="pl-8 max-sm:min-h-11 pointer-coarse:min-h-11"
                value={filter.query}
                onChange={(event) => {
                  const nextQuery = event.target.value;

                  restoredScrollRef.current = true;
                  saveBoardScroll(`${filter.bot}\0${nextQuery}`, 0);

                  if (scrollerRef.current) scrollerRef.current.scrollTop = 0;

                  setFilter({ ...filter, query: nextQuery });
                  onSearchChange?.({ q: nextQuery || undefined });
                }}
              />
            </div>
          </div>
        </div>

        <div data-board-kpi-strip className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <BoardKpiCard
            name="needs-you"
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
            onClick={groups.completed.length > 0 ? scrollToCompleted : undefined}
            caption={
              kpiReady && cancelledCount > 0
                ? `${completedDoneCount} done · ${cancelledCount} cancelled`
                : undefined
            }
          />
        </div>

        <div className="min-w-0 space-y-5">
          <QuickAddTask
            key={`quick-add:${bot ?? "all"}`}
            bot={bot}
            bots={bots}
            withDialog
            selectionActive={selectionActive}
          />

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
              <NeedsYouRows tasks={botTasks} items={items} groups={groups} botOf={botOf} />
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
                <TaskRow key={item.id} task={item} bot={botOf(item.assigneeBotId)} />
              ))}
            </BoardSection>
          ) : null}

          {groups.waiting.length > 0 ? (
            <BoardSection title="Waiting" count={groups.waiting.length}>
              {groups.waiting.map((item) => (
                <TaskRow key={item.id} task={item} bot={botOf(item.assigneeBotId)} />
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
                <TaskRow key={item.id} task={item} bot={botOf(item.assigneeBotId)} />
              ))}
            </BoardSection>
          ) : null}

          {workError ? (
            <Failure title="Could not load sessions" error={workError} retry={() => void refetchWork()} />
          ) : null}

          {showSessionsSection ? (
            <BoardSection
              title="Sessions"
              count={sessionCount}
              footer={
                canLoadMoreSessions || (!term && filter.limit > 5) ? (
                  <div className="flex items-center justify-center gap-2">
                    {canLoadMoreSessions ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="text-xs text-muted-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
                        disabled={workLoading}
                        onClick={() => setFilter({ ...filter, limit: Math.max(30, filter.limit * 2) })}
                      >
                        Show more
                      </Button>
                    ) : null}
                    {!term && filter.limit > 5 ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="text-xs text-muted-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
                        onClick={() => setFilter({ ...filter, limit: 5 })}
                      >
                        Show less
                      </Button>
                    ) : null}
                  </div>
                ) : null
              }
            >
              {standaloneSessions.map((branch) => {
                const expanded =
                  filter.expanded[branch.root.key] ??
                  (Boolean(term) || branch.children.some((child) => child.needs));

                return (
                  <BoardSessionBranch
                    key={branch.root.key}
                    branch={branch}
                    expanded={expanded}
                    onToggleExpanded={() =>
                      setFilter({
                        ...filter,
                        expanded: { ...filter.expanded, [branch.root.key]: !expanded },
                      })
                    }
                    botOf={botOf}
                  />
                );
              })}
              {matchedTaskChildSessions.map(({ child, taskKey }) => (
                <BoardTaskChildSessionRow key={child.key} child={child} taskKey={taskKey} botOf={botOf} />
              ))}
              {sessionCount === 0 && canLoadMoreSessions ? (
                <li className="px-3 py-2.5 text-xs text-muted-foreground">
                  No standalone sessions in the latest items.
                </li>
              ) : null}
            </BoardSection>
          ) : null}

          {tasks.isSuccess && summary.isSuccess && held.isSuccess && !workLoading && !hasAnyContent ? (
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
                <TaskRow key={item.id} task={item} bot={botOf(item.assigneeBotId)} muted />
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
  highlight = false,
  onClick,
}: {
  name: string;
  label: string;
  count: number | "—";
  dotClass: string;
  caption?: string;
  highlight?: boolean;
  onClick?: () => void;
}) {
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
      <h2 className="dex-section-label font-display text-lg font-dex-display tracking-[-0.015em] text-foreground">
        {disclosure ? (
          <button
            type="button"
            aria-expanded={disclosure.expanded}
            onClick={disclosure.toggle}
            className="flex min-h-8 w-full items-center gap-2 rounded-dex-field px-1.5 text-left transition-colors hover:bg-muted dex-touch-row dex-touch:min-h-dex-target"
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

function TaskRow({ task, bot, muted = false }: { task: TaskSummary; bot: RowBotIdentity; muted?: boolean }) {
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
        onPointerEnter={() => scheduleHoverPrefetch(`task:${task.key}`, () => prefetchTask(task.key))}
        onPointerLeave={() => cancelHoverPrefetch(`task:${task.key}`)}
        onPointerDown={() => prefetchTask(task.key)}
        data-board-row
        className={cn(
          rowLinkClass,
          (task.blocked || task.review || task.status === "in_review" || preview || chips.length > 0) &&
            "flex-wrap py-2.5",
          "max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2.5 dex-touch:flex-wrap dex-touch:gap-x-2 dex-touch:gap-y-1",
        )}
      >
        <span aria-hidden className={cn(taskStatusDotClass(task), "max-sm:order-2 dex-touch:order-2")} />
        <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground max-sm:order-2 dex-touch:order-2">
          {task.key}
        </span>
        <span
          className={cn(
            "min-w-0 flex-1 truncate text-sm font-medium max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal dex-touch:order-1 dex-touch:basis-full dex-touch:whitespace-normal dex-touch:line-clamp-2",
            muted ? "text-foreground/85" : "text-foreground",
          )}
        >
          {task.title}
        </span>
        {/* The section already names the normal state. Show only what differs from it. */}
        {task.status !== "ready" && task.workState !== "waiting" ? (
          <span className="max-sm:order-2 dex-touch:order-2">
            <StatusBadge status={hint.status} label={hint.label} size="sm" />
          </span>
        ) : null}
        <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3">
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

function sessionDotClass(row: WorkRow, signal: boolean) {
  if (signal) return "size-2 shrink-0 rounded-full bg-blue-solid";

  if (row.needs) return "size-2 shrink-0 rounded-full bg-orange-solid";

  if (row.beacon === "running" || row.active) return "size-2 shrink-0 rounded-full bg-green-solid";

  return "size-2 shrink-0 rounded-full bg-muted-foreground/35";
}

function BoardSessionBranch({
  branch,
  expanded,
  onToggleExpanded,
  botOf,
}: {
  branch: WorkBranchView;
  expanded: boolean;
  onToggleExpanded: () => void;
  botOf: (id: string) => RowBotIdentity;
}) {
  const { root, children } = branch;
  const signal = root.unread || (!expanded && children.some((child) => child.unread));
  const hoverKey = `board-session:${root.key}`;

  return (
    <li>
      <div className="flex min-w-0 items-center gap-1">
        <Link
          {...workLink(root)}
          data-board-row
          onPointerEnter={() => {
            if (root.session)
              scheduleHoverPrefetch(hoverKey, () => prefetchSession(root.bot.id, root.session!.id));
          }}
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => {
            if (root.session) prefetchSession(root.bot.id, root.session.id);
          }}
          className={cn(
            rowLinkClass,
            "flex-1 max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2.5 dex-touch:flex-wrap dex-touch:gap-x-2 dex-touch:gap-y-1",
          )}
        >
          <span
            aria-hidden
            className={cn(sessionDotClass(root, signal), "max-sm:order-2 dex-touch:order-2")}
          />
          <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal dex-touch:order-1 dex-touch:basis-full dex-touch:line-clamp-2 dex-touch:whitespace-normal">
            {root.title}
          </span>
          {root.label && root.badgeStatus ? (
            <span className="max-sm:order-2 dex-touch:order-2">
              <StatusBadge status={root.badgeStatus} tone={root.badgeTone} label={root.label} size="sm" />
            </span>
          ) : null}
          <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3">
            <RowBot bot={botOf(root.bot.id)} />
            <RowTime at={root.updatedAt} />
          </span>
        </Link>
        {children.length > 0 ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={`${root.title}, ${children.length} child ${children.length === 1 ? "session" : "sessions"}`}
            aria-expanded={expanded}
            onClick={onToggleExpanded}
            className="h-8 shrink-0 gap-1 rounded-dex-row px-2 text-xs tabular-nums text-muted-foreground hover:text-foreground max-sm:h-11 max-sm:min-w-11 pointer-coarse:h-11 pointer-coarse:min-w-11"
          >
            <GitBranch className="size-3.5" aria-hidden />
            {children.length}
            <ChevronRight
              className={cn("size-3.5 transition-transform", expanded && "rotate-90")}
              aria-hidden
            />
          </Button>
        ) : null}
      </div>
      {expanded && children.length > 0 ? (
        <ul className="mb-2 ml-4 space-y-0.5 border-l-2 border-border/70 pl-2">
          {children.map((child) => {
            const childHoverKey = `board-session:${child.key}`;

            return (
              <li key={child.key}>
                <Link
                  {...workLink(child)}
                  data-board-row
                  onPointerEnter={() => {
                    if (child.session)
                      scheduleHoverPrefetch(childHoverKey, () =>
                        prefetchSession(child.bot.id, child.session!.id),
                      );
                  }}
                  onPointerLeave={() => cancelHoverPrefetch(childHoverKey)}
                  onPointerDown={() => {
                    if (child.session) prefetchSession(child.bot.id, child.session.id);
                  }}
                  className={cn(
                    rowLinkClass,
                    "min-h-9 py-1.5 max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2 dex-touch:flex-wrap",
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(sessionDotClass(child, child.unread), "max-sm:order-2 dex-touch:order-2")}
                  />
                  <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground/90 max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal">
                    {child.title}
                  </span>
                  {child.label && child.badgeStatus ? (
                    <span className="max-sm:order-2 dex-touch:order-2">
                      <StatusBadge
                        status={child.badgeStatus}
                        tone={child.badgeTone}
                        label={child.label}
                        size="sm"
                      />
                    </span>
                  ) : null}
                  <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3">
                    <RowBot bot={botOf(child.bot.id)} />
                    <RowTime at={child.updatedAt} />
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      ) : null}
    </li>
  );
}

function BoardTaskChildSessionRow({
  child,
  taskKey,
  botOf,
}: {
  child: WorkRow;
  taskKey: string;
  botOf: (id: string) => RowBotIdentity;
}) {
  const hoverKey = `board-task-child:${child.key}`;

  return (
    <li>
      <div className="flex min-w-0 items-center gap-1">
        <Link
          {...workLink(child)}
          data-board-row
          onPointerEnter={() => {
            if (child.session)
              scheduleHoverPrefetch(hoverKey, () => prefetchSession(child.bot.id, child.session!.id));
          }}
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => {
            if (child.session) prefetchSession(child.bot.id, child.session.id);
          }}
          className={cn(
            rowLinkClass,
            "flex-1 max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2.5 dex-touch:flex-wrap dex-touch:gap-x-2 dex-touch:gap-y-1",
          )}
        >
          <span
            aria-hidden
            className={cn(sessionDotClass(child, child.unread), "max-sm:order-2 dex-touch:order-2")}
          />
          <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground max-sm:order-1 max-sm:basis-full max-sm:line-clamp-2 max-sm:whitespace-normal dex-touch:order-1 dex-touch:basis-full dex-touch:line-clamp-2 dex-touch:whitespace-normal">
            {child.title}
          </span>
          {child.label && child.badgeStatus ? (
            <span className="max-sm:order-2 dex-touch:order-2">
              <StatusBadge status={child.badgeStatus} tone={child.badgeTone} label={child.label} size="sm" />
            </span>
          ) : null}
          <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3">
            <RowBot bot={botOf(child.bot.id)} />
            <RowTime at={child.updatedAt} />
          </span>
        </Link>
        <Link
          to="/board/$taskKey"
          params={{ taskKey }}
          aria-label={`Open linked task ${taskKey}`}
          className="inline-flex h-8 shrink-0 items-center rounded-dex-row border border-border/70 px-2 font-mono text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:h-11 pointer-coarse:h-11"
        >
          {taskKey}
        </Link>
      </div>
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
