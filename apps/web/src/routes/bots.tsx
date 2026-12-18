import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight, Plus, Search } from "lucide-react";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { BotAvatar } from "../components/bot-avatar";
import { BotCreateDialog } from "../components/bot-create-dialog";
import { Failure, Loading } from "../components/feedback";
import { FramedPage, Panel, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import { boardAttentionOptions, botStatus } from "../lib/board-attention";
import { playHaptic } from "../lib/native-host";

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
            {bots.data.bots.map((bot) => {
              const status = botStatus(bot.id!, attention.data, bot.activity);

              return (
                <li key={bot.id}>
                  <Link
                    to="/b/$botId"
                    params={{ botId: bot.id! }}
                    onClick={() => playHaptic("selection")}
                    className="flex min-h-14 items-center gap-3 rounded-md px-3 py-2 hover:bg-accent active:bg-accent"
                  >
                    <BotAvatar bot={bot} className="size-9 shrink-0 text-sm" />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-medium">{bot.name}</span>
                      {status === "needs" ? (
                        <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
                          <span aria-hidden className="size-1.5 rounded-full bg-orange-solid" />
                          Needs attention
                        </span>
                      ) : null}
                    </span>
                    {status === "working" ? (
                      <span
                        role="img"
                        aria-label="Working"
                        title="Working"
                        className="size-2 shrink-0 animate-pulse rounded-full bg-primary"
                      />
                    ) : null}
                    <ChevronRight className="size-4 text-muted-foreground" aria-hidden />
                  </Link>
                </li>
              );
            })}
          </ul>
        </Panel>
      )}
      {creating ? <BotCreateDialog onClose={() => setCreating(false)} /> : null}
    </FramedPage>
  );
}
