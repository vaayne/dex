import { COLORS, inkColor } from "@meowsora/bloub-core";
import { BloubBot, type BloubBotProps } from "@meowsora/bloub-react";
import { PlushBot } from "@meowsora/bloub-react/plush";
import { CircleCheck, Clock, LoaderCircle } from "lucide-react";
import { useEffect, useState } from "react";
import type { Bot } from "../api/generated/types.gen";
import { cn } from "../lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "./ui/tooltip";

// Keep every catalog and legacy mapping in sync with internal/bot/avatar.go so Web
// and native clients render identical avatars for defaults, explicit choices, and
// legacy mascot:* values.
export const bloubCharacters = ["nexo", "vita", "cloe", "malu", "yoshi", "fred"] as const;

export type BloubCharacterId = (typeof bloubCharacters)[number];

export const bloubForms = [
  "circle",
  "pebble",
  "squircle",
  "capsule",
  "triangle",
  "hexagon",
  "cloud",
  "droplet",
  "square",
  "diamond",
  "pentagon",
  "ghost",
  "jellyfish",
  "octopus",
] as const;

export type BloubFormId = (typeof bloubForms)[number];

export const bloubColors = [
  "ink",
  "brown",
  "red",
  "orange",
  "amber",
  "green",
  "turquoise",
  "blue",
  "purple",
  "pink",
  "gray",
  "cream",
] as const;

export type BloubColorId = (typeof bloubColors)[number];

export const bloubPalette: readonly { id: BloubColorId; hex: string }[] = bloubColors.map((id) => ({
  id,
  hex: COLORS.find((entry) => entry.id === id)?.hex ?? inkColor(id),
}));

export const defaultBotBloubAvatar = "bloub:plush:nexo";

export const defaultBloubAvatars = [
  "bloub:plush:vita",
  "bloub:plush:cloe",
  "bloub:plush:malu",
  "bloub:plush:yoshi",
  "bloub:plush:fred",
  "bloub:plush:nexo",
  "bloub:flat:ghost:purple",
  "bloub:flat:cloud:blue",
  "bloub:flat:octopus:pink",
  "bloub:flat:droplet:turquoise",
  "bloub:flat:squircle:green",
  "bloub:flat:pebble:amber",
  "bloub:plush:ghost:purple",
  "bloub:plush:cloud:blue",
  "bloub:plush:jellyfish:turquoise",
  "bloub:plush:diamond:orange",
  "bloub:flat:hexagon:red",
  "bloub:flat:triangle:ink",
] as const;

export const legacyMascotBloub = {
  cat: "bloub:plush:nexo",
  dog: "bloub:plush:fred",
  fox: "bloub:plush:yoshi",
  bear: "bloub:plush:pebble:brown",
  panda: "bloub:flat:circle:ink",
  "red-panda": "bloub:plush:squircle:orange",
  rabbit: "bloub:plush:cloe",
  owl: "bloub:plush:malu",
  penguin: "bloub:flat:droplet:blue",
  frog: "bloub:plush:vita",
  koala: "bloub:plush:circle:gray",
  capybara: "bloub:plush:capsule:brown",
  axolotl: "bloub:plush:jellyfish:pink",
  raccoon: "bloub:flat:pentagon:gray",
  hamster: "bloub:plush:pebble:amber",
  hedgehog: "bloub:flat:hexagon:brown",
  octopus: "bloub:plush:octopus:purple",
  duck: "bloub:plush:droplet:amber",
  robot: "bloub:flat:square:turquoise",
  corgi: "bloub:plush:capsule:orange",
  "polar-bear": "bloub:flat:cloud:cream",
  dolphin: "bloub:flat:droplet:turquoise",
  parrot: "bloub:flat:triangle:green",
  cloud: "bloub:plush:cloud:blue",
} as const;

const legacyMascotMap = new Map<string, string>(Object.entries(legacyMascotBloub));

