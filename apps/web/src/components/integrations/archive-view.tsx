import { editableBotsOptions } from "../../lib/bot-scope";
import { useDeferredValue, useState, useRef } from "react";
import { ArrowLeft, Bell, ChevronRight, Plus, RefreshCw } from "lucide-react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { listEventSubscriptionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import {
  createEventSubscription,
  queryEventArchive,
  updateEventSubscription,
} from "../../api/generated/sdk.gen";
import type { EventSubscription } from "../../api/generated/types.gen";
import { Failure, Loading } from "../feedback";
import { Input, Select } from "../form";
import { Button, buttonVariants } from "../ui/button";
import { Switch } from "../ui/switch";
import { botLabel } from "./plugin-scope";
import { WorkbenchSearch } from "./workbench";

type Refresh = () => Promise<void>;

type ViewProps = { name: string; primary: string; disabled: boolean; refresh: Refresh };

const dates = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  hour: "numeric",
  minute: "2-digit",
});

export function ArchiveView(props: ViewProps) {
  const sources = useQuery({ ...listEventSubscriptionsOptions(), refetchInterval: 10000 });
  const [selected, select] = useState("");
  const [adding, showForm] = useState(false);
  const rows = sources.data?.events.filter((s) => s.plugin === props.name) ?? [];
  const current = rows.find((s) => s.id === selected) ?? rows[0];

  if (sources.isPending) return <Loading rows={2} />;

  if (sources.error)
    return (
      <Failure title="Could not load sources" error={sources.error} retry={() => void sources.refetch()} />
    );

  return (
    <div className="min-w-0 space-y-4 text-sm">
      {current ? (
        <div className="flex items-center justify-between gap-2">
          <h3 className="font-semibold">
            {rows.length} {rows.length === 1 ? "source" : "sources"}
          </h3>
          <Button variant="outline" size="sm" onClick={() => showForm(!adding)} aria-expanded={adding}>
            {adding ? (
              "Cancel"
            ) : (
              <>
                <Plus />
                Add feed
              </>
            )}
          </Button>
        </div>
      ) : null}
      {!current || adding ? (
        <Subscribe
          {...props}
          saved={(id) => {
            select(id);
            showForm(false);
          }}
        />
      ) : null}
      {current ? (
        <div className="grid min-w-0 gap-5 lg:grid-cols-[minmax(0,14rem)_minmax(0,1fr)]">
          <nav aria-label="Sources" className="hidden space-y-1 lg:block">
            {rows.map((s) => (
              <Button
                key={s.id}
                variant={s.id === current.id ? "secondary" : "ghost"}
                aria-current={s.id === current.id ? "true" : undefined}
                className="h-auto w-full justify-start rounded-xl px-3 py-3 text-left whitespace-normal"
                onClick={() => select(s.id)}
              >
                <span className="min-w-0">
                  <span className="block break-words">{s.name}</span>
                  <span className="mt-1 block text-xs font-normal text-muted-foreground">
                    {s.articleCount ?? 0} articles ·{" "}
                    {s.lastError
                      ? "Check failed"
                      : !s.enabled
                        ? "Paused"
                        : s.lastRun
                          ? dates.format(s.lastRun)
                          : "Waiting"}
                  </span>
                </span>
              </Button>
            ))}
          </nav>
          <div className="min-w-0 space-y-3">
            <Select
              aria-label="Source"
              value={current.id}
              className="w-full lg:hidden"
              onChange={(e) => select(e.target.value)}
            >
              {rows.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name} · {s.articleCount ?? 0}
                  {s.lastError ? " · Failed" : ""}
                </option>
              ))}
            </Select>
            <Reader key={current.id} source={current} refresh={props.refresh} disabled={props.disabled} />
          </div>
        </div>
      ) : null}
    </div>
  );
}

