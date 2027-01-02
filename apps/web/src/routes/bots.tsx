import { useContext, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ListFilter, Plus, Search, Settings } from "lucide-react";
import type { Bot, MainPreview } from "../api/generated/types.gen";
import { BotAvatar } from "../components/bot-avatar";
import { Failure, Loading } from "../components/feedback";
import { Empty, FramedPage, ShellContext } from "../components/page";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useApp } from "../lib/app-state";
import { boardAttentionOptions } from "../lib/board-attention";
import { instructionsDirty } from "../lib/instructions";
import { formatTabBadge } from "../lib/route-parent";
import { useNavigation } from "../lib/navigation-model";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchBot, scheduleHoverPrefetch } from "../lib/prefetch";

function botActivitySummary(bot: Bot) {
  const active = bot.activity?.activeSessions ?? 0;

  if (active > 0) return `${active} active ${active === 1 ? "session" : "sessions"}`;

  const channels = bot.activity?.runningChannels ?? 0;

  if (channels > 0) return `${channels} running ${channels === 1 ? "channel" : "channels"}`;

  return undefined;
}

function previewTimestamp(at: number) {
  if (at <= 0) return "";

  const date = new Date(at);
  const now = new Date();

  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();

  return sameDay
    ? date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false })
    : date.toLocaleDateString([], { month: "short", day: "numeric" });
}

export function BotsPage() {
  const { openSearch, openCreateBot } = useContext(ShellContext);
  const { draft } = useApp();
  const [query, setQuery] = useState("");
  const { bots, visibleBots, model } = useNavigation();
  const previewsQuery = useQuery(boardAttentionOptions(true));
  const byId = new Map(model.bots.map((bot) => [bot.id, bot]));

  const previews = new Map<string, MainPreview>();

  for (const preview of previewsQuery.data?.mainPreviews ?? []) {
    previews.set(preview.botId, preview);
  }

  const needle = query.trim().toLowerCase();

  const sorted = [...visibleBots].sort((a, b) => {
    const timeA = previews.get(a.id!)?.at ?? 0;
    const timeB = previews.get(b.id!)?.at ?? 0;

    return timeB - timeA;
  });

  const visible = sorted.filter((bot) => {
    const preview = previews.get(bot.id!);

    return [bot.name, bot.modelId, bot.provider, preview?.text ?? ""].some((field) =>
      field.toLowerCase().includes(needle),
    );
  });

  return (
    <FramedPage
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
            className="size-11 rounded-lg lg:hidden"
          >
            <Search aria-hidden />
          </Button>
          <Button
            variant="outline"
            size="icon"
            aria-label="Search workspace"
            aria-haspopup="dialog"
            onClick={openSearch}
            className="hidden size-10 lg:inline-flex"
          >
            <Search aria-hidden />
          </Button>
          <Button variant="secondary" onClick={openCreateBot} className="h-11 max-lg:w-11 lg:h-10">
            <Plus aria-hidden /> <span className="max-lg:sr-only">New bot</span>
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
            <ListFilter
              aria-hidden
              className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              type="search"
              aria-label="Search bots"
              placeholder="Filter by name, model, or recent message"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              className="h-11 pr-3 pl-[calc(2rem_+_4px)]"
            />
          </div>
          {visible.length ? (
            <ul aria-label="Bots">
              {visible.map((bot) => {
                const botId = bot.id!;
                const navBot = byId.get(botId);
                const preview = previews.get(botId);
                const previewText = preview?.text ? preview.text.replace(/\s+/g, " ").trim() : "";
                const stamp = preview ? previewTimestamp(preview.at) : "";
                const previewUnread = Boolean(preview?.unread);
                const status = navBot?.status;
                const unread = navBot?.unread ?? 0;
                const thinking = status === "working" || (bot.activity?.activeSessions ?? 0) > 0;

                const detail =
                  previewText ||
                  [needle ? bot.modelId : null, botActivitySummary(bot)].filter(Boolean).join(" · ");

                const dirty = instructionsDirty(draft, bot);

                return (
                  <li key={botId} className="flex items-center gap-1">
                    <Link
                      to="/b/$botId"
                      params={{ botId }}
                      onClick={() => playHaptic("selection")}
                      onPointerEnter={() =>
                        scheduleHoverPrefetch(`bots-row:${botId}`, () => prefetchBot(botId))
                      }
                      onPointerLeave={() => cancelHoverPrefetch(`bots-row:${botId}`)}
                      onPointerDown={() => prefetchBot(botId)}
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
                          <span className="block truncate text-xs text-muted-foreground">{detail}</span>
                        ) : null}
                      </span>
                      <span className="flex shrink-0 flex-col items-end gap-1">
                        {stamp ? (
                          <span className="text-xs tabular-nums text-muted-foreground">{stamp}</span>
                        ) : null}
                        <span className="flex items-center gap-1.5">
                          {status === "needs" ? (
                            <span
                              role="status"
                              className="flex shrink-0 items-center gap-1.5 rounded-full bg-orange-tint px-2 py-0.5 text-xs font-medium text-orange"
                            >
                              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange-solid" />
                              Needs you
                            </span>
                          ) : thinking ? (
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
                          ) : (
                            <span className="sr-only">Idle</span>
                          )}
                          {previewUnread || unread > 0 ? (
                            <span
                              role="img"
                              aria-label={previewUnread && unread === 0 ? "Unread" : `${unread} unread`}
                              className="shrink-0 rounded-full bg-primary px-2 py-0.5 text-xs font-medium text-primary-foreground tabular-nums"
                            >
                              {previewUnread && unread === 0 ? "Unread" : formatTabBadge(unread)}
                            </span>
                          ) : null}
                        </span>
                      </span>
                    </Link>
                    <Link
                      to="/b/$botId/bot"
                      params={{ botId }}
                      aria-label={`Bot settings for ${bot.name}`}
                      title={
                        dirty ? `Bot settings (${bot.name} · Unsaved draft)` : `Bot settings (${bot.name})`
                      }
                      onClick={() => playHaptic("selection")}
                      className="relative inline-flex size-10 max-lg:size-11 pointer-coarse:size-11 shrink-0 items-center justify-center rounded-dex-field text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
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
              {needle ? "Try a different Bot name, model, or message." : null}
            </Empty>
          )}
        </div>
      )}
    </FramedPage>
  );
}
