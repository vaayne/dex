import { QuotaButton } from "./provider-quota";
import { useRef, useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { Cable, Clock, Files, ListTodo, Plus, Search, Settings } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { useNavigation } from "../lib/navigation-model";
import { type BotStatus } from "../lib/board-attention";

import { BotContext } from "../lib/bot-scope";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import {
  cancelHoverPrefetch,
  prefetchArtifacts,
  prefetchBoard,
  prefetchBot,
  prefetchIntegrations,
  prefetchSettings,
  scheduleHoverPrefetch,
} from "../lib/prefetch";
import { cn } from "../lib/utils";
import { useShortcutHints } from "../lib/shortcut-hints";
import { BotAvatar, usePrefersReducedMotion } from "./bot-avatar";
import { BotCreateDialog } from "./bot-create-dialog";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { SidebarResizer } from "./sidebar-resizer";
import { ShortcutBadge } from "./shortcut-badge";
import { buttonVariants } from "./ui/button";
import { fieldClass } from "./ui/input";
import { WorkspaceSwitcher } from "./workspace-settings";

const current =
  "relative aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-semibold aria-[current=page]:text-sidebar-accent-foreground aria-[current=page]:ring-1 aria-[current=page]:ring-primary/15 aria-[current=page]:focus-visible:ring-2 aria-[current=page]:focus-visible:ring-ring";

const currentExpanded = cn(
  current,
  'aria-[current=page]:before:content-[""] aria-[current=page]:before:absolute aria-[current=page]:before:left-0 aria-[current=page]:before:top-2 aria-[current=page]:before:bottom-2 aria-[current=page]:before:w-1 aria-[current=page]:before:rounded-full aria-[current=page]:before:bg-primary',
);

const row =
  "h-9 min-w-0 justify-start gap-2.5 rounded-dex-field border-0 px-2 text-dex-detail dex-touch:text-dex-body font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground";

const statusLabel = { needs: "Needs attention", working: "Working" } as const;

/** First column: every sidebar row leads with a 28px slot so icons, logos, and Bloub avatars center alike. */
export const sidebarRowLead = "flex w-7 shrink-0 items-center justify-center";
export const sidebarWidth = { min: 180, max: 380, default: 260 } as const;

type SidebarResize = {
  width: number;
  onCommit: (width: number) => void;
  onCollapse: () => void;
};

export function Sidebar({
  path,
  openBot,
  statuses,
  attentionCount,
  lead,
  onSearch,
  onNavigate,
  className,
  resize,
}: {
  path: string;
  openBot?: string;
  statuses: Map<string, BotStatus>;
  attentionCount: number;
  lead: ReactNode;
  onSearch: () => void;
  onNavigate?: () => void;
  className?: string;
  resize?: SidebarResize;
}) {
  const { bots } = useNavigation();
  const [creating, setCreating] = useState(false);
  const [area] = path.split("/").filter(Boolean);
  const scrollRef = useRef<HTMLDivElement>(null);
  const scrolled = useScrollFade(scrollRef);
  const showHints = useShortcutHints() && Boolean(resize);

  const searchControl = (
    <button
      type="button"
      aria-label="Search workspace"
      aria-haspopup="dialog"
      title="Search workspace (⌘K / Ctrl+K)"
      onClick={onSearch}
      className={cn(
        fieldClass,
        "dex-touch-row flex h-9 w-full min-w-0 items-center justify-start gap-2.5 px-2 text-dex-detail font-medium text-muted-foreground hover:text-foreground",
      )}
    >
      <span className={sidebarRowLead}>
        <Search size={16} aria-hidden />
      </span>
      <span className="truncate">Search</span>
      <kbd
        className={cn(
          "ml-auto shrink-0 rounded-dex-row border border-border bg-card px-1.5 py-0.5 font-mono text-dex-micro text-muted-foreground",
          showHints && "border-primary/40 text-foreground",
        )}
      >
        ⌘K
      </kbd>
    </button>
  );

  return (
    <aside
      id={resize ? "desktop-sidebar" : undefined}
      aria-label="Sidebar"
      style={resize ? { width: resize.width } : undefined}
      className={cn(
        "dex-sidebar relative flex h-full w-[260px] shrink-0 flex-col border-r border-border bg-sidebar",
        className,
      )}
    >
      <div className="dex-sidebar-header flex h-12 shrink-0 items-center gap-1.5 px-2">
        {lead}
        {showHints ? <ShortcutBadge keys="⌘B" /> : null}
      </div>
      <div className="dex-sidebar-search shrink-0 px-2 pb-2">{searchControl}</div>
      <WorkspaceNav
        area={area}
        attentionCount={attentionCount}
        automationFailed={(bots.data?.bots ?? []).some((bot) => bot.activity?.automationFailed)}
        showHints={showHints}
        onNavigate={onNavigate}
      />
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div ref={scrollRef} className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto px-2 pb-3">
          <nav aria-label="Bots" className="flex flex-col gap-0.5">
            <div className="mt-2 flex items-center justify-between px-2 pt-1 pb-2">
              <h2 className="text-xs font-medium text-muted-foreground">Bots</h2>
              <button
                type="button"
                aria-label="New bot"
                title="New bot"
                onClick={() => setCreating(true)}
                className="flex size-6 items-center justify-center rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
              >
                <Plus className="size-3.5" aria-hidden />
              </button>
            </div>
            {(bots.data?.bots ?? []).map((bot, index) => (
              <BotContext.Provider key={bot.id} value={bot.id!}>
                <BotGroup
                  bot={bot}
                  status={statuses.get(bot.id!)}
                  open={bot.id === openBot}
                  shortcut={showHints && index < 9 ? `⌘${index + 1}` : undefined}
                  onNavigate={onNavigate}
                />
              </BotContext.Provider>
            ))}
            {bots.isError ? (
              <p role="alert" className="px-2 text-xs text-red">
                Could not load the bots.
              </p>
            ) : null}
          </nav>
        </div>
        <ScrollFadeOverlay visible={scrolled} surface="sidebar" />
      </div>
      <Footer area={area} showHints={showHints} onNavigate={onNavigate} />
      <WorkspaceSwitcher className="shrink-0 border-t border-border p-2" />
      {resize ? (
        <SidebarResizer
          side="left"
          label="Resize sidebar"
          controls="desktop-sidebar"
          min={sidebarWidth.min}
          max={sidebarWidth.max}
          defaultWidth={sidebarWidth.default}
          {...resize}
        />
      ) : null}
      {creating ? (
        <BotContext.Provider value={openBot ?? "default"}>
          <BotCreateDialog onClose={() => setCreating(false)} />
        </BotContext.Provider>
      ) : null}
    </aside>
  );
}

/** Board and Integrations sit at the top of the sidebar as global destinations above Bots. */
function WorkspaceNav({
  area,
  attentionCount,
  automationFailed = false,
  showHints,
  onNavigate,
}: {
  area: string | undefined;
  attentionCount: number;
  automationFailed?: boolean;
  showHints?: boolean;
  onNavigate?: () => void;
}) {
  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    currentExpanded,
    "dex-touch-row w-full",
  );

  return (
    <nav aria-label="Workspace" className="flex shrink-0 flex-col gap-1 px-2 pb-2">
      <Link
        to="/board"
        aria-current={area === "board" ? "page" : undefined}
        aria-label={boardLabel}
        onClick={onNavigate}
        onPointerEnter={() => scheduleHoverPrefetch("nav:board", () => prefetchBoard())}
        onPointerLeave={() => cancelHoverPrefetch("nav:board")}
        onPointerDown={() => prefetchBoard()}
        onFocus={() => prefetchBoard()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <ListTodo size={16} aria-hidden />
        </span>
        Board
        {showHints ? (
          <ShortcutBadge keys="⌘⇧B" className="ml-auto" />
        ) : attentionCount ? (
          <span aria-hidden className="ml-auto rounded-full bg-muted px-1.5 text-xs tabular-nums text-orange">
            {attentionCount}
          </span>
        ) : null}
      </Link>
      <Link
        to="/artifacts"
        aria-current={area === "artifacts" ? "page" : undefined}
        aria-label="Artifacts"
        onClick={onNavigate}
        onPointerEnter={() => scheduleHoverPrefetch("nav:artifacts", () => prefetchArtifacts())}
        onPointerLeave={() => cancelHoverPrefetch("nav:artifacts")}
        onPointerDown={() => prefetchArtifacts()}
        onFocus={() => prefetchArtifacts()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Files size={16} aria-hidden />
        </span>
        Artifacts
      </Link>
      <Link
        to="/automations"
        aria-current={area === "automations" ? "page" : undefined}
        aria-label={automationFailed ? "Automations, latest run failed" : "Automations"}
        onClick={onNavigate}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Clock size={16} aria-hidden />
        </span>
        Automations
        {automationFailed ? (
          <span
            role="img"
            aria-label="Latest run failed"
            title="Latest run failed"
            className="ml-auto size-2 shrink-0 rounded-full bg-red-solid"
          />
        ) : null}
      </Link>
      <Link
        to="/integrations"
        aria-current={area === "integrations" ? "page" : undefined}
        aria-label="Integrations"
        onClick={onNavigate}
        onPointerEnter={() => scheduleHoverPrefetch("nav:integrations", () => prefetchIntegrations())}
        onPointerLeave={() => cancelHoverPrefetch("nav:integrations")}
        onPointerDown={() => prefetchIntegrations()}
        onFocus={() => prefetchIntegrations()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Cable size={16} aria-hidden />
        </span>
        Integrations
      </Link>
    </nav>
  );
}

/** Settings stays anchored in a single compact row at the bottom of the sidebar. */
function Footer({
  area,
  showHints,
  onNavigate,
}: {
  area: string | undefined;
  showHints?: boolean;
  onNavigate?: () => void;
}) {
  const { errors } = useNavigation();
  const label = `${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`;

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    currentExpanded,
    "dex-touch-row w-full",
  );

  return (
    <nav aria-label="Settings" className="flex shrink-0 flex-col gap-1 border-t border-border p-2">
      <QuotaButton />
      <Link
        to="/settings"
        aria-current={area === "settings" ? "page" : undefined}
        onClick={onNavigate}
        onPointerEnter={() => scheduleHoverPrefetch("nav:settings", () => prefetchSettings())}
        onPointerLeave={() => cancelHoverPrefetch("nav:settings")}
        onPointerDown={() => prefetchSettings()}
        onFocus={() => prefetchSettings()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Settings size={16} aria-hidden />
        </span>
        Settings
        {showHints ? (
          <ShortcutBadge keys="⌘," className="ml-auto" />
        ) : errors ? (
          <span role="img" aria-label={label} title={label} className="size-2 rounded-full bg-red-solid" />
        ) : null}
      </Link>
    </nav>
  );
}

function BotGroup({
  bot,
  status,
  open,
  shortcut,
  onNavigate,
}: {
  bot: Bot;
  status: BotStatus;
  open: boolean;
  shortcut?: string;
  onNavigate?: () => void;
}) {
  const botId = bot.id!;
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot);
  const reducedMotion = usePrefersReducedMotion();
  const [avatarAvailable, setAvatarAvailable] = useState(true);

  const animatedWorkingAvatar =
    avatarAvailable && status === "working" && bot.avatar !== "upload" && !reducedMotion;

  const label = [bot.name, dirty ? "instructions draft" : "", status ? statusLabel[status] : ""]
    .filter(Boolean)
    .join(", ");

  const hoverKey = `sidebar-bot:${botId}`;
  const onPointerEnter = () => scheduleHoverPrefetch(hoverKey, () => prefetchBot(botId));
  const onPointerLeave = () => cancelHoverPrefetch(hoverKey);
  const onPointerDown = () => prefetchBot(botId);

  return (
    <div className="group/bot relative flex min-w-0 items-center">
      <Link
        to="/b/$botId"
        params={{ botId }}
        aria-current={open ? "page" : undefined}
        aria-label={label}
        title={label}
        onClick={onNavigate}
        onPointerEnter={onPointerEnter}
        onPointerLeave={onPointerLeave}
        onPointerDown={onPointerDown}
        className={cn(
          "dex-nav-row dex-touch-row flex h-10 min-w-0 flex-1 items-center gap-2.5 rounded-dex-field px-2 text-dex-detail dex-touch:text-dex-body transition-colors outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring",
          currentExpanded,
          open ? "font-semibold text-foreground" : "font-medium text-muted-foreground hover:text-foreground",
        )}
      >
        <span className={sidebarRowLead}>
          <BotAvatar
            bot={bot}
            onAvailable={setAvatarAvailable}
            size={32}
            thinking={status === "working"}
            className="size-8 shrink-0 text-xs"
          />
        </span>
        <span className="min-w-0 flex-1 truncate">{bot.name}</span>
        {shortcut ? (
          <ShortcutBadge keys={shortcut} className="ml-auto" />
        ) : status === "needs" ? (
          <span className="flex shrink-0 items-center gap-1.5 text-xs font-medium text-orange">
            <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
            <span>Needs you</span>
          </span>
        ) : status === "working" && !animatedWorkingAvatar ? (
          <span
            aria-hidden
            data-working-fallback-dot=""
            className="size-2 shrink-0 rounded-full bg-green-solid"
          />
        ) : null}
      </Link>
      <Link
        to="/b/$botId/bot"
        params={{ botId }}
        aria-label={`Bot settings for ${bot.name}`}
        title={dirty ? `Bot settings (${bot.name} · Unsaved draft)` : `Bot settings (${bot.name})`}
        onClick={onNavigate}
        className={cn(
          "relative flex size-7 shrink-0 items-center justify-center rounded-dex-row text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring pointer-fine:absolute pointer-fine:top-1/2 pointer-fine:right-1 pointer-fine:-translate-y-1/2 pointer-fine:bg-sidebar/95 pointer-fine:backdrop-blur-xs pointer-coarse:size-10",
          !dirty &&
            "pointer-fine:opacity-0 group-hover/bot:opacity-100 group-has-[:focus-visible]/bot:opacity-100",
        )}
      >
        <Settings className="size-3.5" aria-hidden />
        {dirty ? (
          <span
            role="img"
            aria-label="Unsaved draft"
            className="absolute top-1 right-1 size-1.5 rounded-full bg-orange-solid"
          />
        ) : null}
      </Link>
    </div>
  );
}
