import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useLocation } from "@tanstack/react-router";
import { sendMessage } from "../api/generated/sdk.gen";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import type { BoardAttentionQuestion, BoardAttentionSession } from "../api/generated/types.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { refreshBoardAttention, refreshSessions } from "../lib/queries";
import { cn, newId } from "../lib/utils";
import { Failure } from "./feedback";
import { Button, buttonVariants } from "./ui/button";

export interface QuestionAlertItem {
  session: BoardAttentionSession;
  question: BoardAttentionQuestion;
}

export function visibleQuestionAlerts(
  sessions: BoardAttentionSession[] | undefined,
  pathname: string,
): QuestionAlertItem[] {
  if (pathname === "/board") return [];
  const current = /^\/b\/([^/]+)(?:\/s\/(\d+))?(?:\/|$)/.exec(pathname);
  const currentBot = current ? decodeURIComponent(current[1]) : undefined;
  const currentSessionId = current?.[2];
  const onBotMain = current !== null && currentSessionId === undefined && /^\/b\/[^/]+\/?$/.test(pathname);

  return (sessions ?? []).flatMap((session) => {
    if (!session.question) return [];

    const sameSession =
      currentBot === session.botId && (session.main ? onBotMain : currentSessionId === String(session.id));

    if (sameSession) return [];

    return [{ session, question: session.question }];
  });
}

export function QuestionAlerts() {
  const board = useQuery(boardAttentionOptions());
  const bots = useQuery(listBotsOptions());
  const location = useLocation();
  const items = visibleQuestionAlerts(board.data?.sessions, location.pathname);

  if (items.length === 0) return null;

  return (
    <aside
      aria-label="Questions waiting for you"
      className="shrink-0 border-b border-border bg-card px-4 py-3"
    >
      <div
        className={cn("mx-auto max-w-3xl space-y-2.5", items.length > 2 && "max-h-64 overflow-y-auto pr-1")}
      >
        {items.map(({ session, question }) => {
          const bot = bots.data?.bots.find((item) => item.id === session.botId);

          return (
            <QuestionAlert
              key={question.id}
              session={session}
              question={question}
              botName={bot?.name ?? session.botId}
            />
          );
        })}
      </div>
    </aside>
  );
}

function QuestionAlert({
  session,
  question,
  botName,
}: {
  session: BoardAttentionSession;
  question: BoardAttentionQuestion;
  botName: string;
}) {
  const answer = useMutation({
    mutationFn: (choice: string) =>
      sendMessage({
        path: { botId: session.botId, sessionId: session.id },
        body: { id: newId(), text: choice, answersQuestionId: question.id },
        throwOnError: true,
      }),
    onSuccess: () => Promise.all([refreshBoardAttention(), refreshSessions(session.botId)]),
  });

  const uniqueOptions = Array.from(new Set(question.options));
  const sessionLabel = session.main ? "Main" : session.title || "Session";
  const sourceLabel = `${botName} · ${session.taskKey ? `${session.taskKey} · ` : ""}${sessionLabel}`;

  return (
    <article aria-label={sourceLabel} className="rounded-md border border-border bg-background p-3">
      <div className="flex items-start gap-2">
        <span aria-hidden className="mt-1.5 size-1.5 shrink-0 rounded-full bg-orange" />
        <div className="min-w-0 flex-1">
          <p className="text-xs text-muted-foreground">{sourceLabel}</p>
          <p className="mt-1 whitespace-pre-wrap break-words text-sm font-medium text-foreground">
            {question.text}
          </p>
        </div>
      </div>
      <div className="mt-2.5 flex flex-wrap items-center gap-2 pl-3.5">
        {uniqueOptions.map((choice) => (
          <Button
            key={choice}
            size="sm"
            variant="secondary"
            className="h-auto max-w-full whitespace-normal [overflow-wrap:anywhere]"
            disabled={answer.isPending}
            onClick={() => answer.mutate(choice)}
          >
            {choice}
          </Button>
        ))}
        {session.main ? (
          <Link
            className={buttonVariants({ variant: "ghost", size: "sm" })}
            to="/b/$botId"
            params={{ botId: session.botId }}
          >
            Open session
          </Link>
        ) : (
          <Link
            className={buttonVariants({ variant: "ghost", size: "sm" })}
            to="/b/$botId/s/$sessionId"
            params={{ botId: session.botId, sessionId: String(session.id) }}
          >
            Open session
          </Link>
        )}
      </div>
      {answer.error ? (
        <div className="mt-2 pl-3.5">
          <Failure title="Could not send answer" error={answer.error} />
        </div>
      ) : null}
    </article>
  );
}
