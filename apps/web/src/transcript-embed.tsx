/* oxlint-disable anti-slop/no-runtime-typeof */
import { StrictMode, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { z } from "zod";
import type { Item } from "./api/generated/types.gen";
import { Transcript } from "./components/bot/transcript";
import { BotContext } from "./lib/bot-scope";
import { queryClient } from "./lib/queries";
import "./styles.css";

type ChatWidth = "centered" | "wide";

type FrameState = {
  generation: number;
  botId: string;
  sessionId: number;
  items: Item[];
  running: boolean;
  dark: boolean;
  chatWidth: ChatWidth;
};

type HostToTranscriptMessage =
  | {
      type: "frame";
      generation: number;
      botId: string;
      sessionId: number;
      items: Item[];
      running: boolean;
      dark?: boolean;
      chatWidth?: ChatWidth;
    }
  | { type: "theme"; dark: boolean }
  | { type: "scrollToBottom" };

type TranscriptToHostEvent =
  | { type: "ready" }
  | { type: "navigate"; path: string }
  | { type: "openExternal"; url: string }
  | { type: "shortcut"; action: "search" | "toggleSidebar" | "toggleSessions" | "escape" }
  | { type: "retry"; index: number };

type TranscriptMountHandle = {
  post: (rawJson: string) => void;
  unmount: () => void;
};

type MountFn = (
  hostEl: HTMLElement,
  cssHref: string,
  onEvent: (rawJson: string) => void,
) => TranscriptMountHandle;

type NsgoBridge = {
  postMessage: (data: string) => void;
};

declare global {
  interface Window {
    dexTranscriptMount?: MountFn;
    nsgo?: NsgoBridge;
  }
}

const frameSchema = z.object({
  type: z.literal("frame"),
  generation: z.number(),
  botId: z.string(),
  sessionId: z.number(),
  items: z.array(z.custom<Item>(() => true)),
  running: z.boolean(),
  dark: z.boolean().optional(),
  chatWidth: z.enum(["centered", "wide"]).optional(),
});

const themeSchema = z.object({
  type: z.literal("theme"),
  dark: z.boolean(),
});

const scrollSchema = z.object({
  type: z.literal("scrollToBottom"),
});

const hostMessageSchema = z.union([frameSchema, themeSchema, scrollSchema]);

function parseHostMessage(raw: string): HostToTranscriptMessage | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    const result = hostMessageSchema.safeParse(parsed);

    return result.success ? result.data : null;
  } catch {
    return null;
  }
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;

  if (target.isContentEditable) return true;

  const tag = target.tagName;

  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function hasOpenOverlay(root: HTMLElement | null): boolean {
  if (!root) return false;

  return root.querySelector('[role="dialog"], [role="menu"], [data-state="open"]') !== null;
}

type EmbedController = {
  subscribe: (listener: () => void) => () => void;
  getState: () => FrameState | undefined;
  getScrollNonce: () => number;
  dispatch: (msg: HostToTranscriptMessage) => void;
  emit: (event: TranscriptToHostEvent) => void;
  standalone: boolean;
  rootContainer: () => HTMLElement | null;
};

function createEmbedController(
  emit: (event: TranscriptToHostEvent) => void,
  standalone: boolean,
  getRootContainer: () => HTMLElement | null,
): EmbedController {
  let state: FrameState | undefined;
  let scrollNonce = 0;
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
    getScrollNonce: () => scrollNonce,
    emit,
    standalone,
    rootContainer: getRootContainer,
    dispatch: (msg) => {
      if (msg.type === "frame") {
        if (state && state.generation > msg.generation) return;

        state = {
          generation: msg.generation,
          botId: msg.botId,
          sessionId: msg.sessionId,
          items: msg.items,
          running: msg.running,
          dark: msg.dark ?? state?.dark ?? false,
          chatWidth: msg.chatWidth ?? state?.chatWidth ?? "centered",
        };
        notify();

        return;
      }

      if (msg.type === "theme") {
        if (state) {
          state = { ...state, dark: msg.dark };
        } else {
          state = {
            generation: 0,
            botId: "",
            sessionId: 0,
            items: [],
            running: false,
            dark: msg.dark,
            chatWidth: "centered",
          };
        }

        notify();

        return;
      }

      if (msg.type === "scrollToBottom") {
        scrollNonce += 1;
        notify();
      }
    },
  };
}

