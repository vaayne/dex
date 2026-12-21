import { useState } from "react";
import { formatDistanceToNow } from "date-fns";
import { Link } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import { Check, ChevronDown, ChevronRight, ExternalLink } from "lucide-react";
import type { AutomationResultSummary, BoardAttentionSession } from "../api/generated/types.gen";
import { sendMessage } from "../api/generated/sdk.gen";
import { playHaptic } from "../lib/native-host";
import { refreshBoardAttention, refreshSessions } from "../lib/queries";
import { useContinueResult, useDismissResults, useReadResults } from "../lib/automation-results";
import { cn, newId } from "../lib/utils";
import { BotAvatar, BotMeta, type RowBotIdentity } from "./bot-avatar";
import { MarkdownBody } from "./markdown-body";
import { Failure } from "./feedback";
import { Button, buttonVariants } from "./ui/button";

export type ResultGroup = {
  automationId: string;
  automationName: string;
  botId: string;
  runs: AutomationResultSummary[];
  hasFailure: boolean;
  hasUnread: boolean;
};

export function groupResults(items: AutomationResultSummary[]): ResultGroup[] {
  const byAutomation = new Map<string, ResultGroup>();

  for (const item of items) {
    const existing = byAutomation.get(item.automationId);

    if (existing) {
      existing.runs.push(item);

      if (item.outcome === "failed") existing.hasFailure = true;

      if (!item.read) existing.hasUnread = true;
    } else {
      byAutomation.set(item.automationId, {
        automationId: item.automationId,
        automationName: item.automationName,
        botId: item.botId,
        runs: [item],
        hasFailure: item.outcome === "failed",
        hasUnread: !item.read,
      });
    }
  }

  return Array.from(byAutomation.values());
}

