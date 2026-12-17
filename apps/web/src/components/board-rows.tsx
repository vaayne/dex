import { Link } from "@tanstack/react-router";
import type { Bot, TaskSummary } from "../api/generated/types.gen";
import { type attentionItems, compactAgo } from "../lib/board-attention";
import type { partitionBoardTasks } from "../lib/tasks";
import { useNow } from "../lib/clock";
import { cn } from "../lib/utils";
import { BotAvatar, BotMeta } from "./bot-avatar";
import { QuestionRow } from "./board-results";
import { HeldEventRows } from "./held-events";
import { buttonVariants } from "./ui/button";

export function NeedsYouRows({
  items,
  groups,
  botOf,
  onNavigate,
}: {
  items: ReturnType<typeof attentionItems>;
  groups: ReturnType<typeof partitionBoardTasks>;
  botOf: (id: string) => { id: string; name: string };
  onNavigate?: () => void;
}) {
  const { questions, setup, held: heldEvents } = items;

  return (
    <>
      {questions.map(({ session, question }) => (
        <QuestionRow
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
          key={task.id}
          task={task}
          bot={botOf(task.assigneeBotId)}
          kind="review"
        />
      ))}
      {groups.needsAttention.map((task) => (
        <NeedsYouTaskRow
          onNavigate={onNavigate}
          key={task.id}
          task={task}
          bot={botOf(task.assigneeBotId)}
          kind="attention"
        />
      ))}
      {setup.map(({ botId, id, name, targetSessionId }) => (
        <li key={id}>
          <Link
            {...(targetSessionId
              ? {
                  to: "/b/$botId/s/$sessionId" as const,
                  params: { botId, sessionId: String(targetSessionId) },
                }
              : { to: "/b/$botId/bot" as const, params: { botId } })}
            onClick={onNavigate}
            data-activity-row={onNavigate ? "" : undefined}
            aria-label={onNavigate ? name : targetSessionId ? "Configure session model" : "Configure model"}
            className={onNavigate ? panelRow : rowClass}
          >
            {!onNavigate && <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange" />}
            <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
              {name}
              {!onNavigate && (
                <span className="ml-2 font-normal text-muted-foreground">No available model</span>
              )}
            </span>
            <ReasonTag>Setup</ReasonTag>
            {!onNavigate && (
              <>
                <RowBot bot={botOf(botId)} />
                <span className={buttonVariants({ variant: "secondary", size: "xs" })}>Configure</span>
              </>
            )}
          </Link>
        </li>
      ))}
      {heldEvents ? <HeldEventRows collapsible={!!onNavigate} {...heldEvents} /> : null}
    </>
  );
}

const panelRow =
  "flex min-h-11 items-center gap-2 rounded-md px-2 py-1.5 hover:bg-accent aria-current:bg-card aria-current:ring-1 aria-current:ring-border";

const rowClass = "flex min-h-11 items-center gap-3 px-2 py-1.5";

export const rowLinkClass = cn(
  rowClass,
  "-mx-1.5 rounded-md px-3.5 transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring active:bg-accent/70",
);

export function ReasonTag({ children, muted = false }: { children: React.ReactNode; muted?: boolean }) {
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

export function RowBot({ bot }: { bot: Pick<Bot, "id" | "name"> }) {
  return (
    <span className="flex w-28 shrink-0 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto">
      <BotAvatar bot={bot} className="size-4 text-xs" />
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
}: {
  task: TaskSummary;
  bot: Pick<Bot, "id" | "name">;
  onNavigate?: () => void;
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
      <Link
        to="/board/$taskKey"
        params={{ taskKey: task.key }}
        onClick={onNavigate}
        data-activity-row={onNavigate ? "" : undefined}
        data-board-row={!onNavigate || undefined}
        className={onNavigate ? panelRow : rowLinkClass}
      >
        {!onNavigate && (
          <>
            <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange" />
            <span className="w-10 shrink-0 font-mono text-xs text-muted-foreground">{task.key}</span>
          </>
        )}
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium text-foreground">{task.title}</span>
          {onNavigate && <BotMeta bot={bot} suffix={task.key} />}
        </span>
        <ReasonTag>{tag}</ReasonTag>
        {!onNavigate && (
          <>
            <RowBot bot={bot} />
            <RowTime at={task.updatedAt} />
          </>
        )}
      </Link>
    </li>
  );
}