function Subscribe({ name, primary, disabled, refresh, saved }: ViewProps & { saved: (id: string) => void }) {
  const bots = useQuery(editableBotsOptions());
  const [url, setUrl] = useState("");
  const [notify, setNotify] = useState(false);
  const [target, setTarget] = useState("");
  const owner = bots.data?.bots.find((b) => b.id === "default") ?? bots.data?.bots[0];
  const botId = owner?.id;

  const add = useMutation({
    mutationFn: () =>
      createEventSubscription({
        body: {
          plugin: name,
          botId: botId ?? "",
          activateBuiltin: true,
          name: "",
          enabled: true,
          processing: notify ? { mode: "realtime", notifyBotId: target } : { mode: "collect" },
          config: { [primary]: url.trim() },
        },
        throwOnError: true,
      }),
    onSuccess: async ({ data }) => {
      await refresh();
      saved(data.id);
    },
  });

  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        add.mutate();
      }}
    >
      <label htmlFor="archive-url" className="block font-medium">
        Feed URL
      </label>
      <div className="flex gap-2">
        <Input
          id="archive-url"
          type="url"
          required
          maxLength={2048}
          placeholder="https://example.org/feed.xml"
          className="min-w-0 flex-1"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
        />
        <Button
          variant="accent"
          disabled={disabled || !botId || (notify && !target) || !url.trim() || add.isPending}
          type="submit"
        >
          {add.isPending ? "Checking…" : "Subscribe"}
        </Button>
      </div>
      <p className="text-muted-foreground">
        {disabled
          ? "Enable this plugin in settings to subscribe."
          : "New articles are saved automatically. Notifications are off by default."}
      </p>
      <details className="space-y-3">
        <summary className="cursor-pointer font-medium">Advanced</summary>
        <label className="flex items-center gap-2">
          <Switch checked={notify} onCheckedChange={setNotify} />
          Notify on updates
        </label>
        {notify ? (
          <Select aria-label="Event Session Bot" value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value="">Select a Bot</option>
            {bots.data?.bots.map((b) => (
              <option key={b.id} value={b.id}>
                {b.name}
              </option>
            ))}
          </Select>
        ) : null}
        <p className="text-muted-foreground">
          {notify
            ? "Updates start the selected Bot’s Event Session. You won’t receive a direct message."
            : "Collected for " + (owner?.name ?? "the default Bot") + "."}{" "}
          Tool access is managed separately.
        </p>
      </details>
      {add.error || bots.error ? (
        <Failure title="Could not load or add source" error={add.error ?? bots.error} />
      ) : null}
    </form>
  );
}

function statusText(status: string) {
  switch (status) {
    case "feed":
    case "original":
      return "Full text";
    case "restricted":
      return "Access restricted";
    case "pending":
      return "Full text pending";
    case "missing link":
      return "No article link";
    default:
      return "Full text unavailable";
  }
}

