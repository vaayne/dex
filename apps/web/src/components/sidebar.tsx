import { QuotaButton } from "./provider-quota";
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Cable, CalendarClock, FolderOpen, ListTodo, Plus, Radio, Search, Settings } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { getSettingsOptions, listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { activity } from "../lib/activity";
import { boardAttentionOptions, type BotStatus } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { sessionKey, useRecentSessions } from "../lib/recent-sessions";
import { BotContext } from "../lib/bot-scope";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { titleBarDragProps } from "../lib/native-host";
import { cn } from "../lib/utils";
import { BotAvatar, BotAvatarStatus } from "./bot-avatar";
import { BotCreateDialog } from "./bot-create-dialog";
import { Button, buttonVariants } from "./ui/button";
import { WorkspaceSwitcher } from "./workspace-settings";

// The open page and the open Bot share one mark.
const current =
  "aria-[current=page]:bg-card aria-[current=page]:text-foreground aria-[current=page]:shadow-[0_0_0_1px_var(--border),0_1px_2px_rgb(0_0_0/0.06)]";

const row = cn(
  "h-8 min-w-0 justify-start gap-2 rounded-lg border-0 px-2 text-sm font-normal text-muted-foreground hover:bg-accent hover:text-foreground",
  current,
);

const statusLabel = { needs: "Needs attention", working: "Working" } as const;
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
  const bots = useQuery(listBotsOptions());
  const [creating, setCreating] = useState(false);
  const [area] = path.split("/").filter(Boolean);
  const sidebar = useRef<HTMLElement>(null);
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

  return (
    <aside
      ref={sidebar}
      id={resize ? "desktop-sidebar" : undefined}
      aria-label="Sidebar"
      data-compact={compact ? "" : undefined}
      style={resize ? { width: sidebarSize(compact, preview?.width ?? resize.width) } : undefined}
      className={cn(
        "dex-sidebar relative flex h-full shrink-0 flex-col border-r border-border bg-sidebar",
        compact ? "w-14" : "w-[260px]",
        className,
      )}
    >
      <div
        className={cn(
          "dex-sidebar-header flex h-12 shrink-0 items-center gap-1 px-2",
          compact && "h-auto flex-col items-center gap-1 px-0 py-2",
        )}
      >
        <div className="dex-sidebar-titlebar contents" {...titleBarDragProps()}>
          {lead}
        </div>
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
              compact
                ? "size-9 rounded-lg p-0 hover:bg-accent hover:text-foreground"
                : "flex-1 justify-start gap-2 bg-muted/60",
            )}
          >
            <Search />
            {compact ? null : (
              <>
                <span>Search</span>
                <kbd className="ml-auto text-xs">⌘K</kbd>
              </>
            )}
          </Button>
        </div>
      </div>
      <WorkspaceNav
        area={area}
        attentionCount={attentionCount}
        automationFailed={anyAutomationFailed}
        compact={compact}
      />
      <div
        className={cn(
          "flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto pb-3",
          compact ? "items-center px-0" : "px-2",
        )}
      >
        <nav aria-label="Bots" className={cn("flex flex-col gap-0.5", compact && "items-center")}>
          {compact ? null : (
            <div className="mt-2 flex items-center justify-between px-2 py-1">
              <span className="text-xs font-semibold text-muted-foreground">Bots</span>
              <button
                type="button"
                aria-label="New bot"
                title="New bot"
                onClick={() => setCreating(true)}
                className="flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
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
        <SidebarSessionGroups bots={bots.data?.bots ?? []} compact={compact} onNavigate={onNavigate} />
      </div>
      <AllSessionsLink compact={compact} onNavigate={onNavigate} />
      <Footer area={area} compact={compact} />
      <WorkspaceSwitcher
        compact={compact}
        className={cn(
          "shrink-0",
          compact
            ? "flex flex-col items-center py-2 before:mb-2 before:block before:h-px before:w-5 before:bg-border"
            : "border-t border-border p-2",
        )}
      />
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
          data-no-drag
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
 * Rows are a single line — status avatar plus title — because the avatar carries the state and
 * the Bot name lives in the label. The compact rail shows the same avatars as icon buttons.
 */
function SidebarSessionGroups({
  bots,
  compact,
  onNavigate,
}: {
  bots: Bot[];
  compact: boolean;
  onNavigate?: () => void;
}) {
  const board = useQuery(boardAttentionOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const { needs, taskNeeds, running, unreadDone, recent } = activity(board.data, now, visits);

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

  const sessionAvatar = (
    session: (typeof needs)[number],
    group: "needs" | "running" | "unread" | "recent",
    avatarClass: string,
  ) => (
    <BotAvatarStatus
      bot={botOf(session.botId)}
      ring={ringOf(group)}
      dot={group === "recent" ? undefined : dotOf(session, group)}
      dim={group === "recent"}
      className={avatarClass}
    />
  );

  if (compact) {
    const compactSessionLink = (session: (typeof needs)[number], group: "needs" | "running" | "unread") => {
      const bot = botOf(session.botId);

      const title = session.main ? "Main" : session.title.trim() || "Session #" + session.id;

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
          {sessionAvatar(session, group, "size-6 rounded-md")}
        </Link>
      );
    };

    return (
      <nav aria-label="Sessions" className="flex flex-col items-center gap-1 pt-2">
        {needs.map((session) => compactSessionLink(session, "needs"))}
        {taskNeeds.map((task) => {
          const bot = botOf(task.assigneeBotId);

          const label = task.title + ", Needs you, " + bot.name;

          return (
            <Link
              key={task.key}
              to="/board/$taskKey"
              params={{ taskKey: task.key }}
              aria-label={label}
              title={label}
              onClick={onNavigate}
              className={cn("flex size-9 items-center justify-center rounded-lg hover:bg-accent", current)}
            >
              <BotAvatarStatus bot={bot} ring="needs" className="size-6 rounded-md" />
            </Link>
          );
        })}
        {running.map((session) => compactSessionLink(session, "running"))}
        {unreadDone.map((session) => compactSessionLink(session, "unread"))}
        {recent.map((session) => {
          const bot = botOf(session.botId);

          const label = session.title + ", " + bot.name;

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
              <BotAvatarStatus bot={bot} dim className="size-6 rounded-md" />
            </Link>
          );
        })}
      </nav>
    );
  }

  const heading = (label: string, count: number) => (
    <h3 className="flex items-center gap-1.5 px-2 pt-2 pb-1 text-xs font-semibold text-muted-foreground">
      {label}
      <span className="font-normal tabular-nums">({count})</span>
    </h3>
  );

  const sessionRow = (session: (typeof needs)[number], group: "needs" | "running" | "unread") => {
    const bot = botOf(session.botId);

    const title = session.main ? "Main" : session.title.trim() || "Session #" + session.id;

    const status = statusOf(session, group);

    return (
      <Link
        key={sessionKey(session)}
        {...destinationOf(session)}
        activeOptions={{ exact: true, includeSearch: false }}
        aria-label={title + ", " + status + ", " + bot.name}
        title={status + " · " + bot.name}
        onClick={onNavigate}
        className={cn("flex h-8 min-w-0 items-center gap-2 rounded-lg px-2 hover:bg-accent", current)}
      >
        {sessionAvatar(session, group, "size-4 rounded-sm")}
        <span className={cn("min-w-0 flex-1 truncate text-sm", group !== "running" && "font-medium")}>
          {title}
        </span>
      </Link>
    );
  };

  return (
    <nav aria-label="Sessions" className="flex flex-col gap-0.5 pt-2">
      <h2 className="px-2 py-1 text-xs font-semibold text-muted-foreground">Sessions</h2>
      {needs.length + taskNeeds.length > 0 ? (
        <section aria-label="Needs you">
          {heading("Needs you", needs.length + taskNeeds.length)}
          {needs.map((session) => sessionRow(session, "needs"))}
          {taskNeeds.map((task) => {
            const bot = botOf(task.assigneeBotId);

            return (
              <Link
                key={task.key}
                to="/board/$taskKey"
                params={{ taskKey: task.key }}
                aria-label={task.title + ", Needs you, " + bot.name}
                title={"Needs you · " + bot.name}
                onClick={onNavigate}
                className={cn("flex h-8 min-w-0 items-center gap-2 rounded-lg px-2 hover:bg-accent", current)}
              >
                <BotAvatarStatus bot={bot} ring="needs" className="size-4 rounded-sm" />
                <span className="min-w-0 flex-1 truncate text-sm font-medium">{task.title}</span>
              </Link>
            );
          })}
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
          {heading("Unread", unreadDone.length)}
          {unreadDone.map((session) => sessionRow(session, "unread"))}
        </section>
      ) : null}
      {recent.length > 0 ? (
        <section aria-label="Recent">
          {heading("Recent", recent.length)}
          {recent.map((session) => {
            const bot = botOf(session.botId);

            return (
              <Link
                key={sessionKey(session)}
                to="/b/$botId/s/$sessionId"
                params={{ botId: session.botId, sessionId: String(session.id) }}
                activeOptions={{ exact: true, includeSearch: false }}
                aria-label={session.title + ", " + bot.name}
                title={bot.name}
                onClick={onNavigate}
                className={cn("flex h-8 min-w-0 items-center gap-2 rounded-lg px-2 hover:bg-accent", current)}
              >
                <BotAvatarStatus bot={bot} dim className="size-4 rounded-sm" />
                <span className="min-w-0 flex-1 truncate text-sm">{session.title}</span>
              </Link>
            );
          })}
        </section>
      ) : null}
    </nav>
  );
}

/** All sessions stays pinned below the scrolling Bots and session groups. */
function AllSessionsLink({ compact, onNavigate }: { compact: boolean; onNavigate?: () => void }) {
  const link = cn(buttonVariants({ variant: "ghost", size: "sm" }), row);

  return (
    <div className={cn("shrink-0", compact ? "flex justify-center pb-1" : "px-2 pb-1")}>
      <Link
        to="/sessions"
        search={{}}
        activeOptions={{ exact: true, includeSearch: false }}
        aria-label="All sessions"
        title={compact ? "All sessions" : undefined}
        className={cn(link, compact ? "size-9 justify-center p-0" : "w-full")}
        onClick={onNavigate}
      >
        <Radio size={15} aria-hidden />
        {compact ? null : "All sessions"}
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
}: {
  area: string | undefined;
  attentionCount: number;
  automationFailed: boolean;
  compact: boolean;
}) {
  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

  const automationsLabel = automationFailed ? "Automations, latest run failed" : "Automations";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    compact ? "relative size-9 justify-center rounded-lg p-0" : "w-full",
  );

  return (
    <nav
      aria-label="Workspace"
      className={cn(
        "flex shrink-0 flex-col gap-1",
        compact
          ? "items-center pb-2 after:mt-1 after:block after:h-px after:w-5 after:bg-border"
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
        <ListTodo size={15} aria-hidden />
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
        <CalendarClock size={15} aria-hidden />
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
        <FolderOpen size={15} aria-hidden />
        {compact ? null : "Artifacts"}
      </Link>
      <Link
        to="/integrations"
        aria-current={area === "integrations" ? "page" : undefined}
        aria-label="Integrations"
        title={compact ? "Integrations" : undefined}
        className={link}
      >
        <Cable size={15} aria-hidden />
        {compact ? null : "Integrations"}
      </Link>
    </nav>
  );
}

/** Settings stays anchored in a single compact row at the bottom of the sidebar. */
function Footer({ area, compact }: { area: string | undefined; compact: boolean }) {
  const settings = useQuery(getSettingsOptions());
  const errors = settings.data?.providers.filter((p) => p.error).length ?? 0;
  const label = `${errors} ${errors === 1 ? "provider needs" : "providers need"} attention`;
  const settingsLabel = errors ? `Settings, ${label}` : "Settings";

  const link = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    row,
    compact ? "relative size-9 justify-center rounded-lg p-0" : "w-full",
  );

  const dot = "absolute top-1.5 right-1.5 size-2 rounded-full";

  return (
    <nav
      aria-label="Settings"
      className={cn(
        "flex shrink-0 flex-col gap-1",
        compact
          ? "items-center py-2 before:mb-1 before:block before:h-px before:w-5 before:bg-border"
          : "border-t border-border p-2",
      )}
    >
      <QuotaButton compact={compact} />
      <Link
        to="/settings"
        aria-current={area === "settings" ? "page" : undefined}
        aria-label={compact ? settingsLabel : undefined}
        title={compact ? settingsLabel : undefined}
        className={link}
      >
        <Settings size={15} aria-hidden />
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
          "relative flex size-9 items-center justify-center rounded-lg p-0 text-sm hover:bg-accent",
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
        "flex min-w-0 items-center gap-2.5 rounded-lg px-2 text-sm transition-colors outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring",
        mobileDrawer ? "min-h-11" : "h-9",
        current,
        open ? "font-semibold text-foreground" : "font-medium text-muted-foreground hover:text-foreground",
      )}
    >
      <BotAvatar bot={bot} className="size-5 shrink-0 text-xs" />
      <span className="min-w-0 flex-1 truncate">{bot.name}</span>
      {status ? (
        <span
          role="img"
          aria-label={statusLabel[status]}
          title={statusLabel[status]}
          className={cn(
            "size-2 shrink-0 rounded-full",
            status === "needs" ? "bg-orange-solid" : "motion-safe:animate-pulse bg-green-solid",
          )}
        />
      ) : null}
    </Link>
  );
}
