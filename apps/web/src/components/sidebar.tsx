import { QuotaButton } from "./provider-quota";
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { Cable, Files, ListTodo, Plus, Search, Settings } from "lucide-react";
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
import { ShortcutBadge } from "./shortcut-badge";
import { Button, buttonVariants } from "./ui/button";
import { WorkspaceSwitcher } from "./workspace-settings";

const current =
  "relative aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-semibold aria-[current=page]:text-sidebar-accent-foreground aria-[current=page]:ring-1 aria-[current=page]:ring-primary/15 aria-[current=page]:focus-visible:ring-2 aria-[current=page]:focus-visible:ring-ring";

const currentExpanded = cn(
  current,
  'aria-[current=page]:before:content-[""] aria-[current=page]:before:absolute aria-[current=page]:before:left-0 aria-[current=page]:before:top-2 aria-[current=page]:before:bottom-2 aria-[current=page]:before:w-1 aria-[current=page]:before:rounded-full aria-[current=page]:before:bg-primary',
);

const row =
  "h-9 min-w-0 justify-start gap-2.5 rounded-lg border-0 px-2 text-dex-detail dex-touch:text-dex-body font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground";

const statusLabel = { needs: "Needs attention", working: "Working" } as const;

/** First column: every sidebar row leads with a 28px slot so icons, logos, and Bloub avatars center alike. */
export const sidebarRowLead = "flex w-7 shrink-0 items-center justify-center";
export const sidebarWidth = { min: 180, max: 380, default: 260, rail: 52 } as const;

const sidebarSize = (compact: boolean, width: number) => (compact ? `${sidebarWidth.rail}px` : `${width}px`);

