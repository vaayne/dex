import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQueries, useQuery, useMutation } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import type { Bot, Session } from "../api/generated/types.gen";
import {
  getMainSessionOptions,
  listBotsOptions,
  listSessionsOptions,
  archiveSessionMutation,
  unarchiveSessionMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useNow } from "../lib/clock";
import {
  parentName,
  refreshRunningSessions,
  sessionBotId,
  sessionKind,
  sessionState,
  sessionStateName,
  sessionTime,
} from "../lib/sessions";
import { queryClient } from "../lib/queries";
import { sessionKey, useRecentSessions } from "../lib/recent-sessions";
import { Empty, FramedPage, Panel, Section } from "../components/page";
import { Failure, Loading } from "../components/feedback";
import { BotAvatar } from "../components/bot-avatar";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { Input } from "../components/ui/input";
import { SessionStatusIcon } from "../components/session-status";
import { Select } from "../components/form";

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
  const bots = useQuery(listBotsOptions());
  const allBots = bots.data?.bots ?? [];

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
  const [archivedOpen, setArchivedOpen] = useState(false);
  const now = useNow();
  const visited = new Set(useRecentSessions().map(sessionKey));
  const botNames = new Map(allBots.map((bot) => [bot.id, bot.name]));
  const byKey = new Map<string, { session: Session & { botId: string }; sources: Set<string> }>();

  for (const [index, bot] of allBots.entries()) {
    const source = bot.id!;

    for (const item of lists[index]?.data?.sessions ?? []) {
      const botId = sessionBotId(item, source);
      const key = sessionKey({ botId, id: item.id });
      const existing = byKey.get(key);

      if (existing) {
        existing.sources.add(source);

        if (source === botId) existing.session = { ...item, botId };
      } else byKey.set(key, { session: { ...item, botId }, sources: new Set([source]) });
    }
  }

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

  const active = filtered.filter(({ session }) => !session.archivedAt);
  const archived = filtered.filter(({ session }) => session.archivedAt);
  const mainIDs = new Set(mains.flatMap((main) => (main.data ? [main.data.id] : [])));
  const byId = new Map(all.map(({ session }) => [session.id, session]));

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
      description="Find and manage sessions across your Bots. Automation runs are read-only."
      toolbar={
        <div className="flex flex-col gap-3">
          <Input
            type="search"
            aria-label="Search sessions"
            placeholder="Search title or Bot name"
            value={query}
            onChange={(event) => onQuery(event.target.value)}
          />
          <div role="group" aria-label="Filter by Bot" className="flex flex-wrap gap-1.5">
            {[{ id: undefined, name: "All bots" }, ...allBots].map(({ id, name }) => (
              <Button
                key={id ?? "all"}
                variant={id === botFilter ? "secondary" : "outline"}
                size="sm"
                aria-pressed={id === botFilter}
                onClick={() => onFilter(id)}
              >
                {name}{" "}
                <span className="text-muted-foreground tabular-nums">
                  {all.filter((row) => !row.session.archivedAt && forBot(row, id)).length}
                </span>
              </Button>
            ))}
          </div>
        </div>
      }
    >
      <Section
        title="All sessions"
        action={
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
        }
      >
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
        {active.length ? (
          <Panel>
            <ul>{active.map(render)}</ul>
          </Panel>
        ) : null}
        {bots.isPending || lists.some((list) => list.isPending) ? (
          <Loading />
        ) : (
          !active.length &&
          bots.isSuccess && (
            <Empty title="No matching sessions">
              Open a session for work that needs a clean context, or change the filters.
            </Empty>
          )
        )}
      </Section>
      {archived.length ? (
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
              <ul>{archived.map(render)}</ul>
            </Panel>
          ) : null}
        </Section>
      ) : null}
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

  const changeArchive = useMutation({
    ...(session.archivedAt ? unarchiveSessionMutation() : archiveSessionMutation()),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: [{ _id: "listSessions" }] }),
  });

  return (
    <li className="flex items-center gap-3 border-t border-border px-4 py-3.5 first:border-t-0">
      <SessionStatusIcon state={state} className="mt-0.5 self-start" />
      <Link
        to="/b/$botId/s/$sessionId"
        params={{ botId: botId, sessionId: String(session.id) }}
        className="min-w-0 flex-1 hover:underline"
      >
        <span className="block text-sm font-medium text-foreground [overflow-wrap:anywhere]">
          {session.title || "New session"}
        </span>
        <span className="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
          <BotAvatar bot={bot} className="size-3.5 rounded-sm text-xs" /> {bot.name} ·{" "}
          {sessionStateName[state]} · {parent === undefined ? kind : `Started by ${parent}`} ·{" "}
          {sessionTime(session.updatedAt)}
          {recent ? <Badge variant="secondary">Recently opened</Badge> : null}
        </span>
      </Link>
      {kind === "Session" || session.parentId !== undefined ? (
        <Button
          variant="ghost"
          size="sm"
          disabled={changeArchive.isPending}
          onClick={() =>
            changeArchive.mutate({
              path: { botId: botId, sessionId: session.id },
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
