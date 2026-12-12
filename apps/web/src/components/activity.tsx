import { useRef, useState, type KeyboardEvent } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Activity as Pulse, Check, ChevronRight, X } from "lucide-react";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { activity } from "../lib/activity";
import { boardAttentionOptions } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { useNativeBackOverlay } from "../lib/native-host";
import { sessionKey, updateRecents, useRecentSessions } from "../lib/recent-sessions";
import { sessionStateName } from "../lib/sessions";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { SessionStatusIcon } from "./session-status";
import { Button } from "./ui/button";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import { queryClient } from "../lib/queries";

const dotClass = {
  failed: "bg-red",
  stalled: "bg-orange",
  offline: "bg-orange",
  done: "bg-green",
  running: "bg-primary",
  queued: "bg-primary",
};

const rowClass =
  "flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-accent focus-visible:outline-ring";

export function Activity() {
  const board = useQuery(boardAttentionOptions());
  const bots = useQuery(listBotsOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const match = /^\/b\/([^/]+)\/s\/(\d+)\/?$/.exec(path);

  const { status, recent, label, need, dot } = activity(
    board.data,
    now,
    visits,
    (match && `${match[1]}:${match[2]}`) || undefined,
  );

  const [overlay, setOverlay] = useState<"popover" | "sheet" | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const firstRow = () => content.current?.querySelector<HTMLElement>("[data-activity-row]") ?? true;
  const close = () => setOverlay(null);
  useNativeBackOverlay(overlay !== null, close);

  const seen = useMutation({
    mutationFn: async (rows: { botId: string; id: number }[]) => {
      const results = await Promise.allSettled(
        rows.map(({ botId, id }) => markSessionSeen({ path: { botId, sessionId: id }, throwOnError: true })),
      );

      const failed = results.find((result) => result.status === "rejected");

      if (failed) throw failed.reason;
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: boardAttentionOptions().queryKey }),
  });

  const done = status.filter((row) => row.state === "done");

  function moveFocus(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const rows = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("[data-activity-row]"));

    if (!rows.length) return;
    event.preventDefault();
    const index = rows.findIndex((row) => row === document.activeElement);
    rows[index < 0 ? 0 : (index + (event.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length]?.focus();
  }

  function botLabel(botId: string) {
    const bot = bots.data?.bots.find((item) => item.id === botId);

    return (
      <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
        <BotAvatar bot={bot ?? { id: botId, name: botId }} className="size-3.5 rounded-sm text-xs" />
        <span className="truncate">{bot?.name ?? botId}</span>
      </span>
    );
  }

  const body = (
    <div ref={content} onKeyDown={moveFocus} className="flex min-h-0 flex-col">
      <div className="min-h-0 overflow-y-auto overscroll-contain px-3 py-2">
        <section aria-label="Status" className="pb-2">
          <div className="flex min-h-8 items-center justify-between gap-2">
            <h2 className="text-sm font-semibold">Status</h2>
            {done.length ? (
              <Button size="xs" variant="ghost" disabled={seen.isPending} onClick={() => seen.mutate(done)}>
                Mark done as read
              </Button>
            ) : null}
          </div>
          {board.isError ? (
            <Failure title="Could not load activity" error={board.error} retry={() => void board.refetch()} />
          ) : board.isPending ? (
            <Loading label="Loading activity" />
          ) : null}
          {seen.isError ? (
            <Failure
              title="Could not mark sessions as read"
              error={seen.error}
              retry={() => seen.mutate(seen.variables ?? [])}
            />
          ) : null}
          {!status.length && board.isSuccess ? (
            <p className="py-2 text-xs text-muted-foreground">Nothing is running or waiting.</p>
          ) : null}
          {status.map((row) => {
            const title = row.main ? "Main" : row.title.trim() || `Session #${row.id}`;
            const params = { botId: row.botId, sessionId: String(row.id) };

            return (
              <div key={sessionKey(row)} className="flex items-center gap-1">
                <Link
                  {...(row.main
                    ? { to: "/b/$botId", params: { botId: row.botId } }
                    : { to: "/b/$botId/s/$sessionId", params })}
                  data-activity-row
                  aria-label={`${title}, ${sessionStateName[row.state]} · ${bots.data?.bots.find((item) => item.id === row.botId)?.name ?? row.botId}`}
                  onClick={close}
                  className={rowClass}
                >
                  <SessionStatusIcon state={row.state} />
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className={cn("truncate", row.unread && "font-semibold")}>{title}</span>
                    {botLabel(row.botId)}
                  </span>
                  <span className="shrink-0 text-xs text-muted-foreground tabular-nums">{row.text}</span>
                </Link>
                {row.unread ? (
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    className="size-11 sm:size-8"
                    aria-label={`Mark ${title} as read`}
                    title="Mark as read"
                    disabled={seen.isPending}
                    onClick={() => seen.mutate([row])}
                  >
                    <Check aria-hidden />
                  </Button>
                ) : null}
              </div>
            );
          })}
        </section>
        <section aria-label="Recently opened" className="border-t border-border pt-2">
          <div className="flex min-h-8 items-center justify-between gap-2">
            <h2 className="text-sm font-semibold">Recently opened</h2>
            {visits.length ? (
              <Button variant="ghost" size="xs" onClick={() => updateRecents("clear")}>
                Clear
              </Button>
            ) : null}
          </div>
          {!recent.length ? (
            <p className="py-2 text-xs text-muted-foreground">
              Sessions you open on this device appear here.
            </p>
          ) : null}
          {recent.map((row) => (
            <div key={sessionKey(row)} className="flex items-center gap-1">
              <Link
                to="/b/$botId/s/$sessionId"
                params={{ botId: row.botId, sessionId: String(row.id) }}
                data-activity-row
                onClick={close}
                className={rowClass}
              >
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate">{row.title}</span>
                  {botLabel(row.botId)}
                </span>
              </Link>
              <Button
                variant="ghost"
                size="icon-sm"
                className="size-11 sm:size-8"
                aria-label={`Remove ${row.title} from Recently opened`}
                title="Remove"
                onClick={() => updateRecents({ remove: sessionKey(row) })}
              >
                <X aria-hidden />
              </Button>
            </div>
          ))}
        </section>
      </div>
      <div className="shrink-0 border-t border-border bg-sidebar px-3 py-1">
        <Link
          to="/sessions"
          search={{}}
          data-activity-row
          onClick={close}
          className="flex min-h-11 items-center justify-between rounded-md px-2 text-sm font-medium hover:bg-accent focus-visible:outline-ring"
        >
          View all sessions <ChevronRight className="size-4" aria-hidden />
        </Link>
      </div>
    </div>
  );

  return (
    <>
      <Popover
        open={overlay === "popover"}
        onOpenChange={(open) =>
          setOverlay(open ? (matchMedia("(width < 40rem)").matches ? "sheet" : "popover") : null)
        }
      >
        <PopoverTrigger
          render={
            <Button
              ref={trigger}
              variant="ghost"
              size="icon-sm"
              aria-label={label}
              title="Activity"
              className="relative size-11 text-muted-foreground sm:size-8"
            />
          }
        >
          <Pulse aria-hidden />
          {need ? (
            <span
              aria-hidden
              className="absolute top-0 right-0 min-w-4 rounded-full bg-primary px-0.5 text-xs text-primary-foreground tabular-nums"
            >
              {need}
            </span>
          ) : dot ? (
            <span
              aria-hidden
              className={cn(
                "absolute top-1 right-1 size-2 rounded-full ring-2 ring-background",
                dotClass[dot],
              )}
            />
          ) : null}
        </PopoverTrigger>
        <PopoverContent
          align="end"
          aria-label="Activity"
          initialFocus={firstRow}
          finalFocus={trigger}
          className="flex max-h-[min(30rem,var(--available-height))] w-88 max-w-full flex-col gap-0 overflow-hidden p-0"
        >
          {overlay === "popover" ? body : null}
        </PopoverContent>
      </Popover>
      {overlay === "sheet" ? (
        <Drawer
          open
          onOpenChange={(open) => {
            if (!open) close();
          }}
        >
          <DrawerContent finalFocus={trigger}>
            <DrawerTitle className="sr-only">Activity</DrawerTitle>
            {body}
          </DrawerContent>
        </Drawer>
      ) : null}
    </>
  );
}
