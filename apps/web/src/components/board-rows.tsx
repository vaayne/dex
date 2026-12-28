import { Link } from "@tanstack/react-router";
import { type attentionItems, compactAgo } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { cn } from "../lib/utils";
import { BotAvatar, type RowBotIdentity } from "./bot-avatar";
import { HeldEventRows } from "./held-events";
import { buttonVariants } from "./ui/button";

export function BoardAttentionControls({
  setup,
  heldEvents,
  botOf,
  onNavigate,
}: {
  setup: ReturnType<typeof attentionItems>["setup"];
  heldEvents: ReturnType<typeof attentionItems>["held"];
  botOf: (id: string) => RowBotIdentity;
  onNavigate?: () => void;
}) {
  return (
    <>
      {setup.map(({ botId, id, name, targetSessionId }) => (
        <li key={id} className={rowClass}>
          <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
            {name}
            {!onNavigate && (
              <span className="ml-2 font-normal text-muted-foreground">No available model</span>
            )}
          </span>
          <ReasonTag>Setup</ReasonTag>
          {!onNavigate && <RowBot bot={botOf(botId)} />}
          <Link
            {...(targetSessionId
              ? {
                  to: "/b/$botId/s/$sessionId" as const,
                  params: { botId, sessionId: String(targetSessionId) },
                }
              : { to: "/b/$botId/bot" as const, params: { botId } })}
            onClick={onNavigate}
            data-activity-row={onNavigate ? "" : undefined}
            aria-label={`Configure ${targetSessionId ? "session model" : "model"} for ${name}`}
            className={buttonVariants({ variant: "secondary", size: "xs" })}
          >
            Configure
          </Link>
        </li>
      ))}
      {heldEvents ? <HeldEventRows collapsible={!!onNavigate} {...heldEvents} /> : null}
    </>
  );
}

const rowClass = "flex min-h-11 items-center gap-3 px-2 py-1.5";

export const rowLinkClass = cn(
  rowClass,
  "-mx-2 rounded-md px-3 transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring active:bg-accent/70",
);

export function ReasonTag({ children, muted = false }: { children: React.ReactNode; muted?: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-sm px-1.5 py-0.5 text-dex-micro",
        muted ? "bg-muted text-muted-foreground" : "bg-orange-tint font-medium text-orange",
      )}
    >
      <span
        aria-hidden
        className={cn("size-1.5 shrink-0 rounded-full", muted ? "bg-muted-foreground" : "bg-orange-solid")}
      />
      {children}
    </span>
  );
}

export function RowBot({ bot }: { bot: RowBotIdentity }) {
  return (
    <span className="flex w-28 shrink-0 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto">
      <BotAvatar bot={bot} className="size-5 text-xs" />
      <span className="truncate max-sm:hidden">{bot.name}</span>
    </span>
  );
}

export function RowTime({ at }: { at: number }) {
  const now = useNow();

  return (
    <span className="hidden w-8 shrink-0 text-right text-xs text-muted-foreground tabular-nums md:inline">
      {compactAgo(at, now)}
    </span>
  );
}
