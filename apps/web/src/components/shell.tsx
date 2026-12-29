import { WorkContext, WorkProvider } from "./work-state";
import { commandDigit, workspaceCommand, hasOpenOverlay, isEditable } from "../lib/keyboard";
import { KeyboardHelp } from "./keyboard-help";
import { Button, buttonVariants } from "./ui/button";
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
import { getMainSessionOptions } from "../api/generated/@tanstack/react-query.gen";
import type { NotificationsEvent } from "../api/generated/types.gen";
import { NavigationContext, useNavigationModel, useNavigation } from "../lib/navigation-model";
import { Dialog, DialogClose, DialogContent } from "./ui/dialog";
import { PanelLeft, X } from "lucide-react";

import { useNewSession } from "./bot-navigation";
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
  requestNativeSidebarToggle,
  sessionRoute,
  useHostCapabilities,
  useNativeNav,
  useNativeOverlayCount,
  useNativeKeyboardHeight,
  useNativeBackOverlay,
} from "../lib/native-host";
import { putMainSessionDraft } from "../lib/session-draft";
import { useInstructionDrafts } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { ShellContext } from "./page";
import { Sidebar, sidebarWidth } from "./sidebar";
import { SearchDialog } from "./search-dialog";
import { useSystemTheme } from "./theme";
import { isMobileTabRoot, mobileBackLabel, mobileParentRoute } from "../lib/mobile-nav";
import { MobileTabBar } from "./mobile-tab-bar";
import { cn } from "../lib/utils";

const sidebarKey = "dex-sidebar";
const sidebarWidthKey = "dex-sidebar-width";
const desktopSidebarQuery = "(min-width: 1024px)";

const padCollapsedKey = "dex-pad-sidebar-collapsed";

// Touch tablets (iPad portrait) dock a fixed 320px sidebar beside the page
// instead of the icon rail plus covering drawer. Pointer windows at the
// same width keep the rail, so a resized desktop window is unchanged.
const padTouchSidebarQuery = "(min-width: 640px) and (max-width: 1023.98px) and (pointer: coarse)";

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

type SidebarMode = "open" | "collapsed";