function Reader({
  source: s,
  refresh,
  disabled,
}: {
  source: EventSubscription;
  refresh: Refresh;
  disabled: boolean;
}) {
  const bots = useQuery(editableBotsOptions());
  const realtime = s.processing.mode === "realtime";
  const destination = s.processing.notifyBotId ?? s.botId;
  const [target, choose] = useState("");
  const reader = useRef<HTMLDivElement>(null);
  const [article, pick] = useState("");
  const [position, page] = useState(0);
  const [start, turn] = useState(0);
  const [term, search] = useState("");
  const filter = useDeferredValue(term.trim());
  const path = { subscriptionId: s.id };
  const offset = article ? start : position;

  const data = useQuery({
    queryKey: ["archive", s.id, s.lastRun, article, offset, filter],
    queryFn: async () =>
      (
        await queryEventArchive({
          path,
          body: { action: article ? "read" : "list", article, offset, search: filter },
          throwOnError: true,
        })
      ).data,
  });

  const change = useMutation({
    mutationFn: async (action: "retry" | "refresh" | "collect" | "realtime") => {
      if (action === "retry" || action === "refresh")
        await queryEventArchive({ path, body: { article, offset: 0, action }, throwOnError: true });
      else
        await updateEventSubscription({
          path,
          body: {
            name: s.name,
            enabled: s.enabled,
            config: s.config,
            processing: action === "realtime" ? { mode: action, notifyBotId: target } : { mode: action },
          },
          throwOnError: true,
        });
    },
    onSuccess: (_, action) => {
      if (action === "collect" || action === "realtime") choose("");
    },
    onSettled: async () => {
      await refresh();
      await data.refetch();
    },
  });

  const item = data.data?.item;
  const busy = disabled || change.isPending;
  const error = change.variables === "refresh" && s.lastError ? data.error : (change.error ?? data.error);
  const failure = error ? <Failure title="Could not update archive" error={error} /> : null;

  if (article)
    return (
      <div ref={reader} className="min-w-0 space-y-4">
        <Button variant="ghost" size="sm" onClick={() => pick("")}>
          <ArrowLeft />
          All articles
        </Button>
        {failure}
        {data.isLoading ? <Loading rows={3} /> : null}
        {item ? (
          <article className="max-w-prose space-y-4 wrap-anywhere">
            <h3 className="text-xl leading-snug font-semibold">{item.title || "Untitled"}</h3>
            <p className="text-xs text-muted-foreground">
              {s.name} · {dates.format(item.published)} · {statusText(item.status)}
            </p>
            {item.size ? (
              <p className="whitespace-pre-line text-base leading-relaxed">{item.content}</p>
            ) : (
              <>
                {item.summary ? <p>Summary · {item.summary}</p> : null}
                {item.status !== "missing link" ? (
                  <Button variant="outline" disabled={busy} onClick={() => change.mutate("retry")}>
                    Retry full text
                  </Button>
                ) : null}
              </>
            )}
            <div className="flex gap-2">
              {start > 0 ? (
                <Button
                  variant="outline"
                  onClick={() => {
                    turn(start - 4096);
                    reader.current?.scrollIntoView({ block: "start" });
                  }}
                >
                  Previous
                </Button>
              ) : null}
              {start + 4096 < item.size ? (
                <Button
                  variant="outline"
                  onClick={() => {
                    turn(start + 4096);
                    reader.current?.scrollIntoView({ block: "start" });
                  }}
                >
                  Next
                </Button>
              ) : null}
            </div>
          </article>
        ) : null}
      </div>
    );

  return (
    <div className="min-w-0 space-y-3">
      <h3 className="hidden text-lg font-semibold break-words lg:block">{s.name}</h3>
      <div className="flex flex-wrap items-center justify-between gap-1">
        <span className="text-xs text-muted-foreground">
          {s.articleCount ?? 0} articles ·{" "}
          {disabled || !s.enabled
            ? "Paused"
            : s.lastRun
              ? "Checked " + dates.format(s.lastRun)
              : "Waiting for first check"}
        </span>
        <Button
          variant="ghost"
          size="sm"
          disabled={busy || !s.enabled}
          onClick={() => change.mutate("refresh")}
        >
          <RefreshCw />
          {s.lastError ? "Retry" : "Check now"}
        </Button>
      </div>
      {s.lastError ? (
        <p role="alert" className="break-words text-destructive">
          Could not check this feed. Saved articles are still available.
        </p>
      ) : null}
      <details className="space-y-2">
        <summary className="cursor-pointer">
          <Bell className="mr-1 inline size-4" />
          Notifications ·{" "}
          {s.processing.mode === "scheduled" ? "Scheduled" : s.processing.mode === "realtime" ? "On" : "Off"}
        </summary>
        {s.processing.mode === "scheduled" ? null : realtime ? (
          <div className="flex flex-wrap items-center gap-2">
            <span>New articles go to {botLabel(bots.data?.bots, destination)}’s Event Session.</span>
            <Button
              variant="outline"
              size="sm"
              disabled={change.isPending}
              onClick={() => change.mutate("collect")}
            >
              Turn off notifications
            </Button>
          </div>
        ) : (
          <>
            <label className="block font-medium" htmlFor="notify-target">
              Event Session Bot
            </label>
            <div className="flex flex-wrap gap-2">
              <Select
                id="notify-target"
                className="min-w-0 flex-1"
                value={target}
                disabled={busy}
                onChange={(e) => choose(e.target.value)}
              >
                <option value="">Select a Bot</option>
                {bots.data?.bots.map(
                  (bot) =>
                    bot.id && (
                      <option key={bot.id} value={bot.id}>
                        {botLabel(bots.data?.bots, bot.id)}
                      </option>
                    ),
                )}
              </Select>
              <Button
                disabled={busy || !s.enabled || !bots.data?.bots.some((b) => b.id === target)}
                onClick={() => change.mutate("realtime")}
              >
                Enable notifications
              </Button>
            </div>
            {bots.error ? <Failure title="Could not load Bots" error={bots.error} /> : null}
          </>
        )}
        <p className="text-muted-foreground">
          {s.processing.mode === "collect" ? "Only new articles go to the selected Event Session. " : ""}No
          direct messages. Archive access stays with {botLabel(bots.data?.bots, s.botId)}.
        </p>
        <Link
          className={buttonVariants({ variant: "outline", size: "sm" })}
          to="/integrations/events/$subscriptionId"
          params={path}
        >
          View Event
        </Link>
      </details>
      <WorkbenchSearch
        id="article-search"
        label="Search articles"
        placeholder="Search article titles…"
        value={term}
        onChange={(value) => {
          search(value);
          page(0);
        }}
      />
      {failure}
      {data.isLoading ? <Loading rows={3} /> : null}
      {data.data?.items?.length === 0 ? (
        <p className="py-5 text-muted-foreground">{filter ? "No matching titles." : "No articles yet."}</p>
      ) : null}
      <ul className="divide-y divide-border">
        {data.data?.items?.map((a) => (
          <li key={a.id}>
            <Button
              variant="ghost"
              className="h-auto w-full justify-between rounded-lg px-1 py-3 text-left whitespace-normal"
              onClick={() => {
                pick(a.id);
                turn(0);
              }}
            >
              <span className="min-w-0 space-y-1.5 wrap-anywhere">
                <span className="block leading-snug">{a.title || "Untitled"}</span>
                <span className="block text-xs font-normal text-muted-foreground">
                  {dates.format(a.published)} · {statusText(a.status)}
                </span>
              </span>
              <ChevronRight className="shrink-0 text-muted-foreground" />
            </Button>
          </li>
        ))}
      </ul>
      {position > 0 ? (
        <Button variant="ghost" onClick={() => page(position - 10)}>
          Previous
        </Button>
      ) : null}
      {data.data?.items?.length === 10 ? (
        <Button variant="ghost" onClick={() => page(position + 10)}>
          Next
        </Button>
      ) : null}
    </div>
  );
}
