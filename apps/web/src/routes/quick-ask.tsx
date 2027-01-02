import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight } from "lucide-react";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { BotContext, useBotSettings } from "../lib/bot-scope";
import { useChangeStream } from "../lib/change-stream";
import { hasOpenOverlay, isPlainKey } from "../lib/keyboard";
import { isNativeThinShell, listenToThinShell, postNativeHost, useQuickAskVisible } from "../lib/native-host";
import { MainTimeline, QuickAskHandoffContext, type QuickAskHandoff } from "./session";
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

/**
 * Floating Mac Quick Ask panel reusing the shared MainTimeline, composer,
 * draft state, and live streams while delegating full navigation to Main.
 */
export function QuickAskPage() {
  const thinShell = isNativeThinShell();
  const visible = useQuickAskVisible();
  useSystemTheme(thinShell);
  useChangeStream(visible);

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

  const handoff = useMemo<QuickAskHandoff>(
    () => ({
      openBot: (botId) => postNativeHost({ op: "openMain", kind: "bot", botId }),
      openSession: (botId, sessionId, draft) =>
        postNativeHost({ op: "openMain", kind: "session", botId, sessionId, draft }),
      openTask: (taskKey) => postNativeHost({ op: "openMain", kind: "task", taskKey }),
      openArtifact: (artifactId, version) =>
        postNativeHost({ op: "openMain", kind: "artifact", artifactId, version }),
      openBoard: () => postNativeHost({ op: "openMain", kind: "board" }),
    }),
    [],
  );

  useEffect(() => {
    if (!thinShell) return;

    return listenToThinShell(
      (href) => {
        const taskMatch = href.match(/^\/board\/(T-[1-9]\d*)$/);

        if (taskMatch) {
          handoff.openTask(taskMatch[1]!);

          return;
        }

        const sessionMatch = href.match(/^\/b\/([\w-]+)\/s\/([1-9]\d*)$/);

        if (sessionMatch) {
          handoff.openSession(sessionMatch[1]!, Number(sessionMatch[2]));

          return;
        }

        const botMatch = href.match(/^\/b\/([\w-]+)$/);

        if (botMatch) {
          handoff.openBot(botMatch[1]!);

          return;
        }

        handoff.openBoard();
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

  // Intercept same-origin anchor clicks inside transcript markdown so the panel
  // never navigates into FullShell.
  useEffect(() => {
    function onClick(event: MouseEvent) {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

      if (!(event.target instanceof Element)) return;

      const anchor = event.target.closest("a[href]");

      if (!(anchor instanceof HTMLAnchorElement)) return;

      const raw = anchor.getAttribute("href");

      if (!raw || !raw.startsWith("/")) return;

      const url = new URL(raw, window.location.origin);

      if (url.origin !== window.location.origin) return;

      const taskMatch = url.pathname.match(/^\/board\/(T-[1-9]\d*)$/);

      if (taskMatch) {
        event.preventDefault();
        handoff.openTask(taskMatch[1]!);

        return;
      }

      const sessionMatch = url.pathname.match(/^\/b\/([\w-]+)\/s\/([1-9]\d*)$/);

      if (sessionMatch) {
        event.preventDefault();
        handoff.openSession(sessionMatch[1]!, Number(sessionMatch[2]));

        return;
      }

      const botMatch = url.pathname.match(/^\/b\/([\w-]+)$/);

      if (botMatch) {
        event.preventDefault();
        handoff.openBot(botMatch[1]!);

        return;
      }

      if (url.pathname === "/artifacts") {
        const artifactId = url.searchParams.get("artifact");
        const versionRaw = url.searchParams.get("version");
        const version = versionRaw && /^[1-9]\d*$/.test(versionRaw) ? Number(versionRaw) : undefined;

        if (artifactId) {
          event.preventDefault();
          handoff.openArtifact(artifactId, version);
        }

        return;
      }

      if (url.pathname === "/board") {
        event.preventDefault();
        handoff.openBoard();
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
