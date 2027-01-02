import { useBotId } from "./bot-scope";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  getSessionContextDetailsQueryKey,
  getSessionContextQueryKey,
  getSessionQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import type { GetSessionContextData, Item, SessionEvent, UserItem } from "../api/generated/types.gen";
import {
  applyPendingAppends,
  applySessionEvent,
  emptySessionState,
  type SessionState,
} from "./session-state";
import { refreshSessions } from "./queries";
import { checkSession } from "./session";
import { dexTool } from "./tools";
import {
  documentInBackground,
  isLocalNativeWorkspace,
  isNativeThinShell,
  isNativeWorkspace,
  postNativeHost,
} from "./native-host";
import { sessionDetailOptions } from "./prefetch";
import {
  deleteSessionPreview,
  getSessionPreview,
  previewCacheEpoch,
  setSessionPreview,
} from "./session-preview-cache";

const eventTypes = ["snapshot", "item", "append", "run", "child", "notifications", "cli", "queue"];

export async function refreshSessionContext(
  client: QueryClient,
  path: GetSessionContextData["path"],
  event: SessionEvent,
) {
  const completedBoundary =
    event.type === "item" &&
    event.item.kind === "boundary" &&
    (event.item.boundary === "reset" ||
      (event.item.boundary === "compaction" && event.item.status === undefined));

  if (event.type !== "snapshot" && !(event.type === "run" && !event.running) && !completedBoundary) return;

  await Promise.all(
    [getSessionContextQueryKey({ path }), getSessionContextDetailsQueryKey({ path })].map(
      async (queryKey) => {
        // Invalidation alone cannot replace a pending first read.
        await client.cancelQueries({
          queryKey,
          fetchStatus: "fetching",
          predicate: (query) => query.state.data === undefined,
        });
        await client.invalidateQueries({ queryKey });
      },
    ),
  );
}

function liveWindowItems(state: SessionState): Item[] {
  if (!state.history?.length) return state.items;
  const archived = new Set(state.history.map((item) => item.id));

  return state.items.filter((item) => !archived.has(item.id));
}

