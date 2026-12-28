import { useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  getEventSubscriptionOptions,
  getHealthOptions,
  getEventSubscriptionPreferencesOptions,
  getEventSubscriptionSessionOptions,
  listPluginsOptions,
  listEventSubscriptionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import {
  deleteEventSubscription,
  listEventDeliveries,
  previewEventSubscription,
  retryEventSubscriptionBatch,
  setEventSubscriptionPreferences,
  setEventSubscriptionSecret,
} from "../api/generated/sdk.gen";
import type {
  EventSubscription,
  EventDeliveryData,
  EventSubscriptionSession,
} from "../api/generated/types.gen";
import { Confirm } from "../components/confirm";
import { Failure, Loading } from "../components/feedback";
import { Field, Textarea } from "../components/form";
import { CopyChip } from "../components/integrations/workbench";
import { accountWebhook } from "../components/integrations/event-catalog";
import { EventEditor, EventStatus } from "../components/integrations/events-workbench";
import { PluginEditDialog, PluginSecretDialog } from "../components/integrations/plugin-form";
import { FramedPage, Note, Panel, Section } from "../components/page";
import { Button, buttonVariants } from "../components/ui/button";
import { sessionTime } from "../lib/sessions";

export function EventPage({ subscriptionId }: { subscriptionId: string }) {
  const query = useQuery({
    ...getEventSubscriptionOptions({ path: { subscriptionId } }),
    refetchInterval: 10000,
  });

  const session = useQuery({
    ...getEventSubscriptionSessionOptions({ path: { subscriptionId } }),
    refetchInterval: 10000,
  });

  const archived = query.isError && session.data?.readOnly;

  return (
    <FramedPage headerTitle="Event" title={query.data?.name ?? "Event"} description={query.data?.plugin}>
      <Link
        to="/integrations"
        search={{ section: "events" }}
        className={buttonVariants({ variant: "ghost", size: "sm" })}
      >
        Back to Events
      </Link>
      {archived ? (
        <Panel className="space-y-3 p-4">
          <p className="text-sm text-muted-foreground">
            This subscription was deleted. Its recorded events and Event Session are read-only.
          </p>
          <EventSessionLink subscriptionId={subscriptionId} session={session.data} />
        </Panel>
      ) : query.data ? (
        <EventDetails key={subscriptionId} subscription={query.data} session={session.data} />
      ) : query.isPending || session.isPending ? (
        <Loading />
      ) : (
        <Failure
          title="Could not load Event"
          error={query.error ?? session.error}
          retry={() => {
            void query.refetch();
            void session.refetch();
          }}
        />
      )}
      {archived || query.data ? <EventHistory subscriptionId={subscriptionId} /> : null}
    </FramedPage>
  );
}

function EventSessionLink({
  subscriptionId,
  session,
}: {
  subscriptionId: string;
  session: Pick<EventSubscriptionSession, "botId" | "sessionId"> | undefined;
}) {
  if (!session) return null;

  return (
    <Link
      to="/b/$botId/event/$sessionId"
      params={{ botId: session.botId, sessionId: String(session.sessionId) }}
      search={{ subscriptionId }}
      className={buttonVariants({ variant: "outline", size: "sm" })}
    >
      Open Event Session
    </Link>
  );
}

function EventDetails({
  subscription,
  session,
}: {
  subscription: EventSubscription;
  session: EventSubscriptionSession | undefined;
}) {
  const path = { subscriptionId: subscription.id };
  const health = useQuery(getHealthOptions());
  const account = health.data?.manageUsers !== undefined;
  const plugins = useQuery({ ...listPluginsOptions(), enabled: health.isSuccess && !account });

  const plugin = account
    ? subscription.plugin === "webhook"
      ? accountWebhook
      : undefined
    : plugins.data?.installed.find((item) => item.manifest.name === subscription.plugin);

  const module = plugin?.manifest.events;
  const client = useQueryClient();
  const [dialog, setDialog] = useState<"settings" | "delete" | "preferences" | "preview">();
  const [secret, setSecret] = useState<string>();
  const close = () => setDialog(undefined);

  const refresh = async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: getEventSubscriptionOptions({ path }).queryKey }),
      client.invalidateQueries({ queryKey: listEventSubscriptionsOptions().queryKey }),
      client.invalidateQueries({ queryKey: getEventSubscriptionSessionOptions({ path }).queryKey }),
    ]);
  };

  const remove = useMutation({
    mutationFn: () => deleteEventSubscription({ path, throwOnError: true }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  const retry = useMutation({
    mutationFn: () => retryEventSubscriptionBatch({ path, throwOnError: true }),
    onSuccess: refresh,
  });

  return (
    <>
      <Panel className="space-y-3 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <EventStatus subscription={subscription} />
          <EventSessionLink subscriptionId={subscription.id} session={session} />
        </div>
        {subscription.lastError ? <Note tone="warn">{subscription.lastError}</Note> : null}
        {subscription.processingReason ? <Note tone="warn">{subscription.processingReason}</Note> : null}
        {subscription.lastRun !== undefined ? (
          <p className="text-sm text-muted-foreground">Last intake {sessionTime(subscription.lastRun)}</p>
        ) : null}
        {subscription.hookPath ? (
          <CopyChip
            value={
              location.origin === "null" || location.hostname === "local.dex.internal"
                ? subscription.hookPath
                : location.origin + subscription.hookPath
            }
            ariaLabel="Webhook URL"
          />
        ) : null}
        <div className="flex flex-wrap gap-2">
          {plugin ? (
            <Button variant="outline" size="sm" onClick={() => setDialog("settings")}>
              Edit Event
            </Button>
          ) : null}
          <Button variant="outline" size="sm" onClick={() => setDialog("preferences")}>
            Event preferences
          </Button>
          {module?.poll ? (
            <Button
              variant="outline"
              size="sm"
              disabled={!subscription.enabled || !plugin?.enabled}
              onClick={() => setDialog("preview")}
            >
              Preview poll
            </Button>
          ) : null}
          {subscription.processingStatus === "failed" ? (
            <Button
              variant="outline"
              size="sm"
              disabled={retry.isPending || !subscription.enabled}
              onClick={() => retry.mutate()}
            >
              Retry batch
            </Button>
          ) : null}
          {module?.config.secrets.map((name) => (
            <Button key={name} variant="outline" size="sm" onClick={() => setSecret(name)}>
              Set {name}
              {subscription.configuredSecrets.includes(name) ? " · Saved" : ""}
            </Button>
          ))}
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              remove.reset();
              setDialog("delete");
            }}
          >
            Delete Event
          </Button>
        </div>
        {retry.isError ? <Failure title="Could not retry the batch" error={retry.error} /> : null}
        {plugins.isError ? (
          <Failure
            title="Could not load plugin settings"
            error={plugins.error}
            retry={() => void plugins.refetch()}
          />
        ) : null}
      </Panel>
      {dialog === "settings" && plugin ? (
        <EventEditor
          plugin={plugin}
          account={account}
          builtin={
            account || !!plugins.data?.builtins.some((item) => item.manifest.name === subscription.plugin)
          }
          subscription={subscription}
          close={close}
        />
      ) : null}
      {dialog === "preferences" ? (
        <EventPreferencesDialog subscriptionId={subscription.id} close={close} />
      ) : null}
      {dialog === "preview" ? <PreviewDialog subscriptionId={subscription.id} close={close} /> : null}
      {dialog === "delete" ? (
        <Confirm
          title={`Delete ${subscription.name}`}
          description="Dex stops intake and processing and deletes the credentials. Recorded events and the Event Session stay readable."
          confirmLabel="Delete Event"
          onCancel={close}
          pending={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
      {secret ? (
        <PluginSecretDialog
          secret={secret}
          close={() => setSecret(undefined)}
          save={async (value) => {
            await setEventSubscriptionSecret({
              path: { ...path, secret },
              body: { value },
              throwOnError: true,
            });
            await refresh();
          }}
        />
      ) : null}
    </>
  );
}

function EventHistory({ subscriptionId }: { subscriptionId: string }) {
  const history = useInfiniteQuery({
    queryKey: ["event-deliveries", subscriptionId],
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const { data } = await listEventDeliveries({
        path: { subscriptionId },
        query: { beforeSeq: pageParam || undefined },
        signal,
        throwOnError: true,
      });

      return data;
    },
    getNextPageParam: (page) => page.nextBeforeSeq,
  });

  const entries = history.data?.pages.flatMap((page) => page.events) ?? [];

  return (
    <Section title="Recorded events">
      <Button
        variant="outline"
        size="sm"
        disabled={history.isFetching}
        onClick={() => void history.refetch()}
      >
        Refresh events
      </Button>
      {history.isPending ? <Loading bare rows={2} /> : null}
      {history.isError ? (
        <Failure title="Could not load events" error={history.error} retry={() => void history.refetch()} />
      ) : null}
      {history.isSuccess && entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">No events recorded.</p>
      ) : null}
      {entries.length ? (
        <Panel>
          <ul className="divide-y divide-border">
            {entries.map((event) => (
              <EventDeliveryRow key={event.id} event={event} />
            ))}
          </ul>
        </Panel>
      ) : null}
      {history.hasNextPage ? (
        <Button
          variant="outline"
          size="sm"
          disabled={history.isFetching}
          onClick={() => void history.fetchNextPage()}
        >
          Load older events
        </Button>
      ) : null}
    </Section>
  );
}

export function EventDeliveryRow({ event }: { event: EventDeliveryData }) {
  const url = event.url && URL.canParse(event.url) ? new URL(event.url) : undefined;

  return (
    <li className="space-y-1 px-4 py-3 text-sm break-words">
      <div className="flex flex-wrap gap-x-2 gap-y-1 text-xs text-muted-foreground">
        <span>{event.type}</span>
        {event.author?.login ? <span>{event.author.login}</span> : null}
        <time dateTime={new Date(event.occurredAt).toISOString()}>{sessionTime(event.occurredAt)}</time>
      </div>
      {event.title ? (
        <p className="font-medium">{event.title}</p>
      ) : event.objects.length ? (
        <p className="font-medium">{event.objects.map(({ type, key }) => `${type} ${key}`).join(" · ")}</p>
      ) : null}
      {event.summary ? <p className="whitespace-pre-wrap">{event.summary}</p> : null}
      {url?.protocol === "https:" && !url.username && !url.password ? (
        <a
          href={url.href}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center text-muted-foreground underline dex-touch-row"
        >
          Open on {url.host}
        </a>
      ) : null}
    </li>
  );
}

function PreviewDialog({ subscriptionId, close }: { subscriptionId: string; close: () => void }) {
  const preview = useMutation({
    mutationFn: () => previewEventSubscription({ path: { subscriptionId }, throwOnError: true }),
  });

  const events = preview.data?.data.events;

  return (
    <PluginEditDialog
      title="Preview poll"
      description="Read one page without recording events or moving the cursor."
      label="Read preview"
      pending={preview.isPending}
      onClose={close}
      onSave={() => preview.mutate()}
    >
      {preview.isError ? <Failure title="Could not read preview" error={preview.error} /> : null}
      {events?.length ? (
        <ul className="divide-y divide-border">
          {events.map((event) => (
            <EventDeliveryRow key={event.changeKey} event={event} />
          ))}
        </ul>
      ) : events ? (
        <p className="text-sm text-muted-foreground">The poll returned no events.</p>
      ) : null}
    </PluginEditDialog>
  );
}

function EventPreferencesDialog({ subscriptionId, close }: { subscriptionId: string; close: () => void }) {
  const path = { subscriptionId };
  const options = getEventSubscriptionPreferencesOptions({ path });
  const preferences = useQuery(options);
  const [draft, setDraft] = useState<string>();
  const text = draft ?? preferences.data?.text ?? "";
  const client = useQueryClient();

  const save = useMutation({
    mutationFn: () => setEventSubscriptionPreferences({ path, body: { text }, throwOnError: true }),
    onSuccess: ({ data }) => {
      client.setQueryData(options.queryKey, data);
      close();
    },
  });

  return (
    <PluginEditDialog
      title="Event preferences"
      description="Guide what this Event Session reports to Main. These preferences apply to future batches."
      label="Save preferences"
      pending={save.isPending}
      error={save.error}
      disabled={!preferences.isSuccess}
      onClose={close}
      onSave={() => save.mutate()}
    >
      {preferences.isPending ? <Loading bare rows={1} /> : null}
      {preferences.isError ? (
        <Failure
          title="Could not load preferences"
          error={preferences.error}
          retry={() => void preferences.refetch()}
        />
      ) : null}
      {preferences.data ? (
        <Field label="Owner preferences">
          {({ id }) => (
            <Textarea id={id} rows={6} value={text} onChange={(event) => setDraft(event.target.value)} />
          )}
        </Field>
      ) : null}
    </PluginEditDialog>
  );
}
