import { useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQueries, useQuery } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import type { Bot, Session } from "../api/generated/types.gen";
import {
  getMainSessionOptions,
  listBotsOptions,
  listSessionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { useNow } from "../lib/clock";
import { useNavigation } from "../lib/navigation-model";
import {
  parentName,
  refreshRunningSessions,
  indexSessions,
  sessionKind,
  sessionState,
  sessionStateName,
  sessionTime,
} from "../lib/sessions";
import { sessionKey, useRecentSessions } from "../lib/recent-sessions";
import { cancelHoverPrefetch, prefetchSession, scheduleHoverPrefetch } from "../lib/prefetch";
import { Empty, FramedPage, Panel } from "../components/page";
import { Failure, Loading } from "../components/feedback";
import { BotAvatar } from "../components/bot-avatar";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { Input } from "../components/ui/input";
import { SessionStatusIcon } from "../components/session-status";
import { Select } from "../components/form";
import { cn } from "../lib/utils";
import { useListKeyboard } from "../lib/use-list-keyboard";

export function SessionsPage({
  botFilter,
  query,
  onFilter,
  onQuery,
}: {
  botFilter?: string;
  query: string;
  onFilter: (bot?: string) => void;
  onQuery: (query: string) => void;
}) {
  const search = useRef<HTMLInputElement>(null);
  const listRef = useListKeyboard({ search });
  const bots = useQuery(listBotsOptions());
  const allBots = bots.data?.bots ?? [];
  const { groups: navGroups } = useNavigation();

  const lists = useQueries({
    queries: allBots.map((bot) => ({
      ...listSessionsOptions({ path: { botId: bot.id! } }),
      refetchInterval: refreshRunningSessions,
    })),
  });

  const mains = useQueries({
    queries: allBots.map((bot) => getMainSessionOptions({ path: { botId: bot.id! } })),
  });

  const [kind, setKind] = useState("All kinds");
  const now = useNow();
  const visited = new Set(useRecentSessions().map(sessionKey));
  const botNames = new Map(allBots.map((bot) => [bot.id, bot.name]));
  const needsKeys = new Set(navGroups.needs.map(sessionKey));
  const runningKeys = new Set(navGroups.running.map(sessionKey));
  const unreadKeys = new Set(navGroups.unreadDone.map(sessionKey));

  const byKey = indexSessions(
    allBots,
    lists.map((list) => list.data?.sessions),
  );

  const all = Array.from(byKey.values()).toSorted((a, b) => b.session.updatedAt - a.session.updatedAt);

  const forBot = (row: (typeof all)[number], bot?: string) =>
    !bot || row.session.botId === bot || row.sources.has(bot);

  const needle = query.trim().toLowerCase();

  const filtered = all.filter(
    (row) =>
      forBot(row, botFilter) &&
      [row.session.title || "New session", botNames.get(row.session.botId) ?? row.session.botId].some(
        (text) => text.toLowerCase().includes(needle),
      ) &&
      (kind === "All kinds" || sessionKind(row.session) === kind),
  );

  const mainIDs = new Set(mains.flatMap((main) => (main.data ? [main.data.id] : [])));
  const byId = new Map(all.map(({ session }) => [session.id, session]));

  const mainRows: typeof filtered = [];
  const needsRows: typeof filtered = [];
  const runningRows: typeof filtered = [];
  const unreadRows: typeof filtered = [];
  const recentRows: typeof filtered = [];

  for (const row of filtered) {
    const key = sessionKey(row.session);
    const state = sessionState(row.session, now);

    if (row.session.main) mainRows.push(row);
    else if (state === "attention" || state === "failed" || state === "stalled" || needsKeys.has(key))
      needsRows.push(row);
    else if (state === "running" || state === "queued" || runningKeys.has(key)) runningRows.push(row);
    else if (unreadKeys.has(key)) unreadRows.push(row);
    else recentRows.push(row);
  }

  const sections: { key: string; label: string; rows: typeof filtered; dot?: string }[] = [
    { key: "main", label: "Main chats", rows: mainRows },
    { key: "needs", label: "Needs you", rows: needsRows, dot: "bg-orange-solid" },
    { key: "running", label: "Running", rows: runningRows, dot: "bg-green-solid motion-safe:animate-pulse" },
    { key: "unread", label: "Unread", rows: unreadRows, dot: "bg-blue-solid" },
    { key: "recent", label: "Recent", rows: recentRows },
  ].filter((section) => section.rows.length > 0);

  const render = ({ session }: (typeof all)[number]) => {
    const parent = session.parentId === undefined ? undefined : byId.get(session.parentId);

    return (
      <SessionRow
        key={sessionKey(session)}
        session={session}
        now={now}
        parent={parentName(
          session,
          session.parentId !== undefined && mainIDs.has(session.parentId) ? session.parentId : undefined,
          parent ? [parent] : [],
        )}
        recent={visited.has(sessionKey(session))}
        bot={{ id: session.botId, name: botNames.get(session.botId) ?? session.botId }}
      />
    );
  };

  return (
    <FramedPage
      headerTitle="All sessions"
      title="All sessions"
      description="Find and manage sessions across your Bots."
      toolbar={
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <Input
              ref={search}
              type="search"
              aria-label="Search sessions"
              placeholder="Search title or Bot name"
              value={query}
              onChange={(event) => onQuery(event.target.value)}
              className="h-10 flex-1"
            />
            <Select
              aria-label="Kind"
              className="h-10 w-full sm:w-auto sm:text-xs"
              value={kind}
              onChange={(event) => setKind(event.target.value)}
            >
              {["All kinds", "Session", "Automation"].map((value) => (
                <option key={value}>{value}</option>
              ))}
            </Select>
          </div>
          <div role="group" aria-label="Filter by Bot" className="flex flex-wrap gap-1.5">
            {[{ id: undefined, name: "All bots" }, ...allBots].map(({ id, name }) => (
              <Button
                key={id ?? "all"}
                variant={id === botFilter ? "secondary" : "outline"}
                size="sm"
                aria-pressed={id === botFilter}
                onClick={() => onFilter(id)}
                className="rounded-full"
              >
                {name}{" "}
                <span className="text-muted-foreground tabular-nums">
                  {all.filter((row) => forBot(row, id)).length}
                </span>
              </Button>
            ))}
          </div>
        </div>
      }
    >
      <div ref={listRef} className="flex flex-col gap-5">
        {bots.isError ? (
          <Failure title="Could not load bots" error={bots.error} retry={() => void bots.refetch()} />
        ) : null}
        {lists.map((list, index) =>
          list.isError ? (
            <Failure
              key={allBots[index]?.id}
              title={`Could not load sessions for ${allBots[index]?.name}`}
              error={list.error}
              retry={() => void list.refetch()}
            />
          ) : null,
        )}
        {sections.map((section) => (
          <section key={section.key} aria-label={section.label} className="flex flex-col gap-2">
            <h2 className="flex items-center gap-1.5 px-1 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              {section.dot ? (
                <span aria-hidden className={cn("size-2 shrink-0 rounded-full", section.dot)} />
              ) : null}
              <span>{section.label}</span>
              <span className="font-normal tabular-nums">{section.rows.length}</span>
            </h2>
            <Panel>
              <ul>{section.rows.map(render)}</ul>
            </Panel>
          </section>
        ))}
        {bots.isPending || lists.some((list) => list.isPending) ? (
          <Loading />
        ) : (
          !filtered.length &&
          bots.isSuccess && (
            <Empty title="No matching sessions">
              Open a session for work that needs a clean context, or change the filters.
            </Empty>
          )
        )}
      </div>
    </FramedPage>
  );
}