function useSidebarLayout() {
  const [mode, setMode] = useState<SidebarMode>(() => {
    const saved = localStorage.getItem(sidebarKey);

    return saved === "collapsed" ? "collapsed" : "open";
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
  useChangeStream(true);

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
          <FullShell thinShell={thinShell} hostControls={navigation.hostControls} />
        </WorkProvider>
      </QuotaScope>
    </NavigationContext.Provider>
  );
}

function hasTextFocus() {
  return document.activeElement?.matches(
    'textarea, input:not([readonly]):is([type="text"], [type="search"], [type="email"], [type="password"], [type="tel"], [type="url"], [type="number"], :not([type])), [contenteditable]:not([contenteditable="false"])',
  );
}

function usePadLayout() {
  const touch = useMedia(padTouchSidebarQuery);

  const [layout, setLayout] = useState(() => ({
    docked: touch && window.innerHeight >= 500,
    portrait: touch && window.innerHeight >= window.innerWidth,
  }));

  useLayoutEffect(() => {
    if (!touch) return;
    let width: number | undefined;
    let height = window.innerHeight;
    let resizingKeyboard = false;

    function update() {
      // WebViews can resize before reporting keyboard insets and restore height after blur.
      if (
        window.innerWidth === width &&
        window.innerHeight < height &&
        (resizingKeyboard || hasTextFocus())
      ) {
        resizingKeyboard = true;

        return;
      }

      // Entering the tablet range can also be a rotation with the keyboard open.
      const rotated = width !== window.innerWidth && window.innerWidth === window.screen.width;

      width = window.innerWidth;
      height =
        rotated && hasTextFocus() ? Math.max(window.innerHeight, window.screen.height) : window.innerHeight;
      resizingKeyboard = height > window.innerHeight;
      setLayout({ docked: height >= 500, portrait: height >= width });
    }

    update();
    window.addEventListener("resize", update);

    return () => window.removeEventListener("resize", update);
  }, [touch]);

  return { padTouch: touch && layout.docked, padPortrait: layout.portrait };
}

function useSoftKeyboardOpen(phone: boolean) {
  const nativeHeight = useNativeKeyboardHeight();
  const [browserKeyboard, setBrowserKeyboard] = useState(false);

  useEffect(() => {
    const viewport = window.visualViewport;

    if (!phone || !viewport) return;
    let frame = 0;

    const update = () => {
      const field = hasTextFocus();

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

function FullShell({ thinShell, hostControls }: { thinShell: boolean; hostControls: boolean }) {
  useSystemTheme(thinShell);
  const nativeNav = useNativeNav();
  const host = useHostCapabilities();
  const openQuota = useOpenQuota();
  const { bots, model, attention: attentionCount, errors } = useNavigation();
  const instructionDrafts = useInstructionDrafts();
  const statuses = new Map(model.bots.map((bot) => [bot.id, bot.status]));

  const dirtyBots = useMemo(
    () =>
      (bots.data?.bots ?? [])
        .filter((bot) => bot.id && instructionsDirty(instructionDrafts[bot.id] ?? null, bot))
        .map((bot) => bot.id!),
    [bots.data?.bots, instructionDrafts],
  );

  const [menu, setMenu] = useState(false);
  const [creatingBot, setCreatingBot] = useState(false);
  const [search, setSearch] = useState<{ botId?: string } | null>(null);
  const [helpOpen, setHelpOpen] = useState(false);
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

    setSearch(open ? { botId } : null);
  }, []);

  const desktop = useMedia(desktopSidebarQuery);
  const { padTouch, padPortrait } = usePadLayout();
  const phone = useMedia("(width < 40rem)") || (nativeNav.active && host.navigation === "tabs");
  const keyboardOpen = useSoftKeyboardOpen(phone);

  useNativeBackOverlay(menu, () => setMenu(false));
  useNativeBackOverlay(!!search, () => changeSearch(false));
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
  const chat = /^\/b\/[^/]+(?:\/s\/\d+)?\/?$/.test(path);
  const boardRoot = /^\/board\/?$/.test(path);

  const boardAttentionInWeb = boardRoot || (chat && !phone && (dockedBoard || !desktop));
  const navAttention = boardAttentionInWeb ? 0 : attentionCount;

  const taskReturn = path.startsWith("/board/") ? work.drawerReturn : null;
  const parentHref = taskReturn ?? mobileParentRoute(path, searchStr);

  const clearDrawerAfterNavigation = useEffectEvent((href: string, taskDetail: boolean) => {
    if (work.drawerReturn && !taskDetail && href !== work.drawerReturn) {
      work.setDrawerReturn(null);
      work.setDrawer(false);
    }
  });

  useEffect(() => {
    clearDrawerAfterNavigation(path + searchStr, !boardRoot && path.startsWith("/board/"));
  }, [path, searchStr, boardRoot]);

  const shown = useRef(path);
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

  const create = useNewSession(
    (botId, id) => void router.navigate({ href: sessionRoute(botId, String(id)) }),
  );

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

          if (!boardRoot && !(chat && !phone)) void router.navigate({ to: "/board" });
        }

        break;
      case "toggle-sidebar":
        if (nativeNav.active) {
          requestNativeSidebarToggle();
          break;
        }

        if (desktop) toggleSidebar();
        else if (padTouch && padPortrait) togglePad();
        else if (!phone && !padTouch) setMenu((open) => !open);
        break;
      case "toggle-session-rail":
        sessionRailToggle.current?.();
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
      case "new-bot":
        setCreatingBot(true);
        break;
      case "quota":
        if (hostControls) openQuota();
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

    if (closeTopNativeOverlay() || tabRoot) return;

    if (!phone && path.startsWith("/settings/")) {
      void router.navigate({ to: "/b/$botId", params: { botId: lastBot ?? "default" } });

      return;
    }

    void router.navigate({ href: parentHref });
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

  const reportRouteState = useEffectEvent(() => {
    if (thinShell && nativeNav.active) {
      postNativeHost({
        op: "routeState",
        path,
        tabRoot,
        overlays,
        providerErrors: errors,
        boardAttentionInWeb,
        dirtyBots,
      });
    }
  });

  useEffect(() => {
    if (thinShell)
      return listenToThinShell((href) => void router.navigate({ href, replace: true }), {
        onBack: receiveBack,
        onShare: receiveShare,
        onCommand: receiveCommand,
        onReady: () => {
          resendBadge();
          reportCanGoBack();
          reportRouteState();
        },
      });
  }, [router, thinShell]);

  useEffect(() => {
    if (thinShell && nativeNav.active) {
      postNativeHost({
        op: "routeState",
        path,
        tabRoot,
        overlays,
        providerErrors: errors,
        boardAttentionInWeb,
        dirtyBots,
      });
    }
  }, [thinShell, nativeNav.active, path, tabRoot, overlays, errors, boardAttentionInWeb, dirtyBots]);

  useEffect(() => {
    if (thinShell) postNativeHost({ op: "badge", count: attentionCount });
  }, [thinShell, attentionCount]);

  const shell = useMemo(() => {
    return {
      phone,
      boardBack: taskReturn ?? undefined,
      mobileBack:
        phone && !tabRoot
          ? { href: parentHref, label: taskReturn ? "Back to Board" : mobileBackLabel(path, searchStr) }
          : undefined,
      openSearch: () => changeSearch(true),
      sidebar: {
        open: nativeNav.active
          ? nativeNav.sidebarOpen
          : thinShell
            ? padTouch || (desktop && sidebarOpen)
            : !phone,
        toggle: nativeNav.active
          ? requestNativeSidebarToggle
          : desktop
            ? toggleSidebar
            : padTouch
              ? togglePad
              : () => setMenu((open) => !open),
        attention: navAttention > 0,
      },
      registerSessionRail,
      reportDockedBoard: setDockedBoard,
    };
  }, [
    navAttention,
    parentHref,
    taskReturn,
    changeSearch,
    desktop,
    nativeNav.active,
    nativeNav.sidebarOpen,
    padTouch,
    path,
    phone,
    sidebarOpen,
    thinShell,
    registerSessionRail,
    searchStr,
    tabRoot,
    togglePad,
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
        data-native-nav={nativeNav.active ? "true" : undefined}
        data-pad-sidebar={!nativeNav.active && padTouch}
        data-sidebar-open={nativeNav.active ? nativeNav.sidebarOpen : desktop && sidebarOpen}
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
        {!nativeNav.active && padTouch && !(padPortrait && padCollapsed) ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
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
        ) : !nativeNav.active && padTouch ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
            className="hidden sm:flex lg:hidden"
            compact
            onSearch={shell.openSearch}
            lead={
              <div className="flex h-12 items-center">
                <button
                  type="button"
                  aria-label="Show sidebar"
                  title="Show sidebar"
                  onClick={togglePad}
                  className="flex size-11 items-center justify-center rounded-md border border-border bg-sidebar text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <PanelLeft size={16} />
                </button>
              </div>
            }
          />
        ) : null}
        {!nativeNav.active && sidebarOpen ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
            className="hidden lg:flex"
            compact={false}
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
                className="flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                <PanelLeft size={16} />
              </button>
            }
          />
        ) : null}
        {!nativeNav.active && !padTouch && !thinShell ? (
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
            compact
            className={cn("hidden sm:flex", sidebarOpen && "lg:hidden")}
            onSearch={shell.openSearch}
            lead={
              <Button variant="ghost" size="icon-sm" aria-label="Show sidebar" onClick={shell.sidebar.toggle}>
                <PanelLeft />
              </Button>
            }
          />
        ) : null}
        <div className="flex min-w-0 flex-1 flex-col">
          <main id="main" tabIndex={-1} className="flex min-h-0 min-w-0 flex-1 outline-none">
            <BotContext.Provider value={routeBot ?? lastBot ?? "default"}>
              <Outlet />
            </BotContext.Provider>
          </main>
          {!nativeNav.active && phone && tabRoot && overlays === 0 && !keyboardOpen ? (
            <MobileTabBar attention={navAttention} providerErrors={errors} />
          ) : null}
        </div>
      </div>
      <Dialog open={!nativeNav.active && menu && !phone && !padTouch} onOpenChange={setMenu}>
        <DialogContent
          showCloseButton={false}
          aria-label="Navigation"
          className="dex-nav-drawer fixed inset-y-0 left-0 top-0 z-50 flex h-full w-auto max-w-[85vw] translate-x-0 translate-y-0 dex-anim-drawer-in flex-row gap-0 rounded-none bg-sidebar p-0 shadow-raised outline-none lg:hidden"
        >
          <Sidebar
            path={path}
            openBot={routeBot}
            statuses={statuses}
            attentionCount={navAttention}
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
      {helpOpen ? <KeyboardHelp onClose={() => setHelpOpen(false)} /> : null}
      {nativeNav.active && creatingBot ? <BotCreateDialog onClose={() => setCreatingBot(false)} /> : null}
      <SearchDialog
        open={!!search}
        onOpenChange={(open) => changeSearch(open)}
        returnFocus={() => {
          const opener = searchOpener.current;

          if (opener?.isConnected && opener !== document.body && opener.getClientRects().length)
            return opener;

          return (
            [
              ...document.querySelectorAll<HTMLElement>(
                'button[aria-label^="Open navigation"], button[aria-label="Search workspace"]',
              ),
            ].find((button) => button.getClientRects().length > 0) ?? true
          );
        }}
      />
    </ShellContext.Provider>
  );
}
