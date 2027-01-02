import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight } from "lucide-react";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { BotContext, useBotSettings } from "../lib/bot-scope";
import { useChangeStream } from "../lib/change-stream";
import { hasOpenOverlay, isPlainKey } from "../lib/keyboard";
import { beginChatVisit } from "../lib/input-focus";
import {
  isNativeThinShell,
  listenToThinShell,
  postNativeHost,
  QuickAskHandoffContext,
  type QuickAskHandoff,
  useQuickAskVisible,
} from "../lib/native-host";
import { MainTimeline } from "./session";
import { useSystemTheme } from "../components/theme";
import { Failure, Loading } from "../components/feedback";
import { Button } from "../components/ui/button";
import { fieldClass } from "../components/ui/input";
import { cn } from "../lib/utils";

function QuickAskBody({ botId, visible }: { botId: string; visible: boolean }) {
  const settings = useBotSettings(botId);

  if (settings.isPending) return <Loading className="p-4" />;

  if (settings.isError)
    return (
      <div className="p-4">
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      </div>
    );

  return <MainTimeline settings={settings.data} visible={visible} mode="quick-ask" />;
}

function handoffInternalHref(
  rawHref: string,
  handoff: Omit<QuickAskHandoff, "openHref">,
  activeBotId: string,
): boolean {
  let url: URL;

  try {
    url = new URL(rawHref, window.location.href);
  } catch {
    return false;
  }

  // Compare protocol/host because WebKit reports origin === "null" on dex-local://workspace.
  if (url.protocol !== window.location.protocol || url.host !== window.location.host) return false;

  if (url.pathname.startsWith("/api/") || url.pathname.startsWith("/mcp/")) return false;

  const taskMatch = url.pathname.match(/^\/board\/(T-[1-9]\d*)$/);

  if (taskMatch) {
    handoff.openTask(taskMatch[1]!);

    return true;
  }

  const sessionMatch = url.pathname.match(/^\/b\/([\w-]+)\/s\/([1-9]\d*)$/);

  if (sessionMatch) {
    handoff.openSession(sessionMatch[1]!, Number(sessionMatch[2]));

    return true;
  }

  const botSettingsMatch = url.pathname.match(/^\/b\/([\w-]+)\/bot$/);

  if (botSettingsMatch) {
    handoff.openBotSettings(botSettingsMatch[1]!, url.hash === "#channels" ? "channels" : undefined);

    return true;
  }

  const botMatch = url.pathname.match(/^\/b\/([\w-]+)$/);

  if (botMatch) {
    handoff.openBot(botMatch[1]!);

    return true;
  }

  if (url.pathname === "/sessions") {
    const requestedBot = url.searchParams.get("bot");

    handoff.openSessions(requestedBot && /^[\w-]+$/.test(requestedBot) ? requestedBot : activeBotId);

    return true;
  }

  if (url.pathname === "/settings/providers") {
    handoff.openProviders();

    return true;
  }

  if (url.pathname === "/settings/runners") {
    handoff.openRunners();

    return true;
  }

  if (url.pathname === "/artifacts") {
    const artifactId = url.searchParams.get("artifact");
    const versionRaw = url.searchParams.get("version");
    const version = versionRaw && /^[1-9]\d*$/.test(versionRaw) ? Number(versionRaw) : undefined;

    if (artifactId) {
      handoff.openArtifact(artifactId, version);

      return true;
    }
  }

  if (url.pathname === "/board") {
    handoff.openBoard();

    return true;
  }

  // Fallback keeps any other workspace link out of the floating panel.
  handoff.openBot(activeBotId);

  return true;
}

/**
 * Floating Mac Quick Ask panel reusing the shared MainTimeline, composer,
 * draft state, and live streams while delegating full navigation to Main.
 */