function SessionRow({
  session,
  parent,
  now,
  bot,
  recent,
}: {
  session: Session & { botId: string };
  parent?: string;
  now: number;
  bot: Pick<Bot, "id" | "name">;
  recent: boolean;
}) {
  const { botId } = session;
  const kind = sessionKind(session);
  const state = sessionState(session, now);

  return (
    <li className="flex items-center gap-3 border-t border-border px-4 first:border-t-0">
      <span className="flex w-7 shrink-0 items-center justify-center">
        <SessionStatusIcon state={state} />
      </span>
      <Link
        data-list-row
        to="/b/$botId/s/$sessionId"
        params={{ botId: botId, sessionId: String(session.id) }}
        onPointerEnter={() =>
          scheduleHoverPrefetch(`sessions-row:${botId}:${session.id}`, () =>
            prefetchSession(botId, session.id),
          )
        }
        onPointerLeave={() => cancelHoverPrefetch(`sessions-row:${botId}:${session.id}`)}
        onPointerDown={() => prefetchSession(botId, session.id)}
        className="dex-nav-row flex min-w-0 flex-1 flex-col justify-center py-3.5 hover:underline dex-touch:min-h-dex-row"
      >
        <span className="block text-sm font-medium text-foreground [overflow-wrap:anywhere]">
          {session.title || "New session"}
        </span>
        <span className="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
          <BotAvatar bot={bot} className="size-5 rounded-md text-xs" /> {bot.name} · {sessionStateName[state]}{" "}
          · {parent === undefined ? kind : `Started by ${parent}`} · {sessionTime(session.updatedAt)}
          {recent ? <Badge variant="secondary">Recently opened</Badge> : null}
        </span>
      </Link>
      <ChevronRight size={16} className="shrink-0 text-muted-foreground" />
    </li>
  );
}
