import { ArchiveView } from "./archive-view";
import { EventEditor, EventRows } from "./events-workbench";
import { ArrowLeft, ChevronRight, Rss } from "lucide-react";
import { botLabel, toolAudience, ScopePicker, toolScope, ManageScope } from "./plugin-scope";
import { useListKeyboard } from "../../lib/use-list-keyboard";
import { useRef, useState, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronDown, Plus, FolderOpen, Upload } from "lucide-react";
import {
  listBotsOptions,
  listBotPluginToolsOptions,
  listPluginLogsOptions,
  listPluginsOptions,
  listEventSubscriptionsOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import {
  deletePlugin,
  installPlugin,
  setBotPluginTools,
  setPluginEnabled,
  setPluginToolsConfig,
  setPluginToolsSecret,
} from "../../api/generated/sdk.gen";
import type {
  BotPluginToolRef,
  InstalledPlugin,
  PluginLogEntry,
  PluginManifest,
  PluginReloadStatus,
} from "../../api/generated/types.gen";
import { AgentRequest } from "./plugin-request";
import { Select } from "../form";
import { Confirm } from "../confirm";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Note, Section } from "../page";
import { Button, buttonVariants } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { PluginEditDialog, PluginSecretDialog } from "./plugin-form";
import { useConfigEditor } from "./config-editor";
import { PluginSourceViewer, readPluginUpload } from "./plugin-source";
import { WorkbenchEmpty, WorkbenchSearch, WorkbenchSurface } from "./workbench";

export function UploadButtons({ pending, upload }: { pending: boolean; upload: (files: File[]) => void }) {
  const fileInput = useRef<HTMLInputElement>(null);
  const directoryInput = useRef<HTMLInputElement>(null);

  return (
    <div className="flex flex-wrap gap-2">
      {(
        [
          { label: "file", ref: fileInput, Icon: Upload },
          { label: "directory", ref: directoryInput, Icon: FolderOpen },
        ] as const
      ).map(({ label, ref, Icon }) => (
        <div key={label}>
          <Button
            aria-label={`Upload ${label}`}
            variant="outline"
            size="sm"
            className="rounded-lg max-sm:min-h-11"
            disabled={pending}
            onClick={() => ref.current?.click()}
          >
            <Icon aria-hidden />
            Upload {label}
          </Button>
          <input
            ref={ref}
            aria-label={`Upload a plugin ${label}`}
            type="file"
            accept={label === "file" ? ".ts,.js" : undefined}
            webkitdirectory={label === "directory" ? "" : undefined}
            disabled={pending}
            hidden
            onChange={(event) => {
              const files = Array.from(event.target.files ?? []);
              event.target.value = "";

              if (files.length) upload(files);
            }}
          />
        </div>
      ))}
    </div>
  );
}

export function useRefreshPlugins() {
  const client = useQueryClient();

  return () =>
    Promise.all([
      client.invalidateQueries({ queryKey: listPluginsOptions().queryKey }),
      client.invalidateQueries({ queryKey: listEventSubscriptionsOptions().queryKey }),
      client.invalidateQueries({ queryKey: [{ _id: "listBotPluginTools" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getEventSubscription" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getEventSubscriptionSession" }] }),
    ]);
}