export function QuickAskPage() {
  const thinShell = isNativeThinShell();
  const visible = useQuickAskVisible();
  useSystemTheme(thinShell);
  useChangeStream(visible);

  useLayoutEffect(() => {
    if (visible) beginChatVisit();
  }, [visible]);

  const bots = useQuery(listBotsOptions());

  const availableBots = useMemo(
    () => (bots.data?.bots ?? []).filter((bot) => bot.id && !bot.settingsReadOnly),
    [bots.data?.bots],
  );

  const [selectedBot, setSelectedBot] = useState(() => {
    const requested = new URLSearchParams(window.location.search).get("bot");

    return requested && /^[\w-]+$/.test(requested) ? requested : "default";
  });

  const activeBotId = availableBots.some((bot) => bot.id === selectedBot)
    ? selectedBot
    : (availableBots[0]?.id ?? "default");

  const activeBotRef = useRef(activeBotId);

  useEffect(() => {
    activeBotRef.current = activeBotId;
  }, [activeBotId]);

  const handoff = useMemo<QuickAskHandoff>(() => {
    const base: Omit<QuickAskHandoff, "openHref"> = {
      openBot: (botId) => postNativeHost({ op: "openMain", kind: "bot", botId }),
      openSession: (botId, sessionId, draft) =>
        postNativeHost({ op: "openMain", kind: "session", botId, sessionId, draft }),
      openTask: (taskKey) => postNativeHost({ op: "openMain", kind: "task", taskKey }),
      openArtifact: (artifactId, version) =>
        postNativeHost({ op: "openMain", kind: "artifact", artifactId, version }),
      openBoard: () => postNativeHost({ op: "openMain", kind: "board" }),
      openProviders: () => postNativeHost({ op: "openMain", kind: "providers" }),
      openRunners: () => postNativeHost({ op: "openMain", kind: "runners" }),
      openBotSettings: (botId, section) =>
        postNativeHost({ op: "openMain", kind: "bot-settings", botId, section }),
      openSessions: (botId) => postNativeHost({ op: "openMain", kind: "sessions", botId }),
    };

    return {
      ...base,
      openHref: (rawHref) => handoffInternalHref(rawHref, base, activeBotRef.current),
    };
  }, []);

  useEffect(() => {
    if (!thinShell) return;

    return listenToThinShell(
      (href) => {
        if (!handoffInternalHref(href, handoff, activeBotRef.current)) handoff.openBoard();
      },
      { surface: "quick-ask" },
    );
  }, [thinShell, handoff]);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.repeat || !isPlainKey(event) || hasOpenOverlay()) return;

      event.preventDefault();
      postNativeHost({ op: "hideQuickAsk" });
    }

    window.addEventListener("keydown", onKeyDown);

    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // Intercept same-origin anchor clicks inside Quick Ask before Router handlers run
  // so the floating panel never navigates into FullShell.
  useEffect(() => {
    function onClick(event: MouseEvent) {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

      if (!(event.target instanceof Element)) return;

      const anchor = event.target.closest("a[href]");

      if (!(anchor instanceof HTMLAnchorElement)) return;

      const raw = anchor.getAttribute("href");

      if (!raw || raw.startsWith("//")) return;

      const sameOriginPrefix = `${window.location.protocol}//${window.location.host}`;

      if (!raw.startsWith("/") && !raw.startsWith(sameOriginPrefix)) return;

      if (handoffInternalHref(raw, handoff, activeBotRef.current)) {
        event.preventDefault();
        event.stopPropagation();
      }
    }

    document.addEventListener("click", onClick, true);

    return () => document.removeEventListener("click", onClick, true);
  }, [handoff]);

  return (
    <QuickAskHandoffContext.Provider value={handoff}>
      <div className="flex h-dvh min-h-0 flex-col bg-popover text-popover-foreground">
        <header className="flex h-12 shrink-0 items-center gap-2 border-b border-border px-3">
          <span className="shrink-0 font-display text-sm font-semibold text-foreground">Quick Ask</span>
          <select
            aria-label="Choose Bot"
            className={cn(fieldClass, "h-8 min-w-0 max-w-44 rounded-dex-field px-2 text-xs")}
            value={activeBotId}
            onChange={(event) => setSelectedBot(event.target.value)}
          >
            {availableBots.length === 0 ? (
              <option value="default">Dex</option>
            ) : (
              availableBots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {bot.name}
                </option>
              ))
            )}
          </select>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="ml-auto shrink-0 gap-1 px-2 text-xs"
            onClick={() => handoff.openBot(activeBotId)}
          >
            Open in Dex
            <ArrowUpRight className="size-3.5" aria-hidden />
          </Button>
        </header>
        <main className="flex min-h-0 flex-1 flex-col">
          <BotContext.Provider key={activeBotId} value={activeBotId}>
            <QuickAskBody botId={activeBotId} visible={visible} />
          </BotContext.Provider>
        </main>
      </div>
    </QuickAskHandoffContext.Provider>
  );
}
