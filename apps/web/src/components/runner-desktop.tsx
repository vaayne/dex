import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowLeftRight,
  ChevronDown,
  ExternalLink,
  GripVertical,
  Maximize2,
  MessageSquare,
  Minimize2,
  PanelRight,
  RefreshCw,
  X,
} from "lucide-react";
import { getRunnerDesktopOptions } from "../api/generated/@tanstack/react-query.gen";
import { Button } from "./ui/button";
import { Spinner } from "./feedback";
import {
  desktopAddressKey,
  desktopAddressLabel,
  desktopAddressRequirement,
  desktopAddressSummary,
  desktopStorageKey,
  isValidDesktopAddress,
  selectDesktopAddress,
  type DesktopAddressChoice,
} from "../lib/runner-desktop";
import { useLayoutMode } from "../lib/layout";
import {
  isNativeWorkspace,
  useHostFeatures,
  isSameDeviceDesktop,
  postNativeHost,
  supportsNativeTailRemoteRecall,
  useNativeBackOverlay,
  useNativeTailRemoteRecall,
} from "../lib/native-host";
import "./runner-desktop.css";

/**
 * Chat integration: BotLayout owns the desktop panel state and the
 * toggle in the Chat header. The composer never
 * hosts this entry.
 */
type Props = { runnerId: string; runnerName: string; online: boolean; autoOpen?: boolean };

