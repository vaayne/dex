import { useBotSettings, useBotId } from "../lib/bot-scope";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery, useMutation } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import type { Session } from "../api/generated/types.gen";
import {
  getMainSessionOptions,
  listSessionsOptions,
  archiveSessionMutation,
  recordSessionOpenedMutation,
  unarchiveSessionMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useNow } from "../lib/clock";
import {
  activeSessionCount,
  parentName,
  refreshRunningSessions,
  sessionBotId,
  sessionKind,
  sessionState,
  sessionStateName,
  sessionTime,
  uniqueSessions,
} from "../lib/sessions";
import { refreshSessions } from "../lib/queries";
import { Empty, FramedPage, Panel, Section } from "../components/page";
import { Failure, Loading } from "../components/feedback";
import { Button } from "../components/ui/button";
import { SessionStatusIcon } from "../components/session-status";
import { Select } from "../components/form";

export function SessionsPage() {
  const botId = useBotId();
  const settings = useBotSettings(botId);

  const sessions = useQuery({
    ...listSessionsOptions({ path: { botId } }),
    refetchInterval: refreshRunningSessions,
    placeholderData: (previous) => previous,
  });

  const main = useQuery(getMainSessionOptions({ path: { botId } }));
  const [kind, setKind] = useState("All kinds");
  const [archivedOpen, setArchivedOpen] = useState(false);
  const name = settings.data?.bot.name ?? "dex";
  const everySession = sessions.data?.sessions ?? [];
  const now = useNow();

  const all = uniqueSessions(
    everySession.filter((s) => !s.archivedAt),
    botId,
  );

  const list = all.filter((s) => kind === "All kinds" || sessionKind(s) === kind);

  return (
    <FramedPage
      title="Sessions"
      description={`Sessions of ${name} apart from the main timeline. Each session has its own context. Sessions you open and child sessions that ${name} starts take messages. Automation runs are read-only.`}
    >
      <Section
        title="All sessions"
        caption={all.length ? `${activeSessionCount(list, botId, now)} active` : undefined}
        action={
          all.length ? (
            <Select
              aria-label="Kind"
              className="h-8 w-auto text-xs"
              value={kind}
              onChange={(event) => setKind(event.target.value)}
            >
              {["All kinds", "Session", "Automation"].map((value) => (
                <option key={value}>{value}</option>
              ))}
            </Select>
          ) : null
        }
      >
        {sessions.isPending ? (
          <Loading />
        ) : sessions.isError ? (
          <Failure
            title="Could not load sessions"
            error={sessions.error}
            retry={() => void sessions.refetch()}
          />
        ) : list.length ? (
          <Panel>
            <ul>
              {list.map((session) => (
                <SessionRow
                  key={`${sessionBotId(session, botId)}:${session.id}`}
                  session={session}
                  now={now}
                  parent={parentName(session, main.data?.id, everySession)}
                />
              ))}
            </ul>
          </Panel>
        ) : all.length ? (
          <Empty title="No sessions of this kind">Choose All kinds to see every session.</Empty>
        ) : (
          <Empty title="No sessions yet">
            Your sessions, child sessions that {name} starts, and automation runs show here. Use New session
            for work that needs a clean context.
          </Empty>
        )}
      </Section>
      {everySession.some((session) => session.archivedAt) ? (
        <Section
          title="Archived"
          action={
            <Button
              variant="ghost"
              size="sm"
              aria-expanded={archivedOpen}
              onClick={() => setArchivedOpen(!archivedOpen)}
            >
              {archivedOpen ? "Hide archived" : "Show archived"}
            </Button>
          }
        >
          {archivedOpen ? (
            <Panel>
              <ul>
                {everySession
                  .filter((session) => session.archivedAt)
                  .map((session) => (
                    <SessionRow
                      key={`${sessionBotId(session, botId)}:${session.id}`}
                      session={session}
                      now={now}
                      parent={parentName(session, main.data?.id, everySession)}
                    />
                  ))}
              </ul>
            </Panel>
          ) : null}
        </Section>
      ) : null}
    </FramedPage>
  );
}

function SessionRow({ session, parent, now }: { session: Session; parent?: string; now: number }) {
  const botId = useBotId();
  const kind = sessionKind(session);
  const state = sessionState(session, now);

  const ownerBotId = sessionBotId(session, botId);
  const opened = useMutation(recordSessionOpenedMutation());

  const changeArchive = useMutation({
    ...(session.archivedAt ? unarchiveSessionMutation() : archiveSessionMutation()),
    onSuccess: () => refreshSessions(botId),
  });

  return (
    <li className="flex items-center gap-3 border-t border-border px-4 py-3.5 first:border-t-0">
      <SessionStatusIcon state={state} className="mt-0.5 self-start" />
      <Link
        to="/b/$botId/s/$sessionId"
        params={{ botId: ownerBotId, sessionId: String(session.id) }}
        onClick={() => opened.mutate({ path: { botId: ownerBotId, sessionId: session.id } })}
        className="min-w-0 flex-1 hover:underline"
      >
        <span className="block text-sm font-medium text-foreground [overflow-wrap:anywhere]">
          {session.title || "New session"}
        </span>
        <span className="mt-0.5 block text-xs text-muted-foreground">
          {sessionStateName[state]} · {parent === undefined ? kind : `Started by ${parent}`} ·{" "}
          {sessionTime(session.updatedAt)}
        </span>
      </Link>
      {kind === "Session" ? (
        <Button
          variant="ghost"
          size="sm"
          disabled={changeArchive.isPending}
          onClick={() =>
            changeArchive.mutate({
              path: { botId: ownerBotId, sessionId: session.id },
            })
          }
        >
          {session.archivedAt ? "Restore" : "Archive"}
        </Button>
      ) : null}
      {changeArchive.isError ? (
        <span role="alert" className="text-xs text-red">
          Could not change session.
        </span>
      ) : null}
      <ChevronRight size={16} className="shrink-0 text-muted-foreground" />
    </li>
  );
}
