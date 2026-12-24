import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  listBotsOptions,
  listEventSubscriptionsOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import {
  createEventSubscription,
  queryEventArchive,
  updateEventSubscription,
} from "../../api/generated/sdk.gen";
import type { EventSubscription, PluginManifest } from "../../api/generated/types.gen";
import { Failure } from "../feedback";
import { Input, Select } from "../form";
import { Button, buttonVariants } from "../ui/button";
import { Switch } from "../ui/switch";

export function ArchiveView({
  manifest,
  disabled,
  refresh,
}: {
  manifest: PluginManifest;
  disabled: boolean;
  refresh: () => Promise<void[]>;
}) {
  const bots = useQuery(listBotsOptions());
  const sources = useQuery({ ...listEventSubscriptionsOptions(), refetchInterval: 10000 });
  const [url, setUrl] = useState("");
  const [notify, setNotify] = useState(false);
  const [target, setTarget] = useState("");
  const owner = bots.data?.bots.find((b) => b.id === "default") ?? bots.data?.bots[0];
  const botId = notify ? target : owner?.id;
  const primary = manifest.events?.view?.primary;

  const add = useMutation({
    mutationFn: () =>
      createEventSubscription({
        body: {
          plugin: manifest.name,
          botId: botId ?? "",
          activateBuiltin: true,
          name: "",
          enabled: true,
          processing: { mode: notify ? "realtime" : "collect" },
          config: { [primary ?? ""]: url.trim() },
        },
        throwOnError: true,
      }),
    onSuccess: async () => {
      setUrl("");
      setNotify(false);
      setTarget("");
      await refresh();
    },
  });

  return (
    <div className="space-y-3 text-sm">
      <form
        className="space-y-2"
        onSubmit={(e) => {
          e.preventDefault();
          add.mutate();
        }}
      >
        <div className="flex flex-wrap gap-2">
          <Input
            type="url"
            required
            aria-label="Feed URL"
            placeholder="https://example.org/feed.xml"
            className="min-w-0 flex-1"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
          />
          <Button disabled={disabled || !botId || !url.trim() || add.isPending} type="submit">
            {add.isPending ? "Checking…" : "Subscribe"}
          </Button>
        </div>
        <details>
          <summary className="cursor-pointer">Advanced</summary>
          <label className="flex items-center gap-2 py-2">
            <Switch checked={notify} onCheckedChange={setNotify} /> Notify on updates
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
          <p>Updates start an Event Session for the selected Bot. Dex does not message you directly.</p>
        </details>
        <p className="text-muted-foreground">
          {disabled
            ? "Enable this plugin to subscribe."
            : "Archive access requires read tools for the subscription Bot."}{" "}
          {!notify && owner ? "Default Bot · " + owner.name : null}
        </p>
      </form>
      {add.error || sources.error || bots.error ? (
        <Failure title="Could not load or add source" error={add.error ?? sources.error ?? bots.error} />
      ) : null}
      {sources.data?.events
        .filter((s) => s.plugin === manifest.name)
        .map((s) => (
          <Source key={s.id} source={s} refresh={refresh} />
        ))}
    </div>
  );
}

function Source({ source: s, refresh }: { source: EventSubscription; refresh: () => Promise<void[]> }) {
  const [open, setOpen] = useState(false);
  const [article, pick] = useState("");
  const [offset, page] = useState(0);
  const path = { subscriptionId: s.id };

  const data = useQuery({
    queryKey: ["archive", s.id, s.lastRun, article, offset],
    enabled: open,
    queryFn: async () =>
      (
        await queryEventArchive({
          path,
          body: { action: article ? "read" : "list", article, offset },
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
          body: { name: s.name, enabled: s.enabled, config: s.config, processing: { mode: action } },
          throwOnError: true,
        });
    },
    onSettled: async () => {
      await refresh();

      if (open) await data.refetch();
    },
  });

  const item = data.data?.item;
  const step = article ? 4096 : 10;

  return (
    <section className="space-y-2 border-t pt-3">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="outline"
          className="h-auto whitespace-normal break-all"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {s.name}
        </Button>
        <span>
          {s.articleCount ?? 0} articles ·{" "}
          {s.lastRun ? new Date(s.lastRun).toLocaleString() : "Waiting for first check"}
        </span>
        <Button
          size="sm"
          variant="ghost"
          disabled={!s.enabled || change.isPending}
          onClick={() => change.mutate("refresh")}
        >
          {s.lastError ? "Retry" : "Check now"}
        </Button>
        <Link
          className={buttonVariants({ variant: "ghost", size: "sm" })}
          to="/integrations/events/$subscriptionId"
          params={path}
        >
          View Event
        </Link>
      </div>
      {s.lastError ? <p role="alert">{s.lastError}</p> : null}
      {change.error || data.error ? (
        <Failure title="Archive request failed" error={change.error ?? data.error} />
      ) : null}
      {open ? (
        <div className="space-y-2">
          {s.processing.mode === "scheduled" ? (
            <p>Scheduled · {s.botId}</p>
          ) : (
            <label className="flex items-center gap-2">
              <Switch
                disabled={change.isPending}
                checked={s.processing.mode === "realtime"}
                onCheckedChange={(on) => change.mutate(on ? "realtime" : "collect")}
              />
              Notify {s.botId} in the Event Session on updates
            </label>
          )}
          {article ? (
            <Button
              variant="outline"
              onClick={() => {
                pick("");
                page(0);
              }}
            >
              All articles
            </Button>
          ) : null}
          {data.isLoading ? <p>Loading…</p> : null}
          {data.data?.items?.map((a) => (
            <Button
              key={a.id}
              variant="ghost"
              className="h-auto w-full justify-start whitespace-normal break-words text-left"
              onClick={() => {
                pick(a.id);
                page(0);
              }}
            >
              {a.title || "Untitled"} · {a.status}
            </Button>
          ))}
          {item ? (
            <article className="space-y-2 break-words">
              <h4 className="font-medium">{item.title}</h4>
              <p>
                {new Date(item.published).toLocaleString()} · {item.status}
              </p>
              {item.size ? (
                <p className="whitespace-pre-wrap">{item.content}</p>
              ) : (
                <>
                  <p>Summary only · {item.summary}</p>
                  <Button disabled={change.isPending} onClick={() => change.mutate("retry")}>
                    Retry full text
                  </Button>
                </>
              )}
            </article>
          ) : null}
          {offset > 0 ? (
            <Button variant="ghost" onClick={() => page(offset - step)}>
              Previous
            </Button>
          ) : null}
          {(item ? offset + step < item.size : data.data?.items?.length === 10) ? (
            <Button variant="ghost" onClick={() => page(offset + step)}>
              Next
            </Button>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}
