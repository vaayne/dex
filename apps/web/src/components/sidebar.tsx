import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Cable, Check, ListTodo, MessageCircle, Plus, Search, Settings } from "lucide-react";
import type { BoardAttention, Bot } from "../api/generated/types.gen";
import {
  getSessionOptions,
  getSettingsOptions,
  listBotsOptions,
  markSessionSeenMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { BotContext } from "../lib/bot-scope";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import {
  sidebarSessions,
  sidebarStateName,
  sidebarStatus,
  type BotStatus,
  type SidebarSession,
} from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { titleBarDragProps } from "../lib/native-host";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { BotCreateDialog } from "./bot-create-dialog";
import { SessionStatusIcon } from "./session-status";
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
  attention,
  attentionCount,
  lead,
  onSearch,
  className,
  compact: savedCompact = false,
  resize,
}: {
  path: string;
  openBot?: string;
  statuses: Map<string, BotStatus>;
  /** Lists active and recent Sessions under each Bot in expanded sidebars and drawers. */
  attention?: BoardAttention;
  attentionCount: number;
  lead: ReactNode;
  onSearch: () => void;
  className?: string;
  compact?: boolean;
  resize?: SidebarResize;
}) {
  const bots = useQuery(listBotsOptions());
  const params = useParams({ from: "/b/$botId/s/$sessionId", shouldThrow: false });
  const currentBot = params?.botId;
  const sessionId = params?.sessionId;
  const id = Number(sessionId);

  // The Session page owns the fetch. Subscribe here only to its cached title.
  const routeSession = useQuery({
    ...getSessionOptions({ path: { botId: currentBot ?? "", sessionId: id || 0 } }),
    enabled: false,
  });

  const currentSession =
    currentBot && Number.isSafeInteger(id) && id > 0 && routeSession.data && !routeSession.data.main
      ? { id, botId: currentBot, title: routeSession.data.title ?? "" }
      : undefined;

  const [creating, setCreating] = useState(false);
  const [area] = path.split("/").filter(Boolean);
  const sidebar = useRef<HTMLElement>(null);
  const [preview, setPreview] = useState<{ compact: boolean; width: number } | null>(null);
  const compact = preview?.compact ?? savedCompact;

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
      <WorkspaceNav area={area} attentionCount={attentionCount} compact={compact} />
      <nav
        aria-label="Bots"
        className={cn(
          "flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto pb-3",
          compact ? "items-center px-0" : "px-2",
        )}
      >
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
              path={path}
              attention={attention}
              currentSession={currentSession}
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

/** Board and Integrations sit at the top of the sidebar as workspace-level views above Bots. */
function WorkspaceNav({
  area,
  attentionCount,
  compact,
}: {
  area: string | undefined;
  attentionCount: number;
  compact: boolean;
}) {
  const boardLabel = attentionCount
    ? `Board, ${attentionCount} ${attentionCount === 1 ? "item needs" : "items need"} attention`
    : "Board";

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
            <span aria-hidden className="absolute top-1.5 right-1.5 size-2 rounded-full bg-orange" />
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
        to="/integrations"
        aria-current={area === "integrations" ? "page" : undefined}
        aria-label="Integrations"
        title={compact ? "Integrations" : "Shared skills and MCP servers"}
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
            <span aria-hidden className={cn(dot, "bg-red")} />
          ) : (
            <span role="img" aria-label={label} title={label} className="size-2 rounded-full bg-red" />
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
  path,
  attention,
  currentSession,
}: {
  bot: Bot;
  status: BotStatus;
  open: boolean;
  compact: boolean;
  path: string;
  attention?: BoardAttention;
  currentSession?: Parameters<typeof sidebarSessions>[2];
}) {
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot.instructions);

  const label = [bot.name, dirty ? "instructions draft" : "", status ? statusLabel[status] : ""]
    .filter(Boolean)
    .join(", ");

  const now = useNow();
  const sessions = compact ? [] : sidebarSessions(attention, bot.id!, currentSession);
  const markSeen = useMutation(markSessionSeenMutation());
  const sessionPath = (id: number) => `/b/${bot.id}/s/${id}`;
  // A listed Session takes the current mark from its Bot.
  const sessionOpen = sessions.some((session) => path === sessionPath(session.id));

  const botLink = (
    <Link
      to="/b/$botId"
      params={{ botId: bot.id! }}
      aria-current={open && !sessionOpen ? "page" : undefined}
      aria-label={label}
      title={label}
      className={cn(
        "flex h-9 min-w-0 items-center gap-2.5 rounded-lg px-2 text-sm hover:bg-accent",
        current,
        open ? "font-semibold" : "font-medium text-muted-foreground",
        compact && "relative size-9 justify-center p-0",
      )}
    >
      <BotAvatar bot={bot} className={compact ? "size-6 rounded-md text-xs" : "size-5 text-xs"} />
      {compact ? null : <span className="min-w-0 flex-1 truncate">{bot.name}</span>}
      {status ? (
        <span
          role="img"
          aria-label={statusLabel[status]}
          title={statusLabel[status]}
          className={cn(
            "size-2 shrink-0 rounded-full",
            compact && "absolute top-1 right-1",
            status === "needs" ? "bg-orange" : "motion-safe:animate-pulse bg-primary",
          )}
        />
      ) : null}
    </Link>
  );

  if (!sessions.length) return botLink;

  return (
    <div className="flex flex-col gap-0.5">
      {botLink}
      {sessions.map((session) => (
        <SessionRow
          key={session.id}
          session={session}
          now={now}
          open={path === sessionPath(session.id)}
          seen={() => markSeen.mutate({ path: { botId: bot.id!, sessionId: session.id } })}
        />
      ))}
    </div>
  );
}

/** One Session under its Bot. An unread result has a bold title and a Mark as read button on hover. */
function SessionRow({
  session,
  now,
  open,
  seen,
}: {
  session: SidebarSession;
  now: number;
  open: boolean;
  seen: () => void;
}) {
  const { state, text, unread } = sidebarStatus(session, now);
  const title = session.title.trim() || `Session #${session.id}`;
  const label = state ? `${title}, ${sidebarStateName[state]}` : title;

  return (
    <div className="group relative">
      <Link
        to="/b/$botId/s/$sessionId"
        params={{ botId: session.botId, sessionId: String(session.id) }}
        aria-current={open ? "page" : undefined}
        aria-label={label}
        title={label}
        className={cn(
          "flex h-7 min-w-0 items-center gap-2 rounded-lg pr-2 pl-9 text-xs text-muted-foreground hover:bg-accent hover:text-foreground",
          current,
        )}
      >
        {state ? (
          <SessionStatusIcon state={state} />
        ) : (
          <MessageCircle aria-hidden size={14} className="shrink-0" />
        )}
        <span className={cn("min-w-0 flex-1 truncate", unread && "font-semibold text-foreground")}>
          {title}
        </span>
        {text ? (
          <span
            className={cn(
              "shrink-0 tabular-nums",
              (state === "attention" || state === "stalled") && "text-orange",
              state === "failed" && "text-red",
              unread && "group-focus-within:invisible group-hover:invisible",
            )}
          >
            {text}
          </span>
        ) : null}
      </Link>
      {unread ? (
        <button
          type="button"
          aria-label={`Mark ${title} as read`}
          title="Mark as read"
          onClick={seen}
          className="invisible absolute top-1/2 right-1.5 grid size-5 -translate-y-1/2 place-items-center rounded text-muted-foreground group-focus-within:visible group-hover:visible hover:bg-background hover:text-foreground"
        >
          <Check aria-hidden size={12} />
        </button>
      ) : null}
    </div>
  );
}
