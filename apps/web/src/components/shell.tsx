import { projectFromFilter } from "../lib/creation";
import { useApp } from "../lib/app-state";
import { useLayoutMode } from "../lib/layout";
import { settingsReturnState, useProjectRoutes } from "../lib/project-navigation";
import { backLabel, parentRoute } from "../lib/route-parent";
import { WorkContext, WorkProvider } from "./work-state";
import { commandDigit, workspaceCommand, hasOpenOverlay, isEditable } from "../lib/keyboard";
import { allowsAutoFocus, beginChatVisit } from "../lib/input-focus";
import { KeyboardHelp } from "./keyboard-help";
import { buttonVariants } from "./ui/button";
import { BotCreateDialog } from "./bot-create-dialog";
import { QuotaScope, useOpenQuota } from "./provider-quota";
import { BotContext } from "../lib/bot-scope";
import { useChangeStream } from "../lib/change-stream";
import { scheduleWorkspaceWarmup } from "../lib/prefetch";
import { queryClient } from "../lib/queries";
import { preloadCoreRoutes } from "../lib/route-preload";
import {
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Outlet, useBlocker, useRouter, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { getMainSessionOptions, getProjectOptions } from "../api/generated/@tanstack/react-query.gen";
import type { NotificationsEvent } from "../api/generated/types.gen";
import { NavigationContext, useNavigationModel, useNavigation } from "../lib/navigation-model";
import { Dialog, DialogClose, DialogContent } from "./ui/dialog";
import { PanelLeft, X } from "lucide-react";

import { NewSessionDialog } from "./bot-navigation";
import {
  type NativeCommand,
  type NativeShare,
  closeTopNativeOverlay,
  documentInBackground,
  isNativeThinShell,
  isNativeWorkspace,
  nativeUpgradeURL,
  listenToThinShell,
  isNativeMobile,
  postNativeHost,
  sessionRoute,
  useNativeOverlayCount,
  useNativeBackOverlay,
} from "../lib/native-host";
import { putMainSessionDraft, putSessionDraft } from "../lib/session-draft";
import { ShellContext } from "./page";
import { CreateProjectDialog } from "./project-nav";
import { Sidebar, sidebarWidth } from "./sidebar";
import { SearchDialog } from "./search-dialog";
import { useSystemTheme } from "./theme";

const sidebarKey = "dex-sidebar";
const sidebarWidthKey = "dex-sidebar-width";

type SidebarMode = "open" | "collapsed";

function useSidebarLayout() {
  const [mode, setMode] = useState<SidebarMode>(() => {
    const saved = localStorage.getItem(sidebarKey);

    return saved === "collapsed" ? "collapsed" : "open";
  });

  const [width, setWidth] = useState(() => {
    const saved = Number(localStorage.getItem(sidebarWidthKey));

    if (saved >= sidebarWidth.min && saved <= sidebarWidth.max) return saved;

    return sidebarWidth.default;
  });

  const commit = useCallback((next: SidebarMode, nextWidth: number) => {
    setMode(next);
    setWidth(nextWidth);
    localStorage.setItem(sidebarKey, next);
    localStorage.setItem(sidebarWidthKey, String(nextWidth));
  }, []);

  const toggle = useCallback(() => {
    const show = mode === "collapsed";
    commit(show ? "open" : "collapsed", width);
    requestAnimationFrame(() =>
      document
        .querySelector<HTMLElement>(
          show ? 'button[aria-label="Hide sidebar"]' : 'button[aria-label^="Show sidebar"]',
        )
        ?.focus(),
    );
  }, [commit, mode, width]);

  return { mode, width, commit, toggle };
}

export function Shell() {
  const thinShell = isNativeThinShell();

  if (isNativeWorkspace() && !thinShell) {
    const href = nativeUpgradeURL();

    return (
      <main className="flex min-h-dvh flex-col items-center justify-center gap-5 bg-background p-6 text-center text-foreground">
        <p className="max-w-sm text-base dex-touch:text-dex-body">
          This Dex app version is no longer supported. Update the Dex app.
        </p>
        {href ? (
          <a
            className={buttonVariants({ variant: "accent", size: "lg", className: "dex-primary-surface" })}
            href={href}
          >
            Update Dex
          </a>
        ) : null}
      </main>
    );
  }

  return <WorkspaceShell thinShell={thinShell} />;
}

function WorkspaceShell({ thinShell }: { thinShell: boolean }) {
  const navigation = useNavigationModel();

  useEffect(() => {
    return scheduleWorkspaceWarmup(queryClient, {
      preloadRoutes: () => {
        void preloadCoreRoutes();
      },
    });
  }, []);

  return (
    <NavigationContext.Provider value={navigation}>
      <QuotaScope>
        <WorkProvider>
          <FullShell thinShell={thinShell} />
        </WorkProvider>
      </QuotaScope>
    </NavigationContext.Provider>
  );
}

function FullShell({ thinShell }: { thinShell: boolean }) {
  useChangeStream();
  useSystemTheme(thinShell);
  const openQuota = useOpenQuota();
  const { model, attention: attentionCount } = useNavigation();
  const statuses = new Map(model.bots.map((bot) => [bot.id, bot.status]));

  const [menu, setMenu] = useState(false);
  const [creatingBot, setCreatingBot] = useState(false);
  const [creatingProject, setCreatingProject] = useState<{ fromProjectsPage: boolean } | null>(null);
  const [search, setSearch] = useState<{ botId?: string } | null>(null);
  const [helpOpen, setHelpOpen] = useState(false);
  const searchVersion = useRef(0);
  const searchOpener = useRef<HTMLElement | null>(null);
  const work = useContext(WorkContext)!;
  const [dockedBoard, setDockedBoard] = useState(false);
  const sessionRailToggle = useRef<((search?: boolean) => void) | null>(null);

  const registerSessionRail = useCallback((toggle: ((search?: boolean) => void) | null) => {
    sessionRailToggle.current = toggle;
  }, []);

  const changeSearch = useCallback((open: boolean, botId?: string) => {
    if (open) {
      searchOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setMenu(false);
    }

    searchVersion.current++;
    setSearch(open ? { botId } : null);
  }, []);

  const openCreateBot = useCallback(() => {
    setMenu(false);
    setCreatingBot(true);
  }, []);

  const openCreateProject = useCallback((fromProjectsPage = false) => {
    setMenu(false);
    setCreatingProject({ fromProjectsPage });
  }, []);

  const layout = useLayoutMode();
  const isDesktop = layout === "desktop";
  const isMobile = layout === "mobile";

  useNativeBackOverlay(menu, () => setMenu(false));
  useNativeBackOverlay(!!search, () => changeSearch(false));
  const overlays = useNativeOverlayCount();

  // Consume the same overlays as host Back, without adding a route for each popup.
  useBlocker({
    disabled: !isMobile || !overlays,
    enableBeforeUnload: false,
    shouldBlockFn: ({ action }) => action === "BACK" && closeTopNativeOverlay(),
  });

  const { mode: sidebarMode, width, commit, toggle: toggleSidebar } = useSidebarLayout();
  const sidebarOpen = sidebarMode !== "collapsed";
  const router = useRouter();
  const location = useRouterState({ select: (s) => s.location });
  const { pathname: path, searchStr } = location;

  const { resource, resolveBoard } = useProjectRoutes();
  const { notify } = useApp();

  async function openBoard(closeSearch?: () => void) {
    const origin = router.latestLocation;
    const version = searchVersion.current;

    const current = () =>
      router.latestLocation === origin && (!closeSearch || version === searchVersion.current);

    try {
      const target = await resolveBoard();

      if (!current()) return;

      closeSearch?.();
      void router.navigate({ to: "/board", ...target });
    } catch {
      if (current()) notify("Could not load the current session. Try opening Board again.");
    }
  }

  const chat = /^\/b\/[^/]+(?:\/s\/\d+)?\/?$/.test(path);
  const boardRoot = /^\/board\/?$/.test(path);
  const taskDetail = !boardRoot && path.startsWith("/board/");
  const boardAttentionInWeb = boardRoot || (chat && (isMobile || dockedBoard));
  const navAttention = boardAttentionInWeb ? 0 : attentionCount;

  const rawProjectSettingsId = path.match(/^\/projects\/([^/]+)\/settings\/?$/)?.[1];

  const projectSettingsId = rawProjectSettingsId
    ? (() => {
        try {
          return decodeURIComponent(rawProjectSettingsId);
        } catch {
          return rawProjectSettingsId;
        }
      })()
    : undefined;

  // Read the cached project loaded by ProjectSettingsPage so cold-open Back matches header Back without extra requests.
  const { data: projectSettings } = useQuery({
    ...getProjectOptions({ path: { projectId: projectSettingsId ?? "" } }),
    enabled: false,
  });

  const taskReturn = taskDetail ? work.drawerReturn : null;
  const returnHref = taskReturn ?? location.state.returnTo;
  const samePathReturn = returnHref?.split("?")[0] === path;

  const fallbackParent =
    projectSettingsId && projectSettings?.mainSessionId
      ? `/b/coordinator/s/${projectSettings.mainSessionId}`
      : parentRoute(path, searchStr);

  const backTarget = returnHref ?? fallbackParent;

  const goBack = useCallback(() => {
    if (returnHref && router.history.canGoBack()) {
      router.history.back();

      return;
    }

    if (backTarget) void router.navigate({ href: backTarget });
  }, [backTarget, returnHref, router]);

  const clearDrawerAfterNavigation = useEffectEvent((href: string, source: string | undefined) => {
    if (work.drawerReturn && !taskDetail && source !== work.drawerReturn && href !== work.drawerReturn) {
      work.setDrawerReturn(null);
      work.setDrawer(false);
    }
  });

  useEffect(() => {
    clearDrawerAfterNavigation(path + searchStr, location.state.returnTo);
  }, [path, searchStr, location.state.returnTo]);

  const shown = useRef(path);
  const visitedChatPath = useRef(path);
  // The drawer closes when the page changes.
  const [menuPath, setMenuPath] = useState(path);
  const [lastBot, setLastBot] = useState<string>();
  const routeBot = path.match(/^\/b\/([^/]+)/)?.[1];
  const watchedBot = routeBot ?? lastBot ?? "default";

  const { data: mainSession } = useQuery({
    ...getMainSessionOptions({ path: { botId: watchedBot } }),
    enabled: thinShell,
  });

  const mainId = mainSession?.id;

  const onCurrentMainForeground = useEffectEvent(() => {
    const normalized = path.replace(/\/+$/, "");
    const botPath = `/b/${watchedBot}`;

    return (
      (normalized === botPath || (mainId !== undefined && normalized === `${botPath}/s/${mainId}`)) &&
      !documentInBackground()
    );
  });

  useEffect(() => {
    if (!thinShell || !mainId) return;
    const source = new EventSource(`/api/bots/${encodeURIComponent(watchedBot)}/sessions/${mainId}/events`);

    source.addEventListener("notifications", (message: MessageEvent<string>) => {
      try {
        const event: NotificationsEvent = JSON.parse(message.data);

        if (event.initial || onCurrentMainForeground()) return;

        for (const notice of event.notifications) {
          postNativeHost({
            op: "notify",
            kind: "notice",
            botId: watchedBot,
            sessionSeg: "main",
            itemId: notice.id,
            title: "Dex",
            body: notice.text,
          });
        }
      } catch {
        // Skip an invalid notice event.
      }
    });

    return () => source.close();
  }, [thinShell, watchedBot, mainId]);

  const [creatingSession, setCreatingSession] = useState(false);

  const receiveCommand = useEffectEvent((command: NativeCommand | "help") => {
    const boardDrawer = command === "switcher" ? document.querySelector(".dex-session-drawer") : null;

    if (
      hasOpenOverlay(boardDrawer) &&
      !(menu && command === "toggle-sidebar") &&
      command !== "toggle-session-rail"
    ) {
      return;
    }

    switch (command) {
      case "help":
        setHelpOpen(true);
        break;
      case "search":
        changeSearch(true);
        break;
      case "switcher":
        if (sessionRailToggle.current) sessionRailToggle.current(true);
        else {
          work.setSearchRequest((value) => value + 1);

          if (!boardRoot && !chat) void router.navigate({ to: "/board", ...resource("/board") });
        }

        break;
      case "toggle-sidebar":
        if (isDesktop) toggleSidebar();
        else setMenu((open) => !open);
        break;
      case "toggle-session-rail":
        sessionRailToggle.current?.();
        break;
      case "settings":
        void router.navigate({ to: "/settings", state: settingsReturnState(path, location.href) });
        break;
      case "board":
        void openBoard();
        break;
      case "new-session":
        setCreatingSession(true);
        break;
      case "new-bot":
        openCreateBot();
        break;
      case "quota":
        openQuota();
        break;
    }
  });

  const switchBotByIndex = useEffectEvent((index: number) => {
    const bot = model.bots[index];

    if (!bot?.id) return false;

    void router.navigate({ to: "/b/$botId", params: { botId: bot.id } });

    return true;
  });

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (!hasOpenOverlay()) {
        const botDigit = commandDigit(event, false);

        if (botDigit !== undefined && switchBotByIndex(botDigit - 1)) {
          event.preventDefault();

          return;
        }
      }

      const command = workspaceCommand(event);

      if (!command) return;

      if (command === "help" && isEditable(event.target)) return;
      event.preventDefault();

      receiveCommand(command);
    }

    window.addEventListener("keydown", onKeyDown);

    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const receiveBack = useEffectEvent(() => {
    if (!isNativeMobile()) {
      const target =
        document.activeElement instanceof HTMLElement && document.activeElement !== document.body
          ? document.activeElement
          : document.body;

      const event = new KeyboardEvent("keydown", {
        key: "Escape",
        code: "Escape",
        keyCode: 27,
        bubbles: true,
        cancelable: true,
      });

      target.dispatchEvent(event);

      if (!event.defaultPrevented) closeTopNativeOverlay();

      return;
    }

    if (closeTopNativeOverlay()) return;

    if (backTarget) goBack();
  });

  const receiveShare = useEffectEvent((share: NativeShare) => {
    const targetBot = share.botId ?? routeBot ?? lastBot ?? "default";
    putMainSessionDraft(targetBot, share.text, share.files);
    const targetHref = sessionRoute(targetBot, "main");

    if (location.href !== targetHref) void router.navigate({ href: targetHref });
  });

  const canGoBack = overlays > 0 || Boolean(backTarget);
  const reportCanGoBack = useEffectEvent(() => postNativeHost({ op: "canGoBack", canGoBack }));

  useEffect(() => {
    if (thinShell && path !== "/") {
      try {
        localStorage.setItem("dex.last-route", location.href);
      } catch {
        // Keep navigation available if storage is disabled.
      }
    }
  }, [thinShell, path, location.href]);

  useEffect(() => {
    if (thinShell) postNativeHost({ op: "canGoBack", canGoBack });
  }, [thinShell, canGoBack]);

  const resendBadge = useEffectEvent(() => postNativeHost({ op: "badge", count: attentionCount }));

  const receiveSessionDraft = useEffectEvent(
    (payload: { botId: string; sessionId: number; draft: string }) => {
      putSessionDraft(payload.botId, payload.sessionId, payload.draft);
    },
  );

  useEffect(() => {
    if (thinShell)
      return listenToThinShell((href) => void router.navigate({ href, replace: true }), {
        onBack: receiveBack,
        onShare: receiveShare,
        onSessionDraft: receiveSessionDraft,
        onCommand: receiveCommand,
        onReady: () => {
          resendBadge();
          reportCanGoBack();
        },
      });
  }, [router, thinShell]);

  useEffect(() => {
    if (thinShell) postNativeHost({ op: "badge", count: attentionCount });
  }, [thinShell, attentionCount]);

  const shell = useMemo(() => {
    return {
      layout,
      isMobile,
      boardBack: taskReturn ?? undefined,
      back: backTarget
        ? {
            href: backTarget,
            label: taskReturn ? "Back to Board" : backLabel(backTarget),
            explicit: Boolean(returnHref) && !samePathReturn,
            go: goBack,
          }
        : undefined,
      openSearch: () => changeSearch(true),
      openCreateBot,
      openCreateProject,
      sidebar: {
        open: isDesktop && sidebarOpen,
        toggle: isDesktop ? toggleSidebar : () => setMenu((open) => !open),
        attention: navAttention > 0,
      },
      registerSessionRail,
      reportDockedBoard: setDockedBoard,
    };
  }, [
    layout,
    isMobile,
    isDesktop,
    backTarget,
    returnHref,
    samePathReturn,
    goBack,
    taskReturn,
    changeSearch,
    openCreateBot,
    openCreateProject,
    sidebarOpen,
    toggleSidebar,
    navAttention,
    registerSessionRail,
  ]);

  if (routeBot && routeBot !== lastBot) setLastBot(routeBot);

  if (menuPath !== path) {
    setMenuPath(path);
    setMenu(false);
  }

  if (isDesktop && menu) setMenu(false);

  // Start a fresh chat-visit focus lifecycle as soon as the route commits, before async session
  // queries finish, so any user interaction during loading cancels pending auto-focus.
  useLayoutEffect(() => {
    if (visitedChatPath.current === path) return;
    visitedChatPath.current = path;

    if (!/^\/b\/[^/]+(?:\/s\/\d+)?$/.test(path)) return;

    beginChatVisit();

    if (
      !allowsAutoFocus() &&
      document.activeElement instanceof HTMLElement &&
      document.activeElement.matches("[data-board-search]")
    ) {
      document.activeElement.blur();
    }
  }, [path]);

  // After navigation, focus moves to the page title, so keyboard and screen reader users land on
  // the new page.
  useEffect(() => {
    // The first page load keeps the browser's focus.
    if (shown.current === path) return;
    shown.current = path;

    // Chat and Integrations manage focus in their own controls.
    if (path === "/integrations" || /^\/b\/[^/]+(?:\/s\/\d+)?$/.test(path)) return;

    // A redirected page can load its heading after the first frame. Stop waiting if the user
    // starts navigating, so a late heading cannot take focus away from their next action.
    const observer = new MutationObserver(() => focusTitle());

    const stop = () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      document.removeEventListener("focusin", stop);
      document.removeEventListener("pointerdown", stop);
      document.removeEventListener("keydown", stop);
    };

    const focusTitle = () => {
      const main = document.getElementById("main");
      const active = document.activeElement;

      if (main !== active && main?.contains(active)) {
        stop();

        return;
      }

      const title = document.querySelector<HTMLElement>('#main [id="page-title"]:not([inert] *)');

      if (!title) return;
      stop();
      // Preserve list scroll restoration when returning to a scrolled page.
      title.focus({ preventScroll: true });
    };

    document.addEventListener("focusin", stop);
    document.addEventListener("pointerdown", stop);
    document.addEventListener("keydown", stop);

    const frame = requestAnimationFrame(() => {
      observer.observe(document.getElementById("main")!, { childList: true, subtree: true });
      focusTitle();
    });

    return stop;
  }, [path]);

  return (
    <ShellContext.Provider value={shell}>
      <div
        className="dex-shell relative flex h-dvh bg-sidebar text-foreground"
        data-sidebar-open={isDesktop && sidebarOpen}
      >
        <a
          href="#main"
          onClick={(e) => {
            e.preventDefault();
            document.getElementById("main")?.focus();
          }}
          className="dex-skip-link sr-only z-50 rounded-md bg-foreground px-3 py-2 text-background focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
        >
          Skip to content
        </a>
        {isDesktop && sidebarOpen ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
            className="hidden lg:flex"
            resize={{
              width,
              onCommit: (nextWidth) => commit("open", nextWidth),
              onCollapse: toggleSidebar,
            }}
            onSearch={shell.openSearch}
            lead={
              <button
                type="button"
                aria-label="Hide sidebar"
                title="Hide sidebar (⌘B)"
                onClick={toggleSidebar}
                className="flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
              >
                <PanelLeft size={16} />
              </button>
            }
          />
        ) : null}
        <div className="flex min-w-0 flex-1 flex-col">
          <main id="main" tabIndex={-1} className="flex min-h-0 min-w-0 flex-1 outline-none">
            <BotContext.Provider value={routeBot ?? lastBot ?? "default"}>
              <Outlet />
            </BotContext.Provider>
          </main>
        </div>
      </div>
      <Dialog open={isMobile && menu} onOpenChange={setMenu}>
        <DialogContent
          instant
          showCloseButton={false}
          aria-label="Navigation"
          className="dex-nav-drawer fixed inset-y-0 left-0 top-0 z-50 flex h-full w-auto max-w-[min(320px,85vw)] translate-x-0 translate-y-0 flex-row gap-0 rounded-none bg-sidebar p-0 shadow-raised outline-none lg:hidden"
        >
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
            className="max-w-[min(320px,85vw)]"
            onNavigate={() => setMenu(false)}
            onSearch={shell.openSearch}
            lead={
              <DialogClose
                aria-label="Close navigation"
                className="flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground max-lg:size-11 pointer-coarse:size-11"
              >
                <X size={17} />
              </DialogClose>
            }
          />
        </DialogContent>
      </Dialog>
      {helpOpen ? <KeyboardHelp onClose={() => setHelpOpen(false)} /> : null}
      {creatingSession ? (
        <NewSessionDialog
          botId={watchedBot}
          sessionId={Number(path.match(/\/s\/(\d+)/)?.[1]) || undefined}
          projectId={projectFromFilter(
            resource("/board").search?.project ?? new URLSearchParams(searchStr).get("project"),
          )}
          onClose={() => setCreatingSession(false)}
          open={(bot, id) => void router.navigate({ href: sessionRoute(bot, String(id)) })}
        />
      ) : null}
      {creatingBot ? (
        <BotContext.Provider value={routeBot ?? lastBot ?? "default"}>
          <BotCreateDialog onClose={() => setCreatingBot(false)} />
        </BotContext.Provider>
      ) : null}
      {creatingProject ? (
        <CreateProjectDialog
          fromProjectsPage={creatingProject.fromProjectsPage}
          onClose={() => setCreatingProject(null)}
        />
      ) : null}
      <SearchDialog
        open={!!search}
        onBoard={openBoard}
        onOpenChange={(open) => changeSearch(open)}
        returnFocus={() => {
          const opener = searchOpener.current;

          if (opener?.isConnected && opener !== document.body && opener.getClientRects().length)
            return opener;

          return (
            [
              ...document.querySelectorAll<HTMLElement>(
                'button[aria-label^="Show sidebar"], button[aria-label="Search workspace"]',
              ),
            ].find((button) => button.getClientRects().length > 0) ?? true
          );
        }}
      />
    </ShellContext.Provider>
  );
}