function TranscriptEmbedApp({ controller }: { controller: EmbedController }) {
  const [frame, setFrame] = useState<FrameState | undefined>(() => controller.getState());
  const [scrollNonce, setScrollNonce] = useState(() => controller.getScrollNonce());
  const scrollRef = useRef<HTMLDivElement>(null);
  const followRef = useRef(true);
  const generationRef = useRef(0);

  useEffect(() => {
    return controller.subscribe(() => {
      setFrame(controller.getState());
      setScrollNonce(controller.getScrollNonce());
    });
  }, [controller]);

  useEffect(() => {
    const dark = frame?.dark ?? false;
    const chatWidth = frame?.chatWidth ?? "centered";
    const container = controller.rootContainer();

    if (container) {
      container.classList.toggle("dark", dark);
      container.dataset.chatWidth = chatWidth;
    }

    if (controller.standalone) {
      document.documentElement.classList.toggle("dark", dark);
      document.documentElement.dataset.chatWidth = chatWidth;
    }
  }, [controller, frame?.dark, frame?.chatWidth]);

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

      if (event.key === "Escape") {
        if (isEditableElement(target) || hasOpenOverlay(container)) return;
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

  useLayoutEffect(() => {
    const pane = scrollRef.current;

    if (!pane || !frame) return;

    if (generationRef.current !== frame.generation) {
      generationRef.current = frame.generation;
      followRef.current = true;
    }

    if (followRef.current) {
      pane.scrollTop = pane.scrollHeight;
    }
  }, [frame]);

  useLayoutEffect(() => {
    const pane = scrollRef.current;

    if (!pane || scrollNonce === 0) return;

    followRef.current = true;
    pane.scrollTop = pane.scrollHeight;
  }, [scrollNonce]);

  const handleLinkClick = (event: React.MouseEvent<HTMLDivElement>) => {
    if (!(event.target instanceof Element)) return;

    const anchor = event.target.closest("a");

    if (!anchor) return;

    const rawHref = anchor.getAttribute("href");

    if (!rawHref || rawHref.startsWith("#")) return;

    if (rawHref.startsWith("/") && !rawHref.startsWith("//")) {
      event.preventDefault();
      event.stopPropagation();
      controller.emit({ type: "navigate", path: rawHref });

      return;
    }

    try {
      const url = new URL(rawHref, window.location.origin);

      if (url.origin === window.location.origin) {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ type: "navigate", path: `${url.pathname}${url.search}${url.hash}` });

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
    <div
      ref={scrollRef}
      className="dex-transcript-scroll flex h-full min-h-0 w-full flex-col overflow-y-auto bg-card px-6 py-4 text-foreground"
      onScroll={({ currentTarget: pane }) => {
        followRef.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < 64;
      }}
      onClickCapture={handleLinkClick}
    >
      <div className="mx-auto flex w-full max-w-[var(--dex-chat-prose-max)] flex-1 flex-col">
        {frame && frame.sessionId > 0 ? (
          frame.items.length > 0 ? (
            <BotContext.Provider value={frame.botId}>
              <Transcript
                key={`${frame.generation}:${frame.sessionId}`}
                sessionId={frame.sessionId}
                items={frame.items}
                running={frame.running}
                retry={(index) => controller.emit({ type: "retry", index })}
                canRetry={false}
              />
            </BotContext.Provider>
          ) : (
            <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
              {frame.running ? "Thinking…" : "Start a conversation below."}
            </div>
          )
        ) : (
          <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
            Select a bot session to view transcript.
          </div>
        )}
      </div>
    </div>
  );
}

function createTranscriptRouter(controller: EmbedController) {
  const rootRoute = createRootRoute({
    component: () => <TranscriptEmbedApp controller={controller} />,
  });

  const catchAllRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "$",
    component: () => <TranscriptEmbedApp controller={controller} />,
  });

  return createRouter({
    routeTree: rootRoute.addChildren([catchAllRoute]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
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

function mountIntoRoot(mountPoint: HTMLElement, controller: EmbedController) {
  const router = createTranscriptRouter(controller);
  const root = createRoot(mountPoint);

  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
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

const mountTranscriptShadow: MountFn = (hostEl, cssHref, onEvent) => {
  ensureDocumentStyles(cssHref);

  const shadow = hostEl.shadowRoot ?? hostEl.attachShadow({ mode: "open" });
  shadow.innerHTML = "";

  const styleLink = document.createElement("link");
  styleLink.rel = "stylesheet";
  styleLink.href = cssHref;
  shadow.appendChild(styleLink);

  const container = document.createElement("div");
  container.className = "dex-transcript-root";
  container.style.cssText =
    "display:flex;flex-direction:column;width:100%;height:100%;min-height:0;overflow:hidden;background:var(--card);color:var(--foreground);font-family:'Geist Variable','Geist Fallback',system-ui,-apple-system,sans-serif;";
  shadow.appendChild(container);

  const controller = createEmbedController(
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

window.dexTranscriptMount = mountTranscriptShadow;

// Standalone HTML mode (used inside macOS/iOS/Android NSGo core.WebView).
const standaloneEl = document.getElementById("dex-transcript-standalone");

if (standaloneEl) {
  standaloneEl.style.cssText = "height:100dvh;width:100%;display:flex;flex-direction:column;";

  const controller = createEmbedController(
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