function firstLine(text: string) {
  const trimmed = text.trim();

  if (!trimmed) return "";

  const newline = trimmed.indexOf("\n");
  const line = newline === -1 ? trimmed : trimmed.slice(0, newline).trim();

  return line
    .replace(/^#{1,6}\s+/, "")
    .replace(/\*\*(.+?)\*\*/g, "$1")
    .replace(/`([^`]+)`/g, "$1")
    .trim();
}

function shortTime(timestamp: number) {
  return formatDistanceToNow(timestamp, { addSuffix: true });
}

export function QuestionRow({
  bot,
  session,
  onNavigate,
  questionId,
  text,
  options,
}: {
  bot: RowBotIdentity;
  session: BoardAttentionSession;
  onNavigate?: () => void;
  questionId: string;
  text: string;
  options: string[];
}) {
  const answer = useMutation({
    mutationFn: (choice: string) =>
      sendMessage({
        path: { botId: bot.id, sessionId: session.id },
        body: { id: newId(), text: choice, answersQuestionId: questionId },
        throwOnError: true,
      }),
    onSuccess: () => {
      playHaptic("success");

      return Promise.all([refreshBoardAttention(), refreshSessions(bot.id)]);
    },
  });

  const uniqueOptions = Array.from(new Set(options));

  const summary = (
    <div className="flex items-start gap-2.5">
      {!onNavigate && (
        <>
          <span aria-hidden className="mt-2 size-1.5 shrink-0 rounded-full bg-orange-solid" />
          <BotAvatar bot={bot} className="mt-0.5 size-5 text-xs" />
        </>
      )}
      <div className="min-w-0 flex-1">
        <p className="whitespace-pre-wrap break-words text-sm font-medium text-foreground">{text}</p>
        {onNavigate ? (
          <BotMeta bot={bot} suffix={session.main ? "Main" : session.title || "Session"} />
        ) : (
          <p className="mt-0.5 text-xs text-muted-foreground">
            {bot.name} · {session.main ? "Main" : session.title || "Session"}
          </p>
        )}
      </div>
    </div>
  );

  const target = session.main
    ? { to: "/b/$botId" as const, params: { botId: bot.id } }
    : { to: "/b/$botId/s/$sessionId" as const, params: { botId: bot.id, sessionId: String(session.id) } };

  if (onNavigate)
    return (
      <li>
        <Link
          {...target}
          activeOptions={{ exact: true, includeSearch: false }}
          onClick={onNavigate}
          data-activity-row
          className="block rounded-lg px-2 py-2 transition-colors hover:bg-muted aria-[current=page]:bg-sidebar-accent/70"
        >
          {summary}
        </Link>
      </li>
    );

  return (
    <li className="space-y-2.5 px-2 py-3">
      {summary}
      <div className="flex flex-wrap items-center gap-2 pl-8">
        {uniqueOptions.map((choice) => (
          <Button
            key={choice}
            size="sm"
            variant="secondary"
            className={`${controlSize} h-auto max-w-full whitespace-normal [overflow-wrap:anywhere]`}
            disabled={answer.isPending}
            onClick={() => answer.mutate(choice)}
          >
            {choice}
          </Button>
        ))}
        <Link {...target} className={buttonVariants({ variant: "ghost", size: "sm" })}>
          Open session
        </Link>
      </div>
      {answer.error ? (
        <div className="pl-8">
          <Failure title="Could not send answer" error={answer.error} />
        </div>
      ) : null}
    </li>
  );
}

const controlSize = "max-sm:min-h-11 pointer-coarse:min-h-11";

const resultDate = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  hour: "numeric",
  minute: "2-digit",
});

function ResultTime({ at, className }: { at: number; className?: string }) {
  return (
    <time
      dateTime={new Date(at).toISOString()}
      title={shortTime(at)}
      className={cn("shrink-0 text-xs whitespace-nowrap text-muted-foreground tabular-nums", className)}
    >
      {resultDate.format(at)}
    </time>
  );
}

function SelectResult({
  runId,
  label,
  checked,
  disabled,
  onSelect,
}: {
  runId: string;
  label: string;
  checked: boolean;
  disabled: boolean;
  onSelect: (runId: string, checked: boolean) => void;
}) {
  return (
    <label className="grid size-11 shrink-0 cursor-pointer place-items-center rounded-md hover:bg-accent sm:size-8 pointer-coarse:size-11">
      <input
        type="checkbox"
        data-run-id={runId}
        aria-label={label}
        checked={checked}
        disabled={disabled}
        className="size-4 cursor-pointer accent-primary focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:opacity-50"
        onChange={(event) => onSelect(runId, event.currentTarget.checked)}
      />
    </label>
  );
}

export function ResultGroupRow({
  group,
  bot,
  selected,
  onSelect,
  pending,
}: {
  group: ResultGroup;
  bot: RowBotIdentity;
  selected: ReadonlySet<string>;
  onSelect: (runId: string, checked: boolean) => void;
  pending: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const latest = group.runs[0];
  const earlier = group.runs.slice(1);
  const read = useReadResults();
  const dismiss = useDismissResults();
  const next = useContinueResult();
  const dismissGroup = () => dismiss.mutate(group.runs.map((run) => run.runId));

  const unreadRunIds = group.runs.filter((run) => !run.read).map((run) => run.runId);

  const toggle = () => {
    const opening = !expanded;
    setExpanded(opening);

    if (opening && group.hasUnread && !read.isPending && !pending && !selected.size) {
      read.mutate(unreadRunIds);
    }
  };

  if (!latest) return null;

  const preview = firstLine(latest.summary);
  const busy = pending || dismiss.isPending || next.isPending;
  const selecting = selected.size > 0;

  return (
    <li className="px-0.5 py-1">
      <div className="flex items-start gap-1 rounded-lg py-1 transition-colors hover:bg-muted">
        <SelectResult
          runId={latest.runId}
          label={`Select latest result for ${group.automationName}`}
          checked={selected.has(latest.runId)}
          disabled={busy}
          onSelect={onSelect}
        />
        <button
          type="button"
          aria-expanded={expanded}
          onClick={toggle}
          className={`flex min-w-0 flex-1 items-start gap-2 rounded-lg px-1 py-2 text-left ${controlSize}`}
        >
          <BotAvatar bot={bot} className="mt-0.5 size-5 text-xs" />
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex items-start gap-2">
              <span
                className={cn(
                  "min-w-0 flex-1 text-sm font-medium text-foreground [overflow-wrap:anywhere]",
                  !expanded && "line-clamp-2",
                )}
              >
                {group.automationName}
              </span>
              {expanded ? (
                <ChevronDown className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
              ) : (
                <ChevronRight className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
              )}
            </div>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              {group.hasUnread ? <span className="text-xs font-medium text-orange">Unread</span> : null}
              {group.runs.length > 1 ? (
                <span className="rounded-sm bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground">
                  ×{group.runs.length}
                </span>
              ) : null}
              {group.hasFailure ? (
                <span className="rounded-sm bg-red-tint px-1.5 py-0.5 text-xs font-medium text-red">
                  Failed
                </span>
              ) : null}
              <ResultTime at={latest.createdAt} className="ml-auto" />
            </div>
            {!expanded && preview ? (
              <p className="line-clamp-2 text-sm text-muted-foreground [overflow-wrap:anywhere]">{preview}</p>
            ) : null}
          </div>
        </button>
        {!expanded ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={`Mark ${group.automationName} done`}
            title="Done"
            disabled={busy || selecting}
            className={`${controlSize} shrink-0 max-sm:min-w-11 pointer-coarse:min-w-11`}
            onClick={dismissGroup}
          >
            <Check className="size-4" />
          </Button>
        ) : null}
      </div>

      {expanded ? (
        <div className="min-w-0 space-y-3 px-2 pb-3 sm:pl-10">
          {latest.summary ? (
            <MarkdownBody content={latest.summary} />
          ) : (
            <p className="text-sm text-muted-foreground">No summary.</p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" className={controlSize} disabled={busy || selecting} onClick={dismissGroup}>
              {group.runs.length > 1 ? `Done (${group.runs.length})` : "Done"}
            </Button>
            {latest.sessionId ? (
              <Button
                size="sm"
                variant="secondary"
                className={controlSize}
                disabled={busy}
                onClick={() => next.mutate({ result: latest })}
              >
                Continue in session
              </Button>
            ) : null}
            {latest.sessionId ? (
              <Link
                to="/b/$botId/s/$sessionId"
                params={{ botId: latest.botId, sessionId: String(latest.sessionId) }}
                className={buttonVariants({ variant: "ghost", size: "sm", className: controlSize })}
              >
                Run transcript
                <ExternalLink className="size-3" />
              </Link>
            ) : null}
            <Link
              to="/b/$botId/automations/$automationId"
              params={{ botId: latest.botId, automationId: latest.automationId }}
              className={buttonVariants({ variant: "ghost", size: "sm", className: controlSize })}
            >
              Automation
            </Link>
          </div>
          {read.isError ? (
            <Failure
              title="Could not mark result read"
              error={read.error}
              retry={unreadRunIds.length ? () => read.mutate(unreadRunIds) : undefined}
            />
          ) : null}
          {next.error ? <Failure title="Could not continue in session" error={next.error} /> : null}

          {earlier.length > 0 ? (
            <div className="border-t border-border pt-2.5">
              <p className="mb-1.5 text-xs font-medium text-muted-foreground">Earlier ({earlier.length})</p>
              <ul className="divide-y divide-border">
                {earlier.map((run, index) => (
                  <li key={run.runId} className="flex items-start gap-1 py-1">
                    <SelectResult
                      runId={run.runId}
                      label={`Select earlier result ${index + 1} for ${group.automationName}`}
                      checked={selected.has(run.runId)}
                      disabled={busy}
                      onSelect={onSelect}
                    />
                    {run.sessionId ? (
                      <Link
                        to="/b/$botId/s/$sessionId"
                        params={{ botId: run.botId, sessionId: String(run.sessionId) }}
                        className={`flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 gap-y-1 rounded-lg px-1 py-2 text-sm transition-colors hover:bg-muted ${controlSize}`}
                      >
                        <span className="min-w-0 [overflow-wrap:anywhere]">
                          {firstLine(run.summary) || "Open session"}
                        </span>
                        {!run.read ? <span className="text-xs font-medium text-orange">Unread</span> : null}
                        {run.outcome === "failed" ? (
                          <span className="text-xs font-medium text-red">Failed</span>
                        ) : null}
                        <ResultTime at={run.createdAt} />
                      </Link>
                    ) : (
                      <div
                        className={`flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 gap-y-1 px-1 py-2 text-sm ${controlSize}`}
                      >
                        <span className="min-w-0 [overflow-wrap:anywhere]">
                          {firstLine(run.summary) || "No summary"}
                        </span>
                        {!run.read ? <span className="text-xs font-medium text-orange">Unread</span> : null}
                        {run.outcome === "failed" ? (
                          <span className="text-xs font-medium text-red">Failed</span>
                        ) : null}
                        <ResultTime at={run.createdAt} />
                      </div>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Dismiss earlier run"
                      className={`${controlSize} shrink-0 max-sm:min-w-11 pointer-coarse:min-w-11`}
                      disabled={busy || selecting}
                      onClick={() => dismiss.mutate(run.runId)}
                    >
                      <Check className="size-4" />
                    </Button>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </div>
      ) : null}
      {dismiss.error ? <Failure title="Could not mark done" error={dismiss.error} /> : null}
    </li>
  );
}
