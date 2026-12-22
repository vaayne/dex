import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronRight, FolderOpen, Maximize2, Minimize2, SquarePen } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { createBotSession } from "../api/generated/sdk.gen";
import { useNavigation } from "../lib/navigation-model";
import { useApp } from "../lib/app-state";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { errorText, refreshSessions } from "../lib/queries";
import { cn } from "../lib/utils";
import { ArtifactIcon } from "./artifact-icon";
import { DropdownMenuItem } from "./ui/dropdown-menu";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

export function useNewSession(open: (botId: string, id: number) => void) {
  const { notify } = useApp();

  return useMutation({
    mutationFn: async (botId: string) =>
      (await createBotSession({ path: { botId }, throwOnError: true })).data,
    onSuccess: async (session, botId) => {
      await refreshSessions(botId);
      open(botId, session.id);
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

export function NewSession({ botId, menu = false }: { botId: string; menu?: boolean }) {
  const navigate = useNavigate();

  const newSession = useNewSession(
    (target, id) =>
      void navigate({ to: "/b/$botId/s/$sessionId", params: { botId: target, sessionId: String(id) } }),
  );

  const start = () => newSession.mutate(botId);

  return menu ? (
    <DropdownMenuItem disabled={newSession.isPending} onClick={start}>
      New isolated session
    </DropdownMenuItem>
  ) : (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label="New isolated session"
      title="New isolated session"
      disabled={newSession.isPending}
      onClick={start}
      className="size-11 shrink-0 text-muted-foreground hover:text-foreground sm:size-8"
    >
      <SquarePen size={15} aria-hidden />
    </Button>
  );
}

export function BotNavigation({ bot, sessionId }: { bot: Bot; sessionId?: number }) {
  const botId = bot.id!;
  const wide = useChatWidth() === "wide";
  const [artifactsOpen, setArtifactsOpen] = useState(false);
  const [route, setRoute] = useState({ botId, sessionId });

  const { model, sources, sessionId: activeSession } = useNavigation();

  if (route.botId !== botId || route.sessionId !== sessionId) {
    setRoute({ botId, sessionId });
    setArtifactsOpen(false);
  }

  useNativeBackOverlay(artifactsOpen, () => setArtifactsOpen(false));
  const selectTab = () => playHaptic("selection");

  const items = activeSession === sessionId && model.currentBotId === botId ? model.artifacts : [];
  const artifactsLabel = items.length > 0 ? `Session artifacts, ${items.length}` : "Session artifacts";
  const widthLabel = wide ? "Use centered reading width" : "Use wide reading width";

  return (
    <div className="flex shrink-0 items-center gap-0.5">
      <Popover open={artifactsOpen} onOpenChange={setArtifactsOpen}>
        <PopoverTrigger
          render={
            <Button
              variant="ghost"
              size={items.length > 0 ? "sm" : "icon-sm"}
              aria-label={artifactsLabel}
              title="Session artifacts"
              className={cn(
                "shrink-0 text-muted-foreground hover:text-foreground",
                items.length > 0 ? "h-11 gap-1.5 px-2 text-xs sm:h-8" : "size-11 sm:size-8",
                artifactsOpen && "bg-accent text-foreground",
              )}
            />
          }
        >
          <FolderOpen size={15} aria-hidden />
          {items.length > 0 ? <span className="font-mono text-xs tabular-nums">{items.length}</span> : null}
        </PopoverTrigger>
        <PopoverContent align="end" className="w-80 max-w-[calc(100vw-1rem)] p-0">
          <div className="flex items-center justify-between border-b border-border px-3 py-2">
            <span className="text-xs font-semibold text-foreground">Session artifacts</span>
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {items.length} {items.length === 1 ? "artifact" : "artifacts"}
            </span>
          </div>
          <div className="flex max-h-72 flex-col gap-0.5 overflow-y-auto p-1.5">
            {items.length > 0 ? (
              items.map((item, index) => {
                const fromChild = item.sessionId !== sessionId;

                const sourceLabel = fromChild
                  ? sources?.[index]?.sessionTitle || `Session #${item.sessionId}`
                  : undefined;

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
              })
            ) : (
              <p className="px-2 py-4 text-center text-xs text-muted-foreground">
                No artifacts in this session yet.
              </p>
            )}
          </div>
          <div className="border-t border-border bg-sidebar px-3 py-2">
            <Link
              to="/artifacts"
              search={{ bot: botId }}
              onClick={() => {
                selectTab();
                setArtifactsOpen(false);
              }}
              className="flex items-center justify-between text-xs font-medium text-sidebar-accent-foreground hover:underline"
            >
              <span>All artifacts</span>
              <ChevronRight size={13} aria-hidden />
            </Link>
          </div>
        </PopoverContent>
      </Popover>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-pressed={wide}
        aria-label={widthLabel}
        title={widthLabel}
        onClick={() => toggleChatWidth()}
        className="hidden size-8 shrink-0 text-muted-foreground hover:text-foreground lg:inline-flex"
      >
        {wide ? <Minimize2 size={15} aria-hidden /> : <Maximize2 size={15} aria-hidden />}
      </Button>
    </div>
  );
}
