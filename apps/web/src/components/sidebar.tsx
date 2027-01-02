import { settingsReturnState, useProjectRoutes } from "../lib/project-navigation";
import { ProjectNav } from "./project-nav";
import { QuotaButton } from "./provider-quota";
import { useContext, useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "@tanstack/react-router";
import { Cable, ChevronsUpDown, Clock, Files, ListTodo, Plus, Search, Settings } from "lucide-react";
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
import { sidebarCurrent, sidebarRow, sidebarRowLead, sidebarGear } from "../lib/sidebar-styles";
import { useShortcutHints } from "../lib/shortcut-hints";
import { BotAvatar, usePrefersReducedMotion } from "./bot-avatar";
import { ShellContext } from "./page";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { SidebarResizer } from "./sidebar-resizer";
import { ShortcutBadge } from "./shortcut-badge";
import { fieldClass } from "./ui/input";
import { useHostFeatures } from "../lib/native-host";
import { useWorkspaceInfo, workspaceSettingsHref } from "./workspace-settings";

const current = sidebarCurrent;
const row = sidebarRow;

const statusLabel = { needs: "Needs attention", working: "Working" } as const;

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
  const { bots, visibleBots } = useNavigation();
  const { openCreateBot } = useContext(ShellContext);
  const [area] = path.split("/").filter(Boolean);
  const scrollRef = useRef<HTMLDivElement>(null);
  const scrolled = useScrollFade(scrollRef);
  const showHints = useShortcutHints() && Boolean(resize);
  const workspace = useWorkspaceInfo();
  const { switchWorkspace } = useHostFeatures();
  const brandTitle = workspace?.label ?? "Dex";
  const brandSubtitle = workspace?.subtitle ?? window.location.host;

  const brandInner = (
    <>
      <img src="/assets/dex-avatar.png" alt="" className="size-12 shrink-0 rounded-full object-cover" />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-dex-title font-semibold leading-tight text-foreground">
          {brandTitle}
        </span>
        <span className="truncate text-xs leading-tight text-muted-foreground">{brandSubtitle}</span>
      </span>
      {switchWorkspace ? (
        <ChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
      ) : null}
    </>
  );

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
          "ml-auto shrink-0 pointer-coarse:hidden dex-touch:hidden rounded-dex-row border border-border bg-card px-1.5 py-0.5 font-mono text-dex-micro text-muted-foreground",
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
      {resize ? (
        <div className="dex-sidebar-header flex h-12 shrink-0 items-center gap-1.5 px-2">
          {lead}
          {showHints ? <ShortcutBadge keys="⌘B" /> : null}
        </div>
      ) : null}
      <div className="shrink-0 px-2 pb-2">
        <div className="dex-sidebar-brand flex min-w-0 items-center gap-2 rounded-dex-group px-1 py-1">
          {switchWorkspace ? (
            <a
              href={workspaceSettingsHref}
              aria-label={`Switch workspace, ${brandTitle}`}
              title={`Switch workspace, ${brandTitle}`}
              className="flex min-w-0 flex-1 items-center gap-3 rounded-dex-group px-1.5 py-1 text-left outline-none transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
            >
              {brandInner}
            </a>
          ) : (
            <div className="flex min-w-0 flex-1 items-center gap-3 px-1.5 py-1">{brandInner}</div>
          )}
          {!resize ? lead : null}
        </div>
      </div>
      <div className="dex-sidebar-search shrink-0 px-2 pb-2">{searchControl}</div>
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scrollRef}
          data-sidebar-scroller=""
          className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-2 pb-3"
        >
          <WorkspaceNav
            area={area}
            attentionCount={attentionCount}
            automationFailed={(bots.data?.bots ?? []).some((bot) => bot.activity?.automationFailed)}
            showHints={showHints}
            onNavigate={onNavigate}
          />
          <div className="shrink-0">
            <ProjectNav onNavigate={onNavigate} />
          </div>
          <nav aria-label="Bots" className="flex shrink-0 flex-col gap-0.5">
            <div className="dex-sidebar-group mt-2 flex items-center justify-between px-2 pt-1 pb-2">
              <Link
                to="/bots"
                onClick={onNavigate}
                className="rounded-dex-row text-xs font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                Bots
              </Link>
              <button
                type="button"
                aria-label="New bot"
                title="New bot"
                onClick={openCreateBot}
                className="flex size-6 items-center justify-center rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
              >
                <Plus className="size-3.5" aria-hidden />
              </button>
            </div>
            {visibleBots.map((bot, index) => (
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
    </aside>
  );
}

/** Shared Workspace destinations reused by the desktop sidebar and the phone home screen. */
export const workspaceNavItems = [
  {
    to: "/board",
    area: "board",
    label: "Board",
    icon: ListTodo,
    prefetch: () => prefetchBoard(),
    shortcut: "⌘⇧B",
  },
  {
    to: "/artifacts",
    area: "artifacts",
    label: "Artifacts",
    icon: Files,
    prefetch: () => prefetchArtifacts(),
  },
  {
    to: "/automations",
    area: "automations",
    label: "Automations",
    icon: Clock,
  },
  {
    to: "/integrations",
    area: "integrations",
    label: "Integrations",
    icon: Cable,
    prefetch: () => prefetchIntegrations(),
  },
] as const;

/** Board and the shared Workspace destinations sit above Projects and Bots. */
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
  const { resource, projectLoading } = useProjectRoutes();

  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

  const link = cn(
    row,
    current,
    "dex-touch-row w-full outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
  );

  return (
    <nav aria-label="Workspace" className="flex shrink-0 flex-col gap-1">
      {workspaceNavItems.map((item) => {
        const Icon = item.icon;
        const disabled = item.area === "board" && projectLoading;
        const prefetch = "prefetch" in item ? item.prefetch : undefined;

        const itemLabel =
          item.area === "board"
            ? boardLabel
            : item.area === "automations" && automationFailed
              ? "Automations, latest run failed"
              : item.label;

        return (
          <Link
            key={item.to}
            to={item.to}
            {...resource(item.to)}
            disabled={disabled}
            aria-current={area === item.area ? "page" : undefined}
            aria-label={itemLabel !== item.label ? itemLabel : undefined}
            onClick={disabled ? undefined : onNavigate}
            onPointerEnter={prefetch ? () => scheduleHoverPrefetch(`nav:${item.area}`, prefetch) : undefined}
            onPointerLeave={prefetch ? () => cancelHoverPrefetch(`nav:${item.area}`) : undefined}
            onPointerDown={prefetch}
            onFocus={prefetch}
            className={cn(link, "aria-disabled:cursor-not-allowed aria-disabled:opacity-50")}
          >
            <span className={sidebarRowLead}>
              <Icon size={16} aria-hidden />
            </span>
            <span className="min-w-0 flex-1 truncate">{item.label}</span>
            {item.area === "board" && showHints ? (
              <ShortcutBadge keys={item.shortcut} className="ml-auto" />
            ) : item.area === "board" && attentionCount ? (
              <span
                aria-hidden
                className="ml-auto rounded-full bg-muted px-1.5 text-xs tabular-nums text-orange"
              >
                {attentionCount}
              </span>
            ) : item.area === "automations" && automationFailed ? (
              <span
                role="img"
                aria-label="Latest run failed"
                title="Latest run failed"
                className="ml-auto size-2 shrink-0 rounded-full bg-red-solid"
              />
            ) : null}
          </Link>
        );
      })}
    </nav>
  );
}

