import { useContext, useEffect, useRef, useState } from "react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { BotContext, useBotSettings, useBotId } from "../lib/bot-scope";
import { Link, Outlet, useNavigate, useParams, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Check, ChevronDown, EllipsisVertical, Monitor } from "lucide-react";

import type { Bot, Session } from "../api/generated/types.gen";
import {
  getSessionOptions,
  getMainSessionOptions,
  listBotsOptions,
  listRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { SessionTitle, MainTimeline } from "../routes/session";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { BotNavigation, NewSession } from "./bot-navigation";
import { ChatRunnerDesktop } from "./runner-desktop";
import { Button } from "./ui/button";
import { effectiveSessionRunner } from "../lib/workdir";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { InPaneContext, MainPane, MenuButton, ShellContext } from "./page";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { sessionKey, updateRecents } from "../lib/recent-sessions";
import { cn } from "../lib/utils";
import {
  isEmbeddedNativeWeb,
  isNativeWorkspace,
  postNativeHost,
  useNativeBackOverlay,
} from "../lib/native-host";

const channelNames = new Map([
  ["telegram", "Telegram"],
  ["wechat", "WeChat"],
  ["feishu", "Feishu / Lark"],
]);

type BotCrumb = { label: string; to?: "/b/$botId/bot" | "/automations" };

function botPageCrumbs(segment: string | undefined, detail: string | undefined): BotCrumb[] {
  switch (segment) {
    case "bot":
      return [{ label: "Settings" }];
    case "integrations":
    case "skills":
      return [{ label: "Settings", to: "/b/$botId/bot" }, { label: "Integrations" }];
    case "channels":
      return [
        { label: "Settings", to: "/b/$botId/bot" },
        { label: (detail && channelNames.get(detail)) || "Channels" },
      ];
    case "automations":
      return detail
        ? [{ label: "Automations", to: "/automations" }, { label: "Automation" }]
        : [{ label: "Automations" }];
    default:
      return [];
  }
}

type EmbeddedTitleSession = Pick<
  Session,
  | "main"
  | "title"
  | "channel"
  | "automationId"
  | "parentId"
  | "parentBotId"
  | "parentBotName"
  | "taskKey"
  | "taskTitle"
>;

type EmbeddedTitleParent = Pick<Session, "main" | "title">;

type EmbeddedTitleMessage = {
  op: "embeddedTitle";
  route: string;
  title: string;
  main: boolean;
  channel?: string;
  automationId?: string;
  parentId?: number;
  parentBotId?: string;
  parentBotName?: string;
  parentTitle?: string;
  parentMain?: boolean;
  taskKey?: string;
  taskTitle?: string;
};

export function buildEmbeddedTitleMessage(
  route: string,
  session: EmbeddedTitleSession,
  parent?: EmbeddedTitleParent,
): EmbeddedTitleMessage {
  const message: EmbeddedTitleMessage = {
    op: "embeddedTitle",
    route,
    title: session.title || "",
    main: session.main,
  };

  if (session.channel) message.channel = session.channel;

  if (session.automationId) message.automationId = session.automationId;

  if (session.parentId !== undefined) message.parentId = session.parentId;

  if (session.parentBotId) message.parentBotId = session.parentBotId;

  if (session.parentBotName) message.parentBotName = session.parentBotName;

  if (session.taskKey) message.taskKey = session.taskKey;

  if (session.taskTitle) message.taskTitle = session.taskTitle;

  if (parent) {
    message.parentTitle = parent.title || "";
    message.parentMain = parent.main;
  }

  return message;
}

type EmbeddedDesktopMessage = {
  op: "embeddedDesktop";
  route: string;
  available: boolean;
  open: boolean;
  runnerName: string;
};

export type EmbeddedDesktopState = { available: boolean; open: boolean; runnerName: string };

/**
 * The native shell mirrors this toggle in its own top-right session actions
 * (the Web header is hidden in embedded panes), so the pane reports the
 * entry's availability, open state, and Runner name on every change.
 */
export function buildEmbeddedDesktopMessage(
  route: string,
  desktop: EmbeddedDesktopState,
): EmbeddedDesktopMessage {
  return {
    op: "embeddedDesktop",
    route,
    available: desktop.available,
    open: desktop.available && desktop.open,
    runnerName: desktop.available ? desktop.runnerName : "",
  };
}

/**
 * Keep Main mounted after a visit to preserve its stream and draft. Native panes mount it
 * even on direct entry to a subpage because the stream forwards live Main notices to the host.
 */
export function BotLayout() {
  const { botId = "default" } = useParams({ strict: false });

  return (
    <BotContext.Provider key={botId} value={botId}>
      <BotView />
    </BotContext.Provider>
  );
}

function BotView() {
  const botId = useBotId();
  const bots = useQuery(listBotsOptions());
  const missing = bots.data && !bots.data.bots.some((bot) => bot.id === botId);
  const settings = useBotSettings(botId);

  return missing ? (
    <MainPane>
      <div className="p-8">
        <h1 id="page-title" className="text-xl font-semibold">
          Bot not found
        </h1>
        <p className="mt-2 text-muted-foreground">Dex has no bot with this ID.</p>
        <Link to="/" className="mt-4 block underline">
          Open Dex
        </Link>
      </div>
    </MainPane>
  ) : settings.isPending ? (
    <MainPane>
      <Loading className="p-4 sm:p-6" />
    </MainPane>
  ) : settings.isError ? (
    <MainPane>
      <div className="mx-auto max-w-[720px] px-4 py-10 sm:px-8">
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      </div>
    </MainPane>
  ) : (
    <BotPane settings={settings.data} />
  );
}

function BotPane({ settings }: { settings: Settings }) {
  const { activity, phone } = useContext(ShellContext);
  const botId = useBotId();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [, , segment, sessionSegment] = path.split("/").filter(Boolean);
  const onMain = segment === undefined;
  const [visitedMain, setVisitedMain] = useState(onMain);

  if (onMain && !visitedMain) setVisitedMain(true);
  const sessionId = Number(sessionSegment);
  const openSession = segment === "s" && Number.isSafeInteger(sessionId) && sessionId > 0 ? sessionId : 0;

  // The session page reads the same query, so this adds no request.
  const session = useQuery({
    ...getSessionOptions({ path: { botId, sessionId: openSession } }),
    enabled: openSession > 0,
  });

  const main = useQuery({ ...getMainSessionOptions({ path: { botId } }), enabled: onMain });
  const shown = onMain ? main.data : openSession > 0 ? session.data : undefined;

  // The chat desktop follows the session's effective Runner, but only once
  // that binding is confirmed. While the session is loading there is no safe
  // default: a child session may override the bot's Runner, and guessing
  // would briefly point the panel (and its input) at the wrong machine.
  // Switching bot, leaving the chat routes, or changing binding closes the
  // panel and disconnects; it never follows to a new machine, and reopening
  // is always an explicit click.
  const chatRoute = onMain || openSession > 0;

  const effectiveRunnerId = shown ? effectiveSessionRunner(shown, settings.bot) : "";

  const runners = useQuery({ ...listRunnersOptions(), refetchInterval: 10000 });

  // The local Runner is the workspace host itself; it is not a registered
  // environment, so synthesize its entry instead of looking it up.
  const desktopRunner =
    effectiveRunnerId === "local"
      ? { id: "local", name: "Local", kind: "local", runner: { online: true } }
      : runners.data?.runners.find((env) => env.id === effectiveRunnerId);

  const desktopAvailable =
    Boolean(shown) && chatRoute && (effectiveRunnerId === "local" || desktopRunner?.kind === "runner");

  const [desktopOpen, setDesktopOpen] = useState(false);

  const [desktopBinding, setDesktopBinding] = useState(`${botId}:${effectiveRunnerId}`);

  const binding = `${botId}:${chatRoute ? effectiveRunnerId : ""}`;

  if (binding !== desktopBinding) {
    setDesktopBinding(binding);
    setDesktopOpen(false);
  }

  const embedded = isEmbeddedNativeWeb();
  const mountMain = onMain || visitedMain || isNativeWorkspace();

  const needsParent = Boolean(
    !session.data?.main &&
    session.data?.parentId !== undefined &&
    ["web", ""].includes(session.data?.channel ?? ""),
  );

  const parentBotId = session.data?.parentBotId ?? botId;
  const parentId = session.data?.parentId ?? 0;

  // Share query cache with ParentLink without blocking initial embeddedTitle dispatch.
  const parent = useQuery({
    ...getSessionOptions({ path: { botId: parentBotId, sessionId: parentId } }),
    enabled: embedded && openSession > 0 && needsParent && parentId > 0,
  });

  const visitedSession = useRef<string | undefined>(undefined);
  const loadedTitle = session.data?.title ?? "";
  const recordVisit = !!openSession && session.isSuccess && !session.data.main;

  useEffect(() => {
    if (!recordVisit) {
      visitedSession.current = undefined;

      return;
    }

    const visit = { botId, id: openSession, title: loadedTitle, at: Date.now() };
    const key = sessionKey(visit);
    updateRecents(visitedSession.current === key ? { key, title: visit.title } : { visit });
    visitedSession.current = key;
  }, [recordVisit, botId, openSession, loadedTitle]);

  useEffect(() => {
    if (!embedded || !openSession || !session.data) return;
    const message = buildEmbeddedTitleMessage(path, session.data, needsParent ? parent.data : undefined);

    const report = () =>
      queueMicrotask(() => {
        if (location.pathname === path) postNativeHost(message);
      });

    // The shell must report the route before the host can apply its title.
    report();
    window.addEventListener("dex-host-ready", report);

    return () => window.removeEventListener("dex-host-ready", report);
  }, [embedded, openSession, path, session.data, needsParent, parent.data]);

  const isChat = onMain || openSession > 0;
  const isMain = onMain || Boolean(shown?.main);
  const desktopRunnerName = desktopRunner?.name ?? "";
  const desktopEntryAvailable = desktopAvailable && Boolean(desktopRunner);

  // Embedded panes hide the Web header, so the native shell renders the same
  // entry in its top-right session actions from this report and sends
  // dex-native-desktop-toggle back when pressed. The composer hosts neither.
  useEffect(() => {
    if (!embedded || !isChat) return;

    const message = buildEmbeddedDesktopMessage(path, {
      available: desktopEntryAvailable,
      open: desktopOpen,
      runnerName: desktopRunnerName,
    });

    const report = () =>
      queueMicrotask(() => {
        if (location.pathname === path) postNativeHost(message);
      });

    report();

    window.addEventListener("dex-host-ready", report);

    return () => window.removeEventListener("dex-host-ready", report);
  }, [embedded, isChat, path, desktopEntryAvailable, desktopOpen, desktopRunnerName]);

  useEffect(() => {
    if (!embedded) return;

    const toggle = () => {
      if (desktopEntryAvailable) setDesktopOpen((value) => !value);
    };

    window.addEventListener("dex-native-desktop-toggle", toggle);

    return () => window.removeEventListener("dex-native-desktop-toggle", toggle);
  }, [embedded, desktopEntryAvailable]);

  const actions = <BotNavigation bot={settings.bot} sessionId={shown?.id} />;

  return (
    <InPaneContext.Provider value>
      <section className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar sm:bg-card dex-touch:bg-sidebar">
        {!embedded ? (
          <header className="dex-pane-titlebar flex h-12 max-sm:h-14 shrink-0 items-center gap-2 border-b border-border/50 bg-sidebar pr-2 pl-3 sm:bg-card sm:pl-4">
            <MenuButton />
            <div className="flex min-w-0 flex-1 items-center gap-1.5">
              {isChat ? (
                <>
                  {phone ? (
                    <>
                      <BotAvatar bot={settings.bot} className="size-8 shrink-0 rounded-lg text-xs" />
                      <div className="min-w-0">
                        <div
                          id={isMain ? "page-title" : undefined}
                          tabIndex={isMain ? -1 : undefined}
                          className="truncate text-sm font-semibold outline-none"
                        >
                          {settings.bot.name}
                        </div>
                        {!isMain && shown ? (
                          <div className="flex items-center gap-1 text-muted-foreground">
                            <SessionTitle session={shown} heading mainTitle={settings.bot.name} />
                          </div>
                        ) : isMain ? (
                          <div className="text-xs text-muted-foreground">Main chat</div>
                        ) : null}
                      </div>
                    </>
                  ) : !isMain && shown ? (
                    <>
                      <span className="flex min-w-0 items-center gap-1.5">
                        <BotHeaderMenu bot={settings.bot} onMain={false} path={path} />
                        <span className="text-muted-foreground" aria-hidden>
                          /
                        </span>
                      </span>
                      <SessionTitle session={shown} heading mainTitle={settings.bot.name} />
                    </>
                  ) : (
                    <BotHeaderMenu bot={settings.bot} onMain={isMain} path={path} />
                  )}
                </>
              ) : (
                <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm">
                  <span className="flex min-w-0 items-center max-sm:hidden">
                    <BotHeaderMenu bot={settings.bot} onMain={false} path={path} />
                  </span>
                  {botPageCrumbs(segment, sessionSegment).map((crumb, index, crumbs) => (
                    <span
                      key={crumb.label}
                      className={cn(
                        "flex min-w-0 items-center gap-1",
                        index < crumbs.length - 1 && "max-sm:hidden",
                      )}
                    >
                      <span aria-hidden className="shrink-0 text-muted-foreground max-sm:hidden">
                        /
                      </span>
                      {crumb.to === "/automations" ? (
                        <Link
                          to="/automations"
                          search={{ bot: botId }}
                          className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                        >
                          {crumb.label}
                        </Link>
                      ) : crumb.to ? (
                        <Link
                          to={crumb.to}
                          params={{ botId }}
                          className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                        >
                          {crumb.label}
                        </Link>
                      ) : (
                        <span className="min-w-0 truncate font-medium text-foreground">{crumb.label}</span>
                      )}
                    </span>
                  ))}
                </nav>
              )}
            </div>
            <div className="flex shrink-0 items-center justify-end gap-1">
              {isChat ? (
                <>
                  {phone ? actions : null}
                  {desktopAvailable && desktopRunner ? (
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      aria-pressed={desktopOpen}
                      aria-label={`Remote desktop: ${desktopRunner.name}`}
                      title={`Remote desktop: ${desktopRunner.name}`}
                      className={cn(
                        "size-11 shrink-0 text-muted-foreground hover:text-foreground sm:size-8 pointer-coarse:size-11",
                        desktopOpen && "bg-accent text-foreground",
                      )}
                      onClick={() => setDesktopOpen((value) => !value)}
                    >
                      <Monitor aria-hidden className="size-4 shrink-0" />
                    </Button>
                  ) : null}
                  {phone ? (
                    <BotHeaderMenu bot={settings.bot} onMain={isMain} path={path} more />
                  ) : (
                    <>
                      <div className="flex items-center gap-0.5">
                        <NewSession botId={botId} />
                        {actions}
                      </div>
                      <span aria-hidden className="mx-0.5 h-4 w-px bg-border" />
                    </>
                  )}
                </>
              ) : null}
              {activity}
            </div>
          </header>
        ) : null}
        <div
          className={cn(
            "dex-pane-body flex min-h-0 flex-1 overflow-hidden",
            desktopOpen && desktopAvailable ? "desktop-host" : "flex-col",
          )}
        >
          <div inert={!onMain} className={cn("min-h-0 min-w-0 flex-1 flex-col", onMain ? "flex" : "hidden")}>
            {mountMain ? <MainTimeline settings={settings} visible={onMain} /> : null}
          </div>
          {!onMain ? <Outlet /> : null}
          {desktopOpen && desktopAvailable && desktopRunner ? (
            <aside
              key={binding}
              aria-label={`Remote desktop of ${desktopRunner.name}`}
              className="desktop-aside"
            >
              <ChatRunnerDesktop
                runnerId={effectiveRunnerId}
                runnerName={desktopRunner.name}
                online={desktopRunner.runner?.online ?? false}
                onClose={() => setDesktopOpen(false)}
              />
            </aside>
          ) : null}
        </div>
      </section>
    </InPaneContext.Provider>
  );
}

function BotHeaderMenu({
  bot,
  onMain,
  path,
  more = false,
}: {
  bot: Bot;
  onMain: boolean;
  path: string;
  more?: boolean;
}) {
  const botId = bot.id!;
  const navigate = useNavigate();
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot);
  const automationFailed = Boolean(bot.activity?.automationFailed);
  const [open, setOpen] = useState(false);
  const [menuPath, setMenuPath] = useState(path);

  if (menuPath !== path) {
    setMenuPath(path);
    setOpen(false);
  }

  useNativeBackOverlay(open, () => setOpen(false));

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      {more ? (
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-11 text-muted-foreground"
              aria-label="More"
            />
          }
        >
          <EllipsisVertical aria-hidden />
        </DropdownMenuTrigger>
      ) : (
        <DropdownMenuTrigger
          render={
            <button
              type="button"
              id={onMain ? "page-title" : undefined}
              className={cn(
                "flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-sm outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring max-sm:min-h-11 max-sm:px-2.5 pointer-coarse:min-h-11",
                onMain ? "text-foreground" : "shrink-0 text-muted-foreground hover:text-foreground",
              )}
            />
          }
        >
          <BotAvatar bot={bot} className="size-6 shrink-0 rounded-md text-xs" />
          <span
            className={cn(
              "truncate",
              onMain ? "font-display text-base font-semibold tracking-[-0.01em]" : "max-w-20 sm:max-w-28",
            )}
          >
            {bot.name}
          </span>
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        </DropdownMenuTrigger>
      )}
      <DropdownMenuContent
        align={more ? "end" : "start"}
        className="w-56 max-sm:[&_[role=menuitem]]:min-h-11"
      >
        {more ? <NewSession botId={botId} menu /> : null}
        <DropdownMenuItem
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/b/$botId", params: { botId } });
          }}
        >
          <span>Main chat</span>
          {onMain ? <Check className="ml-auto size-4" aria-hidden /> : null}
        </DropdownMenuItem>
        <DropdownMenuItem
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/b/$botId/bot", params: { botId } });
          }}
        >
          <span>Bot settings</span>
          {dirty ? (
            <span
              role="img"
              aria-label="Unsaved draft"
              title="Unsaved draft"
              className="ml-auto size-2 rounded-full bg-orange-solid"
            />
          ) : null}
        </DropdownMenuItem>
        <DropdownMenuItem
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/automations", search: { bot: botId } });
          }}
        >
          <span>Automations</span>
          {automationFailed ? (
            <span
              role="img"
              aria-label="Latest run failed"
              title="Latest run failed"
              className="ml-auto size-2 rounded-full bg-red-solid"
            />
          ) : null}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/sessions", search: { bot: botId } });
          }}
        >
          <span>All sessions</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
