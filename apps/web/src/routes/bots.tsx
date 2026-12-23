import { useContext, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ChevronRight, Plus, Search } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { BotCreateDialog } from "../components/bot-create-dialog";
import { Failure, Loading } from "../components/feedback";
import { Empty, FramedPage, Panel, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useNavigation } from "../lib/navigation-model";
import { QuotaButton } from "../components/provider-quota";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchBot, scheduleHoverPrefetch } from "../lib/prefetch";

function botActivitySummary(bot: Bot) {
  const active = bot.activity?.activeSessions ?? 0;

  if (active > 0) return `${active} active ${active === 1 ? "session" : "sessions"}`;

  const channels = bot.activity?.runningChannels ?? 0;

  if (channels > 0) return `${channels} running ${channels === 1 ? "channel" : "channels"}`;

  return bot.modelId || undefined;
}

export function BotsPage() {
  const { openSearch, phone } = useContext(ShellContext);
  const avatarSize = phone || globalThis.document?.documentElement.classList.contains("dex-mobile") ? 40 : 32;
  const [creating, setCreating] = useState(false);
  const [query, setQuery] = useState("");
  const { bots, model } = useNavigation();
  const byId = new Map(model.bots.map((bot) => [bot.id, bot]));

  const needle = query.trim().toLowerCase();

  const visible = (bots.data?.bots ?? []).filter((bot) =>
    [bot.name, bot.modelId, bot.provider].some((field) => field.toLowerCase().includes(needle)),
  );

  return (
    <FramedPage
      headerTitle="Bots"
      title="Bots"
      actions={
        <>
          <Button
            variant="ghost"
            size="icon"
            aria-label="Search bots and sessions"
            aria-haspopup="dialog"
            onClick={openSearch}
            className="size-11 rounded-lg sm:hidden"
          >
            <Search aria-hidden />
          </Button>
          <Button
            variant="outline"
            size="icon"
            aria-label="Search bots and sessions"
            aria-haspopup="dialog"
            onClick={openSearch}
            className="hidden size-10 sm:inline-flex"
          >
            <Search aria-hidden />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            aria-label="New bot"
            onClick={() => setCreating(true)}
            className="size-11 rounded-lg sm:hidden"
          >
            <Plus aria-hidden />
          </Button>
          <Button
            variant="secondary"
            onClick={() => setCreating(true)}
            className="hidden h-10 sm:inline-flex"
          >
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
        <div className="flex flex-col gap-3">
          <div className="relative">
            <Search
              aria-hidden
              className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              type="search"
              aria-label="Search bots"
              placeholder="Search bots"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              className="h-10 pr-3 pl-[calc(2rem_+_4px)]"
            />
          </div>
          <div className="empty:hidden sm:hidden">
            <QuotaButton standalone />
          </div>
          {visible.length ? (
            <Panel>
              <ul aria-label="Bots" className="divide-y divide-border">
                {visible.map((bot) => {
                  const navBot = byId.get(bot.id!);
                  const status = navBot?.status;
                  const unread = navBot?.unread ?? 0;
                  const detail = botActivitySummary(bot);

                  return (
                    <li key={bot.id}>
                      <Link
                        to="/b/$botId"
                        params={{ botId: bot.id! }}
                        onClick={() => playHaptic("selection")}
                        onPointerEnter={() =>
                          scheduleHoverPrefetch(`bots-row:${bot.id!}`, () => prefetchBot(bot.id!))
                        }
                        onPointerLeave={() => cancelHoverPrefetch(`bots-row:${bot.id!}`)}
                        onPointerDown={() => prefetchBot(bot.id!)}
                        className="dex-nav-row flex min-h-14 items-center gap-3 px-3 py-1.5 max-sm:min-h-[52px] hover:bg-accent active:bg-accent dex-touch:min-h-dex-row"
                      >
                        <BotAvatar
                          bot={bot}
                          size={avatarSize}
                          thinking={status === "working"}
                          className="size-8 shrink-0 text-xs max-sm:size-10 dex-touch:size-10"
                        />
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-sm font-medium">{bot.name}</span>
                          {detail ? (
                            <span className="block truncate text-xs text-muted-foreground">{detail}</span>
                          ) : null}
                        </span>
                        {status === "working" ? (
                          <span
                            role="status"
                            className="flex shrink-0 items-center gap-1.5 rounded-full bg-green-tint px-2 py-0.5 text-xs font-medium text-green"
                          >
                            <span
                              aria-hidden
                              className="size-1.5 shrink-0 rounded-full bg-green-solid motion-safe:animate-pulse"
                            />
                            Running
                          </span>
                        ) : status === "needs" ? (
                          <span
                            role="status"
                            className="flex shrink-0 items-center gap-1.5 rounded-full bg-orange-tint px-2 py-0.5 text-xs font-medium text-orange"
                          >
                            <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange-solid" />
                            Needs you
                          </span>
                        ) : (
                          <span className="shrink-0 rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
                            Idle
                          </span>
                        )}
                        {unread > 0 ? (
                          <span
                            role="img"
                            aria-label={`${unread} unread`}
                            className="flex shrink-0 items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-xs text-foreground tabular-nums"
                          >
                            <span aria-hidden className="size-1.5 rounded-full bg-blue-solid" />
                            {unread}
                          </span>
                        ) : null}
                        <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </Panel>
          ) : (
            <Empty title={needle ? "No matching bots" : "No bots yet"}>
              {needle
                ? "Try a different Bot name or model."
                : "Create a Bot to start its own workspace and sessions."}
            </Empty>
          )}
        </div>
      )}
      {creating ? <BotCreateDialog onClose={() => setCreating(false)} /> : null}
    </FramedPage>
  );
}
