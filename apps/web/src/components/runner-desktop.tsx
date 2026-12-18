import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type RFB from "@novnc/novnc";
import type { RFBCredentials } from "@novnc/novnc";
import { ArrowLeft, Monitor, X } from "lucide-react";
import { getRunnerDesktopOptions } from "../api/generated/@tanstack/react-query.gen";
import { isLocalNativeWorkspace, localDesktopSocket, type DesktopBridgeSocket } from "../lib/native-host";
import { runnerDesktopSummary } from "../lib/runners";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Field } from "./form";
import { Spinner } from "./feedback";

type DesktopPhase = "idle" | "connecting" | "auth" | "connected" | "failed" | "closed";

/**
 * Chat integration: BotLayout owns the desktop panel state and provides this
 * toggle; the session composer consumes it (the BotLayout header is hidden in
 * embedded native panes, the composer is not).
 */
export const RunnerDesktopContext = createContext<{
  open: boolean;
  toggle: () => void;
  available: boolean;
} | null>(null);

export function useRunnerDesktopToggle() {
  return useContext(RunnerDesktopContext);
}

interface DesktopCallbacks {
  onConnect: () => void;
  onDisconnect: (clean: boolean) => void;
  onSecurityFailure: () => void;
  onCredentialsRequired: (types: string[]) => void;
}

async function connectDesktop(
  target: HTMLElement,
  runnerId: string,
  callbacks: DesktopCallbacks,
  viewOnly: boolean,
  isCancelled: () => boolean,
): Promise<RFB> {
  // Loaded on demand: the noVNC module expects a browser window at import
  // time, and several surfaces (tests, native shells) import this file
  // without one. The module loads BEFORE any socket exists: a socket
  // created first starts receiving at once (the VNC banner arrives
  // immediately), and on a cold load those first bytes would land before
  // RFB attaches its handlers and be lost. It also means a view closed
  // during the import dials nothing at all.
  const { default: RFB } = await import("@novnc/novnc");

  if (isCancelled()) throw new Error("Desktop connection cancelled.");

  // Transport follows where this page is served from. Inside a native
  // local workspace (dex-local://workspace) there is no WebSocket to build —
  // the host bridge pumps the machine's loopback VNC instead, and only for
  // the local Runner: the bridge dials this host, never a remote machine.
  // Everywhere else the desktop rides a WebSocket to the Dex server, which
  // forwards it over the Runner tunnel (remote) or dials its own loopback
  // (local).
  let socket: WebSocket | DesktopBridgeSocket;

  if (isLocalNativeWorkspace()) {
    if (runnerId !== "local") {
      throw new Error(
        "Remote Runner desktops are not available inside a local workspace. Open Dex in a browser connected to your server to use this Runner's desktop.",
      );
    }

    const factory = localDesktopSocket();

    if (!factory) {
      throw new Error(
        "This Dex app version cannot show this machine's desktop. Update the app, or open Dex in a browser workspace.",
      );
    }

    socket = factory("/api/settings/runners/local/desktop/ws");
  } else {
    const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const url = `${protocol}//${window.location.host}/api/settings/runners/${encodeURIComponent(runnerId)}/desktop/ws`;

    socket = new WebSocket(url, "binary");
  }

  // The socket and RFB attach in the same task: no message can arrive
  // between creating the socket and RFB owning its handlers.
  try {
    // SAFETY: both transports implement the socket surface RFB drives —
    // send/close plus open/message/close/error events with binary payloads.
    const client = new RFB(target, socket as WebSocket, { wsProtocols: ["binary"] });

    client.scaleViewport = true;
    client.viewOnly = viewOnly;
    client.addEventListener("connect", () => callbacks.onConnect());
    client.addEventListener("disconnect", (event) => callbacks.onDisconnect(event.detail.clean ?? false));
    client.addEventListener("securityfailure", () => callbacks.onSecurityFailure());
    client.addEventListener("credentialsrequired", (event) =>
      callbacks.onCredentialsRequired(event.detail.types ?? ["password"]),
    );

    return client;
  } catch (error) {
    socket.close();

    throw error;
  }
}

/**
 * Remote desktop for one outbound Runner. The byte stream rides the Runner's
 * existing dex-agent connection: the browser opens a WebSocket to Dex, Dex
 * forwards to the Runner's loopback VNC port, and noVNC renders it here.
 * Nothing about the desktop is proxied as a public service.
 */