// A reconnect replaces live items with a snapshot and keeps the loaded history prefix.
export function useSessionStream(sessionId: number, knownMain = false, enabled = true) {
  const botId = useBotId();
  const queryClient = useQueryClient();
  const session = useQuery(sessionDetailOptions(botId, sessionId, queryClient));
  const mainSession = useEffectEvent(() => knownMain || session.data?.main);
  const [state, setState] = useState(emptySessionState);

  const [previewItems, setPreviewItems] = useState<readonly Item[] | undefined>(() =>
    getSessionPreview(botId, sessionId),
  );

  const [queued, setQueued] = useState<UserItem[]>([]);
  const [connection, setConnection] = useState<"connecting" | "ready" | "error">("connecting");
  const [streamError, setStreamError] = useState("");
  const reconnect = useRef<(() => void) | null>(null);
  const latestState = useRef(state);
  const hasSnapshot = useRef(false);
  const snapshotEpoch = useRef(-1);

  useEffect(() => {
    latestState.current = state;
  }, [state]);

  useEffect(() => {
    if (session.isError) deleteSessionPreview(botId, sessionId);
  }, [session.isError, botId, sessionId]);

  const activePreviewItems = session.isError ? undefined : previewItems;

  // Main already has an authorized session ID. Non-main sessions must wait for confirmed detail
  // (not list placeholderData) before opening SSE.
  const canConnect = enabled && (knownMain || (session.isSuccess && !session.isPlaceholderData));
  const [wasConnected, setWasConnected] = useState(canConnect);

  if (wasConnected !== canConnect) {
    setWasConnected(canConnect);

    if (!canConnect) {
      // Clear stale live state on pause so re-showing stays disabled until a fresh snapshot arrives.
      setConnection("connecting");
      setState((previous) => (previous.runTarget ? { ...previous, runTarget: undefined } : previous));
    }
  }

  useEffect(() => {
    hasSnapshot.current = false;
    snapshotEpoch.current = -1;

    if (!canConnect) return;

    let source: EventSource;
    let snapshotSeen = false;
    let firstSnapshotForConnection = true;
    let pendingAppends = new Map<string, string>();
    let rafId: number | null = null;

    function flushAppends() {
      if (rafId !== null) {
        cancelAnimationFrame(rafId);
        rafId = null;
      }

      if (pendingAppends.size === 0) return;

      const batch = pendingAppends;
      pendingAppends = new Map();
      setState((previous) => applyPendingAppends(previous, batch));
    }

    function scheduleFlush() {
      if (rafId !== null) return;
      rafId = requestAnimationFrame(flushAppends);
    }

    function connect() {
      flushAppends();
      source?.close();
      snapshotSeen = false;
      firstSnapshotForConnection = true;
      setConnection("connecting");
      setStreamError("");
      source = new EventSource(`/api/bots/${encodeURIComponent(botId)}/sessions/${sessionId}/events`);
      source.onopen = () => {
        flushAppends();
        snapshotSeen = false;
        firstSnapshotForConnection = true;
        setConnection("connecting");
        setState((previous) => ({ ...previous, children: undefined }));
      };

      const receive = (message: MessageEvent<string>) => {
        try {
          const event: SessionEvent = JSON.parse(message.data);

          if (!eventTypes.includes(event.type)) throw new Error("Unknown session event.");

          if (!snapshotSeen && event.type !== "snapshot")
            throw new Error("The stream did not start with a snapshot.");

          if (event.type === "append") {
            pendingAppends.set(event.id, (pendingAppends.get(event.id) ?? "") + event.text);
            scheduleFlush();
            setConnection("ready");
            setStreamError("");

            return;
          }

          // Flush accumulated deltas before any structural/lifecycle event so order is exact,
          // even in background tabs where rAF may be throttled.
          flushAppends();

          if (event.type === "snapshot") {
            snapshotSeen = true;
            hasSnapshot.current = true;
            snapshotEpoch.current = previewCacheEpoch();
            setPreviewItems(undefined);
            setSessionPreview(botId, sessionId, event.items);
          }

          setState((previous) => {
            const next = applySessionEvent(previous, event);

            if (event.type === "run" && !event.running && snapshotEpoch.current === previewCacheEpoch()) {
              setSessionPreview(botId, sessionId, liveWindowItems(next));
            }

            return next;
          });

          if (event.type === "snapshot")
            setQueued((previous) =>
              previous.filter((item) => !event.items.some((remote) => remote.id === item.id)),
            );

          if (event.type === "item")
            setQueued((previous) => previous.filter((item) => item.id !== event.item.id));

          if (
            event.type === "notifications" &&
            !event.initial &&
            isNativeWorkspace() &&
            !(isNativeThinShell() && mainSession()) &&
            documentInBackground()
          ) {
            for (const notice of event.notifications) {
              postNativeHost({
                op: "notify",
                kind: "notice",
                botId,
                sessionSeg: mainSession() ? "main" : String(sessionId),
                itemId: notice.id,
                title: "Dex",
                body: notice.text,
              });
            }
          }

          setConnection("ready");
          setStreamError("");
          void refreshSessionContext(queryClient, { botId, sessionId }, event);

          // A question can appear between the initial session read and the first snapshot.
          // Calibrate only this session's detail once per connection instead of invalidating the
          // entire bot's session list and artifacts on every snapshot.
          if (event.type === "snapshot" && firstSnapshotForConnection) {
            firstSnapshotForConnection = false;
            void queryClient.invalidateQueries({
              queryKey: getSessionQueryKey({ path: { botId, sessionId } }),
            });
          } else if (
            (event.type === "run" && !event.running) ||
            (event.type === "item" &&
              event.item.kind === "tool" &&
              dexTool(event.item) === "session_update" &&
              event.item.status !== "running")
          ) {
            void refreshSessions(botId);
          }
        } catch {
          flushAppends();
          source.close();
          setConnection("error");
          setStreamError("The session stream returned an invalid event. Reconnect to load a new snapshot.");
        }
      };

      for (const type of eventTypes) source.addEventListener(type, receive);
      source.onerror = () => {
        flushAppends();
        setConnection("error");
        checkSession();
      };
    }

    // A suspended WebView can leave a closed stream without firing an error.
    // EventSource already retries CONNECTING streams. Leave those and live streams alone.
    function resume(event: Event) {
      if (
        event.type === "dex-native-window-focus" &&
        !(event instanceof CustomEvent && event.detail === true)
      )
        return;

      if (document.hidden || source.readyState !== EventSource.CLOSED) return;

      if (!navigator.onLine && !isLocalNativeWorkspace()) return;

      connect();
    }

    function offline() {
      if (isLocalNativeWorkspace()) return;
      flushAppends();
      source.close();
      setConnection("error");
    }

    const events = new AbortController();
    const { signal } = events;
    window.addEventListener("offline", offline, { signal });
    window.addEventListener("online", resume, { signal });
    window.addEventListener("focus", resume, { signal });
    window.addEventListener("pageshow", resume, { signal });
    window.addEventListener("dex-native-window-focus", resume, { signal });
    document.addEventListener("visibilitychange", resume, { signal });
    reconnect.current = connect;
    connect();

    return () => {
      events.abort();

      if (rafId !== null) {
        cancelAnimationFrame(rafId);
        rafId = null;
      }

      if (hasSnapshot.current && snapshotEpoch.current === previewCacheEpoch()) {
        const finalState =
          pendingAppends.size > 0
            ? applyPendingAppends(latestState.current, pendingAppends)
            : latestState.current;

        setSessionPreview(botId, sessionId, liveWindowItems(finalState));
      }

      pendingAppends.clear();
      reconnect.current = null;
      source.close();
    };
  }, [botId, sessionId, canConnect, queryClient]);

  return {
    session,
    state,
    setState,
    previewItems: activePreviewItems,
    queued,
    setQueued,
    connection,
    streamError,
    reconnect,
  };
}
