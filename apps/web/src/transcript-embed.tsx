/* oxlint-disable anti-slop/no-runtime-typeof */
import { StrictMode, useEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  useParams,
} from "@tanstack/react-router";
import { z } from "zod";
import { AppProvider } from "./lib/app-state";
import { BotContext } from "./lib/bot-scope";
import { setChatWidth, type ChatWidth } from "./lib/chat-width";
import { PortalContainerContext } from "./lib/portal-container";
import { queryClient } from "./lib/queries";
import { InPaneContext, ShellContext } from "./components/page";
import { SessionPage } from "./routes/session";
import { TaskDetailPane } from "./routes/task-detail";
import "./styles.css";

type HostToSurfaceMessage =
  | { type: "navigate"; path: string }
  | { type: "theme"; dark: boolean; chatWidth?: ChatWidth };

type SurfaceToHostEvent =
  | { type: "ready" }
  | { type: "navigate"; path: string }
  | { type: "openExternal"; url: string }
  | {
      type: "shortcut";
      action: "search" | "toggleSidebar" | "toggleSessions" | "settings" | "escape";
    };

type SurfaceMountHandle = {
  post: (rawJson: string) => void;
  unmount: () => void;
};

type MountFn = (
  hostEl: HTMLElement,
  cssHref: string,
  onEvent: (rawJson: string) => void,
) => SurfaceMountHandle;

type NsgoBridge = {
  postMessage: (data: string) => void;
};

declare global {
  interface Window {
    dexTranscriptMount?: MountFn;
    dexSurfaceMountCount?: number;
    nsgo?: NsgoBridge;
  }
}

const navigateSchema = z.object({
  type: z.literal("navigate"),
  path: z.string(),
});

const themeSchema = z.object({
  type: z.literal("theme"),
  dark: z.boolean(),
  chatWidth: z.enum(["centered", "wide"]).optional(),
});

const hostMessageSchema = z.union([navigateSchema, themeSchema]);

function parseHostMessage(raw: string): HostToSurfaceMessage | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    const result = hostMessageSchema.safeParse(parsed);

    return result.success ? result.data : null;
  } catch {
    return null;
  }
}

function isWebSurfacePath(path: string): boolean {
  const clean = path.split("?")[0]?.split("#")[0] ?? "";

  if (clean.startsWith("/tasks/") && clean.length > "/tasks/".length) return true;

  if (clean.startsWith("/b/")) {
    const parts = clean.split("/").filter(Boolean);

    if (parts.length === 2) return true;

    if (parts.length === 4 && parts[2] === "s" && /^\d+$/.test(parts[3] ?? "")) return true;
  }

  return false;
}

function hasOpenOverlay(root: HTMLElement | null): boolean {
  if (!root) return false;

  return root.querySelector('[role="dialog"], [role="menu"], [data-state="open"], [data-open]') !== null;
}

type SurfaceState = {
  path: string;
  dark: boolean;
  chatWidth: ChatWidth;
};

type SurfaceController = {
  subscribe: (listener: () => void) => () => void;
  getState: () => SurfaceState;
  dispatch: (msg: HostToSurfaceMessage) => void;
  emit: (event: SurfaceToHostEvent) => void;
  standalone: boolean;
  rootContainer: () => HTMLElement | null;
  portalContainer: () => HTMLElement | undefined;
};

function createSurfaceController(
  emit: (event: SurfaceToHostEvent) => void,
  standalone: boolean,
  getRootContainer: () => HTMLElement | null,
): SurfaceController {
  let state: SurfaceState = {
    path: "/b/default",
    dark: false,
    chatWidth: "centered",
  };

  const listeners = new Set<() => void>();

  const notify = () => {
    for (const listener of listeners) listener();
  };

  return {
    subscribe: (listener) => {
      listeners.add(listener);

      return () => {
        listeners.delete(listener);
      };
    },
    getState: () => state,
    emit,
    standalone,
    rootContainer: getRootContainer,
    portalContainer: () => (standalone ? undefined : (getRootContainer() ?? undefined)),
    dispatch: (msg) => {
      if (msg.type === "navigate") {
        const nextPath = msg.path.trim() || "/b/default";

        if (state.path !== nextPath) {
          state = { ...state, path: nextPath };
          notify();
        }

        return;
      }

      if (msg.type === "theme") {
        const nextWidth = msg.chatWidth ?? state.chatWidth;

        if (state.dark !== msg.dark || state.chatWidth !== nextWidth) {
          state = { ...state, dark: msg.dark, chatWidth: nextWidth };
          notify();
        }
      }
    },
  };
}

