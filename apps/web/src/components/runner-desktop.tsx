import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import RFB, { type RFBCredentials } from "@novnc/novnc";
import { getRunnerDesktopOptions } from "../api/generated/@tanstack/react-query.gen";
import { runnerDesktopSummary } from "../lib/runners";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Field } from "./form";
import { Spinner } from "./feedback";

type DesktopPhase = "idle" | "connecting" | "auth" | "connected" | "failed" | "closed";

interface DesktopCallbacks {
  onConnect: () => void;
  onDisconnect: (clean: boolean) => void;
  onSecurityFailure: () => void;
  onCredentialsRequired: (types: string[]) => void;
}

function connectDesktop(target: HTMLElement, runnerId: string, callbacks: DesktopCallbacks): RFB {
  const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  const url = `${protocol}//${window.location.host}/api/settings/runners/${encodeURIComponent(runnerId)}/desktop/ws`;

  const client = new RFB(target, url, { wsProtocols: ["binary"] });

  client.scaleViewport = true;
  client.viewOnly = false;
  client.addEventListener("connect", () => callbacks.onConnect());
  client.addEventListener("disconnect", (event) => callbacks.onDisconnect(event.detail.clean ?? false));
  client.addEventListener("securityfailure", () => callbacks.onSecurityFailure());
  client.addEventListener("credentialsrequired", (event) =>
    callbacks.onCredentialsRequired(event.detail.types ?? ["password"]),
  );

  return client;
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
}: {
  runnerId: string;
  runnerName: string;
  online: boolean;
  autoOpen?: boolean;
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
        <DesktopView runnerId={runnerId} runnerName={runnerName} autoOpen={autoOpen} />
      )}
    </div>
  );
}

function DesktopView({
  runnerId,
  runnerName,
  autoOpen,
}: {
  runnerId: string;
  runnerName: string;
  autoOpen: boolean;
}) {
  const targetRef = useRef<HTMLDivElement>(null);

  const clientRef = useRef<RFB | null>(null);

  // VNC credentials live only in memory for this view. They are never sent to
  // Dex; noVNC sends them straight to the VNC server over the tunnel.
  const credentialsRef = useRef<RFBCredentials>({});

  const [phase, setPhase] = useState<DesktopPhase>(autoOpen ? "connecting" : "idle");

  const [message, setMessage] = useState("");

  const [authTypes, setAuthTypes] = useState<string[]>(["password"]);

  const [username, setUsername] = useState("");

  const [password, setPassword] = useState("");

  const callbacks = useCallback((): DesktopCallbacks => {
    return {
      onConnect: () => {
        setPhase("connected");
        setPassword("");
      },
      onDisconnect: (clean) => {
        clientRef.current = null;

        if (clean) {
          setPhase("closed");
        } else {
          setPhase("failed");
          setMessage("Connection to the Runner desktop ended unexpectedly.");
        }
      },
      onSecurityFailure: () => {
        setPhase("failed");
        setMessage("The VNC server refused the connection (authentication or security type).");
      },
      onCredentialsRequired: (types) => {
        setAuthTypes(types);
        setPhase("auth");
      },
    };
  }, []);

  useEffect(() => {
    if (!autoOpen) return;

    const target = targetRef.current;

    if (!target) return;

    setPhase("connecting");
    setMessage("");

    const client = connectDesktop(target, runnerId, callbacks());

    clientRef.current = client;

    return () => {
      client.disconnect();
      clientRef.current = null;
    };
  }, [autoOpen, runnerId, callbacks]);

  function connectNow() {
    const target = targetRef.current;

    if (!target) return;

    clientRef.current?.disconnect();
    clientRef.current = null;

    setPhase("connecting");
    setMessage("");

    const client = connectDesktop(target, runnerId, callbacks());

    clientRef.current = client;
  }

  function closeNow() {
    clientRef.current?.disconnect();
    clientRef.current = null;

    credentialsRef.current = {};

    setPhase("idle");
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
          <Button size="xs" variant="outline" onClick={closeNow}>
            Close desktop
          </Button>
        )}
        <div role="status" aria-live="polite" className="flex items-center gap-2">
          {phase === "connecting" ? (
            <span className="flex items-center gap-2 text-sm text-muted-foreground">
              <Spinner /> Connecting to {runnerName}…
            </span>
          ) : null}
          {phase === "connected" ? (
            <span className="text-sm text-muted-foreground">
              Connected — you have control of {runnerName}. Click the desktop, then type; keys go to the
              Runner.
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
        className={open ? "w-full overflow-hidden rounded-md border border-border bg-black" : "hidden"}
        style={{ aspectRatio: "16 / 9", maxHeight: 480 }}
      />
    </div>
  );
}
