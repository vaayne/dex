import { QuotaScope } from "./provider-quota";
import { BotContext } from "../lib/bot-scope";
import { botStatus } from "../lib/board-attention";
import { useChangeStream } from "../lib/change-stream";
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Outlet, useNavigate, useRouter, useRouterState } from "@tanstack/react-router";
import { NavigationContext, useNavigationModel, useNavigation } from "../lib/navigation-model";
import { Dialog, DialogClose, DialogContent } from "./ui/dialog";
import { PanelLeft, X } from "lucide-react";

import { useNewSession } from "./bot-navigation";
import {
  ArtifactPreviewVisibility,
  type MobileTab,
  type NativeCommand,
  type NativeAction,
  type NativeShare,
  closeTopNativeOverlay,
  documentInBackground,
  handoffNativeRoute,
  isEmbeddedNativeWeb,
  isNativeWorkspace,
  listenToEmbeddedShell,
  listenToNativeShell,
  mobileParentRoute,
  mobileTabRoutes,
  nativeStatus,
  postNativeHost,
  sessionRoute,
  useNativeOverlayCount,
} from "../lib/native-host";
import { putMainSessionDraft } from "../lib/session-draft";
import { InPaneContext, ShellContext } from "./page";
import { Sidebar, sidebarWidth } from "./sidebar";
import { SearchDialog } from "./search-dialog";
import { syncSavedNativeAppearance, useSystemTheme } from "./theme";
import { syncSavedNativeChatWidth, useChatWidthSync } from "../lib/chat-width";

const sidebarKey = "dex-sidebar";
const sidebarWidthKey = "dex-sidebar-width";
const desktopSidebarQuery = "(min-width: 1024px)";
const padPortraitQuery = "(orientation: portrait)";
const padCollapsedKey = "dex-pad-sidebar-collapsed";

// Touch tablets (iPad portrait) dock a fixed 320px sidebar beside the page
// instead of the icon rail plus covering drawer. Pointer windows at the
// same width keep the rail, so a resized desktop window is unchanged.
const padTouchSidebarQuery =
  "(min-width: 640px) and (max-width: 1023.98px) and (min-height: 500px) and (pointer: coarse)";

export const padSidebarWidth = 320;

function usePadTouchSidebar() {
  const [pad, setPad] = useState(() => globalThis.matchMedia?.(padTouchSidebarQuery).matches ?? false);

  useEffect(() => {
    const query = matchMedia(padTouchSidebarQuery);
    const onChange = (event: MediaQueryListEvent) => setPad(event.matches);
    query.addEventListener("change", onChange);

    return () => query.removeEventListener("change", onChange);
  }, []);

  return pad;
}

function usePadPortrait() {
  const [portrait, setPortrait] = useState(() => globalThis.matchMedia?.(padPortraitQuery).matches ?? false);

  useEffect(() => {
    const query = matchMedia(padPortraitQuery);
    const update = () => setPortrait(query.matches);
    update();
    query.addEventListener("change", update);

    return () => query.removeEventListener("change", update);
  }, []);

  return portrait;
}

type SidebarMode = "open" | "rail" | "collapsed";

