import { LoaderCircle } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { cn } from "../lib/utils";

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
 * Session state drawn on the Bot avatar: a rotating accent arc while Running, a static orange
 * ring while it Needs you, and a corner dot for Unread (blue) or Failed (red). Recent avatars
 * are desaturated and dimmed. At most a ring plus a dot; the image source stays BotAvatar's.
 */
export function BotAvatarStatus({
  bot,
  ring,
  dot,
  dim = false,
  className,
}: {
  bot: BotAvatarChoice;
  ring?: "running" | "needs";
  dot?: "unread" | "failed";
  dim?: boolean;
  className?: string;
}) {
  return (
    <span className="relative inline-flex shrink-0">
      <BotAvatar bot={bot} className={cn(className, dim && "saturate-50 brightness-75")} />
      {ring === "needs" ? (
        <span aria-hidden className="absolute -inset-0.5 rounded-lg border-2 border-orange-solid" />
      ) : null}
      {ring === "running" ? (
        <span aria-hidden className="absolute -inset-[3px] text-primary">
          <LoaderCircle className="size-full motion-safe:animate-spin" />
        </span>
      ) : null}
      {dot ? (
        <span
          aria-hidden
          className={cn(
            "absolute -right-0.5 -bottom-0.5 size-2 rounded-full",
            dot === "failed" ? "bg-red-solid" : "bg-blue-solid",
          )}
        />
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
