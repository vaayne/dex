import { createContext, useContext, useId, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight, CornerDownRight, MessagesSquare } from "lucide-react";
import type { SessionResultItem } from "../../api/generated/types.gen";
import { listBotsOptions, listSessionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../../lib/bot-scope";
import { sessionBotId } from "../../lib/sessions";
import {
  threadState,
  type ChildThread,
  type ThreadCall,
  type ThreadRef,
  type ThreadState,
} from "../../lib/threads";
import { useLineOverflow } from "../../lib/line-overflow";
import { cn } from "../../lib/utils";
import { Spinner } from "../feedback";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Markdown } from "./markdown-view";

/** The page that shows the thread panel provides this. Without it, a thread opens as a session page. */
export const ThreadContext = createContext<{
  open?: (thread: ThreadRef, opener: HTMLButtonElement) => void;
  children?: Record<number, ThreadState>;
  connection?: "connecting" | "ready" | "error";
} | null>(null);

/** A card, a line or a button that opens one child session. */
function ThreadOpen({
  thread,
  className,
  children,
}: {
  thread?: ThreadRef;
  className?: string;
  children: ReactNode;
}) {
  const context = useContext(ThreadContext);
  const botId = useBotId();

  const bots = useQuery(listBotsOptions());
  const owner = thread?.botId ?? botId;

  if (!thread || !bots.data?.bots.some((bot) => bot.id === owner)) {
    return <span className="ml-auto text-xs text-muted-foreground">Session unavailable</span>;
  }

  if (context?.open)
    return (
      <button
        type="button"
        onClick={(event) => context.open?.(thread, event.currentTarget)}
        className={className}
      >
        {children}
      </button>
    );

  return (
    <Link
      to="/b/$botId/s/$sessionId"
      params={{ botId: thread.botId ?? botId, sessionId: String(thread.sessionId) }}
      className={className}
    >
      {children}
    </Link>
  );
}

/** Cards consume only the parent's content-free execution stream. */
function useThreadState(id: number) {
  const context = useContext(ThreadContext);

  return threadState(context?.children?.[id], context?.connection === "ready");
}

const stateStyle: Record<ThreadState, "secondary" | "outline" | "destructive"> = {
  running: "secondary",
  attention: "secondary",
  waiting: "outline",
  unavailable: "outline",
  idle: "outline",
};

const stateLabels: Record<ThreadState, string> = {
  idle: "Idle",
  attention: "Needs attention",
  waiting: "Waiting to run",
  unavailable: "Status unavailable",
  running: "Running",
};

export function StateBadge({ state }: { state: ThreadState }) {
  if (state === "running") {
    return (
      <span
        role="img"
        aria-label={stateLabels.running}
        title={stateLabels.running}
        data-state={state}
        className="flex shrink-0 items-center"
      >
        <Spinner />
      </span>
    );
  }

  return (
    <Badge variant={stateStyle[state]} data-state={state}>
      {stateLabels[state]}
    </Badge>
  );
}

const threadControl =
  "inline-flex min-h-11 items-center gap-1 rounded-md px-2 text-sm font-medium text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring";

