import { useContext, useEffect, useState, type MouseEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import type { TaskSummary } from "../api/generated/types.gen";
import { RowBot, RowTime, rowLinkClass } from "../components/board-rows";
import { type RowBotIdentity } from "../components/bot-avatar";
import { Failure, Spinner } from "../components/feedback";
import { InsetCard, MainPane, ShellContext } from "../components/page";
import { QuickAddTask } from "../components/quick-add-task";
import { SessionRail } from "../components/session-rail";
import { ReviewSummary } from "../components/task-review";
import { StatusBadge } from "../components/ui/status-badge";
import { WorkContext, useWorkQuery } from "../components/work-state";
import { nextBoardFocusIndex } from "../lib/board-keyboard";
import { useNow } from "../lib/clock";
import { commandDigit, isEditable, isPlainKey, hasOpenOverlay } from "../lib/keyboard";
import { cancelHoverPrefetch, prefetchTask, scheduleHoverPrefetch } from "../lib/prefetch";
import { workLink, workView, type WorkBot } from "../lib/session-rail";
import { taskPrimaryStatus, waitDescription, isClosed, partitionBoardTasks } from "../lib/tasks";
import { cn } from "../lib/utils";

export function BoardPage({ initialBot, initialQuery }: { initialBot?: string; initialQuery?: string }) {
  const { phone } = useContext(ShellContext);
  const { filter, setFilter } = useContext(WorkContext)!;
  const [showCompleted, setShowCompleted] = useState(false);
  const now = useNow();
  const navigate = useNavigate();
  const bots = useQuery(listBotsOptions()).data?.bots.filter((bot): bot is WorkBot => !!bot.id) ?? [];
  const { page, loading, error, refetch } = useWorkQuery(true);
  const view = workView(bots, page, now);

  useEffect(() => {
    if (initialBot !== undefined || initialQuery !== undefined) {
      setFilter((previous) => ({
        ...previous,
        bot: initialBot ?? "",
        query: initialQuery ?? "",
        limit: 5,
      }));
    }
  }, [initialBot, initialQuery, setFilter]);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (hasOpenOverlay()) return;

      const digit = commandDigit(event, true);

      if (digit !== undefined) {
        const match = view.shortcuts[digit - 1];

        if (match) {
          event.preventDefault();
          void navigate(workLink(match));
        }

        return;
      }

      if (!isPlainKey(event) || isEditable(event.target)) return;
      const key = event.key.toLowerCase();

      if (key === "n") {
        document.querySelector<HTMLInputElement>('input[aria-label="Task title"]')?.focus();

        return;
      }

      if (key !== "j" && key !== "k") return;
      const rows = [...document.querySelectorAll<HTMLElement>("[data-board-row], [data-rail-row]")];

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
  }, [navigate, view.shortcuts]);

  const bot = filter.bot || undefined;
  const tasks = useQuery(listTasksOptions({ query: { botId: bot, includeClosed: true } }));

  const dailyKeys = new Set(
    Object.values(view.groups).flatMap((branches) => branches.map(({ root }) => root.task?.key)),
  );

  const groups = partitionBoardTasks((tasks.data?.tasks ?? []).filter(({ key }) => !dailyKeys.has(key)));

  const footer = (
    <div className="space-y-5 py-4">
      <QuickAddTask key={bot ?? "all"} bot={bot} bots={bots} withDialog />
      {tasks.isError ? (
        <Failure title="Could not load tasks" error={tasks.error} retry={() => void tasks.refetch()} />
      ) : null}
      {tasks.isPending ? (
        <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
          <Spinner /> Loading tasks…
        </p>
      ) : null}
      {(
        [
          ["Up Next", groups.upNextReady],
          ["Waiting", groups.waiting],
          ["Completed", groups.completed],
        ] as const
      ).map(([title, rows]) =>
        rows.length ? (
          <BoardSection
            key={title}
            title={title}
            count={rows.length}
            disclosure={
              title === "Completed"
                ? { expanded: showCompleted, toggle: () => setShowCompleted((open) => !open) }
                : undefined
            }
          >
            {rows.map((item) => (
              <TaskRow
                key={item.id}
                task={item}
                bot={
                  bots.find((candidate) => candidate.id === item.assigneeBotId) ?? {
                    id: item.assigneeBotId,
                    name: item.assigneeBotId,
                  }
                }
                muted={title === "Completed"}
              />
            ))}
          </BoardSection>
        ) : null,
      )}
    </div>
  );

  return (
    <MainPane headerTitle={phone ? "Board" : null}>
      <div className="mx-auto flex min-h-0 w-full max-w-4xl flex-1 flex-col px-2 sm:px-6">
        <SessionRail
          full
          open
          botId=""
          bots={bots}
          view={view}
          now={now}
          loading={loading}
          error={error}
          onRetry={() => void refetch()}
          footer={footer}
        />
      </div>
    </MainPane>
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
  const hint = taskPrimaryStatus(task);

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        aria-current={selected ? "page" : undefined}
        onPointerEnter={() => scheduleHoverPrefetch(`task:${task.key}`, () => prefetchTask(task.key))}
        onPointerLeave={() => cancelHoverPrefetch(`task:${task.key}`)}
        onPointerDown={() => prefetchTask(task.key)}
        onClick={(event) => onSelectTask?.(task.key, event)}
        data-board-row
        className={cn(
          rowLinkClass,
          (task.blocked || task.review || task.status === "in_review") && "flex-wrap",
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
        {task.review ? (
          <span className="order-4 basis-full">
            <ReviewSummary task={task} />
          </span>
        ) : null}
        {/* The section already names the normal state. Show only what differs from it. */}
        {task.status !== "ready" && task.workState !== "waiting" ? (
          <span className="max-sm:order-2 dex-touch:order-2 lg:order-2">
            <StatusBadge status={hint.status} label={hint.label} size="sm" />
          </span>
        ) : null}
        <span className="flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto dex-touch:order-3 lg:order-3 lg:ml-auto">
          <RowBot bot={bot} />
          <RowTime at={task.updatedAt} />
        </span>
        {task.blockers
          ?.filter((b) => b.kind === "wait")
          .map((b, i) => (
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
