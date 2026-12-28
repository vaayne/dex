import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Maximize2, Minimize2, MessageSquare, RefreshCw, X, GripVertical, ExternalLink } from "lucide-react";
import { getRunnerDesktopOptions } from "../api/generated/@tanstack/react-query.gen";
import { Button } from "./ui/button";
import { Spinner } from "./feedback";
import {
  desktopAddressKey,
  desktopAddressLabel,
  desktopAddressRequirement,
  desktopStorageKey,
  isValidDesktopAddress,
  selectDesktopAddress,
  type DesktopAddressChoice,
} from "../lib/runner-desktop";
import {
  isNativeWorkspace,
  useHostFeatures,
  isSameDeviceDesktop,
  postNativeHost,
  useNativeBackOverlay,
} from "../lib/native-host";
import "./runner-desktop.css";

/**
 * Chat integration: BotLayout owns the desktop panel state and the
 * toggle in the Chat header. The composer never
 * hosts this entry.
 */
type Props = { runnerId: string; runnerName: string; online: boolean; autoOpen?: boolean };

function Viewer({ url }: { url: string }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const node = ref.current!;
    let first = true;
    let frame = 0;

    function measure() {
      const r = node.getBoundingClientRect();

      const w = window.innerWidth,
        h = window.innerHeight;

      if (!r.width || !r.height || !w || !h || document.hidden) {
        postNativeHost({ op: "tailRemote" });
        first = true;

        return;
      }

      postNativeHost({
        op: "tailRemote",
        url: first ? url : undefined,
        x: r.left / w,
        y: r.top / h,
        width: r.width / w,
        height: r.height / h,
      });
      first = false;
    }

    function update() {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(measure);
    }

    const observer = new ResizeObserver(update);
    observer.observe(node);
    observer.observe(document.documentElement);
    window.addEventListener("resize", update);
    document.addEventListener("visibilitychange", update);
    measure();

    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", update);
      document.removeEventListener("visibilitychange", update);
      postNativeHost({ op: "tailRemote" });
    };
  }, [url]);

  return (
    <div
      ref={ref}
      className="flex min-h-0 flex-1 items-center justify-center bg-muted text-sm text-muted-foreground"
    >
      Connecting to TailRemote…
    </div>
  );
}

