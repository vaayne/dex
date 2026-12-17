import type { Bot } from "../api/generated/types.gen";
import { cn } from "../lib/utils";

// Mascots from https://visualskills.dev/ip-as-logo (free for commercial use); see
// apps/assets/bots/README.md. The hash uses the list length, so any change to this list moves
// existing Bots to other mascots.
const mascots = [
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

/**
 * The mark of a bot: a mascot that stays the same for that bot. The ID picks it, so the list
 * reads at a glance without a stored choice. The default bot is Dex itself and wears the teapot.
 */
export function BotAvatar({ bot, className }: { bot: Pick<Bot, "id" | "name">; className?: string }) {
  let src = "/assets/dex-avatar.png";

  if (bot.id !== "default") {
    let hash = 0;

    for (const char of bot.id || bot.name) hash = (hash * 31 + char.codePointAt(0)!) % mascots.length;
    src = `/assets/bots/${mascots[hash]}.webp`;
  }

  return (
    <img aria-hidden alt="" src={src} className={cn("size-6 shrink-0 rounded-md object-cover", className)} />
  );
}

export function BotMeta({ bot, suffix }: { bot: Pick<Bot, "id" | "name">; suffix?: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
      <BotAvatar bot={bot} className="size-3.5 shrink-0 rounded-sm text-xs" />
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
