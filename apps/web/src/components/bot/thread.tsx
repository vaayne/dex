import { createContext, useContext, useId, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight, ChevronRight, CornerDownRight } from "lucide-react";
import type { SessionResultItem } from "../../api/generated/types.gen";
import { listBotsOptions, listSessionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../../lib/bot-scope";
import { sessionBotId } from "../../lib/sessions";
import { threadState, type ChildThread, type ThreadRef, type ThreadState } from "../../lib/threads";
import { useLineOverflow } from "../../lib/line-overflow";
import { cn } from "../../lib/utils";
import { Spinner } from "../feedback";
import { Button } from "../ui/button";
import { Markdown } from "./markdown-view";
import { FailureDetails } from "./failure-details";

/** Live child execution state provided by the parent session stream. */
export const ThreadContext = createContext<{
  children?: Record<number, ThreadState>;
  connection?: "connecting" | "ready" | "error";
} | null>(null);

/** A link that opens one child session as a session page. */
function ThreadOpen({
  thread,
  className,
  children,
}: {
  thread?: ThreadRef;
  className?: string;
  children: ReactNode;
}) {
  const botId = useBotId();

  const bots = useQuery(listBotsOptions());
  const owner = thread?.botId ?? botId;

  if (!thread || !bots.data?.bots.some((bot) => bot.id === owner)) {
    return <span className="ml-auto text-xs text-muted-foreground">Session link unavailable</span>;
  }

  return (
    <Link
      to="/b/$botId/s/$sessionId"
      params={{ botId: thread.botId ?? botId, sessionId: String(thread.sessionId) }}
      className={className}
    >
      {children}
      <ArrowUpRight aria-hidden className="dex-ext-arrow size-3.5 shrink-0" />
    </Link>
  );
}

type ConnectionState = "connecting" | "ready" | "error" | undefined;

/** Cards consume only the parent's content-free execution stream. */
function useThreadStatus(id: number) {
  const context = useContext(ThreadContext);

  return {
    state: threadState(context?.children?.[id], context?.connection === "ready"),
    connection: context?.connection,
  };
}

const stateLabels: Record<ThreadState, string> = {
  idle: "Idle",
  attention: "Needs attention",
  waiting: "Waiting to run",
  unavailable: "Offline",
  running: "Running",
};

function unavailableLabel(connection: ConnectionState) {
  if (connection === "connecting") return "Connecting…";

  if (connection === "error") return "Reconnecting…";

  return "Offline";
}

function stateBeaconTone(state: ThreadState, connection: ConnectionState) {
  if (state === "attention") return "review";

  if (state === "idle") return "done";

  if (state === "unavailable" && (connection === "connecting" || connection === "error")) {
    return "reconnecting";
  }

  return "neutral";
}

function stateTextClass(state: ThreadState) {
  if (state === "running") return "text-primary";

  if (state === "attention") return "text-orange";

  if (state === "idle") return "text-green";

  return "text-muted-foreground";
}

export function StateBadge({ state, connection }: { state: ThreadState; connection?: ConnectionState }) {
  if (state === "running") {
    return (
      <span
        data-state={state}
        className={cn("inline-flex shrink-0 items-center gap-1.5 text-xs font-medium", stateTextClass(state))}
      >
        <span
          role="img"
          aria-label={stateLabels.running}
          title={stateLabels.running}
          className="inline-flex shrink-0 items-center"
        >
          <Spinner />
        </span>
        <span aria-hidden>{stateLabels.running}</span>
      </span>
    );
  }

  const label = state === "unavailable" ? unavailableLabel(connection) : stateLabels[state];

  return (
    <span
      data-state={state}
      className={cn("inline-flex shrink-0 items-center gap-1.5 text-xs font-medium", stateTextClass(state))}
    >
      <span aria-hidden className="dex-beacon" data-tone={stateBeaconTone(state, connection)} />
      <span>{label}</span>
    </span>
  );
}

const threadControl =
  "dex-inline-link inline-flex items-center gap-1 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:min-h-11 pointer-coarse:min-h-11";

export function ChildCard({ child }: { child: ChildThread }) {
  const botId = useBotId();
  const { state: streamState, connection } = useThreadStatus(child.thread.sessionId);
  const [reportsOpen, setReportsOpen] = useState(false);
  const rounds = [...child.rounds].filter(([, round]) => round.reports.length);
  const count = rounds.reduce((n, [, round]) => n + round.reports.length, 0);

  const botsQuery = useQuery(listBotsOptions());
  const ownerBotId = child.thread.botId ?? botId;
  const knownOwner = botsQuery.data?.bots.some((bot) => bot.id === ownerBotId) ?? false;

  const needSessionLookup =
    !child.thread.botId || (streamState === "unavailable" && connection === "ready" && knownOwner);

  const { data } = useQuery({
    ...listSessionsOptions({ path: { botId: ownerBotId } }),
    enabled: needSessionLookup,
  });

  const session = data?.sessions.find((entry) => entry.id === child.thread.sessionId);
  const thread = session ? { ...child.thread, botId: sessionBotId(session, ownerBotId) } : child.thread;
  const other = thread.botId && thread.botId !== botId ? (child.botName ?? thread.botId) : undefined;
  const body = useId();

  // Recover accurate running/idle state from session list when the parent stream has no live child entry.
  const state: ThreadState =
    streamState === "unavailable" && connection === "ready" && session
      ? session.busy
        ? "running"
        : "idle"
      : streamState;

  const railTone =
    state === "running"
      ? "running"
      : state === "attention"
        ? "review"
        : state === "idle"
          ? "done"
          : undefined;

  return (
    <section
      aria-label={`Child session: ${child.title}`}
      data-tone={railTone}
      className="dex-rail my-1.5 flex min-w-0 flex-col gap-1 py-1 text-sm"
    >
      <header className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
          <StateBadge state={state} connection={connection} />
          <span aria-hidden className="text-xs text-muted-foreground/50">
            ·
          </span>
          <span className="min-w-0 font-medium text-foreground [overflow-wrap:anywhere]">{child.title}</span>
          {other ? (
            <>
              <span aria-hidden className="text-xs text-muted-foreground/50">
                ·
              </span>
              <span className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{other}</span>
            </>
          ) : null}
        </div>
        <ThreadOpen
          thread={thread.botId ? thread : undefined}
          className={cn(threadControl, "ml-auto shrink-0")}
        >
          View session
        </ThreadOpen>
      </header>
      {count ? (
        <div className="min-w-0">
          <button
            type="button"
            aria-expanded={reportsOpen}
            aria-controls={body}
            onClick={() => setReportsOpen((prev) => !prev)}
            className={cn(threadControl, "-ml-1.5 cursor-pointer select-none")}
          >
            <ChevronRight
              aria-hidden
              className={cn(
                "size-3.5 shrink-0 duration-200 motion-safe:transition-transform",
                reportsOpen && "rotate-90",
              )}
            />
            {count} progress {count === 1 ? "report" : "reports"}
          </button>
          <div id={body} className="dex-collapse" data-open={reportsOpen} hidden={!reportsOpen}>
            <div className="min-h-0 overflow-hidden">
              <div className="dex-collapse-body mt-1 mb-1 space-y-2.5 border-l border-border pl-3">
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
                              className="font-mono text-xs text-muted-foreground tabular-nums"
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
            </div>
          </div>
        </div>
      ) : null}
    </section>
  );
}

/** A terminal event stays in the timeline. Its session opens from the child card. */
export function ResultLine({ item }: { item: SessionResultItem }) {
  const done = !item.status || item.status === "done";
  const failed = item.status === "failed";
  const diagnostic = failed ? [item.reason, item.text].filter(Boolean).join("\n\n") : "";
  let label = item.status;

  if (done) {
    if (item.reportKind === "final") label = "sent a final report";
    else if (item.reportKind === "progress") label = "reported progress";
    else label = "completed";
  }

  return (
    <header className="flex min-w-0 items-start gap-2 text-sm leading-5 text-muted-foreground">
      <CornerDownRight size={16} aria-hidden className="mt-0.5 shrink-0" />
      <div className="min-w-0 [overflow-wrap:anywhere]">
        <h3 className="font-normal">
          <span className="font-semibold text-foreground">{item.title}</span> {label}
          {item.reason && !failed ? `: ${item.reason}` : null}
        </h3>
        {diagnostic ? <FailureDetails text={diagnostic} /> : null}
        {!failed && item.text ? <ReportText text={item.text} /> : null}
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
