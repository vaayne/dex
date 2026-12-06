import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight, Plus, Search } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { listBotsOptions, listSessionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { BotAvatar } from "../components/bot-avatar";
import { BotCreateDialog } from "../components/bot-create-dialog";
import { Failure, Loading } from "../components/feedback";
import { FramedPage, Panel, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import { boardAttentionOptions, botStatus } from "../lib/board-attention";
import { playHaptic } from "../lib/native-host";
import { cn } from "../lib/utils";

export function BotsPage() {
  const { openSearch } = useContext(ShellContext);
  const [creating, setCreating] = useState(false);
  const bots = useQuery(listBotsOptions());
  const attention = useQuery(boardAttentionOptions());

  return (
    <FramedPage
      headerTitle="Bots"
      title="Bots"
      actions={
        <>
          <Button
            variant="outline"
            size="icon"
            aria-label="Search bots and sessions"
            aria-haspopup="dialog"
            onClick={openSearch}
            className="size-10"
          >
            <Search aria-hidden />
          </Button>
          <Button variant="secondary" onClick={() => setCreating(true)} className="h-10">
            <Plus aria-hidden /> New bot
          </Button>
        </>
      }
    >
      {bots.isPending ? (
        <Loading />
      ) : bots.isError ? (
        <Failure title="Could not load bots" error={bots.error} retry={() => void bots.refetch()} />
      ) : (
        <Panel>
          <ul aria-label="Bots" className="divide-y divide-border">
            {bots.data.bots.map((bot) => (
              <BotListItem key={bot.id} bot={bot} status={botStatus(bot.id!, attention.data, bot.activity)} />
            ))}
          </ul>
        </Panel>
      )}
      {creating ? <BotCreateDialog onClose={() => setCreating(false)} /> : null}
    </FramedPage>
  );
}

function BotListItem({ bot, status }: { bot: Bot; status: ReturnType<typeof botStatus> }) {
  const botId = bot.id!;
  const sessions = useQuery(listSessionsOptions({ path: { botId } }));
  const recent = (sessions.data?.sessions ?? []).filter((s) => !s.archivedAt && !s.main).slice(0, 2);

  return (
    <li className="py-1">
      <Link
        to="/b/$botId"
        params={{ botId }}
        onClick={() => playHaptic("selection")}
        className="flex min-h-14 items-center gap-3 rounded-md px-3 py-2 hover:bg-accent active:bg-accent"
      >
        <BotAvatar bot={bot} className="size-9 shrink-0 text-sm" />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium">{bot.name}</span>
          {status ? (
            <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
              <span
                aria-hidden
                className={cn("size-1.5 rounded-full", status === "needs" ? "bg-orange" : "bg-primary")}
              />
              {status === "needs" ? "Needs attention" : "Working"}
            </span>
          ) : null}
        </span>
        <ChevronRight className="size-4 text-muted-foreground" aria-hidden />
      </Link>
      {recent.length > 0 ? (
        <div className="mr-3 mb-2 ml-12 flex flex-col gap-1 border-l border-border pl-3">
          {recent.map((session) => {
            const sid = String(session.id);
            const title = session.title?.trim() || `Session #${sid}`;

            return (
              <Link
                key={sid}
                to="/b/$botId/s/$sessionId"
                params={{ botId, sessionId: sid }}
                onClick={() => playHaptic("selection")}
                className="flex min-h-9 items-center justify-between gap-2 rounded-md px-2 text-xs text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                <span className="min-w-0 flex-1 truncate">{title}</span>
                <ChevronRight className="size-3.5 shrink-0 opacity-60" aria-hidden />
              </Link>
            );
          })}
        </div>
      ) : null}
    </li>
  );
}