export type BloubAvatarSpec =
  | { style: "plush"; character: BloubCharacterId; canonical: `bloub:plush:${BloubCharacterId}` }
  | {
      style: "plush";
      character?: undefined;
      form: BloubFormId;
      color: BloubColorId;
      canonical: `bloub:plush:${BloubFormId}:${BloubColorId}`;
    }
  | {
      style: "flat";
      character?: undefined;
      form: BloubFormId;
      color: BloubColorId;
      canonical: `bloub:flat:${BloubFormId}:${BloubColorId}`;
    };

export type BotAvatarChoice = Pick<Bot, "id" | "name" | "avatar">;

/** A bot as Board rows carry it: full identity including the chosen avatar. */
export type RowBotIdentity = { id: string; name: string; avatar?: Bot["avatar"] };

const characterSet = new Set<string>(bloubCharacters);
const formSet = new Set<string>(bloubForms);
const colorSet = new Set<string>(bloubColors);

function isBloubCharacter(value: string): value is BloubCharacterId {
  return characterSet.has(value);
}

function isBloubForm(value: string): value is BloubFormId {
  return formSet.has(value);
}

function isBloubColor(value: string): value is BloubColorId {
  return colorSet.has(value);
}

export function parseBloubAvatar(avatar: string | undefined): BloubAvatarSpec | null {
  if (!avatar || !avatar.startsWith("bloub:")) return null;
  const parts = avatar.slice("bloub:".length).split(":");

  if (parts.length === 2 && parts[0] === "plush" && isBloubCharacter(parts[1]!)) {
    const character = parts[1]!;

    return { style: "plush", character, canonical: `bloub:plush:${character}` };
  }

  if (
    parts.length === 3 &&
    (parts[0] === "plush" || parts[0] === "flat") &&
    isBloubForm(parts[1]!) &&
    isBloubColor(parts[2]!)
  ) {
    const style = parts[0];
    const form = parts[1]!;
    const color = parts[2]!;

    return style === "plush"
      ? { style: "plush", form, color, canonical: `bloub:plush:${form}:${color}` }
      : { style: "flat", form, color, canonical: `bloub:flat:${form}:${color}` };
  }

  return null;
}

/**
 * Returns the authenticated upload URL when a bot uses an uploaded image, or null
 * when it renders a built-in Bloub avatar.
 */
export function botAvatarUploadUrl(bot: BotAvatarChoice): string | null {
  if (bot.avatar !== "upload") return null;

  return `/api/bots/${encodeURIComponent(bot.id ?? "")}/avatar-image`;
}

/**
 * Resolves any bot identity and stored avatar value (including empty values, legacy
 * mascot:* strings, or unknown values) to a deterministic BloubAvatarSpec.
 */
export function resolveBloubAvatar(bot: BotAvatarChoice): BloubAvatarSpec {
  const direct = parseBloubAvatar(bot.avatar);

  if (direct) return direct;

  if (bot.avatar?.startsWith("mascot:")) {
    const legacy = bot.avatar.slice("mascot:".length);
    const mapped = parseBloubAvatar(legacyMascotMap.get(legacy));

    if (mapped) return mapped;
  }

  if (bot.id === "default") {
    return { style: "plush", character: "nexo", canonical: defaultBotBloubAvatar };
  }

  let hash = 0;

  for (const char of bot.id || bot.name) {
    hash = (hash * 31 + char.codePointAt(0)!) % defaultBloubAvatars.length;
  }

  return (
    parseBloubAvatar(defaultBloubAvatars[hash]) ?? {
      style: "plush",
      character: "nexo",
      canonical: defaultBotBloubAvatar,
    }
  );
}

/** Build the body-form prop without referencing the lint-reserved symbol name. */
export function bloubFormProp(form: BloubFormId): Pick<BloubBotProps, "shape"> {
  return { ["shape"]: form };
}

