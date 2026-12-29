import { useContext, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ListFilter, Plus, Search, Settings } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { BotCreateDialog } from "../components/bot-create-dialog";
import { Failure, Loading } from "../components/feedback";
import { Empty, FramedPage, ShellContext } from "../components/page";
import { workspaceNavItems } from "../components/sidebar";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { formatTabBadge } from "../lib/mobile-nav";
import { useNavigation } from "../lib/navigation-model";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchBot, prefetchSettings, scheduleHoverPrefetch } from "../lib/prefetch";
import { cn } from "../lib/utils";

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
  const [creating, setCreating] = useState(false);
  const [query, setQuery] = useState("");
  const { bots, model, attention, errors } = useNavigation();
  const byId = new Map(model.bots.map((bot) => [bot.id, bot]));

  const needle = phone ? "" : query.trim().toLowerCase();

  const visible = (bots.data?.bots ?? []).filter((bot) =>
    [bot.name, bot.modelId, bot.provider].some((field) => field.toLowerCase().includes(needle)),
  );

  const settingsLabel = errors
    ? `Settings, ${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`
    : "Settings";

  const boardBadge = formatTabBadge(attention);
  const automationFailed = (bots.data?.bots ?? []).some((bot) => bot.activity?.automationFailed);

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
      headerTitle={phone ? "Dex" : "Bots"}
      title={phone ? "Dex" : "Bots"}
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
            variant="secondary"
            onClick={() => setCreating(true)}
            className="hidden h-10 sm:inline-flex"
          >
            <Plus aria-hidden /> New bot
          </Button>
        </>
      }
    >
      {phone ? (
        <div className="flex flex-col gap-5 pb-4">
          <nav aria-label="Workspace" className="grid grid-cols-2 gap-1.5 min-[22.5rem]:grid-cols-4">
            {workspaceNavItems.map((item) => {
              const Icon = item.icon;
              const prefetch = "prefetch" in item ? item.prefetch : undefined;

              const itemLabel =
                item.area === "board" && boardBadge
                  ? `Board, ${attention} ${attention === 1 ? "item needs" : "items need"} attention`
                  : item.area === "automations" && automationFailed
                    ? "Automations, latest run failed"
                    : item.label;

              return (
                <Link
                  key={item.to}
                  to={item.to}
                  aria-label={itemLabel}
                  onPointerDown={prefetch}
                  onFocus={prefetch}
                  onClick={() => playHaptic("selection")}
                  className="dex-nav-row flex min-h-14 min-w-0 flex-col items-center justify-center gap-1.5 rounded-dex-field px-1 py-2 text-center text-xs font-medium text-foreground transition-colors hover:bg-accent active:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <span className="relative flex items-center justify-center text-muted-foreground">
                    <Icon className="size-5" aria-hidden />
                    {item.area === "board" && boardBadge ? (
                      <span
                        aria-hidden
                        className="absolute -top-1.5 left-full rounded-full bg-orange-tint px-1.5 text-dex-micro font-semibold text-orange tabular-nums"
                      >
                        {boardBadge}
                      </span>
                    ) : null}
                    {item.area === "automations" && automationFailed ? (
                      <span
                        role="img"
                        aria-label="Latest run failed"
                        className="absolute -top-0.5 -right-1 size-2 rounded-full bg-red-solid ring-2 ring-sidebar"
                      />
                    ) : null}
                  </span>
                  <span className="w-full truncate">{item.label}</span>
                </Link>
              );
            })}
          </nav>

          <section aria-label="Bots" className="flex flex-col gap-2">
            <div className="flex items-center justify-between px-1">
              <h2 className="text-xs font-semibold tracking-wider uppercase text-muted-foreground">Bots</h2>
              <Button
                variant="ghost"
                size="icon"
                aria-label="New bot"
                onClick={() => setCreating(true)}
                className="-mr-2 size-11 rounded-dex-field text-muted-foreground hover:text-foreground"
              >
                <Plus className="size-5" aria-hidden />
              </Button>
            </div>

            {bots.isPending ? (
              <Loading />
            ) : bots.isError ? (
              <Failure title="Could not load bots" error={bots.error} retry={() => void bots.refetch()} />
            ) : visible.length ? (
              <ul aria-label="Bots" className="grid grid-cols-2 gap-2">
                {visible.map((bot, index) => {
                  const navBot = byId.get(bot.id!);
                  const status = navBot?.status;
                  const unread = navBot?.unread ?? 0;
                  const thinking = status === "working" || (bot.activity?.activeSessions ?? 0) > 0;
                  const isOddLast = visible.length % 2 === 1 && index === visible.length - 1;

                  const label = [
                    bot.name,
                    status === "needs" ? "Needs you" : thinking ? "Running" : "Idle",
                    unread > 0 ? `${unread} unread` : null,
                  ]
                    .filter(Boolean)
                    .join(", ");

                  return (
                    <li
                      key={bot.id}
                      className={cn(
                        "min-w-0",
                        isOddLast && "col-span-2 w-[calc(50%-0.25rem)] justify-self-center",
                      )}
                    >
                      <Link
                        to="/b/$botId"
                        params={{ botId: bot.id! }}
                        aria-label={label}
                        onClick={() => playHaptic("selection")}
                        onPointerDown={() => prefetchBot(bot.id!)}
                        className="dex-nav-row flex min-h-24 w-full min-w-0 flex-col items-center justify-center gap-2 rounded-dex-field px-2 py-3 text-center transition-colors hover:bg-accent active:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        <span className="relative flex shrink-0 items-center justify-center">
                          <BotAvatar
                            bot={bot}
                            size={48}
                            thinking={thinking}
                            className="size-12 shrink-0 text-sm"
                          />
                          {status === "needs" ? (
                            <span
                              aria-hidden
                              className="absolute -top-0.5 -right-0.5 size-2.5 rounded-full bg-orange-solid ring-2 ring-sidebar"
                            />
                          ) : unread > 0 ? (
                            <span
                              aria-hidden
                              className="absolute -top-1 -right-2 rounded-full bg-blue-tint px-1.5 text-dex-micro font-semibold text-blue tabular-nums ring-2 ring-sidebar"
                            >
                              {formatTabBadge(unread)}
                            </span>
                          ) : null}
                        </span>
                        <span className="w-full truncate text-sm font-medium text-foreground">
                          {bot.name}
                        </span>
                      </Link>
                    </li>
                  );
                })}
              </ul>
            ) : (
              <Empty title="No bots yet" />
            )}
          </section>
        </div>
      ) : bots.isPending ? (
        <Loading />
      ) : bots.isError ? (
        <Failure title="Could not load bots" error={bots.error} retry={() => void bots.refetch()} />
      ) : (
        <div className="flex flex-col gap-3">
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
          {visible.length ? (
            <ul aria-label="Bots">
              {visible.map((bot) => {
                const navBot = byId.get(bot.id!);
                const status = navBot?.status;
                const unread = navBot?.unread ?? 0;
                const thinking = status === "working";

                const detail = [needle ? bot.modelId : null, botActivitySummary(bot)]
                  .filter(Boolean)
                  .join(" · ");

                const dirty = instructionsDirty(draft, bot);

                return (
                  <li key={bot.id} className="flex items-center gap-1">
                    <Link
                      to="/b/$botId"
                      params={{ botId: bot.id! }}
                      onClick={() => playHaptic("selection")}
                      onPointerEnter={() =>
                        scheduleHoverPrefetch(`bots-row:${bot.id!}`, () => prefetchBot(bot.id!))
                      }
                      onPointerLeave={() => cancelHoverPrefetch(`bots-row:${bot.id!}`)}
                      onPointerDown={() => prefetchBot(bot.id!)}
                      className="dex-nav-row flex min-h-14 min-w-0 flex-1 items-center gap-3 rounded-dex-field px-1 py-1.5 hover:bg-accent active:bg-accent"
                    >
                      <BotAvatar
                        bot={bot}
                        size={32}
                        thinking={thinking}
                        className="size-8 shrink-0 text-xs"
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-sm font-medium">{bot.name}</span>
                        {detail ? (
                          <span className="block wrap-anywhere text-xs text-muted-foreground">{detail}</span>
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
                    </Link>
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