export function RunnerDesktop({
  runnerId,
  runnerName,
  online,
  autoOpen = false,
  startViewOnly = true,
}: {
  runnerId: string;
  runnerName: string;
  online: boolean;
  autoOpen?: boolean;
  startViewOnly?: boolean;
}) {
  const query = useQuery({
    ...getRunnerDesktopOptions({ path: { runnerId } }),
    enabled: online,
    refetchInterval: 15000,
  });

  const status = query.data;

  if (!online && autoOpen) {
    return (
      <p className="text-sm text-muted-foreground">
        {runnerName} is offline. Reconnect it, then open its desktop again.
      </p>
    );
  }

  if (!online) return null;

  if (query.isPending) {
    return (
      <p className="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner /> Checking remote desktop…
      </p>
    );
  }

  if (query.isError || !status) {
    return <p className="text-sm text-muted-foreground">Remote desktop status unavailable.</p>;
  }

  if (!status.supported) {
    // An old agent reports unsupported with an upgrade hint; a truly
    // unsupported platform reports its own hint. Show either when present.
    return status.hint ? <p className="text-sm text-muted-foreground">{status.hint}</p> : null;
  }

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium text-foreground">Remote desktop</span>
        <span className="text-sm text-muted-foreground">{runnerDesktopSummary(status)}</span>
        {status.tailRemoteUrl ? (
          <a
            className="text-sm text-primary underline"
            href={status.tailRemoteUrl}
            target="_blank"
            rel="noreferrer"
          >
            Open in TailRemote
          </a>
        ) : null}
      </div>

      {!status.running ? (
        <p className="text-sm text-muted-foreground">{status.hint}</p>
      ) : (
        <DesktopView
          runnerId={runnerId}
          runnerName={runnerName}
          autoOpen={autoOpen}
          startViewOnly={startViewOnly}
        />
      )}
    </div>
  );
}