function SurfaceShell({ controller }: { controller: SurfaceController }) {
  const [surface, setSurface] = useState<SurfaceState>(() => controller.getState());
  const portalTarget = controller.portalContainer();

  useEffect(() => {
    return controller.subscribe(() => {
      setSurface(controller.getState());
    });
  }, [controller]);

  useEffect(() => {
    const container = controller.rootContainer();

    if (container) {
      container.classList.toggle("dark", surface.dark);
      container.dataset.chatWidth = surface.chatWidth;
    }

    if (controller.standalone) {
      document.documentElement.classList.toggle("dark", surface.dark);
    }

    setChatWidth(surface.chatWidth);
  }, [controller, surface.dark, surface.chatWidth]);

  useEffect(() => {
    const onKeyDown = (event: Event) => {
      if (!(event instanceof KeyboardEvent)) return;

      const target = event.composedPath()[0] ?? event.target;
      const container = controller.rootContainer();

      if (!controller.standalone && container && target instanceof Node) {
        const root = container.getRootNode();

        if (root !== document && !root.contains(target)) return;
      }

      const mod = event.metaKey || event.ctrlKey;
      const key = event.key.toLowerCase();

      if (mod && key === "k") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "shortcut", action: "search" });

        return;
      }

      if (mod && event.altKey && key === "b") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "shortcut", action: "toggleSessions" });

        return;
      }

      if (mod && key === "b") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "shortcut", action: "toggleSidebar" });

        return;
      }

      if (mod && event.key === ",") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "shortcut", action: "settings" });

        return;
      }

      if (event.key === "Escape") {
        if (hasOpenOverlay(container)) return;
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "shortcut", action: "escape" });
      }
    };

    const listenTarget: EventTarget = controller.standalone
      ? window
      : (controller.rootContainer()?.getRootNode() ?? document);

    listenTarget.addEventListener("keydown", onKeyDown, true);

    return () => {
      listenTarget.removeEventListener("keydown", onKeyDown, true);
    };
  }, [controller]);

  const shellContextValue = useMemo(
    () => ({
      openSearch: () => controller.emit({ type: "shortcut", action: "search" }),
    }),
    [controller],
  );

  const handleClickCapture = (event: React.MouseEvent<HTMLDivElement>) => {
    if (!(event.target instanceof Element)) return;

    const anchor = event.target.closest("a");

    if (!anchor) return;

    const rawHref = anchor.getAttribute("href");

    if (!rawHref || rawHref.startsWith("#")) return;

    if (rawHref.startsWith("/") && !rawHref.startsWith("//")) {
      if (!isWebSurfacePath(rawHref)) {
        // Host owns /board, /settings, /b/<id>/bot, etc. Prevent unmounting Chat.
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "navigate", path: rawHref });
      }

      return;
    }

    try {
      const url = new URL(rawHref, window.location.origin);

      if (url.origin === window.location.origin) {
        const nextPath = `${url.pathname}${url.search}${url.hash}`;

        if (!isWebSurfacePath(nextPath)) {
          event.preventDefault();
          event.stopPropagation();
          controller.emit({ type: "navigate", path: nextPath });
        }

        return;
      }

      if (url.protocol === "http:" || url.protocol === "https:") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "openExternal", url: url.href });
      }
    } catch {
      // Leave unparseable links alone.
    }
  };

  return (
    <PortalContainerContext.Provider value={portalTarget}>
      <AppProvider>
        <InPaneContext.Provider value={true}>
          <ShellContext.Provider value={shellContextValue}>
            <div
              className="flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden bg-card text-foreground"
              onClickCapture={handleClickCapture}
            >
              <Outlet />
            </div>
          </ShellContext.Provider>
        </InPaneContext.Provider>
      </AppProvider>
    </PortalContainerContext.Provider>
  );
}

