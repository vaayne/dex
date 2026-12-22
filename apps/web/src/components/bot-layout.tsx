import { useContext, useEffect, useRef, useState } from "react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { BotContext, useBotSettings, useBotId } from "../lib/bot-scope";
import { Link, Outlet, useParams, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";

import type { Session } from "../api/generated/types.gen";
import {
  getSessionOptions,
  getMainSessionOptions,
  listBotsOptions,
  listRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { MainTimeline } from "../routes/session";
import { ChatRunnerDesktop } from "./runner-desktop";
import { ChatWidthButton } from "./bot-navigation";
import { SessionSwitcherPopover, SessionSwitcherSheet } from "./session-switcher";
import { SessionToolsMenu } from "./session-tools-menu";
import { readableSessionTitle } from "../lib/session-title";
import { effectiveSessionRunner } from "../lib/workdir";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { InPaneContext, MainPane, MenuButton, MobileBackLink, ShellContext } from "./page";
import { sessionKey, updateRecents } from "../lib/recent-sessions";
import { cn } from "../lib/utils";
import {
  hasNativeBridge,
  isEmbeddedNativeWeb,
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
  const { activity, phone, registerSwitcher } = useContext(ShellContext);
  const botId = useBotId();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [, , segment, sessionSegment] = path.split("/").filter(Boolean);
  const onMain = segment === undefined;
  const [visitedMain, setVisitedMain] = useState(onMain);
  const [switcherOpen, setSwitcherOpen] = useState(false);
  const [switcherPath, setSwitcherPath] = useState(path);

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
  const mountMain = onMain || visitedMain || hasNativeBridge();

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

  const isChat = chatRoute;

  useEffect(() => {
    if (!embedded && isChat) return registerSwitcher?.(() => setSwitcherOpen((open) => !open));
  }, [embedded, isChat, registerSwitcher]);
  useNativeBackOverlay(!embedded && !phone && switcherOpen, () => setSwitcherOpen(false));
  const isMain = onMain || Boolean(shown?.main);
  const desktopRunnerName = desktopRunner?.name ?? "";
  const desktopEntryAvailable = desktopAvailable && Boolean(desktopRunner);

  if (switcherPath !== path) {
    setSwitcherPath(path);
    setSwitcherOpen(false);
  }

  useNativeBackOverlay(switcherOpen && !phone, () => setSwitcherOpen(false));

  useEffect(() => {
    if (embedded || !isChat) return;

    const shortcut = (event: KeyboardEvent) => {
      if (event.defaultPrevented || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "j")
        return;

      event.preventDefault();
      setSwitcherOpen((open) => !open);
    };

    window.addEventListener("keydown", shortcut);

    return () => window.removeEventListener("keydown", shortcut);
  }, [embedded, isChat]);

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

  const sessionTitle = isMain
    ? "Main chat"
    : shown
      ? readableSessionTitle(shown.title) || "New session"
      : "Session";

  const childSession = !isMain && shown?.parentId !== undefined;

  const switcherProps = {
    routeBotId: botId,
    currentSessionId: !isMain && shown ? shown.id : undefined,
    onMain: isMain,
  };

  const mobileTrigger = (
    <button
      type="button"
      onClick={phone ? () => setSwitcherOpen(true) : undefined}
      aria-label={`Switch session: ${settings.bot.name}, ${sessionTitle}`}
      aria-haspopup={phone ? "dialog" : undefined}
      className="flex min-h-11 min-w-0 flex-1 flex-col items-center justify-center gap-0.5 rounded-md px-1.5 py-0.5 text-center outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring sm:min-h-8"
    >
      <span className="flex min-w-0 max-w-full items-center gap-1 text-xs text-muted-foreground">
        <BotAvatar bot={settings.bot} className="size-4 shrink-0 rounded text-xs" />
        <span className="truncate">{settings.bot.name}</span>
        {childSession ? <span className="shrink-0">· Child session</span> : null}
      </span>
      <span className="flex min-w-0 max-w-full items-center gap-1 text-sm font-semibold text-foreground">
        <span id="page-title" tabIndex={-1} className="min-w-0 truncate outline-none">
          {sessionTitle}
        </span>
        <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
      </span>
    </button>
  );

  const desktopTrigger = (
    <button
      type="button"
      aria-label={`Switch session: ${settings.bot.name}, ${sessionTitle}`}
      className="flex min-h-8 min-w-0 max-w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-sm outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
    >
      <BotAvatar bot={settings.bot} className="size-6 shrink-0 rounded-md text-xs" />
      <span className="max-w-28 truncate text-muted-foreground">{settings.bot.name}</span>
      <span className="shrink-0 text-muted-foreground" aria-hidden>
        /
      </span>
      <span
        id="page-title"
        tabIndex={-1}
        className="min-w-0 truncate font-semibold text-foreground outline-none"
      >
        {sessionTitle}
      </span>
      <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
      <kbd className="ml-1 hidden shrink-0 rounded border border-border px-1 font-mono text-xs text-muted-foreground lg:inline">
        ⌘J
      </kbd>
    </button>
  );

  return (
    <InPaneContext.Provider value>
      <section className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar sm:bg-card dex-touch:bg-sidebar">
        {!embedded ? (
          <header
            className={cn(
              "dex-pane-titlebar flex h-12 max-sm:h-14 shrink-0 items-center gap-1 border-b border-border/50 bg-sidebar pr-1.5 pl-2 sm:gap-2 sm:bg-card sm:pl-4",
              isChat && "dex-chat-titlebar",
            )}
          >
            <MobileBackLink />
            <MenuButton />
            <div className="flex min-w-0 flex-1 items-center">
              {isChat ? (
                phone ? (
                  mobileTrigger
                ) : (
                  <SessionSwitcherPopover
                    open={switcherOpen}
                    onOpenChange={setSwitcherOpen}
                    trigger={desktopTrigger}
                    {...switcherProps}
                  />
                )
              ) : (
                <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm">
                  <Link
                    to="/b/$botId"
                    params={{ botId }}
                    className="flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:hidden"
                  >
                    <BotAvatar bot={settings.bot} className="size-6 shrink-0 rounded-md text-xs" />
                    <span className="truncate">{settings.bot.name}</span>
                  </Link>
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
                  {!isMain && shown?.taskKey ? (
                    <Link
                      to="/board/$taskKey"
                      params={{ taskKey: shown.taskKey }}
                      title={shown.taskTitle || shown.taskKey}
                      aria-label={
                        shown.taskTitle
                          ? `Task ${shown.taskKey}: ${shown.taskTitle}`
                          : `Task ${shown.taskKey}`
                      }
                      className="inline-flex h-7 shrink-0 items-center rounded-full bg-secondary px-2 font-mono text-xs font-medium text-secondary-foreground transition-colors hover:bg-secondary/80 max-sm:h-8 max-sm:px-2.5"
                    >
                      {shown.taskKey}
                    </Link>
                  ) : null}
                  {!phone ? <ChatWidthButton /> : null}
                  <SessionToolsMenu
                    bot={settings.bot}
                    desktopAvailable={desktopEntryAvailable}
                    desktopRunnerName={desktopRunnerName}
                    onToggleDesktop={() => setDesktopOpen((value) => !value)}
                  />
                </>
              ) : null}
              {activity}
            </div>
          </header>
        ) : null}
        {phone && !embedded && isChat ? (
          <SessionSwitcherSheet open={switcherOpen} onOpenChange={setSwitcherOpen} {...switcherProps} />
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