export function PluginsWorkbench({
  heading,
  initialSearch,
  target,
}: {
  initialSearch?: string;
  target?: string;
  heading?: RefObject<HTMLHeadingElement | null>;
}) {
  const query = useQuery({ ...listPluginsOptions(), refetchInterval: 5000 });
  const [adding, setAdding] = useState(false);
  const events = useQuery({ ...listEventSubscriptionsOptions(), refetchInterval: 5000 });
  const [search, setSearch] = useState(initialSearch ?? "");
  const refresh = useRefreshPlugins();
  const [editing, edit] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const list = useListKeyboard({ search: inputRef });

  const installed = new Map(query.data?.installed.map((plugin) => [plugin.manifest.name, plugin]));
  const builtins = new Map(query.data?.builtins.map(({ manifest }) => [manifest.name, manifest]));
  const reloads = new Map(query.data?.reloads?.map((reload) => [reload.name, reload]));
  const filter = search.trim().toLowerCase();

  const names = [...new Set([...installed.keys(), ...builtins.keys(), ...reloads.keys()])].filter((name) =>
    [
      name,
      ...((installed.get(name)?.manifest ?? builtins.get(name))?.tools?.definitions ?? []).map(
        (tool) => tool.name,
      ),
    ].some((value) => value.toLowerCase().includes(filter)),
  );

  const selected =
    initialSearch && (installed.has(initialSearch) || builtins.has(initialSearch))
      ? initialSearch
      : undefined;

  const active = selected ? installed.get(selected) : undefined;
  const builtin = selected ? builtins.get(selected) : undefined;
  const manifest = active?.manifest ?? builtin;
  const view = builtin?.events?.view;

  if (selected && manifest?.events)
    return (
      <div className="min-w-0 space-y-5 pb-20">
        <div className="flex items-center gap-3">
          <Link
            className={buttonVariants({ variant: "ghost", size: "sm" })}
            to="/integrations"
            search={{ section: "plugins", target }}
          >
            <ArrowLeft />
            Plugins
          </Link>
          <h2 ref={heading} tabIndex={-1} className="flex items-center gap-2 text-xl font-semibold break-all">
            {view ? <Rss className="size-5" /> : null}
            {serviceName(selected)}
          </h2>
        </div>
        {view ? (
          <ArchiveView
            name={selected}
            primary={view.primary}
            disabled={active?.enabled === false}
            refresh={async () => {
              await refresh();
            }}
          />
        ) : (
          <>
            <Button disabled={!builtin && !active?.enabled} onClick={() => edit(true)}>
              Add subscription
            </Button>
            {editing ? (
              <EventEditor
                plugin={{ manifest }}
                builtin={!!builtin}
                target={target}
                close={() => edit(false)}
              />
            ) : null}
            {events.isError ? (
              <Failure title="Could not load subscriptions" error={events.error} />
            ) : events.data ? (
              <EventRows rows={events.data.events.filter((e) => e.plugin === selected)} />
            ) : (
              <Loading rows={1} />
            )}
          </>
        )}
        <details className="border-t py-3">
          <summary className="cursor-pointer text-sm font-medium">Plugin settings</summary>
          <ul>
            <PluginRow
              name={selected}
              plugin={active}
              builtin={builtin}
              reload={reloads.get(selected)}
              eventBots={events.data?.events
                .filter((e) => e.plugin === selected && e.enabled)
                .map((e) => e.botId)}
              detail
            />
          </ul>
        </details>
      </div>
    );

  return (
    <div ref={list} className="space-y-5 pb-20">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        Plugins
      </h2>
      {query.isPending ? <Loading rows={3} /> : null}
      {query.isError ? (
        <Failure title="Could not load plugins" error={query.error} retry={() => void query.refetch()} />
      ) : null}
      {query.data && !query.data.available ? <Note tone="warn">The plugin host is unavailable.</Note> : null}
      {query.data?.available ? (
        <>
          <div className="flex items-center justify-between gap-2">
            <WorkbenchSearch
              id="plugins-search"
              inputRef={inputRef}
              label="Search plugins"
              placeholder="Filter plugins…"
              value={search}
              onChange={setSearch}
              className="min-w-0 max-w-72"
            />
            <Button onClick={() => setAdding(true)}>
              <Plus aria-hidden />
              Add Plugin
            </Button>
          </div>
          {adding ? <AddPlugin builtins={builtins} initial={search} close={() => setAdding(false)} /> : null}
          {names.length ? (
            <WorkbenchSurface>
              <ul aria-label="Plugins" className="divide-y divide-border">
                {names.map((name) => (
                  <PluginRow
                    key={name}
                    target={target}
                    name={name}
                    plugin={installed.get(name)}
                    builtin={builtins.get(name)}
                    reload={reloads.get(name)}
                    eventBots={events.data?.events
                      .filter((e) => e.plugin === name && e.enabled)
                      .map((e) => e.botId)}
                  />
                ))}
              </ul>
            </WorkbenchSurface>
          ) : (
            <WorkbenchEmpty
              title={filter ? "No matching plugins" : "No plugins installed"}
              description={filter ? "Change your search to see more plugins." : null}
            />
          )}
        </>
      ) : null}
    </div>
  );
}