/** Settings stays anchored in a compact stacked footer shared by sidebar and drawer. */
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

  const { pathname, href } = useLocation({
    select: (location) => ({ pathname: location.pathname, href: location.href }),
  });

  const label = `${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`;

  const link = cn(
    row,
    current,
    "dex-touch-row w-full outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
  );

  return (
    <nav aria-label="Settings" className="flex shrink-0 flex-col gap-1 border-t border-border p-2">
      <QuotaButton />
      <Link
        to="/settings"
        state={settingsReturnState(pathname, href)}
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
        <span className="min-w-0 flex-1 truncate">Settings</span>
        {showHints ? (
          <ShortcutBadge keys="⌘," className="ml-auto" />
        ) : errors ? (
          <span
            role="img"
            aria-label={label}
            title={label}
            className="ml-auto size-2 shrink-0 rounded-full bg-red-solid"
          />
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
    <div
      className={cn(
        "@container/bot group/nav flex min-w-0 items-center rounded-dex-group transition-colors",
        open ? "bg-sidebar-accent ring-1 ring-primary/15" : "hover:bg-accent/60",
      )}
    >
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
          "dex-nav-row dex-touch-row flex h-10 min-w-0 flex-1 items-center gap-2.5 rounded-dex-group px-2 text-dex-detail dex-touch:text-dex-body outline-none focus-visible:ring-2 focus-visible:ring-ring",
          open
            ? "font-semibold text-sidebar-accent-foreground"
            : "font-medium text-muted-foreground hover:text-foreground",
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
          <span className="flex shrink-0 items-center gap-1 text-xs font-medium text-orange">
            <span
              aria-hidden
              data-status-marker="needs"
              className="size-2 shrink-0 rounded-none bg-orange-solid"
            />
            <span className="@max-[15rem]/bot:hidden">Needs you</span>
          </span>
        ) : status === "working" && !animatedWorkingAvatar ? (
          <span
            aria-hidden
            data-working-fallback-dot=""
            data-status-marker="working"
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
        className={sidebarGear(dirty)}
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
