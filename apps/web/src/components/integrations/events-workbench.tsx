import { GitBranch, Puzzle, Rss, Webhook } from "lucide-react";
import { CapabilityActions, ManagePlugin } from "./capability-actions";
import { Note } from "../page";
import { WorkbenchSearch, WorkbenchSurface } from "./workbench";
import { accountWebhook, eventCatalog } from "./event-catalog";
import { useState, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  getEventSubscriptionOptions,
  listBotsOptions,
  listPluginsOptions,
  listEventSubscriptionsOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import { createEventSubscription, updateEventSubscription } from "../../api/generated/sdk.gen";
import type {
  PluginPackageView,
  EventSubscription,
  EventSubscriptionProcessing,
} from "../../api/generated/types.gen";
import { Failure, Loading } from "../feedback";
import { Field, Input, Select } from "../form";
import { Button, buttonVariants } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { PluginEditDialog } from "./plugin-form";
import { useConfigEditor } from "./config-editor";

const labels = new Map([
  ["rss", "RSS"],
  ["github", "GitHub"],
  ["webhook", "Webhook"],
]);

export function EventsWorkbench({
  heading,
  account = false,
  adding,
  close,
  target,
}: {
  heading: RefObject<HTMLHeadingElement | null>;
  account?: boolean;
  adding: boolean;
  close: () => void;
  target?: string;
}) {
  const [search, setSearch] = useState("");
  const subscriptions = useQuery({ ...listEventSubscriptionsOptions(), refetchInterval: 10000 });
  const term = search.trim().toLowerCase();

  const rows = subscriptions.data?.events.filter((item) =>
    [item.name, item.plugin, item.botId].some((value) => value.toLowerCase().includes(term)),
  );

  const [choice, setChoice] = useState<ReturnType<typeof eventCatalog>[number]>();
  const plugins = useQuery({ ...listPluginsOptions(), enabled: !account && (adding || !!term) });
  const choices = plugins.data ? eventCatalog(plugins.data) : [];

  return (
    <div className="space-y-4 pb-20">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        Events
      </h2>
      <div className="flex flex-wrap justify-between gap-2">
        <WorkbenchSearch
          id="events-search"
          label="Search events"
          placeholder="Search events…"
          value={search}
          onChange={setSearch}
          className="sm:max-w-72"
        />
        {!account ? <ManagePlugin target={target} /> : null}
      </div>
      {subscriptions.isError ? (
        <Failure
          title="Could not load Events"
          error={subscriptions.error}
          retry={() => void subscriptions.refetch()}
        />
      ) : !rows ? (
        <Loading rows={1} />
      ) : rows.length || !term ? (
        <WorkbenchSurface className="px-4 py-2">
          <EventRows rows={rows} />
        </WorkbenchSurface>
      ) : null}
      {term && !rows?.length && !adding
        ? choices
            .filter((item) => item.manifest.name.toLowerCase().includes(term))
            .map((item) => (
              <Button
                key={item.manifest.name}
                variant="outline"
                disabled={item.disabled}
                onClick={() => setChoice(item)}
              >
                Add {labels.get(item.manifest.name) ?? item.manifest.name}
              </Button>
            ))
        : null}
      {!account ? (
        <CapabilityActions
          kind="Event"
          target={target}
          search={search}
          empty={
            rows?.length === 0 && !choices.some((item) => item.manifest.name.toLowerCase().includes(term))
          }
          adding={adding}
          close={close}
          onInstalled={(item) => {
            setSearch("");
            setChoice({ manifest: item.manifest, builtin: false, disabled: !item.enabled });
          }}
        >
          {plugins.isPending ? (
            <Loading rows={3} />
          ) : plugins.isError ? (
            <Failure
              title="Could not load connections"
              error={plugins.error}
              retry={() => void plugins.refetch()}
            />
          ) : !plugins.data.available ? (
            <Note>The plugin host is unavailable.</Note>
          ) : choices.length ? (
            <div className="space-y-2">
              {choices.map((item) => {
                const name = item.manifest.name;

                const Icon =
                  name === "rss"
                    ? Rss
                    : name === "github"
                      ? GitBranch
                      : name === "webhook"
                        ? Webhook
                        : Puzzle;

                return (
                  <Button
                    key={name}
                    variant="outline"
                    className="h-auto min-h-11 w-full justify-start whitespace-normal break-all"
                    disabled={item.disabled}
                    onClick={() => {
                      close();
                      setChoice(item);
                    }}
                  >
                    <Icon aria-hidden />
                    {labels.get(name) ?? name}
                    {item.disabled ? " (disabled)" : null}
                  </Button>
                );
              })}
            </div>
          ) : (
            <Note>No connections available.</Note>
          )}
        </CapabilityActions>
      ) : null}
      {choice || (account && adding) ? (
        <EventEditor
          plugin={choice ?? accountWebhook}
          target={target}
          builtin={choice?.builtin ?? true}
          account={account}
          close={() => {
            setSearch("");
            setChoice(undefined);
            close();
          }}
        />
      ) : null}
    </div>
  );
}

export function EventRows({ rows }: { rows: EventSubscription[] }) {
  return rows.length ? (
    <ul className="divide-y divide-border">
      {rows.map((subscription) => (
        <li key={subscription.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
          <span className="min-w-0 break-words text-sm">
            {subscription.name}
            <span className="block text-xs text-muted-foreground">
              {labels.get(subscription.plugin) ?? subscription.plugin} · {subscription.botId}
            </span>
          </span>
          <div className="flex flex-wrap items-center gap-2">
            <EventStatus subscription={subscription} />
            <Link
              to="/integrations/events/$subscriptionId"
              params={{ subscriptionId: subscription.id }}
              aria-label={`View Event for ${subscription.name}`}
              className={buttonVariants({ variant: "ghost", size: "sm" })}
            >
              View Event
            </Link>
          </div>
        </li>
      ))}
    </ul>
  ) : (
    <p className="text-sm text-muted-foreground">No Events yet. Add an Event to start collecting updates.</p>
  );
}

export function EventStatus({ subscription }: { subscription: EventSubscription }) {
  if (subscription.processingStatus === "failed")
    return <StatusBadge status="failed" label="Batch failed" tone="negative" size="sm" />;

  if (subscription.lastError)
    return <StatusBadge status="failed" label="Intake error" tone="negative" size="sm" />;

  if (!subscription.enabled || subscription.processingStatus === "paused")
    return (
      <StatusBadge
        status="idle"
        label={subscription.enabled ? "Processing paused" : "Off"}
        tone="neutral"
        size="sm"
      />
    );

  return (
    <StatusBadge
      status="done"
      label={subscription.processing.mode === "collect" ? "Collecting" : "Enabled"}
      tone="positive"
      size="sm"
    />
  );
}

export function EventEditor({
  plugin,
  account = false,
  builtin,
  target,
  subscription,
  close,
}: {
  plugin: PluginPackageView;
  account?: boolean;
  builtin: boolean;
  target?: string;
  subscription?: EventSubscription;
  close: () => void;
}) {
  const archive = !!subscription && builtin && plugin.manifest.events?.view?.layout === "archive";

  const [notifyBotId, chooseTarget] = useState(
    subscription?.processing.mode === "realtime"
      ? (subscription.processing.notifyBotId ?? subscription.botId)
      : "",
  );

  const bots = useQuery({ ...listBotsOptions(), enabled: !subscription || archive });
  const [pickedBot, setPickedBot] = useState(target);

  const botId =
    subscription?.botId ??
    pickedBot ??
    bots.data?.bots.find((bot) => bot.id === "default")?.id ??
    bots.data?.bots[0]?.id ??
    "";

  const available = bots.data?.bots.some((bot) => bot.id === botId);
  const [name, setName] = useState(subscription?.name ?? "");
  const [enabled, setEnabled] = useState(subscription?.enabled ?? true);
  const turningOn = !account && builtin && enabled && !subscription?.enabled;
  const settings = plugin.manifest.events?.config;
  const { config, valid, editor } = useConfigEditor(settings?.schema, subscription?.config);

  const [mode, setMode] = useState<EventSubscriptionProcessing["mode"]>(
    subscription?.processing.mode ?? "collect",
  );

  const [seconds, setSeconds] = useState(subscription?.processing.intervalSeconds ?? 1800);
  const client = useQueryClient();
  const validInterval = Number.isSafeInteger(seconds) && seconds >= 1 && seconds <= 2147483647;

  const save = useMutation({
    mutationFn: () => {
      const processing: EventSubscriptionProcessing =
        mode === "scheduled"
          ? { mode, intervalSeconds: seconds }
          : archive && mode === "realtime"
            ? { mode, notifyBotId }
            : { mode };

      const body = { name: name.trim(), enabled, config, processing };

      return subscription
        ? updateEventSubscription({ path: { subscriptionId: subscription.id }, body, throwOnError: true })
        : createEventSubscription({
            body: { ...body, plugin: plugin.manifest.name, botId, activateBuiltin: builtin },
            throwOnError: true,
          });
    },
    onSuccess: async ({ data }) => {
      if (builtin && !account) void client.invalidateQueries({ queryKey: listPluginsOptions().queryKey });

      client.setQueryData(getEventSubscriptionOptions({ path: { subscriptionId: data.id } }).queryKey, data);
      await client.invalidateQueries({ queryKey: listEventSubscriptionsOptions().queryKey });
      await client.invalidateQueries({ queryKey: [{ _id: "getEventSubscriptionSession" }] });
      close();
    },
  });

  return (
    <PluginEditDialog
      title={subscription ? "Edit Event" : `Add ${labels.get(plugin.manifest.name) ?? plugin.manifest.name}`}
      label="Save Event"
      pending={save.isPending}
      error={save.error}
      disabled={
        !valid ||
        !name.trim() ||
        !botId ||
        (!subscription && !available) ||
        (archive && mode === "realtime" && !bots.data?.bots.some((b) => b.id === notifyBotId)) ||
        (mode === "scheduled" && !validInterval)
      }
      onClose={close}
      onSave={() => save.mutate()}
    >
      <Field label="Event name">
        {({ id }) => (
          <Input id={id} maxLength={160} value={name} onChange={(event) => setName(event.target.value)} />
        )}
      </Field>
      {!subscription ? (
        <Field label="Bot">
          {({ id, describedBy }) => (
            <Select
              id={id}
              aria-describedby={describedBy}
              value={available ? botId : ""}
              onChange={(event) => setPickedBot(event.target.value)}
            >
              {!available ? (
                <option value="" disabled>
                  Select a Bot
                </option>
              ) : null}
              {bots.data?.bots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {bot.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
      ) : null}
      {bots.isError ? (
        <Failure title="Could not load Bots" error={bots.error} retry={() => void bots.refetch()} />
      ) : null}
      {editor}
      {settings?.secrets.length ? (
        <p className="break-words rounded-lg bg-muted p-3 text-sm">
          {subscription ? "Close this editor" : "Save, then select View Event"} to set credentials separately
          ({settings.secrets.join(", ")}).
        </p>
      ) : null}
      <label className="flex items-center gap-2 text-sm dex-touch-row">
        <Switch checked={enabled} onCheckedChange={setEnabled} /> Enable subscription
      </label>
      {turningOn ? (
        <Note tone="warn">
          If {labels.get(plugin.manifest.name) ?? plugin.manifest.name} is off, saving also resumes its other
          enabled subscriptions across all Bots.
        </Note>
      ) : null}
      <Field label="Event processing" hint="Choose when the Bot processes new events.">
        {({ id, describedBy }) => (
          <Select
            id={id}
            aria-describedby={describedBy}
            value={mode}
            onChange={(event) => {
              const value = event.target.value;

              if (value === "collect" || value === "scheduled" || value === "realtime") setMode(value);
            }}
          >
            <option value="collect">Collect only</option>
            <option value="realtime">Real time</option>
            <option value="scheduled">On a schedule</option>
          </Select>
        )}
      </Field>
      {archive && mode === "realtime" ? (
        <Field label="Event Session Bot">
          {({ id }) => (
            <Select id={id} value={notifyBotId} onChange={(e) => chooseTarget(e.target.value)}>
              <option value="">Select a Bot</option>
              {bots.data?.bots.map((b) => (
                <option key={b.id} value={b.id}>
                  {b.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
      ) : null}
      {mode === "scheduled" ? (
        <Field label="Interval (seconds)">
          {({ id }) => (
            <Input
              id={id}
              type="number"
              min={1}
              max={2147483647}
              value={seconds || ""}
              onChange={(event) => setSeconds(Number(event.target.value))}
            />
          )}
        </Field>
      ) : null}
    </PluginEditDialog>
  );
}