export function RunnerDesktop({
  runnerId,
  runnerName,
  online,
  autoOpen,
  onClose,
}: Props & { onClose?: () => void }) {
  const [manualOpen, setManualOpen] = useState(false);
  const [dismissed, setDismissed] = useState<string | undefined>(undefined);
  const [full, setFull] = useState(false);
  const startY = useRef(0);
  const [sheet, setSheet] = useState(false);
  const [generation, reload] = useState(0);
  const native = isNativeWorkspace();
  const { sameDeviceDesktop, directDesktopExternal } = useHostFeatures();
  const same = sameDeviceDesktop && runnerId === "local";

  // Narrow native screens open the Viewer full-screen with a chat peek;
  // wider ones (including Android tablets) join the split second column.
  // The distinction is viewport size, never the host platform.
  const narrow = native && Math.min(screen.width, screen.height) < 700;

  const query = useQuery({
    ...getRunnerDesktopOptions({ path: { runnerId } }),
    enabled: online && !same && !manualOpen,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnMount: "always",
  });

  // A native macOS workspace on the Runner machine itself (for example a
  // remote workspace on the Mac running dex-agent) is also same-device:
  // the agent reports its hostname, so Dex can say so before opening a
  // Viewer the official Host would refuse.
  const sameDevice = same || isSameDeviceDesktop(undefined, query.data?.hostname);

  const reported: DesktopAddressChoice[] = query.data?.addresses?.length
    ? query.data.addresses
    : query.data?.tailRemoteUrl
      ? [{ kind: "tailscale", url: query.data.tailRemoteUrl }]
      : [];

  const validAddresses = reported
    .filter(isValidDesktopAddress)
    .filter(
      (address, index, valid) =>
        valid.findIndex((candidate) => desktopAddressKey(candidate) === desktopAddressKey(address)) === index,
    );

  // The remembered route is a kind+host key only; a Direct token is never
  // persisted or shown.
  const [choiceKey, setChoiceKey] = useState<string | undefined>(() => {
    try {
      return localStorage.getItem(desktopStorageKey(runnerId)) ?? undefined;
    } catch {
      return undefined;
    }
  });

  const selected = selectDesktopAddress(validAddresses, choiceKey);

  const chooseAddress = (address: DesktopAddressChoice) => {
    const key = desktopAddressKey(address);
    setChoiceKey(key);

    try {
      localStorage.setItem(desktopStorageKey(runnerId), key);
    } catch {
      // Private browsing may refuse storage; the choice still applies now.
    }
  };

  // Opening the desktop entry goes straight to the official Viewer: native
  // workspaces embed it, browsers open it in a new tab (the Viewer sends
  // X-Frame-Options: DENY, so it cannot be iframed). The button below stays
  // as the fallback when a browser blocks the automatic tab. Native
  // activation is derived state; closing remembers the attempted address so
  // the same entry does not reopen itself.
  const entryOpened = Boolean(onClose) || Boolean(autoOpen);
  const fetching = query.isFetching;
  const failed = query.isError;
  const attempt = selected ? `${runnerId}|${selected.kind}|${selected.url}` : undefined;

  const autoActive = Boolean(
    entryOpened &&
    native &&
    online &&
    !sameDevice &&
    !fetching &&
    !failed &&
    selected &&
    dismissed !== attempt,
  );

  const active = manualOpen || autoActive;
  const autoOpened = useRef<string | undefined>(undefined);

  const openBrowserViewer = useEffectEvent(() => {
    if (
      native ||
      !entryOpened ||
      !online ||
      sameDevice ||
      fetching ||
      failed ||
      !selected ||
      !attempt ||
      dismissed === attempt
    )
      return;

    if (autoOpened.current === attempt) return;
    autoOpened.current = attempt;

    // No noopener/noreferrer feature: either makes window.open return null
    // even when the tab did open. Sever the opener reference explicitly.
    const opened = window.open(selected.url, "_blank");

    if (opened) {
      try {
        opened.opener = null;
      } catch {
        // Severing is best-effort on a cross-origin popup; closing is not.
      }

      onClose?.();
    }
  });

  useEffect(() => {
    if (selected) openBrowserViewer();
  }, [selected]);

  // Android grants no app-wide cleartext allowance for LAN Direct pages,
  // so a validated Direct address opens in the system browser exactly once
  // per address instead of embedding a WebView the platform would refuse.
  const external = native && directDesktopExternal && selected?.kind === "direct";
  const externalUrl = external && active ? selected?.url : undefined;
  const postedExternal = useRef<string | undefined>(undefined);

  useEffect(() => {
    if (!externalUrl || postedExternal.current === externalUrl) return;
    postedExternal.current = externalUrl;
    postNativeHost({ op: "tailRemoteExternal", url: externalUrl });
  }, [externalUrl]);

  const close = () => {
    setManualOpen(false);
    setDismissed(attempt);
    setFull(false);
    setSheet(false);
    onClose?.();
  };

  useNativeBackOverlay(!!onClose || active, () => {
    if (sheet) setSheet(false);
    else if (full) setFull(false);
    else close();
  });
  const layout = !onClose ? "full" : narrow ? (sheet ? "sheet" : "full") : full ? "full" : "split";

  const body = !online ? (
    <p>{runnerName} is offline. Reconnect the Runner and try again.</p>
  ) : sameDevice ? (
    <p>
      TailRemote cannot show this device’s own desktop, so Dex did not open the Viewer. Open Dex on another
      device — a phone, tablet, or computer on the same tailnet or LAN — to view {runnerName}.
    </p>
  ) : query.isFetching ? (
    <span className="flex gap-2">
      <Spinner />
      Checking {runnerName}…
    </span>
  ) : query.isError ? (
    <p>Unable to reach {runnerName}.</p>
  ) : selected ? (
    <>
      <Button
        onClick={() => {
          if (native) setManualOpen(true);
          else window.open(selected.url, "_blank", "noopener,noreferrer");
        }}
      >
        {!native && <ExternalLink />}Open TailRemote Viewer
      </Button>
      <p className="text-muted-foreground">{desktopAddressRequirement(selected)}</p>
    </>
  ) : (
    <>
      <p>
        Start TailRemote on {runnerName} and check <code>tailremote status</code>. For Tailnet, enable
        Tailscale HTTPS on the Runner and join the same tailnet on this device. For Direct, enable Direct
        Network on the Runner and connect this device to its LAN or VPN.
      </p>
      <a
        className="underline"
        href="https://github.com/LewisOrton/tailremote#readme"
        target="_blank"
        rel="noreferrer"
      >
        TailRemote setup guide
      </a>
      <p>
        On Linux, run the TailRemote user service as the logged-in Wayland desktop user. Grant screen and
        input access if prompted. X11 is unsupported.
      </p>
      <a
        className="underline"
        href="https://github.com/LewisOrton/tailremote/tree/v2.5.1/linux#install"
        target="_blank"
        rel="noreferrer"
      >
        Linux setup guide
      </a>
    </>
  );

  if (!onClose && !active && !autoOpen && !online) return null;

  const selector = validAddresses.length > 1 && (
    <div className="flex flex-wrap gap-1.5" role="group" aria-label="Desktop address">
      {validAddresses.map((address) => {
        const key = desktopAddressKey(address);

        return (
          <Button
            key={key}
            type="button"
            size="xs"
            variant={selected && desktopAddressKey(selected) === key ? "default" : "outline"}
            aria-pressed={Boolean(selected && desktopAddressKey(selected) === key)}
            onClick={() => chooseAddress(address)}
          >
            {desktopAddressLabel(address)}
          </Button>
        );
      })}
    </div>
  );

  const content =
    active && online && !sameDevice && !query.isError && selected ? (
      external ? (
        <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 p-4 text-center text-sm text-muted-foreground">
          {selector}
          <p>Opening the Direct address in your browser…</p>
          <p>{desktopAddressRequirement(selected)}</p>
        </div>
      ) : (
        <>
          {selector}
          <Viewer key={`${generation}:${selected.url}`} url={selected.url} />
        </>
      )
    ) : (
      <div className="flex flex-col items-start gap-3 overflow-auto p-4 text-sm">
        {selector}
        {body}
        {!sameDevice && online && !query.isFetching && (
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
            Check again
          </Button>
        )}
      </div>
    );

  if (!active && !onClose) return content;

  return (
    <section className="desktop-view" data-layout={layout} data-narrow={narrow}>
      {layout === "split" && (
        <div
          className="desktop-grip"
          role="separator"
          aria-label="Resize desktop"
          onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
          onPointerMove={(e) => {
            if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
            const host = e.currentTarget.closest<HTMLElement>(".desktop-host")!;
            const r = host.getBoundingClientRect();
            const row = getComputedStyle(host).flexDirection === "row";
            const share = row ? (r.right - e.clientX) / r.width : (e.clientY - r.top) / r.height;
            host.style.setProperty("--desktop-share", Math.min(0.75, Math.max(0.32, share)) * 100 + "%");
          }}
        >
          <GripVertical size={14} />
        </div>
      )}
      {layout === "sheet" && (
        <button
          className="chat-handle"
          aria-label="Collapse chat"
          onPointerDown={(e) => {
            startY.current = e.clientY;
            e.currentTarget.setPointerCapture(e.pointerId);
          }}
          onPointerUp={(e) => {
            if (e.clientY - startY.current > 24) setSheet(false);
          }}
          onClick={() => setSheet(false)}
        >
          <span />
        </button>
      )}
      <div className="desktop-tools">
        <strong className="min-w-0 flex-1 truncate text-sm">{runnerName}</strong>
        {!native && selected && (
          <Button
            variant="ghost"
            size="icon"
            title="Open in new window"
            aria-label="Open in new window"
            onClick={() => window.open(selected.url, "_blank", "noopener,noreferrer")}
          >
            <ExternalLink />
          </Button>
        )}
        {active && (
          <Button
            variant="ghost"
            size="icon"
            title="Reconnect"
            aria-label="Reconnect"
            onClick={async () => {
              await query.refetch();
              reload((i) => i + 1);
            }}
          >
            <RefreshCw />
          </Button>
        )}
        {onClose &&
          (narrow ? (
            <Button
              variant="ghost"
              size="icon"
              title="Chat"
              aria-label="Chat"
              aria-pressed={sheet}
              onClick={() => setSheet(!sheet)}
            >
              <MessageSquare />
            </Button>
          ) : (
            <Button
              variant="ghost"
              size="icon"
              title="Toggle full screen"
              aria-label="Toggle full screen"
              onClick={() => setFull(!full)}
            >
              {full ? <Minimize2 /> : <Maximize2 />}
            </Button>
          ))}
        <Button variant="ghost" size="icon" title="Close desktop" aria-label="Close desktop" onClick={close}>
          <X />
        </Button>
      </div>
      {content}
    </section>
  );
}

export const ChatRunnerDesktop = RunnerDesktop;
