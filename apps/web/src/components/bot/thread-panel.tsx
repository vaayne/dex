import { useCallback, useLayoutEffect, useMemo, useRef, useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ExternalLink, X } from "lucide-react";
import type { Session, HistoryPage, Item, ChildEvent } from "../../api/generated/types.gen";
import { listBotRunnersOptions, listBotsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { BotContext, useBotId } from "../../lib/bot-scope";
import { useNativeBackOverlay } from "../../lib/native-host";
import { mergeHistory } from "../../lib/session-state";
import { useSessionStream } from "../../lib/session-stream";
import { usePinnedScroll } from "../../lib/use-pinned-scroll";
import { threadState, type ThreadRef } from "../../lib/threads";
import { Failure, Loading } from "../feedback";
import { IconButton } from "../icon-button";
import { LoadEarlierButton } from "../timeline-actions";
import { Dialog, DialogContent } from "../ui/dialog";
import { StateBadge } from "./thread";
import { Transcript } from "./transcript";

// Match the Tailwind lg breakpoint where the panel becomes a split view.
const widePanel = () => matchMedia("(min-width: 1024px)");

function subscribePanelWidth(update: () => void) {
  const media = widePanel();

  media.addEventListener("change", update);

  return () => media.removeEventListener("change", update);
}

/**
 * The transcript of a child session beside its parent, read-only and live while the child runs.
 * It covers the parent on a narrow screen.
 */
export function ThreadPanel({
  thread,
  opener,
  onClose,
}: {
  thread: ThreadRef;
  opener: HTMLButtonElement;
  onClose: () => void;
}) {
  const current = useBotId();
  const botId = thread.botId ?? current;

  // A child can belong to another bot, so the stream and the transcript read in that bot.
  return (
    <BotContext.Provider value={botId}>
      <PanelBody
        key={`${botId}/${thread.sessionId}`}
        sessionId={thread.sessionId}
        botId={botId}
        opener={opener}
        onClose={onClose}
      />
    </BotContext.Provider>
  );
}

function PanelBody({
  sessionId,
  botId,
  opener,
  onClose,
}: {
  sessionId: number;
  botId: string;
  opener: HTMLButtonElement;
  onClose: () => void;
}) {
  const { session, state, setState, connection, reconnect } = useSessionStream(sessionId);

  return (
    <ThreadView
      botId={botId}
      sessionId={sessionId}
      session={session}
      items={state.items}
      running={state.running}
      status={state.children?.[sessionId]}
      historyBefore={state.historyBefore}
      connection={connection}
      reconnect={() => reconnect.current?.()}
      onPage={(page) => setState((previous) => mergeHistory(previous, page))}
      opener={opener}
      onClose={onClose}
    />
  );
}

/** The panel without its stream. The page passes the items that the stream holds. */
export function ThreadView({
  botId,
  sessionId,
  session,
  items,
  running,
  status,
  historyBefore,
  connection,
  reconnect,
  onPage,
  opener,
  onClose,
}: {
  botId: string;
  sessionId: number;
  session: { data?: Session; error?: unknown; isError: boolean; isPending: boolean; refetch: () => void };
  items: Item[];
  running: boolean;
  status?: ChildEvent["state"];
  historyBefore?: number;
  connection: "connecting" | "ready" | "error";
  reconnect: () => void;
  onPage: (page: HistoryPage) => void;
  opener?: HTMLButtonElement;
  onClose: () => void;
}) {
  const bots = useQuery(listBotsOptions());
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));

  const runnerNames = useMemo(
    () => new Map((runners.data?.runners ?? []).map((env) => [env.id, env.name])),
    [runners.data?.runners],
  );

  const foundBot = bots.data?.bots.find((item) => item.id === botId);
  const unavailable = (bots.isSuccess && !foundBot) || session.isError;
  const bot = foundBot?.name ?? (bots.isSuccess ? "Deleted Bot" : botId);
  const scroll = usePinnedScroll();
  const close = useRef<HTMLButtonElement>(null);

  const wide = useSyncExternalStore(
    subscribePanelWidth,
    () => widePanel().matches,
    () => true,
  );

  useNativeBackOverlay(!wide, onClose);

  useLayoutEffect(() => {
    if (wide) {
      close.current?.focus({ preventScroll: true });

      return () => {
        if (opener?.isConnected) opener.focus({ preventScroll: true });
      };
    }

    // The modal portal is outside the app root. Dialog handles the tab loop and Escape;
    // inert prevents programmatic focus and pointer interaction with the covered UI.
    const root = document.getElementById("root");

    if (!root || root.inert) return;

    root.inert = true;

    return () => {
      root.inert = false;
    };
  }, [wide, opener]);

  const scroller = useCallback(
    (container: HTMLDivElement | null) => {
      const content = container?.firstElementChild;

      if (!container || !content) return;

      const observer = new ResizeObserver(() => {
        if (container.clientHeight > 0 && scroll.pinned.current) {
          scroll.scrollToBottom(container);
        }
      });

      observer.observe(content);

      return () => observer.disconnect();
    },
    [scroll],
  );

  const statusState = threadState(status, connection === "ready");

  const content = (
    <>
      <header className="flex min-h-12 shrink-0 items-center gap-2 border-b border-border py-2 pr-2 pl-4">
        <div className="min-w-0 flex-1">
          <h2 className="truncate text-sm font-semibold">{session.data?.title || "Session"}</h2>
          <p className="truncate text-xs text-muted-foreground">{bot}</p>
        </div>
        <StateBadge state={statusState} />
        {!unavailable ? (
          <Link
            to="/b/$botId/s/$sessionId"
            params={{ botId, sessionId: String(sessionId) }}
            aria-label="Open as a session page"
            title="Open as a session page"
            onClick={(event) => {
              // Main stays mounted on same-tab navigation, including this panel's portal.
              if (
                !event.defaultPrevented &&
                event.button === 0 &&
                !event.metaKey &&
                !event.ctrlKey &&
                !event.shiftKey &&
                !event.altKey
              ) {
                onClose();
              }
            }}
            className="flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
          >
            <ExternalLink aria-hidden className="size-4" />
          </Link>
        ) : null}
        <IconButton ref={close} label="Close child session" onClick={onClose}>
          <X aria-hidden className="size-4" />
        </IconButton>
      </header>
      <div
        ref={scroller}
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain"
        onScroll={(event) => {
          scroll.onScroll(event.currentTarget);
        }}
      >
        <div className="flex flex-col gap-3 px-4 py-5">
          {bots.isSuccess && !foundBot ? (
            <p className="text-sm text-muted-foreground">
              This Bot was deleted. Its child Session is no longer available.
            </p>
          ) : session.isError ? (
            <Failure
              title="Could not load this child session"
              error={session.error}
              retry={() => void session.refetch()}
            />
          ) : session.isPending ? (
            <Loading />
          ) : (
            <>
              {connection === "error" ? (
                <Failure title="Connection lost">
                  <button type="button" className="underline" onClick={reconnect}>
                    Reconnect
                  </button>
                </Failure>
              ) : null}
              <LoadEarlierButton sessionId={sessionId} before={historyBefore} onPage={onPage} />
              <Transcript
                sessionId={sessionId}
                items={items}
                running={running}
                retry={() => {}}
                canRetry={false}
                runners={runnerNames}
              />
            </>
          )}
        </div>
      </div>
    </>
  );

  if (!wide) {
    return (
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open) onClose();
        }}
      >
        <DialogContent
          aria-label="Child session"
          showCloseButton={false}
          initialFocus={close}
          finalFocus={() => (opener?.isConnected ? opener : true)}
          className="inset-0 flex h-full w-full max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none bg-background p-0 shadow-none ring-0 sm:max-w-none dark:ring-0"
        >
          {content}
        </DialogContent>
      </Dialog>
    );
  }

  return (
    <aside
      aria-label="Child session"
      onKeyDown={(event) => {
        if (event.key === "Escape") onClose();
      }}
      className="flex w-[420px] min-w-0 shrink-0 flex-col border-l border-border bg-background xl:w-[480px]"
    >
      {content}
    </aside>
  );
}
