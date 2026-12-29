import { useContext, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ListFilter, Plus, Search, Settings } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { BotCreateDialog } from "../components/bot-create-dialog";
import { Failure, Loading } from "../components/feedback";
import { Empty, FramedPage, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { useNavigation } from "../lib/navigation-model";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchBot, prefetchSettings, scheduleHoverPrefetch } from "../lib/prefetch";

function botActivitySummary(bot: Bot) {
  const active = bot.activity?.activeSessions ?? 0;

  if (active > 0) return `${active} active ${active === 1 ? "session" : "sessions"}`;

  const channels = bot.activity?.runningChannels ?? 0;

  if (channels > 0) return `${channels} running ${channels === 1 ? "channel" : "channels"}`;

  return undefined;
}

export function BotsPage() {
  const { openSearch, phone } = useContext(ShellContext);
  const { draft } = useApp();
  const avatarSize = phone || globalThis.document?.documentElement.classList.contains("dex-mobile") ? 40 : 32;
  const [creating, setCreating] = useState(false);
  const [query, setQuery] = useState("");
  const { bots, model, errors } = useNavigation();
  const byId = new Map(model.bots.map((bot) => [bot.id, bot]));

  const needle = phone ? "" : query.trim().toLowerCase();

  const visible = (bots.data?.bots ?? []).filter((bot) =>
    [bot.name, bot.modelId, bot.provider].some((field) => field.toLowerCase().includes(needle)),
  );

  const settingsLabel = errors
    ? `Settings, ${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`
    : "Settings";

  return (
    <FramedPage
      headerLeading={
        phone ? (
          <Link
            to="/settings"
            aria-label={settingsLabel}
            title={settingsLabel}
            onPointerDown={() => prefetchSettings()}
            onFocus={() => prefetchSettings()}
            onClick={() => playHaptic("selection")}
            className="relative flex size-11 shrink-0 items-center justify-center rounded-dex-field text-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring sm:hidden"
          >
            <Settings className="size-5" aria-hidden />
            {errors > 0 ? (
              <span
                aria-hidden
                className="absolute top-2.5 right-2.5 size-2 rounded-full bg-red-solid ring-2 ring-sidebar"
              />
            ) : null}
          </Link>
        ) : undefined
      }
      headerTitle="Bots"
      title="Bots"
      actions={
        <>
          <Button
            variant="ghost"
            size="icon"
            aria-label="Search workspace"
            aria-haspopup="dialog"
            onClick={openSearch}
            className="size-11 rounded-lg sm:hidden"
          >
            <Search aria-hidden />
          </Button>
          <Button
            variant="outline"
            size="icon"
            aria-label="Search workspace"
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
          {!phone ? (
            <div className="relative">
              <ListFilter
                aria-hidden
                className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
              />
              <Input
                type="search"
                aria-label="Search bots"
                placeholder="Filter by name or model"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                className="h-11 pr-3 pl-[calc(2rem_+_4px)]"
              />
            </div>
          ) : null}
          {visible.length ? (
            <ul aria-label="Bots">
              {visible.map((bot) => {
                const navBot = byId.get(bot.id!);
                const status = navBot?.status;
                const unread = navBot?.unread ?? 0;

                const thinking = status === "working" || (phone && (bot.activity?.activeSessions ?? 0) > 0);

                const label = phone
                  ? [
                      bot.name,
                      status === "needs" ? "Needs you" : thinking ? "Running" : "Idle",
                      unread > 0 ? `${unread} unread` : null,
                    ]
                      .filter(Boolean)
                      .join(", ")
                  : undefined;

                const detail = phone
                  ? ""
                  : [needle ? bot.modelId : null, botActivitySummary(bot)].filter(Boolean).join(" · ");

                const dirty = instructionsDirty(draft, bot);

                return (
                  <li key={bot.id} className="flex items-center gap-1">
                    <Link
                      to="/b/$botId"
                      params={{ botId: bot.id! }}
                      aria-label={label}
                      onClick={() => playHaptic("selection")}
                      onPointerEnter={() =>
                        scheduleHoverPrefetch(`bots-row:${bot.id!}`, () => prefetchBot(bot.id!))
                      }
                      onPointerLeave={() => cancelHoverPrefetch(`bots-row:${bot.id!}`)}
                      onPointerDown={() => prefetchBot(bot.id!)}
                      className="dex-nav-row flex min-h-14 min-w-0 flex-1 items-center gap-3 rounded-dex-field px-1 py-1.5 max-sm:min-h-[52px] hover:bg-accent active:bg-accent dex-touch:min-h-dex-row"
                    >
                      <BotAvatar
                        bot={bot}
                        size={avatarSize}
                        thinking={thinking}
                        className="size-8 shrink-0 text-xs max-sm:size-10 dex-touch:size-10"
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-sm font-medium">{bot.name}</span>
                        {detail ? (
                          <span className="block wrap-anywhere text-xs text-muted-foreground">{detail}</span>
                        ) : null}
                      </span>
                      {!phone ? (
                        <>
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
                            <span className="sr-only">Idle</span>
                          )}
                          {unread > 0 ? (
                            <span
                              role="img"
                              aria-label={`${unread} unread`}
                              className="shrink-0 rounded-full bg-blue-tint px-2 py-0.5 text-xs font-medium text-blue tabular-nums"
                            >
                              {unread}
                            </span>
                          ) : null}
                        </>
                      ) : null}
                    </Link>
                    {!phone ? (
                      <Link
                        to="/b/$botId/bot"
                        params={{ botId: bot.id! }}
                        aria-label={`Bot settings for ${bot.name}`}
                        title={
                          dirty ? `Bot settings (${bot.name} · Unsaved draft)` : `Bot settings (${bot.name})`
                        }
                        onClick={() => playHaptic("selection")}
                        className="relative inline-flex size-10 shrink-0 items-center justify-center rounded-dex-field text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                      >
                        <Settings className="size-4" aria-hidden />
                        {dirty ? (
                          <span
                            role="img"
                            aria-label="Unsaved draft"
                            className="absolute top-2 right-2 size-2 rounded-full bg-orange-solid"
                          />
                        ) : null}
                      </Link>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          ) : (
            <Empty title={needle ? "No matching bots" : "No bots yet"}>
              {needle ? "Try a different Bot name or model." : null}
            </Empty>
          )}
        </div>
      )}
      {creating ? <BotCreateDialog onClose={() => setCreating(false)} /> : null}
    </FramedPage>
  );
}
