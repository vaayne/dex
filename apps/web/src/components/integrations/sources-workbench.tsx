import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  getSourceOptions,
  listBotsOptions,
  listSourcesOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import { createSource, updateSource } from "../../api/generated/sdk.gen";
import type { InstalledPlugin, Source, SourceProcessing } from "../../api/generated/types.gen";
import { Failure, Loading } from "../feedback";
import { Field, Input, Select } from "../form";
import { buttonVariants } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { ConfigField, ConfigSchema, parseConfig, PluginEditDialog } from "./plugin-form";

export function SourceRows({ plugin }: { plugin: string }) {
  const sources = useQuery({ ...listSourcesOptions(), refetchInterval: 10000 });

  if (sources.isError)
    return (
      <Failure title="Could not load Sources" error={sources.error} retry={() => void sources.refetch()} />
    );

  if (!sources.data) return <Loading bare rows={1} />;

  const rows = sources.data.sources.filter((source) => source.plugin === plugin);

  return rows.length ? (
    <ul className="divide-y divide-border">
      {rows.map((source) => (
        <li key={source.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
          <span className="min-w-0 break-words text-sm">{source.name}</span>
          <div className="flex flex-wrap items-center gap-2">
            <SourceStatus source={source} />
            <Link
              to="/integrations/sources/$sourceId"
              params={{ sourceId: source.id }}
              aria-label={`View events for ${source.name}`}
              className={buttonVariants({ variant: "ghost", size: "sm" })}
            >
              View Source
            </Link>
          </div>
        </li>
      ))}
    </ul>
  ) : (
    <p className="text-sm text-muted-foreground">No Sources yet.</p>
  );
}

export function SourceStatus({ source }: { source: Source }) {
  if (source.processingStatus === "failed")
    return <StatusBadge status="failed" label="Batch failed" tone="negative" size="sm" />;

  if (source.lastError) return <StatusBadge status="failed" label="Intake error" tone="negative" size="sm" />;

  if (!source.enabled || source.processingStatus === "paused")
    return (
      <StatusBadge
        status="idle"
        label={source.enabled ? "Processing paused" : "Off"}
        tone="neutral"
        size="sm"
      />
    );

  return (
    <StatusBadge
      status="done"
      label={source.processing.mode === "collect" ? "Collecting" : "Enabled"}
      tone="positive"
      size="sm"
    />
  );
}

export function SourceEditor({
  plugin,
  source,
  close,
}: {
  plugin: InstalledPlugin;
  source?: Source;
  close: () => void;
}) {
  const bots = useQuery({ ...listBotsOptions(), enabled: !source });
  const [pickedBot, setPickedBot] = useState("");

  const botId =
    source?.botId ??
    (pickedBot || bots.data?.bots.find((bot) => bot.id === "default")?.id || bots.data?.bots[0]?.id || "");

  const [name, setName] = useState(source?.name ?? "");
  const [enabled, setEnabled] = useState(source?.enabled ?? true);
  const [config, setConfig] = useState(JSON.stringify(source?.config ?? {}, null, 2));
  const [mode, setMode] = useState<SourceProcessing["mode"]>(source?.processing.mode ?? "collect");
  const [seconds, setSeconds] = useState(source?.processing.intervalSeconds ?? 1800);
  const client = useQueryClient();
  const validInterval = Number.isSafeInteger(seconds) && seconds >= 1;

  const save = useMutation({
    mutationFn: () => {
      const processing: SourceProcessing =
        mode === "scheduled" ? { mode, intervalSeconds: seconds } : { mode };

      const body = { name: name.trim(), enabled, config: parseConfig(config), processing };

      return source
        ? updateSource({ path: { sourceId: source.id }, body, throwOnError: true })
        : createSource({ body: { ...body, plugin: plugin.manifest.name, botId }, throwOnError: true });
    },
    onSuccess: async ({ data }) => {
      client.setQueryData(getSourceOptions({ path: { sourceId: data.id } }).queryKey, data);
      await client.invalidateQueries({ queryKey: listSourcesOptions().queryKey });
      close();
    },
  });

  return (
    <PluginEditDialog
      title={source ? "Edit Source" : "Create Source"}
      label="Save Source"
      pending={save.isPending}
      error={save.error}
      disabled={!name.trim() || !botId || (mode === "scheduled" && !validInterval)}
      onClose={close}
      onSave={() => save.mutate()}
    >
      <Field label="Source name">
        {({ id }) => (
          <Input id={id} maxLength={160} value={name} onChange={(event) => setName(event.target.value)} />
        )}
      </Field>
      {!source ? (
        <Field label="Bot" hint="Dex creates a dedicated Event Session for this Bot.">
          {({ id, describedBy }) => (
            <Select
              id={id}
              aria-describedby={describedBy}
              value={botId}
              onChange={(event) => setPickedBot(event.target.value)}
            >
              {!botId ? <option value="">Select a Bot</option> : null}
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
      <label className="flex items-center gap-2 text-sm dex-touch-row">
        <Switch checked={enabled} onCheckedChange={setEnabled} /> Enable subscription
      </label>
      <Field
        label="Event processing"
        hint="Processing runs in the Event Session and can report relevant events to Main."
      >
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
      {mode === "scheduled" ? (
        <Field label="Interval (seconds)">
          {({ id }) => (
            <Input
              id={id}
              type="number"
              min={1}
              value={seconds || ""}
              onChange={(event) => setSeconds(Number(event.target.value))}
            />
          )}
        </Field>
      ) : null}
      <ConfigField
        value={config}
        change={setConfig}
        hint="Store credentials separately after saving the subscription."
      />
      <ConfigSchema schema={plugin.manifest.sources?.config.schema} />
    </PluginEditDialog>
  );
}
