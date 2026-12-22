import { buttonVariants } from "./ui/button";
import { QuotaScope } from "./provider-quota";
import { BotContext } from "../lib/bot-scope";
import { useChangeStream } from "../lib/change-stream";
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Outlet, useBlocker, useRouter, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { getMainSessionOptions } from "../api/generated/@tanstack/react-query.gen";
import type { NotificationsEvent } from "../api/generated/types.gen";
import { NavigationContext, useNavigationModel, useNavigation } from "../lib/navigation-model";
import { Dialog, DialogClose, DialogContent } from "./ui/dialog";
import { PanelLeft, X } from "lucide-react";

import { useNewSession } from "./bot-navigation";
import {
  ArtifactPreviewVisibility,
  type NativeAction,
  type NativeCommand,
  type NativeShare,
  closeTopNativeOverlay,
  documentInBackground,
  handoffNativeRoute,
  isEmbeddedNativeWeb,
  isNativeThinShell,
  isNativeWorkspace,
  nativeUpgradeURL,
  listenToEmbeddedShell,
  listenToThinShell,
  isNativeMobile,
  postNativeHost,
  sessionRoute,
  useNativeOverlayCount,
  useNativeKeyboardHeight,
  useNativeBackOverlay,
} from "../lib/native-host";
import { putMainSessionDraft } from "../lib/session-draft";
import { InPaneContext, ShellContext } from "./page";
import { Sidebar, sidebarWidth } from "./sidebar";
import { SearchDialog } from "./search-dialog";
import { useSystemTheme } from "./theme";
import { listenNativeChatWidth } from "../lib/chat-width";
import { isMobileTabRoot, mobileBackLabel, mobileParentRoute } from "../lib/mobile-nav";
import { MobileTabBar } from "./mobile-tab-bar";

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

