import { projectBot } from "../lib/bot-scope";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { listBotsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import { heldEventsOptions } from "../lib/board-attention";
import { attachHeldEvent, dismissHeldEvent } from "../api/generated/sdk.gen";
import type { Bot, HeldEvent, TaskSummary } from "../api/generated/types.gen";
import { Failure } from "./feedback";
import { Select } from "./form";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

const reasons: Record<HeldEvent["reason"], string> = {
  unmatched: "No matching task",
  conflict: "Matches several tasks",
};

// A source link comes from outside Dex. Only a web address can open.
function sourceHref(url: string) {
  return /^https?:\/\//i.test(url) ? url : undefined;
}

export function HeldEventRows({
  events,
  total,
  collapsible,
}: {
  collapsible?: boolean;
  events: HeldEvent[];
  total: number;
}) {
  const bots = useQuery(listBotsOptions());

  const tasks = useQuery({
    ...listTasksOptions({ query: { includeClosed: false } }),
    enabled: events.length > 0,
  });

  if (!events.length) return null;

  const open = tasks.data?.tasks ?? [];
  const botList = (bots.data?.bots ?? []).map((b) => projectBot(b));

  return (
    <>
      {tasks.isError ? <Failure title="Could not load tasks for attachment" error={tasks.error} /> : null}
      {events.map((event) => (
        <HeldEventRow collapsible={collapsible} key={event.id} event={event} tasks={open} bots={botList} />
      ))}
      {total > events.length ? (
        <li className="px-2 py-3 text-sm text-muted-foreground">
          Showing the newest {events.length} of {total} held events.
        </li>
      ) : null}
    </>
  );
}

function HeldEventRow({
  event,
  tasks,
  bots,
  collapsible,
}: {
  collapsible?: boolean;
  event: HeldEvent;
  tasks: TaskSummary[];
  bots: Bot[];
}) {
  const [expanded, setExpanded] = useState(false);
  const [selected, setSelected] = useState("");
  const client = useQueryClient();
  // An attach also links the event objects, and no API removes a link. The owner must pick the Task.
  const task = tasks.find((item) => item.id === selected);
  const href = sourceHref(event.sourceUrl);

  const refresh = async () => {
    await client.invalidateQueries({ queryKey: heldEventsOptions().queryKey });
    await client.invalidateQueries({ queryKey: listTasksOptions().queryKey.slice(0, 1) });
  };

  const attach = useMutation({
    mutationFn: (target: TaskSummary) =>
      attachHeldEvent({
        path: { eventId: event.id },
        body: { botId: target.assigneeBotId, taskId: target.id },
        throwOnError: true,
      }),
    onSuccess: refresh,
  });

  const dismiss = useMutation({
    mutationFn: () => dismissHeldEvent({ path: { eventId: event.id }, throwOnError: true }),
    onSuccess: refresh,
  });

  return (
    <li className="space-y-2.5 px-2 py-3">
      {collapsible && (
        <button
          type="button"
          data-activity-row
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
          className="block w-full truncate rounded-md text-left text-sm font-medium hover:bg-accent"
        >
          {event.eventType} · {event.content || reasons[event.reason]}
        </button>
      )}
      {(!collapsible || expanded) && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <span className="font-medium text-foreground">{event.eventType}</span>
            <Badge variant="outline">{reasons[event.reason]}</Badge>
            <span className="text-muted-foreground">
              {event.authorLogin || "Unknown author"}
              {event.authorAssociation ? ` · ${event.authorAssociation}` : ""}
            </span>
            {href ? (
              <a
                className="inline-flex items-center gap-1 text-muted-foreground hover:text-foreground"
                href={href}
                target="_blank"
                rel="noreferrer"
              >
                Source
                <ExternalLink className="size-3" />
              </a>
            ) : null}
          </div>
          {event.content ? (
            <p className="line-clamp-3 whitespace-pre-wrap break-words text-sm text-muted-foreground">
              {event.content}
            </p>
          ) : null}
          <div className="flex flex-wrap items-center gap-2">
            <Select
              className="h-8 w-auto max-w-full text-sm"
              aria-label="Task"
              value={task?.id ?? ""}
              disabled={!tasks.length}
              onChange={(change) => setSelected(change.target.value)}
            >
              <option value="">Attach to task…</option>
              {tasks.map((item) => (
                <option key={item.id} value={item.id}>
                  {item.key} · {item.title} (
                  {bots.find((bot) => bot.id === item.assigneeBotId)?.name ?? item.assigneeBotId})
                </option>
              ))}
            </Select>
            <Button
              size="sm"
              disabled={!task || attach.isPending}
              onClick={() => task && attach.mutate(task)}
            >
              Attach
            </Button>
            <Button size="sm" variant="ghost" disabled={dismiss.isPending} onClick={() => dismiss.mutate()}>
              Dismiss
            </Button>
          </div>
          {attach.error ? <Failure title="Could not attach event" error={attach.error} /> : null}
          {dismiss.error ? <Failure title="Could not dismiss event" error={dismiss.error} /> : null}
        </>
      )}
    </li>
  );
}
