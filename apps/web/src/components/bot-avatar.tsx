import * as Bloub from "@meowsora/bloub-react";
import { CircleCheck, Clock, Folder, LoaderCircle } from "lucide-react";
import { useEffect, useState } from "react";
import type { Bot, Project } from "../api/generated/types.gen";
import { cn } from "../lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "./ui/tooltip";

// The server validates these IDs in internal/bot/avatar.go.
export const bloubForms = Bloub.SHAPES.map(({ id }) => id);
export const bloubPalette = Bloub.COLORS;

export type BloubFormId = (typeof bloubForms)[number];

export type BloubColorId = Bloub.ColorId;

export const defaultBotBloubAvatar = "bloub:plush:squircle:orange";

export const defaultBloubAvatars = [
  "bloub:plush:flower:green",
  "bloub:plush:triangle:pink",
  "bloub:plush:circle:purple",
  "bloub:plush:spark:red",
  "bloub:plush:hexagon:amber",
  "bloub:plush:squircle:orange",
  "bloub:flat:ghost:purple",
  "bloub:flat:cloud:blue",
  "bloub:flat:octopus:pink",
  "bloub:flat:droplet:turquoise",
  "bloub:flat:squircle:green",
  "bloub:flat:pebble:amber",
  "bloub:plush:ghost:purple",
  "bloub:plush:cloud:blue",
  "bloub:plush:octopus:turquoise",
  "bloub:plush:diamond:orange",
  "bloub:flat:hexagon:red",
  "bloub:flat:triangle:ink",
] as const;

type Appearance = { style: "flat" | "plush"; form: BloubFormId; color: BloubColorId };

export type BloubAvatarSpec = Appearance & { canonical: string };

export type BotAvatarChoice = Pick<Bot, "id" | "name" | "avatar">;

/** A bot as Board rows carry it: full identity including the chosen avatar. */
export type RowBotIdentity = { id: string; name: string; avatar?: Bot["avatar"] };

const formSet = new Set<string>(bloubForms);
const colorSet = new Set<string>(bloubPalette.map(({ id }) => id));

function isBloubForm(value: string): value is BloubFormId {
  return formSet.has(value);
}

function isBloubColor(value: string): value is BloubColorId {
  return colorSet.has(value);
}

export function parseBloubAvatar(avatar: string | undefined): BloubAvatarSpec | null {
  if (!avatar || !avatar.startsWith("bloub:")) return null;
  const parts = avatar.slice("bloub:".length).split(":");

  if (
    parts.length === 3 &&
    (parts[0] === "plush" || parts[0] === "flat") &&
    isBloubForm(parts[1]!) &&
    isBloubColor(parts[2]!)
  ) {
    const style = parts[0];
    const form = parts[1]!;
    const color = parts[2]!;

    return { style, form, color, canonical: avatar };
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

export function resolveBloubAvatar(bot: BotAvatarChoice): BloubAvatarSpec {
  const direct = parseBloubAvatar(bot.avatar);

  if (direct) return direct;

  if (bot.id === "default") return parseBloubAvatar(defaultBotBloubAvatar)!;

  let hash = 0;

  for (const char of bot.id || bot.name) {
    hash = (hash * 31 + char.codePointAt(0)!) % defaultBloubAvatars.length;
  }

  return parseBloubAvatar(defaultBloubAvatars[hash])!;
}

export function BloubCanvas({
  spec,
  onAvailable,
  ...props
}: { spec: Appearance; onAvailable: (available: boolean) => void } & Bloub.BloubBotProps) {
  // Bloub can still paint Flat after a material error. Only the renderer knows if a frame failed.
  return (
    <Bloub.BloubBot
      material={spec.style}
      {...{ ["shape"]: spec.form }}
      color={spec.color}
      {...props}
      onRenderStatus={(status) => {
        if (status === "ready") onAvailable(true);

        if (status === "unavailable" || status === "error") onAvailable(false);
      }}
    />
  );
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

export function BotAvatar({
  bot,
  className,
  size,
  thinking = false,
  follow = false,
  ariaLabel,
  onAvailable,
}: {
  bot: BotAvatarChoice;
  className?: string;
  size?: number;
  thinking?: boolean;
  follow?: boolean;
  ariaLabel?: string;
  onAvailable?: (available: boolean) => void;
}) {
  const reducedMotion = usePrefersReducedMotion();
  const [failedSpec, setFailedSpec] = useState<string>();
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
  const failed = failedSpec === spec.canonical;
  const animated = !failed && !reducedMotion && (thinking || allowFollow);

  return (
    <span
      aria-hidden={ariaLabel ? undefined : true}
      role={ariaLabel ? "img" : undefined}
      aria-label={ariaLabel}
      data-avatar-spec={spec.canonical}
      data-avatar-style={spec.style}
      data-avatar-state={state}
      data-avatar-animated={animated ? "true" : "false"}
      className={cn("inline-flex size-6 shrink-0 items-center justify-center overflow-visible", className)}
    >
      {failed ? (
        <span
          aria-hidden
          className="flex size-full items-center justify-center rounded-full bg-accent text-xs font-medium text-accent-foreground"
        >
          {Array.from(bot.name.trim() || bot.id || "?")[0]?.toUpperCase()}
        </span>
      ) : (
        <BloubCanvas
          onAvailable={(available) => {
            setFailedSpec(available ? undefined : spec.canonical);
            onAvailable?.(available);
          }}
          key={spec.canonical}
          spec={spec}
          size={pixelSize}
          state={thinking ? "think" : "idle"}
          paused={!animated}
          follow={allowFollow}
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

/**
 * Renders a Project icon: Bloub specs reuse BotAvatar, legacy emoji/text values stay readable,
 * and empty icons show the default Folder mark.
 */
export function ProjectIcon({
  project,
  size = 20,
  className,
  thinking = false,
  follow = false,
}: {
  project: Pick<Project, "id" | "name" | "icon">;
  size?: number;
  className?: string;
  thinking?: boolean;
  follow?: boolean;
}) {
  if (parseBloubAvatar(project.icon)) {
    return (
      <BotAvatar
        bot={{ id: project.id, name: project.name, avatar: project.icon }}
        size={size}
        thinking={thinking}
        follow={follow}
        className={cn("rounded-md", className)}
      />
    );
  }

  if (project.icon.trim()) {
    return (
      <span
        aria-hidden
        data-project-icon="legacy"
        className={cn(
          "inline-flex shrink-0 items-center justify-center truncate leading-none",
          size >= 48 ? "text-3xl" : size >= 32 ? "text-lg" : "text-sm",
          className,
        )}
      >
        {project.icon}
      </span>
    );
  }

  return (
    <Folder
      aria-hidden
      data-project-icon="default"
      className={cn(
        "shrink-0 text-muted-foreground",
        size >= 48 ? "size-9" : size >= 32 ? "size-5" : "size-4",
        className,
      )}
    />
  );
}