function builtinPath(manifest: PluginManifest) {
  return manifest.native ? `builtin/${manifest.name}/plugin.json` : `builtin/${manifest.name}.ts`;
}

function AddPlugin({
  builtins,
  initial,
  close,
}: {
  builtins: Map<string, PluginManifest>;
  initial: string;
  close: () => void;
}) {
  const [source, setSource] = useState<string | File[]>("");
  const [scope, setScope] = useState("");
  const [view, setView] = useState<"source" | "Tool" | "Event">();
  const refresh = useRefreshPlugins();
  const builtin = Array.isArray(source) ? undefined : builtins.get(source);

  const install = useMutation({
    mutationFn: async () =>
      installPlugin({
        body: {
          ...(Array.isArray(source) ? await readPluginUpload(source) : { builtin: source }),
          toolScope: toolScope(scope),
        },
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  if (view === "source" && builtin)
    return <PluginSourceViewer path={builtinPath(builtin)} close={() => setView(undefined)} />;

  if (view && view !== "source")
    return <AgentRequest kind={view} initial={initial.trim()} close={() => setView(undefined)} />;

  return (
    <AdaptiveOverlay
      title="Add Plugin"
      onClose={close}
      pending={install.isPending}
      footer={
        <>
          <Button variant="secondary" disabled={install.isPending} onClick={close}>
            Cancel
          </Button>
          <Button disabled={!source || install.isPending} onClick={() => install.mutate()}>
            {builtin ? "Install " + builtin.name : "Install plugin"}
          </Button>
        </>
      }
    >
      <div className="space-y-4 text-sm">
        <label className="block space-y-1">
          Built-in plugin
          <Select
            value={builtin?.name ?? ""}
            disabled={install.isPending}
            onChange={(e) => {
              install.reset();
              setSource(e.target.value);
            }}
          >
            <option value="">Choose a plugin</option>
            {[...builtins.keys()].map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </Select>
        </label>
        {builtin ? (
          <Button variant="outline" size="sm" onClick={() => setView("source")}>
            View {builtinPath(builtin)}
          </Button>
        ) : null}
        <UploadButtons
          pending={install.isPending}
          upload={(files) => {
            install.reset();
            setSource(files);
          }}
        />
        {Array.isArray(source) ? (
          <p className="break-all">{source[0]?.webkitRelativePath.split("/")[0] || source[0]?.name}</p>
        ) : null}
        {source ? (
          !builtin || builtin.tools ? (
            <ScopePicker
              value={scope}
              change={setScope}
              pending={install.isPending}
              description={builtin?.native?.scopeDescription}
            />
          ) : (
            <p>Events only. Add subscriptions separately.</p>
          )
        ) : (
          <div className="space-y-2 border-t border-border pt-4">
            <p>Create with Agent</p>
            <div className="flex gap-2">
              {(["Tool", "Event"] as const).map((kind) => (
                <Button key={kind} variant="outline" onClick={() => setView(kind)}>
                  Create {kind}
                </Button>
              ))}
            </div>
          </div>
        )}
        {install.isError ? <Failure title="Could not install plugin" error={install.error} /> : null}
      </div>
    </AdaptiveOverlay>
  );
}

type PluginDialog =
  | { kind: "config" | "delete" | "logs" }
  | { kind: "file"; path: string }
  | { kind: "secret"; name: string };

function serviceName(name: string) {
  return (
    new Map([
      ["rss", "RSS"],
      ["github", "GitHub"],
      ["webhook", "Webhook"],
    ]).get(name) ?? name
  );
}

function PluginRow({
  detail = false,
  target,
  name,
  plugin,
  builtin,
  reload,
  eventBots,
}: {
  name: string;
  plugin?: InstalledPlugin;
  builtin?: PluginManifest;
  reload?: PluginReloadStatus;
  eventBots?: string[];
  detail?: boolean;
  target?: string;
}) {
  const [expanded, setExpanded] = useState(detail);
  const access = plugin?.tools?.access ?? [];

  const varies = access.some(
    (item) => item.shared !== access[0].shared || item.botIds.join(",") !== access[0].botIds.join(","),
  );

  const first = access[0];
  const bots = useQuery(listBotsOptions());
  const botName = (id: string) => botLabel(bots.data?.bots, id);
  const [selectedBot, setSelectedBot] = useState("");

  const audience = varies ? "Varies by tool" : first ? toolAudience(first, bots.data?.bots) : "No tools";

  const [dialog, setDialog] = useState<PluginDialog>();
  const close = () => setDialog(undefined);
  const refresh = useRefreshPlugins();
  const path = { name };
  const manifest = plugin?.manifest ?? builtin;
  const files = reload?.files?.length ? reload.files : builtin ? [builtinPath(builtin)] : [];

  const toggle = useMutation({
    mutationFn: (enabled: boolean) => setPluginEnabled({ path, body: { enabled }, throwOnError: true }),
    onSuccess: refresh,
  });

  const remove = useMutation({
    mutationFn: () => deletePlugin({ path, throwOnError: true }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  return (
    <li className="space-y-3 p-3 sm:p-4">
      <div className="grid grid-cols-[1fr_auto] items-center gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
        <div className="min-w-0">
          <h3 className="break-all font-medium">
            {manifest?.events && !detail ? (
              <Link
                to="/integrations"
                search={{ section: "plugins", plugin: name, target }}
                className="inline-flex items-center gap-2 hover:underline"
              >
                {builtin?.events?.view ? <Rss className="size-4" /> : null}
                {serviceName(name)}
              </Link>
            ) : (
              serviceName(name)
            )}
          </h3>
          <p className="text-sm text-muted-foreground">
            {[
              manifest?.tools &&
                (manifest.tools.definitions.length === 1
                  ? "1 tool"
                  : manifest.tools.definitions.length + " tools"),
              builtin?.events?.view ? "Feed archive" : manifest?.events && "Events",
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
        <div className="col-span-2 row-start-2 break-words text-sm text-muted-foreground sm:col-span-1 sm:col-start-2 sm:row-start-1">
          {!plugin && builtin ? (
            builtin.events?.view ? (
              "Subscribe to a feed"
            ) : (
              "Available"
            )
          ) : plugin?.enabled ? (
            <>
              {plugin.tools ? <p>Tools · {audience}</p> : null}
              {manifest?.events ? (
                <p>
                  Events ·{" "}
                  {eventBots
                    ? [...new Set(eventBots)].map(botName).join(", ") || "No active subscriptions"
                    : "Unknown"}
                </p>
              ) : null}
            </>
          ) : (
            "No active access"
          )}
        </div>
        <div className="flex items-center gap-2">
          {reload?.status === "error" ? <StatusBadge status="failed" label="Reload failed" /> : null}
          {reload?.status === "missing" ? <StatusBadge status="blocked" label="Source missing" /> : null}
          {plugin ? (
            <>
              <StatusBadge
                status={plugin.enabled ? "done" : "idle"}
                label={plugin.enabled ? "Enabled" : "Disabled"}
              />
              <Switch
                aria-label={`Enable ${name}`}
                checked={plugin.enabled}
                disabled={toggle.isPending}
                onCheckedChange={(enabled) => toggle.mutate(enabled)}
              />
            </>
          ) : null}
          {detail ? null : manifest?.events ? (
            <Link
              data-list-row
              aria-label={"Open " + serviceName(name)}
              className={buttonVariants({ variant: "ghost", size: "icon" })}
              to="/integrations"
              search={{ section: "plugins", plugin: name, target }}
            >
              <ChevronRight />
            </Link>
          ) : (
            <Button
              data-list-row
              size="sm"
              variant="ghost"
              aria-label={"Details for " + name}
              aria-expanded={expanded}
              onClick={() => setExpanded(!expanded)}
            >
              <ChevronDown aria-hidden className={expanded ? "rotate-180" : ""} />
            </Button>
          )}
        </div>
      </div>
      {toggle.isError ? <Failure title="Could not change plugin status" error={toggle.error} /> : null}
      {expanded ? (
        <div className="space-y-4 border-t border-border pt-3">
          <p className="text-sm text-muted-foreground">Version {manifest?.version}</p>
          {plugin?.tools ? (
            <ManageScope
              description={manifest?.native?.scopeDescription}
              name={name}
              tools={plugin.tools}
              refresh={refresh}
            />
          ) : null}
          {reload?.error ? <Failure title="Could not reload the source" error={reload.error} /> : null}
          {plugin?.tools ? (
            <div className="space-y-2">
              <label className="block space-y-1 text-sm">
                Individual tool access
                <Select value={selectedBot} onChange={(e) => setSelectedBot(e.target.value)}>
                  <option value="">Choose a Bot</option>
                  {bots.data?.bots
                    .filter((bot) => bot.id)
                    .map((bot) => (
                      <option key={bot.id} value={bot.id}>
                        {bot.id && botName(bot.id)}
                      </option>
                    ))}
                </Select>
              </label>
              <p className="text-sm text-muted-foreground">
                {manifest?.native?.accessDescription ??
                  `Bots share tool settings and credentials${plugin.tools.identity ? " · " + plugin.tools.identity : ""}.`}
              </p>
              {selectedBot ? (
                <BotPluginsWorkbench key={selectedBot} botId={selectedBot} pluginName={name} />
              ) : null}
            </div>
          ) : null}
          <div className="flex flex-wrap gap-2">
            {files.map((file) => (
              <Button
                key={file}
                variant="ghost"
                size="sm"
                aria-label={`View ${file}`}
                className="h-auto min-h-8 max-w-full whitespace-normal break-all"
                onClick={() => setDialog({ kind: "file", path: file })}
              >
                {files.length === 1 ? "View source" : file}
              </Button>
            ))}
            {plugin ? (
              <>
                <Button size="sm" variant="outline" onClick={() => setDialog({ kind: "logs" })}>
                  Logs
                </Button>
                {manifest?.tools ? (
                  <Button size="sm" variant="outline" onClick={() => setDialog({ kind: "config" })}>
                    Tools config
                  </Button>
                ) : null}
              </>
            ) : null}
            {plugin || (reload && !builtin) ? (
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  remove.reset();
                  setDialog({ kind: "delete" });
                }}
              >
                Delete plugin
              </Button>
            ) : null}
          </div>
          {plugin && manifest?.tools?.config.secrets.length ? (
            <div className="flex flex-wrap items-center gap-2 rounded-lg bg-muted p-3">
              <h4 className="text-sm font-medium">Tool credentials</h4>
              {manifest.tools.config.secrets.map((secret) => (
                <Button
                  key={secret}
                  size="sm"
                  variant="outline"
                  onClick={() => setDialog({ kind: "secret", name: secret })}
                >
                  Set {secret}
                  {plugin.tools?.configuredSecrets.includes(secret) ? " · Saved" : ""}
                </Button>
              ))}
            </div>
          ) : null}
          {!selectedBot && plugin && manifest?.tools ? (
            <ul className="space-y-2 break-words border-t border-border pt-3 text-sm">
              {manifest.tools.definitions.map((tool) => (
                <li key={tool.name}>
                  <span className="font-mono">
                    {name}_{tool.name}
                  </span>
                  <p className="text-muted-foreground">{tool.description}</p>
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}
      {dialog?.kind === "file" ? <PluginSourceViewer path={dialog.path} close={close} /> : null}
      {dialog?.kind === "logs" ? <PluginLogs name={name} close={close} /> : null}
      {dialog?.kind === "config" && plugin ? <ToolsConfig plugin={plugin} close={close} /> : null}
      {dialog?.kind === "delete" ? (
        <Confirm
          title={`Delete ${name}`}
          description={
            name === "email"
              ? "Dex removes Email, saved email for all Bots, subscriptions, grants, and credentials. Recorded events and Event Sessions stay available."
              : "Dex removes the plugin, its uploaded files, stored data, subscriptions, grants, and credentials. Recorded events and Event Sessions stay available."
          }
          confirmLabel="Delete plugin"
          onCancel={close}
          pending={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
      {dialog?.kind === "secret" ? (
        <PluginSecretDialog
          secret={dialog.name}
          close={close}
          save={async (value) => {
            await setPluginToolsSecret({
              path: { ...path, secret: dialog.name },
              body: { value },
              throwOnError: true,
            });
            await refresh();
          }}
        />
      ) : null}
    </li>
  );
}

function ToolsConfig({ plugin, close }: { plugin: InstalledPlugin; close: () => void }) {
  const settings = plugin.manifest.tools?.config;
  const stored = plugin.tools?.config;

  const { editor, valid, config } = useConfigEditor(
    settings?.schema,
    stored && Object.keys(stored).length ? stored : undefined,
  );

  const refresh = useRefreshPlugins();

  const save = useMutation({
    mutationFn: () =>
      setPluginToolsConfig({
        path: { name: plugin.manifest.name },
        body: config,
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  return (
    <PluginEditDialog
      title={`${plugin.manifest.name} Tools config`}
      label="Save config"
      description="These settings apply to all Bots that use these tools."
      disabled={!valid}
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => save.mutate()}
    >
      {editor}
      {settings?.secrets.length ? (
        <p className="break-words text-sm text-muted-foreground">
          Set credentials separately on the plugin card ({settings.secrets.join(", ")}).
        </p>
      ) : null}
    </PluginEditDialog>
  );
}

function PluginLogs({ name, close }: { name: string; close: () => void }) {
  const logs = useQuery({
    ...listPluginLogsOptions({ path: { name } }),
    refetchOnMount: "always",
  });

  const entries = new Map<string, { entry: PluginLogEntry; count: number }>();

  for (const entry of logs.data ?? []) {
    const key = JSON.stringify([entry.timestamp, entry.level, entry.message]);
    const existing = entries.get(key);

    if (existing) existing.count++;
    else entries.set(key, { entry, count: 1 });
  }

  return (
    <AdaptiveOverlay
      title={`${name} logs`}
      onClose={close}
      footer={
        <>
          <Button variant="secondary" disabled={logs.isFetching} onClick={() => void logs.refetch()}>
            Refresh logs
          </Button>
          <Button onClick={close}>Done</Button>
        </>
      }
    >
      {logs.isPending ? <Loading /> : null}
      {logs.isError ? <Failure title="Could not load logs" error={logs.error} /> : null}
      {entries.size ? (
        <ol className="divide-y divide-border">
          {Array.from(entries, ([key, { entry, count }]) => {
            const time = new Date(entry.timestamp);

            const status =
              entry.level === "error" ? "failed" : entry.level === "warn" ? "needs_attention" : "idle";

            return (
              <li key={key} className="space-y-2 py-3">
                <div className="flex flex-wrap items-center gap-2">
                  <StatusBadge status={status} label={entry.level} />
                  <time className="text-xs text-muted-foreground" dateTime={time.toISOString()}>
                    {time.toLocaleString()}
                  </time>
                  {count > 1 ? <span className="text-xs text-muted-foreground">{count} entries</span> : null}
                </div>
                <p className="whitespace-pre-wrap break-words font-mono text-sm">{entry.message}</p>
              </li>
            );
          })}
        </ol>
      ) : logs.isSuccess ? (
        <p className="text-sm text-muted-foreground">No recent logs.</p>
      ) : null}
    </AdaptiveOverlay>
  );
}

export function BotPluginsWorkbench({ botId, pluginName }: { botId: string; pluginName?: string }) {
  const path = { botId };
  const options = listBotPluginToolsOptions({ path });
  const query = useQuery(options);
  const client = useQueryClient();

  const save = useMutation({
    mutationFn: async ({ target, selected }: { target: BotPluginToolRef; selected: boolean }) => {
      const current = await client.fetchQuery({ ...options, staleTime: 0 });

      const expected = current.tools
        .filter((item) => item.selected)
        .map(({ plugin, tool }) => ({ plugin, tool }));

      const tools = expected.filter((item) => item.plugin !== target.plugin || item.tool !== target.tool);

      if (selected) tools.push(target);

      return setBotPluginTools({ path, body: { expected, tools }, throwOnError: true });
    },
    onSuccess: async ({ data }) => {
      client.setQueryData(options.queryKey, data);
      await client.invalidateQueries({ queryKey: listPluginsOptions().queryKey });
    },
  });

  if (query.isError)
    return <Failure title="Could not load tools" error={query.error} retry={() => void query.refetch()} />;

  if (!query.data) return <Loading />;

  const tools = query.data.tools.filter((item) => !pluginName || item.plugin === pluginName);

  return (
    <Section title="Plugin tools">
      {tools.length ? (
        <WorkbenchSurface>
          <ul className="divide-y divide-border">
            {tools.map((item) => (
              <li key={`${item.plugin}/${item.tool}`} className="flex items-start justify-between gap-4 p-4">
                <div className="min-w-0 space-y-1 break-words text-sm">
                  <p className="font-mono font-medium">
                    {item.plugin}_{item.tool}
                  </p>
                  <p>{item.description}</p>
                  {item.accessDescription ? (
                    <p className="text-muted-foreground">{item.accessDescription}</p>
                  ) : !pluginName ? (
                    <>
                      <p className="text-muted-foreground">
                        Identity: {item.identity || `Shared ${item.plugin} Tools credentials`}
                      </p>
                      <p className="text-muted-foreground">
                        Network:{" "}
                        {item.permissions.fetch?.origins
                          .map(({ origin, methods }) => `${origin} (${methods.join(", ")})`)
                          .join(", ") || "None"}
                      </p>
                      <p className="text-muted-foreground">
                        Credentials: {item.permissions.secrets.join(", ") || "None"}
                      </p>
                    </>
                  ) : null}
                  {!item.enabled ? <p className="text-muted-foreground">Plugin is disabled</p> : null}
                </div>
                <Switch
                  checked={item.selected}
                  disabled={save.isPending || (!item.enabled && !item.selected)}
                  aria-label={`Use ${item.plugin}_${item.tool}`}
                  onCheckedChange={(selected) =>
                    save.mutate({ target: { plugin: item.plugin, tool: item.tool }, selected })
                  }
                />
              </li>
            ))}
          </ul>
        </WorkbenchSurface>
      ) : (
        <Note>No plugin tools are installed.</Note>
      )}
      {save.isError ? <Failure title="Could not save tool selection" error={save.error} /> : null}
      {!pluginName ? (
        <Link to="/integrations" search={{ section: "plugins" }} className="text-sm underline">
          Manage plugins
        </Link>
      ) : null}
    </Section>
  );
}
