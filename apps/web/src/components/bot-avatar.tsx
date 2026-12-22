import { CircleCheck, Clock, LoaderCircle } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { cn } from "../lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "./ui/tooltip";

// Mascots from https://visualskills.dev/ip-as-logo (free for commercial use); see
// apps/assets/bots/README.md. The hash uses the list length, so any change to this list moves
// existing Bots that use the default avatar to other mascots.
export const botMascots = [
  "cat",
  "dog",
  "fox",
  "bear",
  "panda",
  "red-panda",
  "rabbit",
  "owl",
  "penguin",
  "frog",
  "koala",
  "capybara",
  "axolotl",
  "raccoon",
  "hamster",
  "hedgehog",
  "octopus",
  "duck",
  "robot",
  "corgi",
  "polar-bear",
  "dolphin",
  "parrot",
  "cloud",
];

export type BotAvatarChoice = Pick<Bot, "id" | "name" | "avatar">;

/** A bot as Board rows carry it: full identity including the chosen avatar. */
export type RowBotIdentity = { id: string; name: string; avatar?: Bot["avatar"] };

/**
 * The image of a bot: an uploaded image or a chosen mascot when the bot has one,
 * otherwise the mascot its ID hashes to. The default bot is Dex itself and wears
 * the teapot until it chooses another avatar.
 */
export function botAvatarSrc(bot: BotAvatarChoice): string {
  if (bot.avatar === "upload") {
    return `/api/bots/${encodeURIComponent(bot.id ?? "")}/avatar-image`;
  }

  const mascot = bot.avatar?.startsWith("mascot:") ? bot.avatar.slice("mascot:".length) : "";

  if (botMascots.includes(mascot)) {
    return `/assets/bots/${mascot}.webp`;
  }

  if (bot.id === "default") {
    return "/assets/dex-avatar.png";
  }

  let hash = 0;

  for (const char of bot.id || bot.name) hash = (hash * 31 + char.codePointAt(0)!) % botMascots.length;

  return `/assets/bots/${botMascots[hash]}.webp`;
}

export function BotAvatar({ bot, className }: { bot: BotAvatarChoice; className?: string }) {
  return (
    <img
      aria-hidden
      alt=""
      src={botAvatarSrc(bot)}
      className={cn("size-6 shrink-0 rounded-md object-cover", className)}
    />
  );
}

/**
 * The status glyph of a Session row: a rotating arc while Running, a static orange ring while
 * it Needs you, a blue dot for Unread, a red corner dot for Failed, and a muted dot for Recent.
 * Session rows do not repeat the Bot avatar; the glyph sits in a 20px column exactly as wide
 * as the Bot avatar in Bots rows, so session titles align with Bot names. Bot identity stays
 * in the accessible label (and a low-emphasis subtitle for duplicate titles).
 */
export function SessionStatusGlyph({
  ring,
  dot,
  dim = false,
  done = false,
}: {
  ring?: "running" | "needs";
  dot?: "unread" | "failed";
  dim?: boolean;
  done?: boolean;
}) {
  return (
    <span aria-hidden className="relative flex size-5 shrink-0 items-center justify-center">
      {dim ? <Clock className="size-4 text-muted-foreground" /> : null}
      {done ? <CircleCheck className="size-4 text-green" /> : null}
      {ring === "needs" ? <span className="size-4 rounded-full border-2 border-orange-solid" /> : null}
      {ring === "running" ? <LoaderCircle className="size-4 text-primary motion-safe:animate-spin" /> : null}
      {!ring && !dim && !done && dot === "unread" ? (
        <span className="size-2 rounded-full bg-blue-solid" />
      ) : null}
      {done && dot === "unread" ? (
        <span className="absolute right-0 bottom-0 size-2 rounded-full bg-blue-solid" />
      ) : null}
      {dot === "failed" ? (
        <span className="absolute right-0 bottom-0 size-2 rounded-full bg-red-solid" />
      ) : null}
    </span>
  );
}

export function BotMeta({ bot, suffix }: { bot: BotAvatarChoice; suffix?: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
      <BotAvatar bot={bot} className="size-5 shrink-0 rounded-md text-xs" />
      <span className={cn("truncate", suffix ? "max-w-1/2 shrink-0" : "min-w-0")}>{bot.name}</span>
      {suffix ? (
        <>
          <span className="shrink-0" aria-hidden>
            ·
          </span>
          <span className="min-w-0 flex-1 truncate">{suffix}</span>
        </>
      ) : null}
    </span>
  );
}

export function BotAvatarStack({ bots }: { bots: readonly BotAvatarChoice[] }) {
  if (!bots.length) return null;
  const names = bots.map((bot) => bot.name).join(", ");

  return (
    <Tooltip>
      <TooltipTrigger render={<span />} aria-label={names} role="img" className="flex shrink-0 -space-x-1.5">
        {bots.slice(0, 3).map((bot) => (
          <BotAvatar key={bot.id} bot={bot} className="rounded-full bg-card ring-2 ring-card" />
        ))}
        {bots.length > 3 ? (
          <span className="grid min-w-6 place-items-center rounded-full bg-muted px-1 text-xs font-medium text-muted-foreground ring-2 ring-card">
            +{bots.length - 3}
          </span>
        ) : null}
      </TooltipTrigger>
      <TooltipContent className="wrap-anywhere">{names}</TooltipContent>
    </Tooltip>
  );
}
