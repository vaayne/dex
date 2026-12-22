import { QuotaButton } from "./provider-quota";
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  Cable,
  CalendarClock,
  Check,
  CheckCheck,
  FolderOpen,
  ListTodo,
  Plus,
  Radio,
  Search,
  Settings,
} from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { markSessionSeenMutation } from "../api/generated/@tanstack/react-query.gen";
import { useNavigation } from "../lib/navigation-model";
import { type BotStatus } from "../lib/board-attention";

import { sessionKey } from "../lib/recent-sessions";
import { sessionDisplayTitle } from "../lib/session-title";
import { BotContext } from "../lib/bot-scope";
import { refreshBoardAttention } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { cn } from "../lib/utils";
import { BotAvatar, SessionStatusGlyph } from "./bot-avatar";
import { BotCreateDialog } from "./bot-create-dialog";
import { Failure } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { Button, buttonVariants } from "./ui/button";
import { globalPages } from "./settings-switcher";
import { WorkspaceSwitcher } from "./workspace-settings";

const current =
  "relative aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-semibold aria-[current=page]:text-sidebar-accent-foreground aria-[current=page]:ring-1 aria-[current=page]:ring-primary/15 aria-[current=page]:focus-visible:ring-2 aria-[current=page]:focus-visible:ring-ring";

const currentExpanded = cn(
  current,
  'aria-[current=page]:before:content-[""] aria-[current=page]:before:absolute aria-[current=page]:before:left-0 aria-[current=page]:before:top-2 aria-[current=page]:before:bottom-2 aria-[current=page]:before:w-1 aria-[current=page]:before:rounded-full aria-[current=page]:before:bg-primary',
);

const row =
  "h-9 min-w-0 justify-start gap-2.5 rounded-lg border-0 px-2 text-sm font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground";

const statusLabel = { needs: "Needs attention", working: "Working" } as const;
const statusBadgeText = { needs: "Needs you", working: "Running" } as const;

