import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  CalendarClock,
  ChevronRight,
  Ellipsis,
  FolderOpen,
  MessageCircleDashed,
  Settings,
} from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { createBotSession } from "../api/generated/sdk.gen";
import { listArtifactsOptions, listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { errorText, refreshSessions } from "../lib/queries";
import { cn } from "../lib/utils";
import { ArtifactIcon } from "./artifact-icon";
import { Button, buttonVariants } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";

/**
 * Opens a session without a project. The server reuses the newest empty session, which keeps its
 * own settings. The current project is not copied: its path can be invalid on another Runner.
 */
function useNewSession() {
  const botId = useBotId();
  const navigate = useNavigate();
  const { notify } = useApp();

  return useMutation({
    mutationFn: async () => (await createBotSession({ path: { botId }, throwOnError: true })).data,
    onSuccess: async (session) => {
      await refreshSessions(botId);
      await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(session.id) } });
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

export function BotNavigation({
  bot,
  sessionId,
  showWidthToggle = false,
}: {
  bot: Bot;
  sessionId?: number;
  showWidthToggle?: boolean;
}) {
  const botId = bot.id!;
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot.instructions);
  const [artifactsOpen, setArtifactsOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [route, setRoute] = useState({ botId, sessionId });
  const newSession = useNewSession();
  const bots = useQuery(listBotsOptions());

  const sessionArtifacts = useQuery({
    ...listArtifactsOptions({ query: { botId, sessionId: sessionId! } }),
    enabled: artifactsOpen && Boolean(sessionId),
    staleTime: 0,
  });

  const activity = bots.data?.bots.find((item) => item.id === botId)?.activity;
  const failed = activity?.automationFailed ?? false;

  if (route.botId !== botId || route.sessionId !== sessionId) {
    setRoute({ botId, sessionId });
    setArtifactsOpen(false);
    setMenuOpen(false);
  }

  useNativeBackOverlay(artifactsOpen, () => setArtifactsOpen(false));
  useNativeBackOverlay(menuOpen, () => setMenuOpen(false));
  const selectTab = () => playHaptic("selection");

  return (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label="New isolated session"
        title="New isolated session"
        disabled={newSession.isPending}
        onClick={() => newSession.mutate()}
        className="size-11 shrink-0 text-muted-foreground sm:size-8"
      >
        <MessageCircleDashed size={15} aria-hidden />
      </Button>

      {sessionId ? (
        <Popover open={artifactsOpen} onOpenChange={setArtifactsOpen}>
          <PopoverTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="Artifacts"
                title="Artifacts"
                className={cn(
                  "size-11 shrink-0 text-muted-foreground sm:size-8",
                  artifactsOpen && "bg-accent text-foreground",
                )}
              />
            }
          >
            <FolderOpen size={15} aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="end" className="w-80 max-w-[calc(100vw-1rem)] p-0">
            <div className="flex items-center justify-between border-b border-border px-3 py-2">
              <span className="text-xs font-semibold text-foreground">Session artifacts</span>
              <span className="font-mono text-xs text-muted-foreground tabular-nums">
                {sessionArtifacts.data
                  ? `${sessionArtifacts.data.artifacts.length} ${sessionArtifacts.data.artifacts.length === 1 ? "file" : "files"}`
                  : "…"}
              </span>
            </div>
            {sessionArtifacts.isPending ? (
              <p className="px-3 py-5 text-center text-xs text-muted-foreground">Loading artifacts…</p>
            ) : sessionArtifacts.isError ? (
              <div className="flex flex-col items-center gap-2 px-3 py-5 text-center">
                <p className="text-xs text-destructive">Could not load artifacts.</p>
                <Button size="xs" variant="secondary" onClick={() => void sessionArtifacts.refetch()}>
                  Retry
                </Button>
              </div>
            ) : !sessionArtifacts.data.artifacts.length ? (
              <p className="px-3 py-5 text-center text-xs text-muted-foreground">
                No artifacts in this session yet.
              </p>
            ) : (
              <div className="flex max-h-72 flex-col gap-0.5 overflow-y-auto p-1.5">
                {sessionArtifacts.data.artifacts.map((item) => (
                  <Link
                    key={item.id}
                    to="/b/$botId/artifacts"
                    params={{ botId }}
                    search={{ artifact: item.id, session: sessionId }}
                    onClick={() => {
                      selectTab();
                      setArtifactsOpen(false);
                    }}
                    className="flex items-center gap-2 rounded-md px-2 py-2 text-xs hover:bg-accent"
                  >
                    <ArtifactIcon name={item.name} className="size-3.5 shrink-0 text-muted-foreground" />
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">{item.name}</span>
                    <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                      v{item.version}
                    </span>
                    <ChevronRight size={13} className="shrink-0 text-muted-foreground" aria-hidden />
                  </Link>
                ))}
              </div>
            )}
            <div className="border-t border-border bg-sidebar px-3 py-2">
              <Link
                to="/b/$botId/artifacts"
                params={{ botId }}
                search={{ session: sessionId }}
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
      ) : (
        <Link
          to="/b/$botId/artifacts"
          params={{ botId }}
          onClick={selectTab}
          aria-label="Artifacts"
          title="Artifacts"
          className={cn(
            buttonVariants({ variant: "ghost", size: "icon-sm" }),
            "size-11 shrink-0 text-muted-foreground sm:size-8",
          )}
        >
          <FolderOpen size={15} aria-hidden />
        </Link>
      )}

      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="Bot menu"
              title="Bot menu"
              className="relative size-11 text-muted-foreground sm:size-8"
            />
          }
        >
          <Ellipsis aria-hidden />
          {failed || dirty ? (
            <span
              aria-hidden
              className={cn("absolute top-1 right-1 size-1.5 rounded-full", failed ? "bg-red" : "bg-orange")}
            />
          ) : null}
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem
            render={<Link to="/b/$botId/automations" params={{ botId }} onClick={selectTab} />}
          >
            <CalendarClock aria-hidden /> Automations
            {failed ? <span className="ml-auto text-xs text-red">Latest run failed</span> : null}
          </DropdownMenuItem>
          <DropdownMenuItem render={<Link to="/b/$botId/bot" params={{ botId }} onClick={selectTab} />}>
            <Settings aria-hidden /> Bot settings
            {dirty ? <span className="ml-auto text-xs text-orange">Unsaved draft</span> : null}
          </DropdownMenuItem>
          {showWidthToggle ? (
            <DropdownMenuCheckboxItem
              className="hidden lg:flex"
              checked={wide}
              onCheckedChange={toggleChatWidth}
            >
              Wide reading width
            </DropdownMenuCheckboxItem>
          ) : null}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}
