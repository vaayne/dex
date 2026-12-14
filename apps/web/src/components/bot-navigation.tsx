import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight, FolderOpen } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { listArtifactsOptions } from "../api/generated/@tanstack/react-query.gen";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { ArtifactIcon } from "./artifact-icon";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

/**
 * On-demand Files button in the Chat top bar. Invisible when the current session (and its
 * descendant child sessions) has produced 0 files; shows a subtle count and popover when > 0.
 */
export function BotNavigation({ bot, sessionId }: { bot: Bot; sessionId?: number }) {
  const botId = bot.id!;
  const [artifactsOpen, setArtifactsOpen] = useState(false);
  const [route, setRoute] = useState({ botId, sessionId });

  const sessionArtifacts = useQuery({
    ...listArtifactsOptions({ query: { botId, sessionId: sessionId!, includeDescendants: true } }),
    enabled: Boolean(sessionId),
  });

  if (route.botId !== botId || route.sessionId !== sessionId) {
    setRoute({ botId, sessionId });
    setArtifactsOpen(false);
  }

  useNativeBackOverlay(artifactsOpen, () => setArtifactsOpen(false));
  const selectTab = () => playHaptic("selection");

  const items = sessionArtifacts.data?.artifacts ?? [];

  if (!sessionId || items.length === 0) return null;

  return (
    <Popover open={artifactsOpen} onOpenChange={setArtifactsOpen}>
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="sm"
            aria-label={`Session files, ${items.length}`}
            title="Session files"
            className={cn(
              "h-11 shrink-0 gap-1.5 px-2 text-xs text-muted-foreground sm:h-8",
              artifactsOpen && "bg-accent text-foreground",
            )}
          />
        }
      >
        <FolderOpen size={15} aria-hidden />
        <span className="font-mono text-xs tabular-nums">{items.length}</span>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 max-w-[calc(100vw-1rem)] p-0">
        <div className="flex items-center justify-between border-b border-border px-3 py-2">
          <span className="text-xs font-semibold text-foreground">Session files</span>
          <span className="font-mono text-xs text-muted-foreground tabular-nums">
            {items.length} {items.length === 1 ? "file" : "files"}
          </span>
        </div>
        <div className="flex max-h-72 flex-col gap-0.5 overflow-y-auto p-1.5">
          {items.map((item) => {
            const fromChild = item.sessionId !== sessionId;
            const sourceLabel = fromChild ? item.sessionTitle || `Session #${item.sessionId}` : undefined;

            return (
              <Link
                key={item.id}
                to="/artifacts"
                search={{ artifact: item.id, session: item.sessionId }}
                onClick={() => {
                  selectTab();
                  setArtifactsOpen(false);
                }}
                className="flex items-center gap-2 rounded-md px-2 py-2 text-xs hover:bg-accent"
              >
                <ArtifactIcon name={item.name} className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-medium text-foreground">{item.name}</span>
                  {sourceLabel ? (
                    <span className="truncate text-xs text-muted-foreground">from {sourceLabel}</span>
                  ) : null}
                </span>
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  v{item.version}
                </span>
                <ChevronRight size={13} className="shrink-0 text-muted-foreground" aria-hidden />
              </Link>
            );
          })}
        </div>
        <div className="border-t border-border bg-sidebar px-3 py-2">
          <Link
            to="/artifacts"
            search={{ bot: botId }}
            onClick={() => {
              selectTab();
              setArtifactsOpen(false);
            }}
            className="flex items-center justify-between text-xs font-medium text-primary hover:underline"
          >
            <span>All artifacts</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </div>
      </PopoverContent>
    </Popover>
  );
}
