import { useContext, useEffect, useRef, useState } from "react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { BotContext, useBotSettings, useBotId } from "../lib/bot-scope";
import { Link, Outlet, useParams, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";

import type { Session } from "../api/generated/types.gen";
import {
  getSessionOptions,
  getMainSessionOptions,
  listBotsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { SessionTitle, MainTimeline } from "../routes/session";
import { BotNavigation } from "./bot-navigation";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { InPaneContext, MainPane, MenuButton, MobileBackLink, ShellContext } from "./page";
import { sessionKey, updateRecents } from "../lib/recent-sessions";
import { cn } from "../lib/utils";
import {
  isEmbeddedNativeWeb,
  isNativeWorkspace,
  postNativeHost,
  titleBarDragProps,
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
    case "secrets":
      return [{ label: "Settings", to: "/b/$botId/bot" }, { label: "Secrets" }];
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
  "main" | "title" | "channel" | "automationId" | "parentId" | "parentBotId" | "parentBotName"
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

  if (parent) {
    message.parentTitle = parent.title || "";
    message.parentMain = parent.main;
  }

  return message;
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
      <Loading />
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
  const { mobileParent, activity } = useContext(ShellContext);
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
  const recordVisit = !embedded && !!openSession && session.isSuccess && !session.data.main;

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

  return (
    <InPaneContext.Provider value>
      <section className="flex min-w-0 flex-1 flex-col overflow-hidden bg-background">
        {!embedded ? (
          <header
            className="dex-pane-titlebar flex h-12 shrink-0 items-center gap-2 border-b border-border pr-2 pl-3 sm:pl-4"
            {...titleBarDragProps()}
          >
            {mobileParent ? !openSession ? <MobileBackLink parent={mobileParent} /> : null : <MenuButton />}
            <div data-no-drag className="flex min-w-0 flex-1 items-center gap-1.5">
              {shown ? (
                <>
                  <Link
                    to="/b/$botId"
                    params={{ botId }}
                    className="flex min-w-0 items-center gap-1 rounded-md hover:bg-accent"
                    aria-label={settings.bot.name}
                  >
                    <BotAvatar bot={settings.bot} className="size-5 rounded-md text-xs" />
                    {shown.main ? (
                      <SessionTitle session={shown} heading mainTitle={settings.bot.name} />
                    ) : (
                      <span className="max-w-20 truncate text-sm sm:max-w-28">{settings.bot.name}</span>
                    )}
                  </Link>
                  {shown.main ? null : (
                    <>
                      <span className="text-muted-foreground" aria-hidden>
                        /
                      </span>
                      <SessionTitle session={shown} heading mainTitle={settings.bot.name} />
                    </>
                  )}
                </>
              ) : (
                <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm">
                  <Link
                    to="/b/$botId"
                    params={{ botId }}
                    className="flex shrink-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                  >
                    <BotAvatar bot={settings.bot} className="size-5 rounded-md text-xs" />
                    <span className="max-w-28 truncate">{settings.bot.name}</span>
                  </Link>
                  {botPageCrumbs(segment, sessionSegment).map((crumb) => (
                    <span key={crumb.label} className="flex min-w-0 items-center gap-1">
                      <span aria-hidden className="shrink-0 text-muted-foreground">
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
              <BotNavigation bot={settings.bot} sessionId={shown?.id} />
              {activity}
            </div>
          </header>
        ) : null}
        <div className="dex-pane-body flex min-h-0 flex-1 flex-col overflow-hidden">
          <div inert={!onMain} className={cn("min-h-0 flex-1 flex-col", onMain ? "flex" : "hidden")}>
            {mountMain ? <MainTimeline settings={settings} visible={onMain} /> : null}
          </div>
          {!onMain ? <Outlet /> : null}
        </div>
      </section>
    </InPaneContext.Provider>
  );
}