function BotChatRoute() {
  const { botId } = useParams({ strict: false });
  const resolvedBot = botId || "default";

  return (
    <BotContext.Provider value={resolvedBot}>
      <SessionPage />
    </BotContext.Provider>
  );
}

function BotSessionRoute() {
  const { botId, sessionId } = useParams({ strict: false });
  const resolvedBot = botId || "default";
  const parsedId = Number(sessionId);

  if (!Number.isSafeInteger(parsedId) || parsedId <= 0) {
    return (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        Invalid session ID.
      </div>
    );
  }

  return (
    <BotContext.Provider value={resolvedBot}>
      <SessionPage sessionId={parsedId} />
    </BotContext.Provider>
  );
}

function TaskDetailRoute() {
  const { taskKey } = useParams({ strict: false });

  if (!taskKey) {
    return (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        Task not found.
      </div>
    );
  }

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto overscroll-contain bg-card px-4 py-6 sm:px-6">
      <TaskDetailPane taskKey={taskKey} embedded />
    </div>
  );
}

function createSurfaceRouter(controller: SurfaceController) {
  const rootRoute = createRootRoute({
    component: () => <SurfaceShell controller={controller} />,
  });

  const botLayout = createRoute({
    getParentRoute: () => rootRoute,
    path: "/b/$botId",
    component: Outlet,
  });

  const botMainRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/",
    component: BotChatRoute,
  });

  const botSessionRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/s/$sessionId",
    component: BotSessionRoute,
  });

  const taskDetailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/tasks/$taskKey",
    component: TaskDetailRoute,
  });

  // Stub routes keep TanStack Router type-safe if a programmatic Link resolves
  // before click interception; actual navigation is delegated to the NSGo host.
  const empty = () => null;
  const homeStub = createRoute({ getParentRoute: () => rootRoute, path: "/", component: empty });
  const boardStub = createRoute({ getParentRoute: () => rootRoute, path: "/board", component: empty });
  const settingsStub = createRoute({ getParentRoute: () => rootRoute, path: "/settings", component: empty });
  const botSettingsStub = createRoute({ getParentRoute: () => botLayout, path: "/bot", component: empty });

  const botIntegrationsStub = createRoute({
    getParentRoute: () => botLayout,
    path: "/integrations",
    component: empty,
  });

  const sessionsStub = createRoute({ getParentRoute: () => rootRoute, path: "/sessions", component: empty });

  const artifactsStub = createRoute({
    getParentRoute: () => rootRoute,
    path: "/artifacts",
    component: empty,
  });

  const catchAllRoute = createRoute({ getParentRoute: () => rootRoute, path: "$", component: empty });

  const initialPath = isWebSurfacePath(controller.getState().path)
    ? controller.getState().path
    : "/b/default";

  return createRouter({
    routeTree: rootRoute.addChildren([
      homeStub,
      boardStub,
      settingsStub,
      sessionsStub,
      artifactsStub,
      taskDetailRoute,
      botLayout.addChildren([botMainRoute, botSessionRoute, botSettingsStub, botIntegrationsStub]),
      catchAllRoute,
    ]),
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  });
}