function useMedia(query: string) {
  const [matches, setMatches] = useState(() => globalThis.matchMedia?.(query).matches ?? false);

  useEffect(() => {
    const media = matchMedia(query);
    const update = () => setMatches(media.matches);
    update();
    media.addEventListener("change", update);

    return () => media.removeEventListener("change", update);
  }, [query]);

  return matches;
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
  const thinShell = isNativeThinShell();

  if (isNativeWorkspace() && !embedded && !thinShell) {
    const href = nativeUpgradeURL();

    return (
      <main className="flex min-h-dvh flex-col items-center justify-center gap-5 bg-background p-6 text-center text-foreground">
        <p className="max-w-sm text-base dex-touch:text-dex-body">
          This Dex app version is no longer supported. Update to v0.21.0 or later.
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

  return <WorkspaceShell embedded={embedded} thinShell={thinShell} />;
}

function WorkspaceShell({ embedded, thinShell }: { embedded: boolean; thinShell: boolean }) {
  const navigation = useNavigationModel(embedded);

  return (
    <NavigationContext.Provider value={navigation}>
      {embedded ? (
        <EmbeddedShell />
      ) : (
        <QuotaScope>
          <FullShell thinShell={thinShell} />
        </QuotaScope>
      )}
    </NavigationContext.Provider>
  );
}

function EmbeddedShell() {
  useChangeStream();
  useSystemTheme(true);
  useEffect(listenNativeChatWidth, []);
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
    postNativeHost({ op: "badge", count: attention });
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
      bots: "/bots",
      board: "/board",
      integrations: "/integrations",
      settings: "/settings",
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

function useSoftKeyboardOpen(phone: boolean) {
  const nativeHeight = useNativeKeyboardHeight();
  const [browserKeyboard, setBrowserKeyboard] = useState(false);

  useEffect(() => {
    const viewport = window.visualViewport;

    if (!phone || !viewport) return;
    let frame = 0;

    const update = () => {
      const field = document.activeElement?.matches(
        'textarea, input:not([readonly]):is([type="text"], [type="search"], [type="email"], [type="password"], [type="tel"], [type="url"], [type="number"], :not([type])), [contenteditable]:not([contenteditable="false"])',
      );

      setBrowserKeyboard(Boolean(field) && window.innerHeight - viewport.height > 150);
    };

    const afterFocus = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(update);
    };

    update();
    viewport.addEventListener("resize", update);
    window.addEventListener("resize", update);
    document.addEventListener("focusin", afterFocus);
    document.addEventListener("focusout", afterFocus);

    return () => {
      cancelAnimationFrame(frame);
      viewport.removeEventListener("resize", update);
      window.removeEventListener("resize", update);
      document.removeEventListener("focusin", afterFocus);
      document.removeEventListener("focusout", afterFocus);
    };
  }, [phone]);

  return nativeHeight > 0 || (phone && browserKeyboard);
}

function FullShell({ thinShell }: { thinShell: boolean }) {
  useChangeStream();
  useSystemTheme(thinShell);
  const { model, attention: attentionCount, errors } = useNavigation();
  const attention = attentionCount > 0;
  const statuses = new Map(model.bots.map((bot) => [bot.id, bot.status]));

  const [menu, setMenu] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const searchOpener = useRef<HTMLElement | null>(null);

  const changeSearch = useCallback((open: boolean) => {
    if (open) {
      searchOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setMenu(false);
    }

    setSearchOpen(open);
  }, []);

  const desktop = useMedia(desktopSidebarQuery);
  const padTouch = useMedia(padTouchSidebarQuery);
  const padPortrait = useMedia(padPortraitQuery);
  const phone = useMedia("(width < 40rem)");
  const keyboardOpen = useSoftKeyboardOpen(phone);

  useNativeBackOverlay(menu, () => setMenu(false));
  useNativeBackOverlay(searchOpen, () => changeSearch(false));
  const overlays = useNativeOverlayCount();

  // Consume the same overlays as host Back, without adding a route for each popup.
  useBlocker({
    disabled: !phone || !overlays,
    enableBeforeUnload: false,
    shouldBlockFn: ({ action }) => action === "BACK" && closeTopNativeOverlay(),
  });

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
  const router = useRouter();
  const location = useRouterState({ select: (s) => s.location });
  const { pathname: path, searchStr } = location;
  const tabRoot = isMobileTabRoot(path);
  const shown = useRef(path);
  // The drawer closes when the page changes.
  const [menuPath, setMenuPath] = useState(path);
  const [lastBot, setLastBot] = useState<string>();
  const routeBot = path.match(/^\/b\/([^/]+)/)?.[1];
  const switcher = useRef<() => void>(undefined);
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

  const registerSwitcher = useCallback((open: () => void) => {
    switcher.current = open;

    return () => {
      if (switcher.current === open) switcher.current = undefined;
    };
  }, []);

  const create = useNewSession(
    (botId, id) => void router.navigate({ href: sessionRoute(botId, String(id)) }),
  );

  const receiveCommand = useEffectEvent((command: NativeCommand) => {
    switch (command) {
      case "search":
        changeSearch(true);
        break;
      case "switcher":
        switcher.current?.();
        break;
      case "toggle-sidebar":
        if (desktop) toggleSidebar();
        else if (padTouch && padPortrait) togglePad();
        else if (!phone && !padTouch) setMenu((open) => !open);
        break;
      case "settings":
        void router.navigate({ to: "/settings" });
        break;
      case "board":
        void router.navigate({ to: "/board" });
        break;
      case "new-session":
        if (!create.isPending) create.mutate(routeBot ?? lastBot ?? "default");
        break;
    }
  });

  const receiveBack = useEffectEvent(() => {
    if (closeTopNativeOverlay() || tabRoot) return;

    if (!phone && path.startsWith("/settings/")) {
      void router.navigate({ to: "/b/$botId", params: { botId: lastBot ?? "default" } });

      return;
    }

    void router.navigate({ href: mobileParentRoute(path, searchStr) });
  });

  const receiveShare = useEffectEvent((share: NativeShare) => {
    const targetBot = share.botId ?? routeBot ?? lastBot ?? "default";
    putMainSessionDraft(targetBot, share.text, share.files);
    const targetHref = sessionRoute(targetBot, "main");

    if (location.href !== targetHref) void router.navigate({ href: targetHref });
  });

  const canGoBack = overlays > 0 || !tabRoot;
  const reportCanGoBack = useEffectEvent(() => postNativeHost({ op: "canGoBack", canGoBack }));

  useEffect(() => {
    if (thinShell && isNativeMobile() && path !== "/") {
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

  useEffect(() => {
    if (thinShell)
      return listenToThinShell((href) => void router.navigate({ href, replace: true }), {
        onBack: receiveBack,
        onShare: receiveShare,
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
      phone,
      mobileBack:
        phone && !tabRoot
          ? { href: mobileParentRoute(path, searchStr), label: mobileBackLabel(path, searchStr) }
          : undefined,
      openSearch: () => changeSearch(true),
      registerSwitcher: thinShell ? registerSwitcher : undefined,
      sidebar: {
        open: sidebarOpen,
        toggle: toggleSidebar,
        attention,
      },
    };
  }, [
    attention,
    changeSearch,
    path,
    phone,
    registerSwitcher,
    searchStr,
    sidebarOpen,
    tabRoot,
    thinShell,
    toggleSidebar,
  ]);

  if (routeBot && routeBot !== lastBot) setLastBot(routeBot);

  if (menuPath !== path) {
    setMenuPath(path);
    setMenu(false);
  }

  if ((phone || desktop || padTouch) && menu) setMenu(false);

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
        className="dex-shell relative flex h-dvh bg-sidebar text-foreground"
        data-sidebar-open={desktop && sidebarOpen}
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
        {padTouch && !(padPortrait && padCollapsed) ? (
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
        ) : (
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
        )}
        {sidebarOpen ? (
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
              className="dex-pad-sidebar-toggle absolute z-20 flex size-11 items-center justify-center rounded-md border border-border bg-sidebar text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <PanelLeft size={16} />
            </button>
          ) : null}
          <main id="main" tabIndex={-1} className="flex min-h-0 min-w-0 flex-1 outline-none">
            <BotContext.Provider value={routeBot ?? lastBot ?? "default"}>
              <Outlet />
            </BotContext.Provider>
          </main>
          {phone && tabRoot && overlays === 0 && !keyboardOpen ? (
            <MobileTabBar attention={attentionCount} providerErrors={errors} />
          ) : null}
        </div>
      </div>
      <Dialog open={menu && !phone && !padTouch} onOpenChange={setMenu}>
        <DialogContent
          showCloseButton={false}
          aria-label="Navigation"
          className="dex-nav-drawer fixed inset-y-0 left-0 top-0 z-50 flex h-full w-auto max-w-[85vw] translate-x-0 translate-y-0 dex-anim-drawer-in flex-row gap-0 rounded-none bg-sidebar p-0 shadow-raised outline-none lg:hidden"
        >
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={attentionCount}
            className="max-w-[85vw]"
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