function useSidebarLayout() {
  const [mode, setMode] = useState<SidebarMode>(() => {
    const saved = localStorage.getItem(sidebarKey);

    return saved === "collapsed" || saved === "rail" ? saved : "open";
  });

  const [width, setWidth] = useState(() => {
    const saved = Number(localStorage.getItem(sidebarWidthKey));

    if (saved >= sidebarWidth.min && saved <= sidebarWidth.max) return saved;

    // Coarse pointers (iPad landscape) start in the same 320px band as portrait.
    return (globalThis.matchMedia?.("(pointer: coarse)").matches ?? false)
      ? padSidebarWidth
      : sidebarWidth.default;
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
  const embedded = isEmbeddedNativeWeb();
  const navigation = useNavigationModel(embedded);

  return (
    <NavigationContext.Provider value={navigation}>
      {embedded ? (
        <EmbeddedShell />
      ) : (
        <QuotaScope>
          <FullShell />
        </QuotaScope>
      )}
    </NavigationContext.Provider>
  );
}

function sendBadge(count: number) {
  postNativeHost({ op: "badge", count });
}

function EmbeddedShell() {
  useChangeStream();
  useSystemTheme(true);
  useChatWidthSync(true);
  const router = useRouter();
  const location = useRouterState({ select: (state) => state.location });
  const overlayOpen = useNativeOverlayCount() > 0;
  // Older embedded hosts do not report canvas visibility.
  const [previewVisible, setPreviewVisible] = useState(true);
  const [quotaCanvas, setQuotaCanvas] = useState(false);

  const { model, bots, attention, board } = useNavigation();

  const publish = useCallback(() => {
    if (!bots.isSuccess) return;
    postNativeHost({ op: "navigationModel", model });
    sendBadge(attention);
  }, [bots.isSuccess, model, attention]);

  const reportRoute = useCallback(() => {
    postNativeHost({ op: "embeddedRoute", route: location.href });
  }, [location.href]);

  const reportOverlay = useCallback(() => {
    postNativeHost({ op: "embeddedOverlay", open: overlayOpen });
  }, [overlayOpen]);

  const openChat = (botId: string, id?: number) => {
    const main = board.data?.sessions.some((row) => row.botId === botId && row.id === id && row.main);
    const route = sessionRoute(botId, !id || main ? "main" : String(id));

    if (!previewVisible) postNativeHost({ op: "openNativeRoute", route });
    else void router.navigate({ href: route });
  };

  const create = useNewSession(openChat);

  const receiveAction = useEffectEvent(({ action, botId, sessionId }: NativeAction) => {
    if (action === "refreshNavigation") {
      void bots.refetch();
      void board.refetch();

      return;
    }

    if (action === "openSession" || action === "newSession") {
      if (!botId) return;

      if (action === "openSession") openChat(botId, sessionId);
      else if (!create.isPending) create.mutate(botId);

      return;
    }

    const filter = botId ? "?bot=" + encodeURIComponent(botId) : "";

    const href = {
      ...mobileTabRoutes,
      sessions: "/sessions",
      openAllSessions: "/sessions" + filter,
      openArtifacts: "/artifacts" + filter,
      openBotSettings: botId ? "/b/" + botId + "/bot" : "",
      openRunner: "/settings/runners",
      openAutomations: "/automations" + filter,
    }[action];

    if (!href || handoffNativeRoute(href.split("?")[0], href)) return;

    if (href === location.href) reportRoute();
    else void router.navigate({ href });
  });

  const reportReadyState = useEffectEvent(() => {
    reportRoute();
    reportOverlay();
    publish();
  });

  const receiveShare = useEffectEvent((share: NativeShare) => {
    const routeBot = /^\/b\/([\w-]+)/.exec(location.pathname)?.[1];
    putMainSessionDraft(share.botId ?? routeBot ?? "default", share.text, share.files);
  });

  useEffect(() => {
    const unblock = router.history.block({
      blockerFn: ({ nextLocation }) => handoffNativeRoute(nextLocation.pathname, nextLocation.href),
      enableBeforeUnload: false,
    });

    const disconnect = listenToEmbeddedShell((href) => void router.navigate({ href, replace: true }), {
      onShare: receiveShare,
      onAction: receiveAction,
      onBack: closeTopNativeOverlay,
      onReady: reportReadyState,
      onCanvasVisible: (visible) => {
        setQuotaCanvas(visible);

        if (visible) setPreviewVisible(true);
        else flushSync(() => setPreviewVisible(false));
      },
    });

    return () => {
      unblock();
      disconnect();
    };
  }, [router]);
  useEffect(reportRoute, [reportRoute]);
  useEffect(publish, [publish]);
  useEffect(reportOverlay, [reportOverlay]);

  return (
    <main id="main" tabIndex={-1} className="flex h-dvh min-h-0 min-w-0 flex-1 outline-none">
      <InPaneContext.Provider value={true}>
        <BotContext.Provider value="default">
          <ArtifactPreviewVisibility.Provider value={previewVisible}>
            <QuotaScope canvas={quotaCanvas}>
              <Outlet />
            </QuotaScope>
          </ArtifactPreviewVisibility.Provider>
        </BotContext.Provider>
      </InPaneContext.Provider>
    </main>
  );
}

function FullShell() {
  useChangeStream();
  const { bots, board: summary, attention: attentionCount } = useNavigation();

  const attention = attentionCount > 0;

  const statuses = new Map((bots.data?.bots ?? []).map((bot) => [bot.id!, botStatus(bot.id!, summary.data)]));

  const [menu, setMenu] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [nativeMenuSearch, setNativeMenuSearch] = useState(false);
  const [nativeMobileTabs, setNativeMobileTabs] = useState(false);
  const openOverlayCount = useNativeOverlayCount();

  const searchOpener = useRef<HTMLElement | null>(null);

  const changeSearch = useCallback((open: boolean) => {
    if (open) {
      searchOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setMenu(false);
    }

    setSearchOpen(open);
  }, []);

  const padTouch = usePadTouchSidebar();
  const padPortrait = usePadPortrait();

  const [padCollapsed, setPadCollapsed] = useState(() => localStorage.getItem(padCollapsedKey) === "true");

  const togglePad = useCallback(() => {
    setPadCollapsed((collapsed) => {
      const next = !collapsed;

      localStorage.setItem(padCollapsedKey, String(next));

      return next;
    });
  }, []);

  const { mode: sidebarMode, width, commit, toggle: toggleSidebar } = useSidebarLayout();
  const sidebarOpen = sidebarMode !== "collapsed";
  const location = useRouterState({ select: (s) => s.location });
  const path = location.pathname;
  const shown = useRef(path);
  // The drawer closes when the page changes.
  const [menuPath, setMenuPath] = useState(path);
  const [lastBot, setLastBot] = useState<string>();
  const routeBot = path.match(/^\/b\/([^/]+)/)?.[1];
  const navigate = useNavigate();
  const botName = bots.data?.bots.find((bot) => bot.id === routeBot)?.name;
  const parent = useMemo(() => mobileParentRoute(path, botName, lastBot), [path, botName, lastBot]);
  const area = path.split("/")[1];

  const tab =
    area === "bots" || area === "board" || area === "integrations" || area === "settings" ? area : "none";

  const overlayOpen = menu || searchOpen || openOverlayCount > 0;
  const canGoBack = overlayOpen || parent !== null;
  const hideTabBar = overlayOpen || tab === "none" || parent?.label != null;

  const mobileNav = useMemo(
    () => (nativeMobileTabs ? ({ op: "mobileNav", tab, canGoBack, hideTabBar } as const) : undefined),
    [nativeMobileTabs, tab, canGoBack, hideTabBar],
  );

  const seenQuestions = useRef<Set<string> | null>(null);

  const openNativeRoute = useEffectEvent((href: string) => {
    setMenu(false);
    setSearchOpen(false);
    void navigate({ href });
  });

  const receiveCommand = useEffectEvent((command: NativeCommand) => {
    switch (command) {
      case "settings":
        openNativeRoute("/settings/general");
        break;
      case "board":
        openNativeRoute("/board");
        break;
      case "search":
        setMenu(false);
        setSearchOpen((open) => !open);
        break;
      case "toggleSidebar":
        if (matchMedia(desktopSidebarQuery).matches) {
          setMenu(false);
          toggleSidebar();
        } else setMenu((open) => !open);
        break;
    }
  });

  const receiveMobileTab = useEffectEvent((target: MobileTab) => {
    if (nativeMobileTabs && !hideTabBar) openNativeRoute(mobileTabRoutes[target]);
  });

  const receiveMobileBack = useEffectEvent(() => {
    if (!nativeMobileTabs || closeTopNativeOverlay()) return;

    if (searchOpen) setSearchOpen(false);
    else if (menu) setMenu(false);
    else if (parent) openNativeRoute(parent.to);
  });

  const receiveShare = useEffectEvent((share: NativeShare) => {
    if (!share.text && !share.files.length) return;
    const botId = routeBot ?? lastBot ?? "default";

    putMainSessionDraft(botId, share.text, share.files);
    void navigate({ to: "/b/$botId", params: { botId } });
  });

  const status = useMemo(
    () => nativeStatus(summary.isSuccess ? summary.data : undefined, attentionCount),
    [summary.isSuccess, summary.data, attentionCount],
  );

  const lastStatus = useRef<typeof status>(undefined);

  const resendNativeState = useEffectEvent(() => {
    syncSavedNativeAppearance();
    syncSavedNativeChatWidth();

    if (mobileNav) postNativeHost(mobileNav);
    sendBadge(attentionCount);

    if (status) {
      postNativeHost(status);
      lastStatus.current = status;
    }
  });

  useEffect(
    () =>
      listenToNativeShell(bots.isSuccess, {
        navigate: (href) => openNativeRoute(href),
        share: (detail) => receiveShare(detail),
        command: (command) => receiveCommand(command),
        commandHost: setNativeMenuSearch,
        mobileTabs: (active) => {
          if (active) setMenu(false);
          setNativeMobileTabs(active);
        },
        mobileTab: (target) => receiveMobileTab(target),
        mobileBack: () => receiveMobileBack(),
        hostReady: () => resendNativeState(),
      }),
    [bots.isSuccess],
  );

  useEffect(() => {
    if (bots.isSuccess && mobileNav) postNativeHost(mobileNav);
  }, [bots.isSuccess, mobileNav]);

  useEffect(() => {
    const query = matchMedia(desktopSidebarQuery);

    const onChange = (event: MediaQueryListEvent) => {
      if (event.matches) setMenu(false);
    };

    query.addEventListener("change", onChange);

    return () => query.removeEventListener("change", onChange);
  }, []);

  useEffect(() => {
    if (bots.isSuccess) sendBadge(attentionCount);
  }, [bots.isSuccess, attentionCount]);

  useEffect(() => {
    if (!bots.isSuccess || !status) return;

    const previous = lastStatus.current;

    if (
      previous?.working === status.working &&
      previous.attention === status.attention &&
      previous.title === status.title &&
      previous.route === status.route
    )
      return;

    postNativeHost(status);
    lastStatus.current = status;
  }, [bots.isSuccess, status]);

  useEffect(() => {
    if (!isNativeWorkspace() || !bots.isSuccess || !summary.data) return;
    const seed = seenQuestions.current === null;
    const seen = (seenQuestions.current ??= new Set());

    for (const session of summary.data.sessions) {
      const question = session.question;

      if (!question || seen.has(question.id)) continue;
      seen.add(question.id);
      const sessionSeg = session.main ? "main" : String(session.id);

      if (!seed && (documentInBackground() || path !== sessionRoute(session.botId, sessionSeg))) {
        postNativeHost({
          op: "notify",
          kind: "ask",
          botId: session.botId,
          sessionSeg,
          itemId: question.id,
          title: "Dex: Question for you",
          body: question.text,
        });
      }
    }
  }, [bots.isSuccess, summary.data, path]);

  const shell = useMemo(() => {
    return {
      openDrawer: () => setMenu(true),
      openSearch: () => changeSearch(true),
      nativeMobileTabs,
      mobileParent: nativeMobileTabs ? parent : null,
      attention,
      sidebar: {
        open: sidebarOpen,
        rail: sidebarMode === "rail",
        toggle: toggleSidebar,
        attention,
      },
    };
  }, [attention, changeSearch, nativeMobileTabs, parent, sidebarMode, sidebarOpen, toggleSidebar]);

  useSystemTheme(bots.isSuccess);
  useChatWidthSync(bots.isSuccess);

  if (routeBot && routeBot !== lastBot) setLastBot(routeBot);

  if (menuPath !== path) {
    setMenuPath(path);
    setMenu(false);
  }

  // The docked Pad sidebar replaces the drawer; never leave it open behind it.
  if (padTouch && menu) setMenu(false);

  // After navigation, focus moves to the page title, so keyboard and screen reader users land on
  // the new page.
  useEffect(() => {
    // The first page load keeps the browser's focus.
    if (shown.current === path) return;
    shown.current = path;

    // Integrations gives focus to its directory heading, search field, or dialog.
    if (path === "/integrations") return;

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
      const title = document.querySelector<HTMLElement>('#main [id="page-title"]:not([inert] *)');

      if (!title) return;
      stop();
      title.focus();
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
        className="dex-shell relative flex h-dvh bg-sidebar text-foreground lg:gap-0 lg:p-0"
        data-sidebar-open={sidebarOpen && !nativeMobileTabs ? "" : undefined}
        data-sidebar-rail={sidebarMode === "rail" && !nativeMobileTabs ? "" : undefined}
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
        {!nativeMobileTabs && padTouch && !(padPortrait && padCollapsed) ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={attentionCount}
            className="w-[320px]"
            mobileDrawer={false}
            onSearch={shell.openSearch}
            lead={
              padPortrait ? (
                <button
                  type="button"
                  aria-label="Collapse sidebar"
                  title="Collapse sidebar"
                  onClick={togglePad}
                  className="flex size-11 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <PanelLeft size={16} />
                </button>
              ) : null
            }
          />
        ) : !nativeMobileTabs ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={attentionCount}
            className="hidden sm:flex lg:hidden"
            compact
            onSearch={shell.openSearch}
            lead={
              <button
                type="button"
                aria-label="Open navigation"
                title="Open navigation"
                onClick={() => setMenu(true)}
                className="flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                <PanelLeft size={16} />
              </button>
            }
          />
        ) : null}
        {sidebarOpen && !nativeMobileTabs ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={attentionCount}
            className="hidden lg:flex"
            compact={sidebarMode === "rail"}
            resize={{
              width,
              onCommit: (compact, nextWidth) => commit(compact ? "rail" : "open", nextWidth),
              onCollapse: toggleSidebar,
            }}
            onSearch={shell.openSearch}
            lead={
              <button
                type="button"
                aria-label="Hide sidebar"
                title="Hide sidebar"
                onClick={toggleSidebar}
                className="flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                <PanelLeft size={16} />
              </button>
            }
          />
        ) : null}
        <div className="flex min-w-0 flex-1 flex-col">
          {padTouch && padPortrait && padCollapsed ? (
            <button
              type="button"
              aria-label="Show sidebar"
              title="Show sidebar"
              onClick={togglePad}
              className="absolute top-2 left-2 z-20 flex size-11 items-center justify-center rounded-md border border-border bg-sidebar text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <PanelLeft size={16} />
            </button>
          ) : null}
          <main id="main" tabIndex={-1} className="flex min-h-0 min-w-0 flex-1 outline-none">
            <BotContext.Provider value={routeBot ?? lastBot ?? "default"}>
              <Outlet />
            </BotContext.Provider>
          </main>
        </div>
      </div>
      <Dialog open={menu && !padTouch} onOpenChange={setMenu}>
        <DialogContent
          showCloseButton={false}
          aria-label="Navigation"
          className="fixed inset-y-0 left-0 top-0 z-50 flex h-full w-auto max-w-[85vw] translate-x-0 translate-y-0 dex-anim-drawer-in flex-row gap-0 rounded-none bg-sidebar p-0 shadow-raised outline-none lg:hidden max-sm:w-full max-sm:max-w-none"
        >
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={attentionCount}
            className="max-w-[85vw] max-sm:w-full max-sm:max-w-none max-sm:border-r-0"
            compact={false}
            mobileDrawer
            onNavigate={() => setMenu(false)}
            onSearch={shell.openSearch}
            lead={
              <DialogClose
                aria-label="Close navigation"
                className="flex size-11 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground sm:size-8"
              >
                <X size={17} />
              </DialogClose>
            }
          />
        </DialogContent>
      </Dialog>
      <SearchDialog
        open={searchOpen}
        onOpenChange={changeSearch}
        nativeMenuSearch={nativeMenuSearch}
        returnFocus={() => {
          const opener = searchOpener.current;

          if (opener?.isConnected && opener !== document.body && opener.getClientRects().length)
            return opener;

          return (
            [
              ...document.querySelectorAll<HTMLElement>(
                'button[aria-label^="Open navigation"], button[aria-label="Search bots and sessions"]',
              ),
            ].find((button) => button.getClientRects().length > 0) ?? true
          );
        }}
      />
    </ShellContext.Provider>
  );
}