function DesktopView({
  runnerId,
  runnerName,
  autoOpen,
  startViewOnly = true,
}: {
  runnerId: string;
  runnerName: string;
  autoOpen: boolean;
  startViewOnly?: boolean;
}) {
  const targetRef = useRef<HTMLDivElement>(null);

  const clientRef = useRef<RFB | null>(null);

  const connectGeneration = useRef(0);

  // VNC credentials live only in memory for this view. They are never sent to
  // Dex; noVNC sends them straight to the VNC server over the tunnel.
  const credentialsRef = useRef<RFBCredentials>({});

  const [phase, setPhase] = useState<DesktopPhase>(autoOpen ? "connecting" : "idle");

  const [message, setMessage] = useState("");

  const [authTypes, setAuthTypes] = useState<string[]>(["password"]);

  const [username, setUsername] = useState("");

  const [password, setPassword] = useState("");

  const [controlling, setControlling] = useState(!startViewOnly);

  // Callbacks carry the connection generation they were built for. A stale
  // client (replaced, closed, or unmounted) must not move phase, message, or
  // control state owned by the current connection.
  const callbacks = useCallback(
    (generation: number): DesktopCallbacks => {
      const current = () => generation === connectGeneration.current;

      return {
        onConnect: () => {
          if (!current()) return;

          setPhase("connected");
          setPassword("");
        },
        onDisconnect: (clean) => {
          if (!current()) return;

          clientRef.current = null;
          credentialsRef.current = {};
          setPassword("");
          setUsername("");
          setControlling(!startViewOnly);

          if (clean) {
            setPhase("closed");
          } else {
            setPhase("failed");
            setMessage("Connection to the Runner desktop ended unexpectedly.");
          }
        },
        onSecurityFailure: () => {
          if (!current()) return;

          setPhase("failed");
          setMessage("The VNC server refused the connection (authentication or security type).");
        },
        onCredentialsRequired: (types) => {
          if (!current()) return;

          setAuthTypes(types);
          setPhase("auth");
        },
      };
    },
    [startViewOnly],
  );

  useEffect(() => {
    if (!autoOpen) return;

    const target = targetRef.current;

    if (!target) return;

    setPhase("connecting");
    setMessage("");
    setControlling(!startViewOnly);

    const generation = ++connectGeneration.current;

    let cancelled = false;

    let client: RFB | null = null;

    void connectDesktop(
      target,
      runnerId,
      callbacks(generation),
      startViewOnly,
      () => cancelled || generation !== connectGeneration.current,
    )
      .then((connected) => {
        if (cancelled || generation !== connectGeneration.current) {
          connected.disconnect();

          return;
        }

        client = connected;
        clientRef.current = connected;
      })
      .catch((error) => {
        if (cancelled || generation !== connectGeneration.current) return;

        setPhase("failed");
        setMessage(error instanceof Error ? error.message : "Desktop connection failed.");
      });

    return () => {
      cancelled = true;
      client?.disconnect();

      if (clientRef.current === client) clientRef.current = null;
    };
  }, [autoOpen, runnerId, callbacks, startViewOnly]);

  // Unmount always tears down the live connection, including one started by
  // the Open desktop button, and drops in-memory credentials. Without this,
  // leaving the page (or switching bot) leaks the stream and keeps sending
  // input to a desktop nobody is watching.
  useEffect(() => {
    const generation = connectGeneration;
    const client = clientRef;
    const credentials = credentialsRef;

    return () => {
      generation.current++;
      client.current?.disconnect();
      client.current = null;
      credentials.current = {};
    };
  }, []);

  function connectNow() {
    const target = targetRef.current;

    if (!target) return;

    clientRef.current?.disconnect();
    clientRef.current = null;

    setPhase("connecting");
    setMessage("");
    setControlling(!startViewOnly);

    const generation = ++connectGeneration.current;

    void connectDesktop(
      target,
      runnerId,
      callbacks(generation),
      startViewOnly,
      () => generation !== connectGeneration.current,
    )
      .then((connected) => {
        if (generation !== connectGeneration.current) {
          connected.disconnect();

          return;
        }

        clientRef.current = connected;
      })
      .catch((error) => {
        if (generation !== connectGeneration.current) return;

        setPhase("failed");
        setMessage(error instanceof Error ? error.message : "Desktop connection failed.");
      });
  }

  function closeNow() {
    connectGeneration.current++;
    clientRef.current?.disconnect();
    clientRef.current = null;

    credentialsRef.current = {};
    setPassword("");
    setUsername("");

    setControlling(!startViewOnly);

    setPhase("idle");
  }

  function takeControl() {
    if (clientRef.current) clientRef.current.viewOnly = false;

    setControlling(true);
  }

  function stopControl() {
    if (clientRef.current) clientRef.current.viewOnly = true;

    setControlling(false);
  }

  function submitCredentials() {
    credentialsRef.current = {
      username: username || undefined,
      password,
    };

    clientRef.current?.sendCredentials(credentialsRef.current);

    setPhase("connecting");
  }

  const open = phase !== "idle";

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        {!open ? (
          <Button size="xs" variant="outline" onClick={connectNow}>
            Open desktop
          </Button>
        ) : (
          <>
            {phase === "connected" ? (
              controlling ? (
                <Button size="xs" variant="outline" onClick={stopControl}>
                  Stop controlling
                </Button>
              ) : (
                <Button size="xs" variant="outline" onClick={takeControl}>
                  Take control
                </Button>
              )
            ) : null}
            <Button size="xs" variant="ghost" onClick={closeNow}>
              Disconnect
            </Button>
          </>
        )}
        <div role="status" aria-live="polite" className="flex items-center gap-2">
          {phase === "connecting" ? (
            <span className="flex items-center gap-2 text-sm text-muted-foreground">
              <Spinner /> Connecting to {runnerName}…
            </span>
          ) : null}
          {phase === "connected" ? (
            <span className="text-sm text-muted-foreground">
              {controlling
                ? `You control ${runnerName}. Click the desktop, then type; keys go to the Runner.`
                : `Viewing ${runnerName} (view-only). Take control to type.`}
            </span>
          ) : null}
          {phase === "failed" ? <span className="text-sm text-orange">{message}</span> : null}
          {phase === "closed" ? <span className="text-sm text-muted-foreground">Desktop closed.</span> : null}
        </div>
      </div>
      {phase === "auth" ? (
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            submitCredentials();
          }}
        >
          {authTypes.includes("username") ? (
            <Field label="Username">
              {({ id }) => (
                <Input
                  id={id}
                  autoComplete="username"
                  value={username}
                  onChange={(event) => setUsername(event.target.value)}
                />
              )}
            </Field>
          ) : null}
          <Field label="VNC password">
            {({ id }) => (
              <Input
                id={id}
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                required
              />
            )}
          </Field>
          <Button type="submit" size="xs" variant="outline" disabled={password === ""}>
            Connect with password
          </Button>
        </form>
      ) : null}
      {/* One persistent target element: noVNC appends its canvas to it, so it
          must not be remounted when visibility changes. */}
      <div
        ref={targetRef}
        role="application"
        aria-label={`Remote desktop of ${runnerName}`}
        className={open ? "w-full overflow-hidden rounded-md border border-border bg-muted" : "hidden"}
        style={{ aspectRatio: "16 / 9", maxHeight: 480 }}
      />
    </div>
  );
}

export function ChatRunnerDesktop({
  runnerId,
  runnerName,
  online,
  onClose,
}: {
  runnerId: string;
  runnerName: string;
  online: boolean;
  onClose: () => void;
}) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Wide screens keep the chat header (and its desktop toggle) visible
          beside the panel, so a second panel title bar would only repeat the
          Runner name. This bar exists for narrow fullscreen, where it covers
          the chat header and needs its own way back. */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border px-3 lg:hidden">
        <Button size="xs" variant="ghost" className="lg:hidden" onClick={onClose}>
          <ArrowLeft aria-hidden className="size-4" /> Chat
        </Button>
        <Monitor aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">{runnerName}</span>
        <Button
          size="icon"
          variant="ghost"
          aria-label="Close desktop"
          title="Close desktop"
          className="lg:hidden"
          onClick={onClose}
        >
          <X aria-hidden className="size-4" />
        </Button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto p-3">
        <RunnerDesktop runnerId={runnerId} runnerName={runnerName} online={online} autoOpen startViewOnly />
      </div>
    </div>
  );
}