export function ChildCard({ child }: { child: ChildThread }) {
  const botId = useBotId();
  const state = useThreadState(child.thread.sessionId);
  const rounds = [...child.rounds].filter(([, round]) => round.reports.length);
  const count = rounds.reduce((n, [, round]) => n + round.reports.length, 0);
  const legacy = rounds.some(([, round]) => round.reports.some((report) => report.reportKind === "legacy"));

  const { data } = useQuery({
    ...listSessionsOptions({ path: { botId } }),
    enabled: !child.thread.botId,
  });

  const session = data?.sessions.find((entry) => entry.id === child.thread.sessionId);
  const thread = session ? { ...child.thread, botId: sessionBotId(session, botId) } : child.thread;
  const other = thread.botId && thread.botId !== botId ? (child.botName ?? thread.botId) : undefined;
  const body = useId();

  return (
    <section
      aria-label={`Child session: ${child.title}`}
      className={cn(
        "my-2 min-w-0 rounded-lg border bg-card px-3.5 py-2.5 text-sm shadow-card transition-colors",
        state === "running" ? "border-primary/30" : "border-border",
      )}
    >
      <header className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
        <span className="inline-flex min-w-0 items-start gap-2">
          <MessagesSquare aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <span className="font-medium [overflow-wrap:anywhere]">{child.title}</span>
        </span>
        {other ? (
          <span className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{other}</span>
        ) : null}
        <StateBadge state={state} />
        <ThreadOpen thread={thread.botId ? thread : undefined} className={cn(threadControl, "ml-auto")}>
          View session
        </ThreadOpen>
      </header>
      {count ? (
        <details className="group/progress min-w-0">
          <summary
            aria-controls={body}
            className={cn(
              threadControl,
              "-ml-2 cursor-pointer list-none select-none [&::-webkit-details-marker]:hidden",
            )}
          >
            <ChevronRight aria-hidden className="size-4 shrink-0 group-open/progress:rotate-90" />
            {count}
            {legacy ? "" : " progress"} {count === 1 ? "report" : "reports"}
          </summary>
          <div id={body} className="mb-2 space-y-3 border-l pl-3">
            {rounds.map(([turn, round], index) => (
              <div key={turn ?? "legacy"}>
                {rounds.length > 1 ? (
                  <h4 className="mb-1 text-xs font-medium text-muted-foreground">
                    {turn ? `Run ${index + 1}` : "Earlier reports"}
                  </h4>
                ) : null}
                <ol className="space-y-2">
                  {round.reports.map((report) => (
                    <li key={report.id}>
                      {report.at ? (
                        <time
                          dateTime={new Date(report.at).toISOString()}
                          className="text-xs text-muted-foreground"
                        >
                          {new Date(report.at).toLocaleString()}
                        </time>
                      ) : null}
                      {report.text ? <ReportText text={report.text} /> : null}
                    </li>
                  ))}
                </ol>
              </div>
            ))}
          </div>
        </details>
      ) : null}
    </section>
  );
}

/** Waiting or failed tool calls have not yet identified a child that can open. */
export function DispatchLine({ call }: { call: ThreadCall }) {
  const send = call.kind === "send";

  return (
    <p className="my-1 flex min-w-0 flex-wrap items-center gap-2 text-sm text-muted-foreground">
      <CornerDownRight aria-hidden className="size-3.5 shrink-0" />
      <span className="min-w-0 [overflow-wrap:anywhere]">
        {send && call.status === "error" ? `Could not send to ${call.title}` : call.title}
      </span>
      {call.status === "running" ? (
        <Badge variant="secondary">
          <Spinner />
          {send ? "Sending a message" : "Preparing delegation"}
        </Badge>
      ) : call.status === "error" && !send ? (
        <Badge variant="destructive">not started</Badge>
      ) : null}
      {call.error ? (
        <span className="min-w-0 text-red whitespace-pre-wrap [overflow-wrap:anywhere]">{call.error}</span>
      ) : null}
    </p>
  );
}

/** A terminal event stays in the timeline. Its session opens from the child card. */
export function ResultLine({ item }: { item: SessionResultItem }) {
  const done = !item.status || item.status === "done";
  let label = item.status;

  if (done) {
    if (item.reportKind === "final") label = "sent a final report";
    else if (item.reportKind === "progress") label = "reported progress";
    else if (item.reportKind === "legacy" && item.text) label = "reported";
    else label = "completed";
  }

  return (
    <header className="flex min-w-0 items-start gap-2 text-sm leading-5 text-muted-foreground">
      <CornerDownRight size={16} aria-hidden className="mt-0.5 shrink-0" />
      <div className="min-w-0 [overflow-wrap:anywhere]">
        <h3 className="font-normal">
          <span className="font-semibold text-foreground">{item.title}</span> {label}
          {item.reason ? `: ${item.reason}` : null}
        </h3>
        {item.text ? <ReportText text={item.text} /> : null}
      </div>
    </header>
  );
}

/** A child writes reports in Markdown. A long report opens on request, so it does not bury the parent's turn. */
function ReportText({ text }: { text: string }) {
  const [expanded, setExpanded] = useState(false);
  const { ref, overflow } = useLineOverflow(12);
  const id = useId();
  const clipped = overflow && !expanded;

  return (
    <div className="min-w-0 text-foreground [overflow-wrap:anywhere]">
      <div id={id} className={cn(!expanded && "max-h-[12lh] overflow-hidden", clipped && "dex-message-fade")}>
        <div ref={ref} className="flow-root">
          <Markdown text={text} compact clipped={clipped} />
        </div>
      </div>
      {overflow ? (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="mt-1 -ml-2 max-sm:min-h-11 pointer-coarse:min-h-11"
          aria-controls={id}
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "Show less" : "Show more"}
        </Button>
      ) : null}
    </div>
  );
}