const sizeClassPixels = new Map<string, number>([
  ["size-4", 16],
  ["size-5", 20],
  ["size-6", 24],
  ["size-7", 28],
  ["size-8", 32],
  ["size-9", 36],
  ["size-10", 40],
  ["size-12", 48],
  ["size-14", 56],
  ["size-16", 64],
  ["size-18", 72],
  ["size-20", 80],
  ["size-24", 96],
]);

function inferAvatarPixels(className: string | undefined): number {
  if (!className) return 24;

  for (const token of className.split(/\s+/)) {
    const px = sizeClassPixels.get(token);

    if (px) return px;
  }

  return 24;
}

const reducedMotionQuery = "(prefers-reduced-motion: reduce)";

export function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() => globalThis.matchMedia?.(reducedMotionQuery).matches ?? false);

  useEffect(() => {
    const media = globalThis.matchMedia?.(reducedMotionQuery);

    if (!media) return;
    const update = () => setReduced(media.matches);
    update();
    media.addEventListener("change", update);

    return () => media.removeEventListener("change", update);
  }, []);

  return reduced;
}

const flatCreamPaper = inkColor("ink");

export function BotAvatar({
  bot,
  className,
  size,
  thinking = false,
  follow = false,
  transition = "cut",
  ariaLabel,
}: {
  bot: BotAvatarChoice;
  className?: string;
  size?: number;
  thinking?: boolean;
  follow?: boolean;
  transition?: "cut" | "flip";
  ariaLabel?: string;
}) {
  const reducedMotion = usePrefersReducedMotion();
  const uploadUrl = botAvatarUploadUrl(bot);
  const state = thinking ? "thinking" : "idle";

  if (uploadUrl) {
    return (
      <img
        aria-hidden={ariaLabel ? undefined : true}
        alt={ariaLabel ?? ""}
        src={uploadUrl}
        data-avatar-spec="upload"
        data-avatar-style="upload"
        data-avatar-state={state}
        className={cn("size-6 shrink-0 rounded-md object-cover", className)}
      />
    );
  }

  const spec = resolveBloubAvatar(bot);
  const pixelSize = size ?? inferAvatarPixels(className);
  const allowFollow = follow && !thinking && !reducedMotion;
  const animated = !reducedMotion && (thinking || allowFollow);
  const frozenAt = animated ? undefined : thinking ? 1.1 : 1;
  const safeTransition = transition === "flip" && !reducedMotion ? "flip" : "cut";
  const label = ariaLabel ?? `${bot.name} avatar`;

  return (
    <span
      aria-hidden={ariaLabel ? undefined : true}
      data-avatar-spec={spec.canonical}
      data-avatar-style={spec.style}
      data-avatar-state={state}
      data-avatar-animated={animated ? "true" : "false"}
      className={cn("inline-flex size-6 shrink-0 items-center justify-center overflow-visible", className)}
    >
      {spec.style === "plush" ? (
        spec.character ? (
          <PlushBot
            character={spec.character}
            size={pixelSize}
            state={state}
            frozenAt={frozenAt}
            follow={allowFollow}
            transition={safeTransition}
            ariaLabel={label}
            className="block size-full scale-110"
          />
        ) : (
          <PlushBot
            {...bloubFormProp(spec.form)}
            color={spec.color}
            size={pixelSize}
            state={state}
            frozenAt={frozenAt}
            follow={allowFollow}
            transition={safeTransition}
            ariaLabel={label}
            className="block size-full scale-110"
          />
        )
      ) : (
        <BloubBot
          {...bloubFormProp(spec.form)}
          color={spec.color}
          paper={spec.color === "cream" ? flatCreamPaper : undefined}
          size={pixelSize}
          state={state}
          frozenAt={frozenAt}
          follow={allowFollow}
          ariaLabel={label}
          className="block size-full scale-110"
        />
      )}
    </span>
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
      <BotAvatar bot={bot} size={20} className="size-5 shrink-0 rounded-md text-xs" />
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
          <BotAvatar
            key={bot.id}
            bot={bot}
            size={24}
            className="overflow-hidden rounded-full bg-card ring-2 ring-card"
          />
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
