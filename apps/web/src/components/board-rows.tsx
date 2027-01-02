import type { MouseEvent } from "react";
import { Link } from "@tanstack/react-router";
import type { TaskSummary } from "../api/generated/types.gen";
import { type attentionItems, compactAgo } from "../lib/board-attention";
import { briefPreview, type partitionBoardTasks } from "../lib/tasks";
import { useNow } from "../lib/clock";
import { cancelHoverPrefetch, prefetchTask, scheduleHoverPrefetch } from "../lib/prefetch";
import { cn } from "../lib/utils";
import { BotAvatar, BotMeta, type RowBotIdentity } from "./bot-avatar";
import { QuestionRow } from "./board-results";
import { HeldEventRows } from "./held-events";
import { ReviewSummary } from "./task-review";
import { buttonVariants } from "./ui/button";

export function NeedsYouRows({
  tasks,
  items,
  groups,
  botOf,
  onNavigate,
  selectedTaskKey,
  onSelectTask,
}: {
  items: ReturnType<typeof attentionItems>;
  tasks?: TaskSummary[];
  groups: ReturnType<typeof partitionBoardTasks>;
  botOf: (id: string, projectId?: string) => RowBotIdentity;
  onNavigate?: () => void;
  selectedTaskKey?: string;
  onSelectTask?: (taskKey: string, event: MouseEvent<HTMLAnchorElement>) => void;
}) {
  const { questions, setup, held: heldEvents } = items;

  return (
    <>
      {questions.map(({ session, question }) => (
        <QuestionRow
          plan={tasks?.find(
            (t) =>
              t.review?.type === "plan" &&
              t.responsibleSessionId === session.id &&
              t.assigneeBotId === session.botId,
          )}
          key={`${session.botId}:${session.id}:${question.id}`}
          bot={botOf(session.botId)}
          session={session}
          onNavigate={onNavigate}
          questionId={question.id}
          text={question.text}
          options={question.options}
        />
      ))}
      {groups.inReview.map((task) => (
        <NeedsYouTaskRow
          onNavigate={onNavigate}
          selected={selectedTaskKey === task.key}
          onSelectTask={onSelectTask}
          key={task.id}
          task={task}
          bot={botOf(task.assigneeBotId, task.projectId)}
          kind="review"
        />
      ))}
      {groups.needsAttention.map((task) => (
        <NeedsYouTaskRow
          onNavigate={onNavigate}
          selected={selectedTaskKey === task.key}
          onSelectTask={onSelectTask}
          key={task.id}
          task={task}
          bot={botOf(task.assigneeBotId, task.projectId)}
          kind="attention"
        />
      ))}
      <BoardAttentionControls setup={setup} heldEvents={heldEvents} botOf={botOf} onNavigate={onNavigate} />
    </>
  );
}

export function BoardAttentionControls({
  setup,
  heldEvents,
  botOf,
  onNavigate,
}: {
  setup: ReturnType<typeof attentionItems>["setup"];
  heldEvents: ReturnType<typeof attentionItems>["held"];
  botOf: (id: string, projectId?: string) => RowBotIdentity;
  onNavigate?: () => void;
}) {
  return (
    <>
      {setup.map(({ botId, id, name, targetSessionId }) => (
        <li key={id} className={rowClass}>
          <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
            {name}
            {!onNavigate && (
              <span className="ml-2 font-normal text-muted-foreground">No available model</span>
            )}
          </span>
          <ReasonTag>Setup</ReasonTag>
          {!onNavigate && <RowBot bot={botOf(botId)} />}
          <Link
            {...(targetSessionId
              ? {
                  to: "/b/$botId/s/$sessionId" as const,
                  params: { botId, sessionId: String(targetSessionId) },
                }
              : { to: "/b/$botId/bot" as const, params: { botId } })}
            onClick={onNavigate}
            data-activity-row={onNavigate ? "" : undefined}
            aria-label={`Configure ${targetSessionId ? "session model" : "model"} for ${name}`}
            className={buttonVariants({ variant: "secondary", size: "xs" })}
          >
            Configure
          </Link>
        </li>
      ))}
      {heldEvents ? <HeldEventRows collapsible={!!onNavigate} {...heldEvents} /> : null}
    </>
  );
}

const panelRow =
  "flex min-h-11 items-center gap-2 rounded-dex-row px-2 py-1.5 hover:bg-accent aria-[current=page]:bg-card aria-[current=page]:ring-1 aria-[current=page]:ring-border";