function SurfaceBridgeApp({ controller }: { controller: SurfaceController }) {
  const router = useMemo(() => createSurfaceRouter(controller), [controller]);
  const hostSyncingRef = useRef(false);
  const lastHostPathRef = useRef(controller.getState().path);

  useEffect(() => {
    const syncFromHost = () => {
      const nextPath = controller.getState().path;

      if (!nextPath || !isWebSurfacePath(nextPath)) return;

      const currentPath = `${router.state.location.pathname}${router.state.location.searchStr ?? ""}`;

      if (currentPath === nextPath) {
        lastHostPathRef.current = nextPath;

        return;
      }

      hostSyncingRef.current = true;
      lastHostPathRef.current = nextPath;
      void router.navigate({ to: nextPath, replace: true }).finally(() => {
        hostSyncingRef.current = false;
      });
    };

    syncFromHost();

    return controller.subscribe(syncFromHost);
  }, [controller, router]);

  useEffect(() => {
    return router.subscribe("onResolved", ({ toLocation }) => {
      if (hostSyncingRef.current) return;

      const nextPath = `${toLocation.pathname}${toLocation.searchStr ?? ""}`;

      if (nextPath === lastHostPathRef.current) return;

      lastHostPathRef.current = nextPath;

      if (isWebSurfacePath(nextPath)) {
        controller.emit({ type: "navigate", path: nextPath });
      }
    });
  }, [controller, router]);

  return <RouterProvider router={router} />;
}

function ensureDocumentStyles(cssHref: string) {
  const docHref = new URL("transcript-document.css", new URL(cssHref, window.location.href)).href;
  const existing = document.head.querySelector(`link[data-dex-transcript-doc="${docHref}"]`);

  if (existing) return;

  const link = document.createElement("link");
  link.rel = "stylesheet";
  link.href = docHref;
  link.dataset.dexTranscriptDoc = docHref;
  document.head.appendChild(link);
}

function mountIntoRoot(mountPoint: HTMLElement, controller: SurfaceController) {
  window.dexSurfaceMountCount = (window.dexSurfaceMountCount ?? 0) + 1;

  const root = createRoot(mountPoint);

  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <SurfaceBridgeApp controller={controller} />
      </QueryClientProvider>
    </StrictMode>,
  );

  return {
    root,
    unmount: () => {
      root.unmount();
    },
  };
}

const mountSurfaceShadow: MountFn = (hostEl, cssHref, onEvent) => {
  ensureDocumentStyles(cssHref);

  const shadow = hostEl.shadowRoot ?? hostEl.attachShadow({ mode: "open" });
  shadow.innerHTML = "";

  const styleLink = document.createElement("link");
  styleLink.rel = "stylesheet";
  styleLink.href = cssHref;
  shadow.appendChild(styleLink);

  const container = document.createElement("div");
  container.className =
    "dex-transcript-root flex h-full w-full min-h-0 flex-col overflow-hidden bg-card text-foreground antialiased";
  container.style.cssText =
    "display:flex;flex-direction:column;width:100%;height:100%;min-height:0;overflow:hidden;background:var(--card);color:var(--foreground);font-family:'Geist Variable','Geist Fallback',system-ui,-apple-system,sans-serif;";
  shadow.appendChild(container);

  const controller = createSurfaceController(
    (event) => onEvent(JSON.stringify(event)),
    false,
    () => container,
  );

  const mounted = mountIntoRoot(container, controller);
  queueMicrotask(() => {
    controller.emit({ type: "ready" });
  });

  return {
    post: (rawJson: string) => {
      const msg = parseHostMessage(rawJson);

      if (msg) controller.dispatch(msg);
    },
    unmount: () => {
      mounted.unmount();
    },
  };
};

window.dexTranscriptMount = mountSurfaceShadow;

// Standalone HTML mode (used inside macOS/iOS/Android NSGo core.WebView).
const standaloneEl = document.getElementById("dex-transcript-standalone");

if (standaloneEl) {
  standaloneEl.style.cssText = "height:100dvh;width:100%;display:flex;flex-direction:column;";

  const controller = createSurfaceController(
    (event) => {
      window.nsgo?.postMessage(JSON.stringify(event));
    },
    true,
    () => standaloneEl,
  );

  window.addEventListener("message", (event: MessageEvent) => {
    if (typeof event.data !== "string") return;

    const msg = parseHostMessage(event.data);

    if (msg) controller.dispatch(msg);
  });

  mountIntoRoot(standaloneEl, controller);
  controller.emit({ type: "ready" });
}
