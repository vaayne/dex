import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { CalendarClock, Ellipsis, FolderOpen, List, Plus, Settings } from "lucide-react";
import type { Bot, Session } from "../api/generated/types.gen";
import { createBotSession, setSessionProject } from "../api/generated/sdk.gen";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { errorText, refreshSessions } from "../lib/queries";
import { cn } from "../lib/utils";
import { Artifacts } from "./bot/artifacts";
import { SessionProject } from "./session-project";
import { Button } from "./ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";

/** Opens a session with the current project. The server reuses the newest empty session. */
function useNewSession(cwd: string, created: (session: Session) => void) {
  const botId = useBotId();
  const navigate = useNavigate();
  const { notify } = useApp();

  return useMutation({
    mutationFn: async () => {
      const { data: session } = await createBotSession({ path: { botId }, throwOnError: true });
      await setSessionProject({
        path: { botId, sessionId: session.id },
        body: { cwd },
        throwOnError: true,
      });

      return { ...session, cwd };
    },
    onSuccess: async (session) => {
      await refreshSessions(botId);
      await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(session.id) } });
      created(session);
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

/**
 * The Bot menu at the right of the pane title bar. One menu holds every Bot action, so the title
 * bar shows only the Bot and the session.
 */
export function BotNavigation({ bot, cwd, sessionId }: { bot: Bot; cwd: string; sessionId?: number }) {
  const botId = bot.id!;
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot.instructions);
  const [created, setCreated] = useState<Session>();
  const [menuOpen, setMenuOpen] = useState(false);
  const [artifactsOpen, setArtifactsOpen] = useState(false);
  const [artifactsSession, setArtifactsSession] = useState(sessionId);
  const newSession = useNewSession(cwd, setCreated);
  const bots = useQuery(listBotsOptions());
  const activity = bots.data?.bots.find((item) => item.id === botId)?.activity;
  const automations = activity?.enabledAutomations ?? 0;
  const failed = activity?.automationFailed ?? false;

  // This component stays mounted across sessions. A change of session, also by browser Back,
  // closes Artifacts, so it does not open again in the next session.
  if (artifactsSession !== sessionId) {
    setArtifactsSession(sessionId);
    setArtifactsOpen(false);
  }

  useNativeBackOverlay(menuOpen, () => setMenuOpen(false));

  const automationLabel = [
    "Automations",
    automations ? `${automations} on` : "",
    failed ? "latest run failed" : "",
  ]
    .filter(Boolean)
    .join(", ");

  const selectTab = () => playHaptic("selection");
  const settingsLabel = dirty ? "Bot settings, unsaved instructions draft" : "Bot settings";

  // The trigger name replaces the names of its marks, so it states both of them.
  const menuLabel = [
    `Bot menu: ${bot.name}`,
    failed ? "latest automation run failed" : "",
    dirty ? "unsaved instructions draft" : "",
  ]
    .filter(Boolean)
    .join(", ");

  return (
    <>
      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="relative shrink-0 text-muted-foreground"
              aria-label={menuLabel}
              title={menuLabel}
            />
          }
        >
          <Ellipsis aria-hidden="true" />
          {failed || dirty ? (
            <span
              aria-hidden
              className={cn("absolute top-1 right-1 size-1.5 rounded-full", failed ? "bg-red" : "bg-orange")}
            />
          ) : null}
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60 max-w-[calc(100vw-1rem)]">
          <DropdownMenuItem disabled={newSession.isPending} onClick={() => newSession.mutate()}>
            <Plus size={15} /> New session
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem render={<Link to="/b/$botId/sessions" params={{ botId }} />} onClick={selectTab}>
            <List size={15} /> Sessions
          </DropdownMenuItem>
          <DropdownMenuItem
            render={<Link to="/b/$botId/automations" params={{ botId }} />}
            onClick={selectTab}
            aria-label={automationLabel}
          >
            <CalendarClock size={15} /> Automations
            {automations ? <span className="text-xs tabular-nums">{automations}</span> : null}
            {failed ? (
              <span
                role="img"
                aria-label="Latest automation run failed"
                className="size-1.5 rounded-full bg-red"
              />
            ) : null}
          </DropdownMenuItem>
          {sessionId ? (
            <DropdownMenuItem onClick={() => setArtifactsOpen(true)}>
              <FolderOpen size={15} /> Artifacts
            </DropdownMenuItem>
          ) : null}
          <DropdownMenuItem
            render={<Link to="/b/$botId/bot" params={{ botId }} />}
            onClick={selectTab}
            aria-label={settingsLabel}
          >
            <Settings size={15} /> Bot settings
            {dirty ? (
              <span aria-label="Unsaved instructions draft" className="text-orange">
                Draft
              </span>
            ) : null}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {artifactsOpen && sessionId ? (
        <Artifacts
          key={`${botId}:${sessionId}`}
          sessionId={sessionId}
          onClose={() => setArtifactsOpen(false)}
        />
      ) : null}
      {created ? (
        <SessionProject
          key={created.id}
          sessionId={created.id}
          cwd={created.cwd}
          runnerId={created.runnerId}
          initialOpen
          onClose={() => setCreated(undefined)}
        />
      ) : null}
    </>
  );
}