const rowClass = "flex min-h-11 items-center gap-3 px-2 py-1.5";

export const rowLinkClass = cn(
  rowClass,
  "-mx-2 rounded-dex-row px-3 transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring active:bg-accent/70",
);

export function ReasonTag({ children, muted = false }: { children: React.ReactNode; muted?: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-dex-row px-1.5 py-0.5 text-dex-micro",
        muted ? "bg-muted text-muted-foreground" : "bg-orange-tint font-medium text-orange",
      )}
    >
      <span
        aria-hidden
        className={cn("size-1.5 shrink-0 rounded-full", muted ? "bg-muted-foreground" : "bg-orange-solid")}
      />
      {children}
    </span>
  );
}

export function RowBot({ bot }: { bot: RowBotIdentity }) {
  return (
    <span className="flex w-28 shrink-0 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto">
      <BotAvatar bot={bot} className="size-5 text-xs" />
      <span className="truncate max-sm:hidden">{bot.name}</span>
    </span>
  );
}

export function RowTime({ at }: { at: number }) {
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
  onNavigate,
  selected = false,
  onSelectTask,
}: {
  task: TaskSummary;
  bot: RowBotIdentity;
  onNavigate?: () => void;
  selected?: boolean;
  onSelectTask?: (taskKey: string, event: MouseEvent<HTMLAnchorElement>) => void;
  kind: "review" | "attention";
}) {
  const reason =
    kind === "attention" && task.attentionReason && task.attentionReason !== "delayed"
      ? task.attentionReason.replaceAll("_", " ")
      : "";

  const tag =
    kind === "review" ? "In review" : reason ? reason[0]!.toUpperCase() + reason.slice(1) : "Needs you";

  const goalPreview = !onNavigate && !task.review ? briefPreview(task.goal) : "";

  return (
    <li>
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        aria-current={selected ? "page" : undefined}
        onPointerEnter={() => scheduleHoverPrefetch(`task:${task.key}`, () => prefetchTask(task.key))}
        onPointerLeave={() => cancelHoverPrefetch(`task:${task.key}`)}
        onPointerDown={() => prefetchTask(task.key)}
        onClick={(event) => {
          onNavigate?.();
          onSelectTask?.(task.key, event);
        }}
        data-activity-row={onNavigate ? "" : undefined}
        data-board-row={!onNavigate || undefined}
        className={
          onNavigate
            ? panelRow
            : cn(
                rowLinkClass,
                "max-sm:flex-wrap max-sm:gap-x-2 max-sm:gap-y-1 max-sm:py-2.5 lg:flex-wrap lg:gap-x-2 lg:gap-y-1 lg:py-2.5",
                selected &&
                  "lg:bg-sidebar-accent/70 lg:text-sidebar-accent-foreground lg:hover:bg-sidebar-accent",
              )
        }
      >
        {!onNavigate && (
          <>
            <span aria-hidden className="size-2 shrink-0 max-sm:hidden lg:hidden" />
            <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground max-sm:order-2 lg:order-2">
              {task.key}
            </span>
          </>
        )}
        <span
          className={
            onNavigate
              ? "min-w-0 flex-1"
              : "min-w-0 flex-1 max-sm:order-1 max-sm:basis-full lg:order-1 lg:basis-full"
          }
        >
          <span
            className={
              onNavigate
                ? "block truncate text-sm font-medium text-foreground"
                : "block truncate text-sm font-medium text-foreground max-sm:line-clamp-2 max-sm:whitespace-normal lg:line-clamp-2 lg:whitespace-normal"
            }
          >
            {task.title}
          </span>
          {!onNavigate && <ReviewSummary task={task} />}
          {goalPreview ? (
            <span className="mt-0.5 block truncate text-xs text-muted-foreground">{goalPreview}</span>
          ) : null}
          {onNavigate && <BotMeta bot={bot} suffix={task.key} />}
        </span>
        <span
          className={
            onNavigate
              ? "shrink-0"
              : "flex shrink-0 items-center gap-2 max-sm:order-3 max-sm:ml-auto lg:order-3 lg:ml-auto"
          }
        >
          <ReasonTag>{tag}</ReasonTag>
          {!onNavigate && (
            <>
              <RowBot bot={bot} />
              <RowTime at={task.updatedAt} />
            </>
          )}
        </span>
      </Link>
    </li>
  );
}