type SidebarResize = {
  width: number;
  onCommit: (compact: boolean, width: number) => void;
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
  compact: savedCompact = false,
  mobileDrawer = false,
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
  compact?: boolean;
  mobileDrawer?: boolean;
  resize?: SidebarResize;
}) {
  const { bots } = useNavigation();
  const [creating, setCreating] = useState(false);
  const [area] = path.split("/").filter(Boolean);
  const sidebar = useRef<HTMLElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const scrolled = useScrollFade(scrollRef);
  const compact = savedCompact;
  const showHints = useShortcutHints() && !compact && !mobileDrawer;

  const drag = useRef<{
    pointer: number;
    left: number;
    handle: HTMLDivElement;
    next?: { compact: boolean; width: number };
    cleanup: () => void;
  } | null>(null);

  useEffect(() => () => drag.current?.cleanup(), []);

  function finishDrag(commit: boolean) {
    const active = drag.current;

    if (!resize || !active) return;
    drag.current = null;
    active.cleanup();
    const next = commit && active.next ? active.next : { compact: savedCompact, width: resize.width };

    if (sidebar.current) sidebar.current.style.width = sidebarSize(next.compact, next.width);

    if (commit && active.next) resize.onCommit(next.compact, next.width);
  }

  function startResize(event: PointerEvent<HTMLDivElement>) {
    if (!resize || event.button !== 0 || !event.isPrimary || drag.current) return;
    event.preventDefault();
    const handle = event.currentTarget;
    const pointer = event.pointerId;
    const left = sidebar.current!.getBoundingClientRect().left;
    const prevCursor = document.documentElement.style.cursor;
    const prevSelect = document.documentElement.style.userSelect;

    handle.dataset.resizing = "";
    document.documentElement.style.cursor = "col-resize";
    document.documentElement.style.userSelect = "none";

    // Track on window instead of relying on pointer capture: WebKit can fire lostpointercapture
    // before pointerup (or during compact layout flips), which would otherwise cancel every drag.
    const onMove = (move: globalThis.PointerEvent) => {
      const active = drag.current;

      if (!active || move.pointerId !== active.pointer) return;
      const raw = move.clientX - active.left;
      const width = Math.min(sidebarWidth.max, Math.max(sidebarWidth.min, raw));

      active.next = { compact: false, width };

      if (sidebar.current) sidebar.current.style.width = sidebarSize(false, width);
    };

    const onUp = (up: globalThis.PointerEvent) => {
      if (drag.current?.pointer === up.pointerId) finishDrag(true);
    };

    const onCancel = (cancel: globalThis.PointerEvent) => {
      if (drag.current?.pointer === cancel.pointerId) finishDrag(false);
    };

    const onBlur = () => finishDrag(false);

    const cleanup = () => {
      delete handle.dataset.resizing;
      document.documentElement.style.cursor = prevCursor;
      document.documentElement.style.userSelect = prevSelect;
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onCancel);
      window.removeEventListener("blur", onBlur);
    };

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onCancel);
    window.addEventListener("blur", onBlur);
    drag.current = { pointer, left, handle, cleanup };
  }

  function resizeByKey(event: KeyboardEvent<HTMLDivElement>) {
    if (!resize) return;
    const { min, max } = sidebarWidth;
    const { width, onCommit, onCollapse } = resize;

    switch (event.key) {
      case "ArrowLeft":
        onCommit(false, Math.max(min, width - 20));
        break;
      case "ArrowRight":
        onCommit(false, Math.min(max, width + 20));
        break;
      case "Home":
        onCommit(false, min);
        break;
      case "End":
        onCommit(false, max);
        break;
      case "Enter":
        onCollapse();
        break;
      default:
        return;
    }

    event.preventDefault();
  }

  const workspace = (
    <WorkspaceNav
      area={area}
      attentionCount={attentionCount}
      compact={compact}
      mobileDrawer={mobileDrawer}
      showHints={showHints}
    />
  );

  const settings = (
    <Footer area={area} compact={compact} mobileDrawer={mobileDrawer} showHints={showHints}>
      {mobileDrawer ? <WorkspaceSwitcher compact={compact} className="shrink-0" /> : null}
    </Footer>
  );

  const searchControl =
    compact || mobileDrawer ? (
      <div className="dex-sidebar-search contents">
        <Button
          variant="ghost"
          size="sm"
          aria-label="Search bots and sessions"
          aria-haspopup="dialog"
          title="Search bots and sessions (⌘K / Ctrl+K)"
          onClick={onSearch}
          className={cn(
            "min-w-0 text-muted-foreground",
            mobileDrawer && "min-h-11",
            compact
              ? "size-9 rounded-lg p-0 hover:bg-accent hover:text-foreground"
              : "flex-1 justify-start gap-2 rounded-xl border border-border bg-card px-2 shadow-input hover:bg-popover hover:text-foreground dark:hover:bg-popover",
          )}
        >
          <Search />
          {compact ? null : <span className="truncate">Search</span>}
        </Button>
      </div>
    ) : (
      <Button
        variant="ghost"
        size="sm"
        aria-label="Search bots and sessions"
        aria-haspopup="dialog"
        title="Search bots and sessions (⌘K / Ctrl+K)"
        onClick={onSearch}
        className="h-9 w-full min-w-0 justify-start gap-2.5 rounded-xl border border-border bg-card px-2 text-dex-detail text-muted-foreground shadow-input hover:bg-popover hover:text-foreground dark:hover:bg-popover"
      >
        <span className={sidebarRowLead}>
          <Search size={16} aria-hidden />
        </span>
        <span className="truncate">Search</span>
        <kbd
          className={cn(
            "ml-auto shrink-0 rounded-md border border-border bg-popover px-1.5 py-0.5 font-mono text-dex-micro text-muted-foreground",
            showHints && "border-primary/40 text-foreground",
          )}
        >
          ⌘K
        </kbd>
      </Button>
    );

  const section = mobileDrawer
    ? "text-xs font-semibold tracking-wider uppercase text-muted-foreground"
    : "text-xs font-medium text-muted-foreground";

  return (
    <aside
      ref={sidebar}
      id={resize ? "desktop-sidebar" : undefined}
      aria-label="Sidebar"
      data-compact={compact ? "" : undefined}
      style={resize ? { width: sidebarSize(compact, resize.width) } : undefined}
      className={cn(
        "dex-sidebar relative flex h-full shrink-0 flex-col border-r border-border bg-sidebar",
        compact ? "w-13" : "w-[260px]",
        className,
      )}
    >
      {mobileDrawer ? (
        <div className="flex min-h-14 shrink-0 items-center justify-between border-b border-border pl-4 pr-2">
          <span className="font-semibold">Dex</span>
          {lead}
        </div>
      ) : null}
      <div
        className={cn(
          "dex-sidebar-header flex h-12 shrink-0 items-center gap-1.5 px-2",
          mobileDrawer && "h-16 px-3",
          compact && "h-auto flex-col items-center gap-1 px-0 py-2",
        )}
      >
        {mobileDrawer ? null : lead}
        {compact || mobileDrawer ? searchControl : showHints ? <ShortcutBadge keys="⌘B" /> : null}
      </div>
      {compact || mobileDrawer ? null : (
        <div className="dex-sidebar-search shrink-0 px-2 pb-2">{searchControl}</div>
      )}
      {mobileDrawer ? null : workspace}
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scrollRef}
          className={cn(
            "flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto pb-3",
            compact ? "items-center px-0" : "px-2",
          )}
        >
          {mobileDrawer ? (
            <>
              <h2 className={cn(section, "px-2 pt-1 pb-2")}>Workspace</h2>
              {workspace}
            </>
          ) : null}
          <nav aria-label="Bots" className={cn("flex flex-col gap-0.5", compact && "items-center")}>
            {compact ? null : (
              <div className="mt-2 flex items-center justify-between px-2 pt-1 pb-2">
                <h2 className={section}>Bots</h2>
                <button
                  type="button"
                  aria-label="New bot"
                  title="New bot"
                  onClick={() => setCreating(true)}
                  className={cn(
                    "flex items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground",
                    mobileDrawer ? "size-11" : "size-6",
                  )}
                >
                  <Plus className="size-3.5" aria-hidden />
                </button>
              </div>
            )}
            {(bots.data?.bots ?? []).map((bot, index) => (
              <BotContext.Provider key={bot.id} value={bot.id!}>
                <BotGroup
                  bot={bot}
                  status={statuses.get(bot.id!)}
                  open={bot.id === openBot}
                  compact={compact}
                  mobileDrawer={mobileDrawer}
                  shortcut={showHints && index < 9 ? `⌘${index + 1}` : undefined}
                  onNavigate={onNavigate}
                />
              </BotContext.Provider>
            ))}
            {compact ? (
              <button
                type="button"
                aria-label="New bot"
                title="New bot"
                onClick={() => setCreating(true)}
                className={cn(
                  buttonVariants({ variant: "ghost", size: "sm" }),
                  row,
                  "mt-1 size-9 justify-center rounded-lg p-0",
                )}
              >
                <Plus className="size-4 shrink-0" aria-hidden />
              </button>
            ) : null}
            {bots.isError ? (
              <p role="alert" className={compact ? "sr-only" : "px-2 text-xs text-red"}>
                Could not load the bots.
              </p>
            ) : null}
          </nav>
        </div>
        <ScrollFadeOverlay visible={scrolled} surface="sidebar" />
      </div>
      {mobileDrawer ? (
        <div className="shrink-0 border-t border-border bg-card p-2">{settings}</div>
      ) : (
        <>
          {settings}
          <WorkspaceSwitcher
            compact={compact}
            className={cn(
              "shrink-0",
              compact
                ? "flex flex-col items-center py-2 before:mb-2 before:block before:h-px before:w-5 before:bg-border"
                : "border-t border-border p-2",
            )}
          />
        </>
      )}
      {resize ? (
        <div
          role="separator"
          aria-label="Resize sidebar"
          aria-controls="desktop-sidebar"
          aria-orientation="vertical"
          aria-valuemin={sidebarWidth.rail}
          aria-valuemax={sidebarWidth.max}
          aria-valuenow={compact ? sidebarWidth.rail : resize.width}
          aria-valuetext={compact ? "Icon rail" : undefined}
          tabIndex={0}
          className="dex-sidebar-resize absolute inset-y-0 -right-1.5 z-20 w-3 cursor-col-resize touch-none outline-none before:absolute before:inset-y-0 before:left-1/2 before:w-0.5 before:-translate-x-1/2 hover:before:bg-ring/60 focus-visible:before:bg-ring data-resizing:before:bg-ring"
          onPointerDown={startResize}
          onDoubleClick={() => resize.onCommit(false, sidebarWidth.default)}
          onKeyDown={resizeByKey}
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
  compact,
  mobileDrawer,
  showHints,
}: {
  area: string | undefined;
  attentionCount: number;
  compact: boolean;
  mobileDrawer?: boolean;
  showHints?: boolean;
}) {
  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    compact ? current : currentExpanded,
    compact ? "size-9 justify-center rounded-lg p-0" : "w-full",
    !compact && "dex-touch-row",
    mobileDrawer && !compact && "min-h-11",
  );

  return (
    <nav
      aria-label="Workspace"
      className={cn(
        "flex shrink-0 flex-col gap-1",
        compact
          ? "items-center pb-2 after:mt-1 after:block after:h-px after:w-5 after:bg-border"
          : mobileDrawer
            ? ""
            : "px-2 pb-2",
      )}
    >
      <Link
        to="/board"
        aria-current={area === "board" ? "page" : undefined}
        aria-label={boardLabel}
        title={compact ? boardLabel : undefined}
        onPointerEnter={() => scheduleHoverPrefetch("nav:board", () => prefetchBoard())}
        onPointerLeave={() => cancelHoverPrefetch("nav:board")}
        onPointerDown={() => prefetchBoard()}
        onFocus={() => prefetchBoard()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <ListTodo size={16} aria-hidden />
        </span>
        {compact ? null : "Board"}
        {showHints ? (
          <ShortcutBadge keys="⌘⇧B" className="ml-auto" />
        ) : attentionCount ? (
          compact ? (
            <span aria-hidden className="absolute top-1.5 right-1.5 size-2 rounded-full bg-orange-solid" />
          ) : (
            <span
              aria-hidden
              className="ml-auto rounded-full bg-muted px-1.5 text-xs tabular-nums text-orange"
            >
              {attentionCount}
            </span>
          )
        ) : null}
      </Link>
      <Link
        to="/artifacts"
        aria-current={area === "artifacts" ? "page" : undefined}
        aria-label="Artifacts"
        title={compact ? "Artifacts" : undefined}
        onPointerEnter={() => scheduleHoverPrefetch("nav:artifacts", () => prefetchArtifacts())}
        onPointerLeave={() => cancelHoverPrefetch("nav:artifacts")}
        onPointerDown={() => prefetchArtifacts()}
        onFocus={() => prefetchArtifacts()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Files size={16} aria-hidden />
        </span>
        {compact ? null : "Artifacts"}
      </Link>
      <Link
        to="/integrations"
        aria-current={area === "integrations" ? "page" : undefined}
        aria-label="Integrations"
        title={compact ? "Integrations" : undefined}
        onPointerEnter={() => scheduleHoverPrefetch("nav:integrations", () => prefetchIntegrations())}
        onPointerLeave={() => cancelHoverPrefetch("nav:integrations")}
        onPointerDown={() => prefetchIntegrations()}
        onFocus={() => prefetchIntegrations()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Cable size={16} aria-hidden />
        </span>
        {compact ? null : "Integrations"}
      </Link>
    </nav>
  );
}

/** Settings stays anchored in a single compact row at the bottom of the sidebar. */
function Footer({
  area,
  compact,
  mobileDrawer,
  showHints,
  children,
}: {
  area: string | undefined;
  compact: boolean;
  mobileDrawer?: boolean;
  showHints?: boolean;
  children?: ReactNode;
}) {
  const { errors, hostControls } = useNavigation();
  const label = `${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`;
  const settingsLabel = errors ? `Settings, ${label}` : "Settings";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    compact ? current : currentExpanded,
    compact ? "size-9 justify-center rounded-lg p-0" : "w-full",
    mobileDrawer && !compact && "min-h-11",
  );

  const dot = "absolute top-1.5 right-1.5 size-2 rounded-full";

  return (
    <nav
      aria-label="Settings"
      className={cn(
        "flex shrink-0 flex-col gap-1",
        compact
          ? "items-center py-2 before:mb-1 before:block before:h-px before:w-5 before:bg-border"
          : mobileDrawer
            ? ""
            : "border-t border-border p-2",
      )}
    >
      {hostControls ? <QuotaButton compact={compact} /> : null}
      {children}
      <Link
        to="/settings"
        aria-current={area === "settings" ? "page" : undefined}
        aria-label={compact ? settingsLabel : undefined}
        title={compact ? settingsLabel : undefined}
        onPointerEnter={() => scheduleHoverPrefetch("nav:settings", () => prefetchSettings())}
        onPointerLeave={() => cancelHoverPrefetch("nav:settings")}
        onPointerDown={() => prefetchSettings()}
        onFocus={() => prefetchSettings()}
        className={link}
      >
        <span className={sidebarRowLead}>
          <Settings size={16} aria-hidden />
        </span>
        {compact ? null : "Settings"}
        {showHints ? (
          <ShortcutBadge keys="⌘," className="ml-auto" />
        ) : errors ? (
          compact ? (
            <span aria-hidden className={cn(dot, "bg-red-solid")} />
          ) : (
            <span role="img" aria-label={label} title={label} className="size-2 rounded-full bg-red-solid" />
          )
        ) : null}
      </Link>
    </nav>
  );
}

function BotGroup({
  bot,
  status,
  open,
  compact,
  mobileDrawer,
  shortcut,
  onNavigate,
}: {
  bot: Bot;
  status: BotStatus;
  open: boolean;
  compact: boolean;
  mobileDrawer: boolean;
  shortcut?: string;
  onNavigate?: () => void;
}) {
  const botId = bot.id!;
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot);
  const reducedMotion = usePrefersReducedMotion();
  const animatedWorkingAvatar = status === "working" && bot.avatar !== "upload" && !reducedMotion;

  const label = [bot.name, dirty ? "instructions draft" : "", status ? statusLabel[status] : ""]
    .filter(Boolean)
    .join(", ");

  const hoverKey = `sidebar-bot:${botId}`;
  const onPointerEnter = () => scheduleHoverPrefetch(hoverKey, () => prefetchBot(botId));
  const onPointerLeave = () => cancelHoverPrefetch(hoverKey);
  const onPointerDown = () => prefetchBot(botId);

  if (compact) {
    return (
      <Link
        to="/b/$botId"
        params={{ botId }}
        aria-current={open ? "page" : undefined}
        aria-label={label}
        title={label}
        onPointerEnter={onPointerEnter}
        onPointerLeave={onPointerLeave}
        onPointerDown={onPointerDown}
        className={cn(
          "dex-nav-row flex size-10 items-center justify-center rounded-lg p-0 text-sm hover:bg-accent",
          current,
          open ? "font-semibold" : "font-medium text-muted-foreground",
        )}
      >
        <BotAvatar bot={bot} size={32} thinking={status === "working"} className="size-8 shrink-0 text-xs" />
        {status === "needs" || (status === "working" && !animatedWorkingAvatar) ? (
          <span
            role="img"
            aria-label={statusLabel[status]}
            title={statusLabel[status]}
            className={cn(
              "absolute top-1 right-1 size-2 shrink-0 rounded-full",
              status === "needs" ? "bg-orange-solid" : "bg-green-solid",
            )}
          />
        ) : null}
      </Link>
    );
  }

  return (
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
        "dex-nav-row flex min-w-0 items-center gap-2.5 rounded-lg px-2 text-dex-detail dex-touch:text-dex-body transition-colors outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring",
        mobileDrawer ? "min-h-11" : "h-10",
        currentExpanded,
        open ? "font-semibold text-foreground" : "font-medium text-muted-foreground hover:text-foreground",
      )}
    >
      <span className={sidebarRowLead}>
        <BotAvatar bot={bot} size={32} thinking={status === "working"} className="size-8 shrink-0 text-xs" />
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
  );
}
