import { useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Clock, EllipsisVertical, Files, Maximize2, Minimize2, Monitor, Settings } from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { instructionsDirty } from "../lib/instructions";
import { useNativeBackOverlay } from "../lib/native-host";
import { Button } from "./ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";

const itemClass = "rounded-lg px-2.5 py-1.5";
const iconClass = "size-4 text-muted-foreground";

/**
 * The unified ••• menu: tools and Bot management only, in one order on every platform.
 * Session switching (including New session and Main chat) lives in the Session Switcher.
 */
export function SessionToolsMenu({
  bot,
  desktopAvailable,
  desktopRunnerName,
  showReadingWidth = false,
  onToggleDesktop,
}: {
  bot: Bot;
  desktopAvailable: boolean;
  desktopRunnerName: string;
  showReadingWidth?: boolean;
  onToggleDesktop: () => void;
}) {
  const botId = bot.id!;
  const navigate = useNavigate();
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot);
  const automationFailed = Boolean(bot.activity?.automationFailed);
  const wide = useChatWidth() === "wide";
  const [open, setOpen] = useState(false);

  const hasTools = showReadingWidth || desktopAvailable;

  useNativeBackOverlay(open, () => setOpen(false));

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            className="size-11 shrink-0 text-muted-foreground hover:text-foreground sm:size-8 pointer-coarse:size-11"
            aria-label="More"
            title="Session actions"
          />
        }
      >
        <EllipsisVertical aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-52 rounded-xl p-1 max-sm:[&_[role=menuitem]]:min-h-11">
        {showReadingWidth ? (
          <DropdownMenuItem
            className={itemClass}
            onClick={() => {
              setOpen(false);
              toggleChatWidth();
            }}
          >
            {wide ? (
              <Minimize2 className={iconClass} aria-hidden />
            ) : (
              <Maximize2 className={iconClass} aria-hidden />
            )}
            <span>{wide ? "Centered width" : "Wide width"}</span>
          </DropdownMenuItem>
        ) : null}
        {desktopAvailable ? (
          <DropdownMenuItem
            className={itemClass}
            onClick={() => {
              setOpen(false);
              onToggleDesktop();
            }}
          >
            <Monitor className={iconClass} aria-hidden />
            <span>Desktop</span>
            {desktopRunnerName ? (
              <span className="ml-auto truncate text-xs text-muted-foreground">{desktopRunnerName}</span>
            ) : null}
          </DropdownMenuItem>
        ) : null}
        {hasTools ? <DropdownMenuSeparator /> : null}
        <DropdownMenuItem
          className={itemClass}
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/artifacts", search: { bot: botId } });
          }}
        >
          <Files className={iconClass} aria-hidden />
          <span>Artifacts</span>
        </DropdownMenuItem>
        <DropdownMenuItem
          className={itemClass}
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/automations", search: { bot: botId } });
          }}
        >
          <Clock className={iconClass} aria-hidden />
          <span>Automations</span>
          {automationFailed ? (
            <span
              role="img"
              aria-label="Latest run failed"
              title="Latest run failed"
              className="ml-auto size-2 rounded-full bg-red-solid"
            />
          ) : null}
        </DropdownMenuItem>
        <DropdownMenuItem
          className={itemClass}
          onClick={() => {
            setOpen(false);
            void navigate({ to: "/b/$botId/bot", params: { botId } });
          }}
        >
          <Settings className={iconClass} aria-hidden />
          <span>Bot settings</span>
          {dirty ? (
            <span
              role="img"
              aria-label="Unsaved draft"
              title="Unsaved draft"
              className="ml-auto size-2 rounded-full bg-orange-solid"
            />
          ) : null}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