/** First column: every sidebar row leads with a 20px slot so icons and status glyphs center alike. */
const rowLead = "flex w-5 shrink-0 items-center justify-center";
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
  const [preview, setPreview] = useState<{ compact: boolean; width: number } | null>(null);
  const compact = preview?.compact ?? savedCompact;
  const anyAutomationFailed = (bots.data?.bots ?? []).some((bot) => bot.activity?.automationFailed);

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
    setPreview(null);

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
      const nextCompact = raw < 140;
      const width = nextCompact ? resize.width : Math.min(sidebarWidth.max, Math.max(sidebarWidth.min, raw));

      if (nextCompact !== (active.next?.compact ?? savedCompact)) setPreview({ compact: nextCompact, width });
      active.next = { compact: nextCompact, width };

      if (sidebar.current) sidebar.current.style.width = sidebarSize(nextCompact, width);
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
        if (!compact) {
          if (width <= min) onCommit(true, width);
          else onCommit(false, Math.max(min, width - 20));
        }

        break;
      case "ArrowRight":
        onCommit(false, compact ? min : Math.min(max, width + 20));
        break;
      case "Home":
        onCommit(true, width);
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
      automationFailed={anyAutomationFailed}
      compact={compact}
      mobileDrawer={mobileDrawer}
    />
  );

  const settings = (
    <Footer area={area} compact={compact} mobileDrawer={mobileDrawer}>
      {mobileDrawer ? <WorkspaceSwitcher compact={compact} className="shrink-0" /> : null}
    </Footer>
  );

  const section = mobileDrawer
    ? "text-xs font-semibold uppercase text-muted-foreground"
    : "text-sm font-semibold text-foreground";

  return (
    <aside
      ref={sidebar}
      id={resize ? "desktop-sidebar" : undefined}
      aria-label="Sidebar"
      data-compact={compact ? "" : undefined}
      style={resize ? { width: sidebarSize(compact, preview?.width ?? resize.width) } : undefined}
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
          "dex-sidebar-header flex h-12 shrink-0 items-center gap-1 px-2",
          mobileDrawer && "h-16 px-3",
          compact && "h-auto flex-col items-center gap-1 px-0 py-2",
        )}
      >
        {mobileDrawer ? null : lead}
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
            {compact ? null : (
              <>
                <span>Search</span>
                {mobileDrawer ? null : (
                  <kbd className="ml-auto rounded-md border border-border bg-popover px-1.5 py-0.5 font-mono text-xs text-muted-foreground">
                    ⌘K
                  </kbd>
                )}
              </>
            )}
          </Button>
        </div>
      </div>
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
          {!compact && !mobileDrawer && area === "settings" ? (
            <nav aria-label="Preferences" className="mt-2 flex flex-col gap-0.5">
              <h2 className="px-2 pt-1 pb-1.5 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                Preferences
              </h2>
              {globalPages.map(({ to, label, icon: Icon }) => (
                <Link
                  key={to}
                  to={to}
                  activeOptions={{ exact: true, includeSearch: false }}
                  aria-current={path === to ? "page" : undefined}
                  onClick={onNavigate}
                  className={cn(
                    "flex h-9 min-w-0 items-center gap-2.5 rounded-lg px-2 text-sm font-medium text-muted-foreground outline-none hover:bg-accent/60 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
                    currentExpanded,
                  )}
                >
                  <span className={rowLead}>
                    <Icon size={15} aria-hidden />
                  </span>
                  <span className="min-w-0 flex-1 truncate">{label}</span>
                </Link>
              ))}
            </nav>
          ) : (
            <>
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
                {(bots.data?.bots ?? []).map((bot) => (
                  <BotContext.Provider key={bot.id} value={bot.id!}>
                    <BotGroup
                      bot={bot}
                      status={statuses.get(bot.id!)}
                      open={bot.id === openBot}
                      compact={compact}
                      mobileDrawer={mobileDrawer}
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
              <SidebarSessionGroups
                bots={bots.data?.bots ?? []}
                compact={compact}
                mobileDrawer={mobileDrawer}
                onNavigate={onNavigate}
              />
            </>
          )}
        </div>
        <ScrollFadeOverlay visible={scrolled} surface="sidebar" />
      </div>
      <AllSessionsLink compact={compact} mobileDrawer={mobileDrawer} onNavigate={onNavigate} />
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

/**
 * Session groups in priority order: Needs you, Running, Unread, then Recent visits (at most
 * five). A Session appears in only its highest-priority group and empty groups are hidden.
 * Rows are a single line — status avatar plus title — because the avatar carries the state. When a
 * title repeats across the visible groups, the row also shows its Bot name and #id; Task rows carry
 * a Task marker. Unread rows can be marked read in place, one at a time or all at once. The compact
 * rail shows the same avatars as icon buttons.
 */
function SidebarSessionGroups({
  bots,
  compact,
  mobileDrawer,
  onNavigate,
}: {
  bots: Bot[];
  compact: boolean;
  mobileDrawer?: boolean;
  onNavigate?: () => void;
}) {
  const {
    board,
    model,
    currentVisit,
    groups: { needs, running, unreadDone, recent: visits },
  } = useNavigation();

  const recent = mobileDrawer && currentVisit ? [currentVisit, ...visits] : visits;
  const seen = useMutation(markSessionSeenMutation());

  const markRead = (session: (typeof unreadDone)[number]) => {
    seen.mutate(
      { path: { botId: session.botId, sessionId: session.id } },
      { onSuccess: () => void refreshBoardAttention() },
    );
  };

  const markAllRead = async () => {
    await Promise.all(
      unreadDone.map((session) =>
        seen.mutateAsync({ path: { botId: session.botId, sessionId: session.id } }),
      ),
    );

    await refreshBoardAttention();
  };

  const botOf = (botId: string) => bots.find((item) => item.id === botId) ?? { id: botId, name: botId };

  const ringOf = (group: "needs" | "running" | "unread" | "recent") =>
    group === "needs" ? "needs" : group === "running" ? "running" : undefined;

  const dotOf = (session: (typeof needs)[number], group: "needs" | "running" | "unread") =>
    session.state === "failed" ? "failed" : group === "unread" ? "unread" : undefined;

  const statusOf = (session: (typeof needs)[number], group: "needs" | "running" | "unread") =>
    group === "needs"
      ? session.state === "failed"
        ? "Failed"
        : "Needs you"
      : group === "running"
        ? session.state === "running"
          ? "Running"
          : session.text || "Running"
        : "Unread";

  const destinationOf = (session: (typeof needs)[number]) =>
    session.main
      ? ({ to: "/b/$botId", params: { botId: session.botId } } as const)
      : ({
          to: "/b/$botId/s/$sessionId",
          params: { botId: session.botId, sessionId: String(session.id) },
        } as const);

  const displayTitleOf = (session: { id: number; main?: boolean; title: string }) =>
    sessionDisplayTitle(session);

  const titleCounts = new Map<string, number>();

  for (const title of [
    ...needs.map(displayTitleOf),
    ...running.map(displayTitleOf),
    ...unreadDone.map(displayTitleOf),
    ...recent.map(displayTitleOf),
  ]) {
    titleCounts.set(title, (titleCounts.get(title) ?? 0) + 1);
  }

  const duplicateHint = (session: {
    botId: string;
    id: number;
    main?: boolean;
    title: string;
    disambiguator?: string;
  }) => {
    const title = displayTitleOf(session);

    if ((titleCounts.get(title) ?? 0) <= 1) return null;
    const bot = botOf(session.botId);
    const id = session.disambiguator ?? `#${session.id}`;

    return `${bot.name} ${id}`;
  };

  const sessionGlyph = (
    session: (typeof needs)[number],
    group: "needs" | "running" | "unread" | "recent",
  ) => (
    <SessionStatusGlyph
      ring={ringOf(group)}
      dot={group === "recent" ? undefined : dotOf(session, group)}
      dim={group === "recent"}
    />
  );

  const mainBot = mobileDrawer ? model.currentBotId : undefined;
  const hasGroups = model.sessionGroups.length > 0 || mainBot;

  if (!hasGroups) {
    if (!board.isError) return null;

    return compact ? (
      <p role="alert" className="sr-only">
        Could not load sessions.
      </p>
    ) : (
      <div className="px-2 pt-2">
        <Failure title="Could not load sessions" error={board.error} retry={() => void board.refetch()} />
      </div>
    );
  }

  if (compact) {
    const compactSessionLink = (session: (typeof needs)[number], group: "needs" | "running" | "unread") => {
      const bot = botOf(session.botId);

      const title = displayTitleOf(session);

      const label = title + ", " + statusOf(session, group) + ", " + bot.name;

      return (
        <Link
          key={sessionKey(session)}
          {...destinationOf(session)}
          activeOptions={{ exact: true, includeSearch: false }}
          aria-label={label}
          title={label}
          onClick={onNavigate}
          className={cn("flex size-9 items-center justify-center rounded-lg hover:bg-accent", current)}
        >
          {sessionGlyph(session, group)}
        </Link>
      );
    };

    return (
      <nav
        aria-label="Sessions"
        className="mt-2 flex flex-col items-center gap-1 border-t border-border pt-3"
      >
        {needs.map((session) => compactSessionLink(session, "needs"))}
        {running.map((session) => compactSessionLink(session, "running"))}
        {unreadDone.map((session) => compactSessionLink(session, "unread"))}
        {recent.map((session) => {
          const bot = botOf(session.botId);

          const label = displayTitleOf(session) + ", " + bot.name;

          return (
            <Link
              key={sessionKey(session)}
              to="/b/$botId/s/$sessionId"
              params={{ botId: session.botId, sessionId: String(session.id) }}
              activeOptions={{ exact: true, includeSearch: false }}
              aria-label={label}
              title={label}
              onClick={onNavigate}
              className={cn("flex size-9 items-center justify-center rounded-lg hover:bg-accent", current)}
            >
              <SessionStatusGlyph dim />
            </Link>
          );
        })}
      </nav>
    );
  }

  const heading = (label: string, count: number, actions?: ReactNode) => (
    <h3 className="flex items-center gap-1.5 px-2 pt-3 pb-1 text-xs font-medium text-muted-foreground">
      {label === "Needs you" ? (
        <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
      ) : null}
      {label}
      <span className="font-normal tabular-nums">({count})</span>
      {actions ? <span className="ml-auto">{actions}</span> : null}
    </h3>
  );

  const sessionRow = (session: (typeof needs)[number], group: "needs" | "running" | "unread") => {
    const bot = botOf(session.botId);

    const title = displayTitleOf(session);

    const status = statusOf(session, group);
    const hint = duplicateHint(session);

    const link = (
      <Link
        key={sessionKey(session)}
        {...destinationOf(session)}
        activeOptions={{ exact: true, includeSearch: false }}
        aria-label={title + ", " + status + ", " + bot.name}
        title={status + " · " + bot.name}
        onClick={onNavigate}
        className={cn(
          "flex min-w-0 items-center gap-2.5 rounded-lg px-2 outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring " +
            (mobileDrawer ? "min-h-11" : "h-9"),
          group === "unread" && (mobileDrawer ? "pr-12" : "pr-8"),
          group !== "running" && "font-medium",
          currentExpanded,
        )}
      >
        {sessionGlyph(session, group)}
        <span className="min-w-0 flex-1 truncate text-sm">{title}</span>
        {hint ? <span className="shrink-0 text-xs text-muted-foreground">{hint}</span> : null}
      </Link>
    );

    if (group !== "unread") return link;

    return (
      <div key={sessionKey(session)} className="group relative">
        {link}
        <button
          type="button"
          aria-label={`Mark ${title} as read`}
          title="Mark as read"
          disabled={seen.isPending}
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            markRead(session);
          }}
          className={cn(
            "absolute top-1/2 flex -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground opacity-60 transition-opacity hover:bg-accent hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100",
            mobileDrawer ? "right-0 size-11" : "right-1 size-6",
          )}
        >
          <Check className="size-3.5" aria-hidden />
        </button>
      </div>
    );
  };

  const rows = (
    <>
      {mainBot ? (
        <Link
          to="/b/$botId"
          params={{ botId: mainBot }}
          activeOptions={{ exact: true, includeSearch: false }}
          className={cn(row, currentExpanded, "flex min-h-11 items-center")}
          onClick={onNavigate}
        >
          Main chat
        </Link>
      ) : null}
      {needs.length > 0 ? (
        <section aria-label="Needs you">
          {heading("Needs you", needs.length)}
          {needs.map((session) => sessionRow(session, "needs"))}
        </section>
      ) : null}
      {running.length > 0 ? (
        <section aria-label="Running">
          {heading("Running", running.length)}
          {running.map((session) => sessionRow(session, "running"))}
        </section>
      ) : null}
      {unreadDone.length > 0 ? (
        <section aria-label="Unread">
          {heading(
            "Unread",
            unreadDone.length,
            <button
              type="button"
              aria-label="Mark all as read"
              title="Mark all as read"
              disabled={seen.isPending}
              onClick={() => void markAllRead()}
              className={cn(
                "flex items-center gap-1 rounded-md font-normal text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50",
                mobileDrawer ? "min-h-11 min-w-11 justify-center px-2" : "px-1.5 py-0.5",
              )}
            >
              <CheckCheck className="size-3.5" aria-hidden />
              Mark all read
            </button>,
          )}
          {unreadDone.map((session) => sessionRow(session, "unread"))}
        </section>
      ) : null}
      {recent.length > 0 ? (
        <section aria-label="Recent">
          {heading("Recent", recent.length)}
          {recent.map((session) => {
            const bot = botOf(session.botId);

            const title = displayTitleOf(session);

            return (
              <Link
                key={sessionKey(session)}
                to="/b/$botId/s/$sessionId"
                params={{ botId: session.botId, sessionId: String(session.id) }}
                activeOptions={{ exact: true, includeSearch: false }}
                aria-label={title + ", " + bot.name}
                title={bot.name}
                onClick={onNavigate}
                className={cn(
                  "flex min-w-0 items-center gap-2.5 rounded-lg px-2 outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring " +
                    (mobileDrawer ? "min-h-11" : "h-9"),
                  currentExpanded,
                )}
              >
                <SessionStatusGlyph dim />
                <span className="min-w-0 flex-1 truncate text-sm">{title}</span>
                {duplicateHint(session) ? (
                  <span className="shrink-0 text-xs text-muted-foreground">{duplicateHint(session)}</span>
                ) : null}
              </Link>
            );
          })}
        </section>
      ) : null}
      {seen.isError ? (
        <div className="px-2 pt-2">
          <Failure title="Could not mark as read" error={seen.error} />
        </div>
      ) : null}
    </>
  );

  return (
    <nav aria-label="Sessions" className="flex flex-col gap-0.5">
      {mobileDrawer ? (
        <details open className="group/sessions">
          <summary className="flex min-h-11 cursor-pointer items-center justify-between px-2 text-xs text-muted-foreground">
            <span className="font-semibold uppercase">Sessions</span>
            <span className="group-open/sessions:hidden">Expand</span>
            <span className="hidden group-open/sessions:inline">Collapse</span>
          </summary>
          {rows}
        </details>
      ) : (
        <>
          <h2 className="px-2 pt-3 pb-2 text-sm font-semibold text-foreground">Sessions</h2>
          {rows}
        </>
      )}
    </nav>
  );
}

/** All sessions stays pinned below the scrolling Bots and session groups. */
function AllSessionsLink({
  compact,
  mobileDrawer,
  onNavigate,
}: {
  compact: boolean;
  mobileDrawer?: boolean;
  onNavigate?: () => void;
}) {
  const link = cn(buttonVariants({ variant: "ghost", size: "sm" }), row, mobileDrawer && "min-h-11");

  return (
    <div className={cn("shrink-0", compact ? "flex justify-center pb-1" : "px-2 pb-1")}>
      <Link
        to="/sessions"
        search={{}}
        activeOptions={{ exact: true, includeSearch: false }}
        aria-label="All sessions"
        title={compact ? "All sessions" : undefined}
        className={cn(
          link,
          compact ? current : currentExpanded,
          compact
            ? "size-9 justify-center p-0"
            : (mobileDrawer ? "min-h-11 " : "h-9 ") +
                "w-full gap-2.5 px-2 text-foreground hover:text-foreground",
        )}
        onClick={onNavigate}
      >
        {compact ? (
          <Radio size={15} aria-hidden />
        ) : (
          <>
            <span className="flex w-5 shrink-0 justify-center">
              <Radio size={16} aria-hidden />
            </span>
            All sessions
          </>
        )}
      </Link>
    </div>
  );
}

/** Board, Automations, Artifacts, and Integrations sit at the top of the sidebar as workspace-level views above Bots. */
function WorkspaceNav({
  area,
  attentionCount,
  automationFailed,
  compact,
  mobileDrawer,
}: {
  area: string | undefined;
  attentionCount: number;
  automationFailed: boolean;
  compact: boolean;
  mobileDrawer?: boolean;
}) {
  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

  const automationsLabel = automationFailed ? "Automations, latest run failed" : "Automations";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    compact ? current : currentExpanded,
    compact ? "size-9 justify-center rounded-lg p-0" : "w-full",
    !compact && "pointer-coarse:min-h-11",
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
        className={link}
      >
        <span className={rowLead}>
          <ListTodo size={15} aria-hidden />
        </span>
        {compact ? null : "Board"}
        {attentionCount ? (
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
        to="/automations"
        search={{}}
        aria-current={area === "automations" ? "page" : undefined}
        aria-label={automationsLabel}
        title={compact ? automationsLabel : undefined}
        className={link}
      >
        <span className={rowLead}>
          <CalendarClock size={15} aria-hidden />
        </span>
        {compact ? null : "Automations"}
        {automationFailed ? (
          compact ? (
            <span aria-hidden className="absolute top-1.5 right-1.5 size-2 rounded-full bg-red-solid" />
          ) : (
            <span
              role="img"
              aria-label="Latest run failed"
              title="Latest run failed"
              className="ml-auto size-2 rounded-full bg-red-solid"
            />
          )
        ) : null}
      </Link>
      <Link
        to="/artifacts"
        aria-current={area === "artifacts" ? "page" : undefined}
        aria-label="Artifacts"
        title={compact ? "Artifacts" : undefined}
        className={link}
      >
        <span className={rowLead}>
          <FolderOpen size={15} aria-hidden />
        </span>
        {compact ? null : "Artifacts"}
      </Link>
      <Link
        to="/integrations"
        aria-current={area === "integrations" ? "page" : undefined}
        aria-label="Integrations"
        title={compact ? "Integrations" : undefined}
        className={link}
      >
        <span className={rowLead}>
          <Cable size={15} aria-hidden />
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
  children,
}: {
  area: string | undefined;
  compact: boolean;
  mobileDrawer?: boolean;
  children?: ReactNode;
}) {
  const { errors } = useNavigation();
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
      <QuotaButton compact={compact} />
      {children}
      <Link
        to="/settings"
        aria-current={area === "settings" ? "page" : undefined}
        aria-label={compact ? settingsLabel : undefined}
        title={compact ? settingsLabel : undefined}
        className={link}
      >
        <span className={rowLead}>
          <Settings size={15} aria-hidden />
        </span>
        {compact ? null : "Settings"}
        {errors ? (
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
  onNavigate,
}: {
  bot: Bot;
  status: BotStatus;
  open: boolean;
  compact: boolean;
  mobileDrawer: boolean;
  onNavigate?: () => void;
}) {
  const botId = bot.id!;
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot);

  const label = [bot.name, dirty ? "instructions draft" : "", status ? statusLabel[status] : ""]
    .filter(Boolean)
    .join(", ");

  if (compact) {
    return (
      <Link
        to="/b/$botId"
        params={{ botId }}
        aria-current={open ? "page" : undefined}
        aria-label={label}
        title={label}
        className={cn(
          "flex size-9 items-center justify-center rounded-lg p-0 text-sm hover:bg-accent",
          current,
          open ? "font-semibold" : "font-medium text-muted-foreground",
        )}
      >
        <BotAvatar bot={bot} className="size-6 rounded-md text-xs" />
        {status ? (
          <span
            role="img"
            aria-label={statusLabel[status]}
            title={statusLabel[status]}
            className={cn(
              "absolute top-1 right-1 size-2 shrink-0 rounded-full",
              status === "needs" ? "bg-orange-solid" : "motion-safe:animate-pulse bg-green-solid",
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
      className={cn(
        "flex min-w-0 items-center gap-2.5 rounded-lg px-2 text-sm transition-colors outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring",
        mobileDrawer ? "min-h-11" : "h-9",
        currentExpanded,
        open ? "font-semibold text-foreground" : "font-medium text-muted-foreground hover:text-foreground",
      )}
    >
      <BotAvatar bot={bot} className="size-5 shrink-0 text-xs" />
      <span className="min-w-0 flex-1 truncate">{bot.name}</span>
      {status ? (
        <span
          className={cn(
            "flex shrink-0 items-center gap-1.5 text-xs font-medium",
            status === "needs" ? "text-orange" : "text-green",
          )}
        >
          <span
            aria-hidden
            className={cn(
              "size-2 shrink-0 rounded-full",
              status === "needs" ? "bg-orange-solid" : "motion-safe:animate-pulse bg-green-solid",
            )}
          />
          <span>{statusBadgeText[status]}</span>
        </span>
      ) : null}
    </Link>
  );
}