function Viewer({ url, recall = false }: { url: string; recall?: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const measureRef = useRef<((showRecall?: boolean) => void) | null>(null);
  const readRecall = useEffectEvent(() => recall);

  useLayoutEffect(() => {
    const node = ref.current!;
    let first = true;
    let frame = 0;

    function measure(showRecall = readRecall()) {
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
        recall: showRecall || undefined,
      });
      first = false;
    }

    function update() {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => measure());
    }

    measureRef.current = measure;
    const observer = new ResizeObserver(update);
    observer.observe(node);
    observer.observe(document.documentElement);
    window.addEventListener("resize", update);
    window.addEventListener("dex-native-geometry", update);
    document.addEventListener("visibilitychange", update);
    measure();

    return () => {
      measureRef.current = null;
      observer.disconnect();
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", update);
      window.removeEventListener("dex-native-geometry", update);
      document.removeEventListener("visibilitychange", update);
      postNativeHost({ op: "tailRemote" });
    };
  }, [url]);

  useLayoutEffect(() => {
    measureRef.current?.(recall);
  }, [recall]);

  return (
    <div
      ref={ref}
      data-slot="runner-desktop-viewer"
      className="desktop-viewer flex min-h-0 flex-1 items-center justify-center bg-muted text-sm text-muted-foreground"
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
  onBoard,
}: Props & { onClose?: () => void; onBoard?: () => void }) {
  const [manualOpen, setManualOpen] = useState(false);
  const [dismissed, setDismissed] = useState<string | undefined>(undefined);
  const [full, setFull] = useState(false);
  const [immersive, setImmersive] = useState(false);
  const [switcherOpen, setSwitcherOpen] = useState(false);
  const startY = useRef(0);
  const [sheet, setSheet] = useState(false);
  const [generation, reload] = useState(0);
  const native = isNativeWorkspace();
  const { sameDeviceDesktop, directDesktopExternal } = useHostFeatures();
  const same = sameDeviceDesktop && runnerId === "local";

  // Mobile layout (< 64rem) opens the Viewer full-screen with a chat peek;
  // desktop layout (>= 64rem) docks the Viewer in the split second column.
  const narrow = useLayoutMode() === "mobile";
  const [prevNarrow, setPrevNarrow] = useState(narrow);

  if (prevNarrow !== narrow) {
    setPrevNarrow(narrow);

    if (!narrow) {
      setSheet(false);
      setImmersive(false);
    }
  }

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
    setDismissed(undefined);
    setSwitcherOpen(false);

    try {
      localStorage.setItem(desktopStorageKey(runnerId), key);
    } catch {
      // Private browsing may refuse storage; the choice still applies now.
    }

    if (failed) void query.refetch();
  };

  // Opening the desktop entry goes straight to the official Viewer: native
  // workspaces embed it, browsers open it in a new tab (the Viewer sends
  // X-Frame-Options: DENY, so it cannot be iframed). The button below stays
  // as the fallback when a browser blocks the automatic tab. Native
  // activation is derived state; closing remembers the attempted address so
  // the same entry does not reopen itself.
  const entryOpened = Boolean(onClose) || Boolean(autoOpen);
  const fetching = query.isFetching;
  const failed = query.isError || query.isRefetchError;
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
    setImmersive(false);
    setSwitcherOpen(false);
    setSheet(false);
    onClose?.();
  };

  useNativeBackOverlay(!!onClose || active, () => {
    if (switcherOpen) setSwitcherOpen(false);
    else if (sheet) setSheet(false);
    else if (immersive) setImmersive(false);
    else if (full) setFull(false);
    else close();
  });
  const layout = !onClose ? "full" : narrow ? (sheet ? "sheet" : "full") : full ? "full" : "split";
  const viewerActive = Boolean(active && online && !sameDevice && !failed && selected && !external);
  const hasMultipleAddresses = validAddresses.length > 1;
  const canImmersive = narrow && viewerActive;
  const hideToolbar = canImmersive && immersive && !sheet;
  const nativeRecall = supportsNativeTailRemoteRecall();
  const showWebRecallBar = hideToolbar && !nativeRecall;
  const showSwitcher = hasMultipleAddresses && switcherOpen && !hideToolbar;
  const framed = active || Boolean(onClose);

  useNativeTailRemoteRecall(canImmersive, () => setImmersive(false));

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
  ) : failed ? (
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

  const addressSwitcher = (
    <div className="desktop-switcher" role="region" aria-label="Switch connection">
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="Desktop address">
        {validAddresses.map((address) => {
          const key = desktopAddressKey(address);
          const isCurrent = Boolean(selected && desktopAddressKey(selected) === key);

          return (
            <Button
              key={key}
              type="button"
              size="xs"
              variant={isCurrent ? "default" : "outline"}
              aria-pressed={isCurrent}
              onClick={() => chooseAddress(address)}
            >
              {desktopAddressLabel(address)}
            </Button>
          );
        })}
      </div>
      {selected && <p className="text-xs text-muted-foreground">{desktopAddressRequirement(selected)}</p>}
    </div>
  );

  const content =
    viewerActive && selected ? (
      <Viewer key={`${generation}:${selected.url}`} url={selected.url} recall={hideToolbar && nativeRecall} />
    ) : active && online && !sameDevice && !failed && selected && external ? (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 p-4 text-center text-sm text-muted-foreground">
        <p>Opening the Direct address in your browser…</p>
        <p>{desktopAddressSummary(selected)}</p>
        <p>{desktopAddressRequirement(selected)}</p>
      </div>
    ) : (
      <div className="flex flex-col items-start gap-3 overflow-auto p-4 text-sm">
        {!framed && hasMultipleAddresses && (
          <div className="flex w-full flex-col gap-2">
            <div className="flex flex-wrap items-center gap-2">
              {selected && (
                <span className="text-xs text-muted-foreground">{desktopAddressSummary(selected)}</span>
              )}
              <Button
                type="button"
                variant={switcherOpen ? "secondary" : "outline"}
                size="xs"
                aria-expanded={switcherOpen}
                onClick={() => setSwitcherOpen((open) => !open)}
              >
                <ArrowLeftRight />
                Switch connection
              </Button>
            </div>
            {switcherOpen && addressSwitcher}
          </div>
        )}
        {framed && selected && (
          <p className="text-xs text-muted-foreground">Connection: {desktopAddressSummary(selected)}</p>
        )}
        {body}
        {!sameDevice && online && !query.isFetching && (
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
            Check again
          </Button>
        )}
      </div>
    );

  if (!framed) return content;

  return (
    <section className="desktop-view" data-layout={layout} data-narrow={narrow} data-immersive={hideToolbar}>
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
      {hideToolbar ? (
        showWebRecallBar ? (
          <div className="desktop-recall-bar">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="desktop-recall-button"
              aria-label="Show desktop controls"
              title="Show desktop controls"
              onClick={() => setImmersive(false)}
            >
              <ChevronDown className="desktop-recall-icon" aria-hidden="true" />
              <span className="desktop-recall-label">Controls</span>
            </Button>
          </div>
        ) : null
      ) : (
        <div className="desktop-tools">
          <strong className="min-w-0 flex-1 truncate text-sm">{runnerName}</strong>
          {hasMultipleAddresses && (
            <Button
              type="button"
              variant={switcherOpen ? "secondary" : "ghost"}
              size={narrow ? "icon" : "xs"}
              className="desktop-switch-button"
              title="Switch connection"
              aria-label="Switch connection"
              aria-expanded={switcherOpen}
              onClick={() => setSwitcherOpen((open) => !open)}
            >
              <ArrowLeftRight />
              {!narrow && <span className="desktop-switch-label">Switch connection</span>}
            </Button>
          )}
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
                onClick={() => {
                  setImmersive(false);
                  setSheet(!sheet);
                }}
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
          {onBoard && layout === "full" ? (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="size-11"
              aria-label="Open Board"
              title="Open Board"
              onClick={onBoard}
            >
              <PanelRight aria-hidden />
            </Button>
          ) : null}
          {canImmersive && (
            <Button
              variant="ghost"
              size="icon"
              title="Full screen"
              aria-label="Full screen"
              onClick={() => {
                setSwitcherOpen(false);
                setSheet(false);
                setImmersive(true);
              }}
            >
              <Maximize2 />
            </Button>
          )}
          <Button
            variant="ghost"
            size="icon"
            title="Close desktop"
            aria-label="Close desktop"
            onClick={close}
          >
            <X />
          </Button>
        </div>
      )}
      {showSwitcher && addressSwitcher}
      {content}
    </section>
  );
}

export const ChatRunnerDesktop = RunnerDesktop;
