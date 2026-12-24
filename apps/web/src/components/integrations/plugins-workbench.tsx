import { useRef, useState, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { FolderOpen, Puzzle, Upload } from "lucide-react";
import {
  listBotPluginToolsOptions,
  listPluginLogsOptions,
  listPluginsOptions,
  listSourcesOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import {
  deletePlugin,
  inspectPlugin,
  installPlugin,
  setBotPluginTools,
  setPluginModuleEnabled,
  setPluginToolsConfig,
  setPluginToolsSecret,
} from "../../api/generated/sdk.gen";
import type {
  BotPluginToolRef,
  InstalledPlugin,
  PluginLogEntry,
  PluginPackageInput,
  PluginPackageView,
} from "../../api/generated/types.gen";
import { Confirm } from "../confirm";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Note, Section } from "../page";
import { Button } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { ConfigField, ConfigSchema, parseConfig, PluginEditDialog, PluginSecretDialog } from "./plugin-form";
import { ModulePermissions, PermissionChanges } from "./plugin-permissions";
import { PluginDraft, PluginSourceViewer, readPluginUpload } from "./plugin-source";
import { SourceEditor, SourceRows } from "./sources-workbench";
import { WorkbenchEmpty, WorkbenchSearch, WorkbenchSurface } from "./workbench";

type Candidate = { input: PluginPackageInput; view: PluginPackageView };

const modules = ["sources", "tools"] as const;

type ModuleName = (typeof modules)[number];

type WorkbenchDialog = { kind: "source"; path: string } | { kind: "install"; candidate: Candidate };

type PluginDialog =
  | { kind: "declaration" | "config" | "source" | "delete" | "logs" }
  | { kind: "enable"; module: ModuleName }
  | { kind: "secret"; name: string };

function useRefreshPlugins() {
  const client = useQueryClient();

  return async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: listPluginsOptions().queryKey }),
      client.invalidateQueries({ queryKey: listSourcesOptions().queryKey }),
      client.invalidateQueries({ queryKey: [{ _id: "listBotPluginTools" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getSource" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getSourceSession" }] }),
    ]);
  };
}

export function PluginsWorkbench({ heading }: { heading?: RefObject<HTMLHeadingElement | null> }) {
  const query = useQuery({ ...listPluginsOptions(), refetchInterval: 5000 });
  const refresh = useRefreshPlugins();
  const [dialog, setDialog] = useState<WorkbenchDialog>();
  const candidate = dialog?.kind === "install" ? dialog.candidate : undefined;
  const close = () => setDialog(undefined);
  const [search, setSearch] = useState("");
  const fileInput = useRef<HTMLInputElement>(null);
  const directoryInput = useRef<HTMLInputElement>(null);

  const inspect = useMutation({
    mutationFn: async (files: File[]) => {
      const input = await readPluginUpload(files);
      const { data: view } = await inspectPlugin({ body: input, throwOnError: true });

      return { input, view };
    },
    onSuccess: (result) => setDialog({ kind: "install", candidate: result }),
  });

  const install = useMutation({
    mutationFn: ({ input, view }: Candidate) =>
      installPlugin({
        body: { ...input, digest: view.digest, permissions: view.permissions },
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  const installed = query.data?.installed ?? [];
  const queryText = search.trim().toLowerCase();
  const previous = installed.find((item) => item.manifest.name === candidate?.view.manifest.name);
  const drafts = (query.data?.drafts ?? []).filter(({ name }) => name.toLowerCase().includes(queryText));

  const matches = ({ manifest }: PluginPackageView) =>
    [manifest.name, ...(manifest.tools?.definitions ?? []).map((tool) => tool.name)].some((value) =>
      value.toLowerCase().includes(queryText),
    );

  const visibleInstalled = installed.filter(matches);
  const visibleBuiltins = query.data?.builtins.filter(matches) ?? [];

  return (
    <div className="space-y-5 pb-20">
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
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="w-full max-w-72">
              <WorkbenchSearch
                id="plugins-search"
                label="Search plugins"
                placeholder="Filter plugins…"
                value={search}
                onChange={setSearch}
              />
            </div>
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
                    disabled={inspect.isPending || install.isPending}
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
                    disabled={inspect.isPending || install.isPending}
                    hidden
                    onChange={(event) => {
                      const files = Array.from(event.target.files ?? []);
                      event.target.value = "";

                      if (files.length) {
                        install.reset();
                        inspect.mutate(files);
                      }
                    }}
                  />
                </div>
              ))}
            </div>
          </div>
          {inspect.isPending ? <Loading label="Checking source" bare rows={1} /> : null}
          {inspect.isError ? <Failure title="Could not inspect the source" error={inspect.error} /> : null}
          {drafts.length ? (
            <Section title="Managed source">
              <div className="space-y-4">
                {drafts.map((draft) => (
                  <PluginDraft
                    key={draft.name}
                    draft={draft}
                    active={installed.find((plugin) => plugin.manifest.name === draft.name)}
                    refresh={refresh}
                  />
                ))}
              </div>
            </Section>
          ) : null}
          <Section title="Installed plugins">
            <div className="space-y-4">
              {visibleInstalled.map((plugin) => (
                <PluginCard key={plugin.manifest.name} plugin={plugin} />
              ))}
              {!visibleInstalled.length ? (
                <WorkbenchEmpty
                  icon={<Puzzle className="size-4" />}
                  title={queryText ? "No matching plugins" : "No plugins installed"}
                  description={
                    queryText
                      ? "Change your search to see more plugins."
                      : "Create a plugin, upload source code, or install a built-in plugin."
                  }
                />
              ) : null}
            </div>
          </Section>
          <Section title="Available plugins">
            {visibleBuiltins.length ? (
              <WorkbenchSurface>
                <ul className="divide-y divide-border">
                  {visibleBuiltins.map((view) => {
                    const { name, version, sources, tools } = view.manifest;
                    const existing = installed.find((item) => item.manifest.name === name);

                    return (
                      <li key={name} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                        <div className="min-w-0">
                          <p className="break-words font-medium">{name}</p>
                          <p className="text-sm text-muted-foreground">
                            {[version, sources && "Sources", tools && "Tools"].filter(Boolean).join(" · ")}
                          </p>
                        </div>
                        <div className="flex flex-wrap items-center gap-2">
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => setDialog({ kind: "source", path: `builtin/${name}.ts` })}
                          >
                            View source
                          </Button>
                          {existing?.digest === view.digest ? (
                            <span className="text-sm text-muted-foreground">Installed</span>
                          ) : (
                            <Button
                              variant="outline"
                              size="xs"
                              className="rounded-md px-2.5"
                              disabled={inspect.isPending || install.isPending}
                              onClick={() => {
                                install.reset();
                                setDialog({ kind: "install", candidate: { input: { builtin: name }, view } });
                              }}
                            >
                              {existing ? "Update" : "Install"} {name}
                            </Button>
                          )}
                        </div>
                      </li>
                    );
                  })}
                </ul>
              </WorkbenchSurface>
            ) : (
              <p className="text-sm text-muted-foreground">No matching built-in plugins.</p>
            )}
          </Section>
        </>
      ) : null}
      {dialog?.kind === "source" ? <PluginSourceViewer path={dialog.path} close={close} /> : null}
      {candidate ? (
        <PluginEditDialog
          title={`${previous ? "Update" : "Install"} ${candidate.view.manifest.name}`}
          label={previous ? "Confirm update" : "Confirm install"}
          description={`Review the module permissions for version ${candidate.view.manifest.version}.`}
          pending={install.isPending}
          error={install.error}
          onClose={close}
          onSave={() => install.mutate(candidate)}
        >
          {previous ? (
            <PermissionChanges before={previous} after={candidate.view} />
          ) : (
            <ModulePermissions view={candidate.view} />
          )}
        </PluginEditDialog>
      ) : null}
    </div>
  );
}

function PluginCard({ plugin }: { plugin: InstalledPlugin }) {
  const { manifest } = plugin;
  const path = { name: manifest.name };
  const refresh = useRefreshPlugins();

  const [dialog, setDialog] = useState<PluginDialog>();
  const close = () => setDialog(undefined);

  const toggle = useMutation({
    mutationFn: ({ module, enabled }: { module: ModuleName; enabled: boolean }) =>
      setPluginModuleEnabled({
        path: { ...path, module },
        body: { enabled, digest: plugin.digest },
        throwOnError: true,
      }),
    onSuccess: async (_response, { enabled }) => {
      await refresh();

      if (enabled) close();
    },
  });

  const remove = useMutation({
    mutationFn: () => deletePlugin({ path, throwOnError: true }),
    onSuccess: refresh,
  });

  return (
    <WorkbenchSurface className="divide-y divide-border">
      <div className="flex flex-wrap items-center justify-between gap-3 p-4">
        <div className="min-w-0">
          <h3 className="break-words font-semibold">{manifest.name}</h3>
          <p className="text-sm text-muted-foreground">{manifest.version}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            variant="outline"
            className="rounded-lg px-3"
            onClick={() => setDialog({ kind: "declaration" })}
          >
            Permissions
          </Button>
          <Button size="sm" variant="outline" onClick={() => setDialog({ kind: "logs" })}>
            Logs
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="rounded-lg px-3"
            onClick={() => {
              remove.reset();
              setDialog({ kind: "delete" });
            }}
          >
            Delete plugin
          </Button>
        </div>
      </div>
      {modules.map((module) => {
        if (!manifest[module]) return null;
        const label = module === "sources" ? "Sources" : "Tools";
        const enabled = plugin[module]?.enabled;

        return (
          <div key={module} className="space-y-3 p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h4 className="text-sm font-semibold">{label}</h4>
              <Button
                size="sm"
                variant="outline"
                className="rounded-lg px-3"
                disabled={toggle.isPending}
                onClick={() => {
                  if (enabled) {
                    toggle.mutate({ module, enabled: false });
                  } else {
                    toggle.reset();
                    setDialog({ kind: "enable", module });
                  }
                }}
              >
                {enabled ? "Disable" : "Enable"} {manifest.name} {label}
              </Button>
            </div>
            {module === "sources" && manifest.sources ? (
              <>
                <Button
                  size="xs"
                  variant="ghost"
                  className="rounded-md"
                  onClick={() => setDialog({ kind: "source" })}
                >
                  Create Source
                </Button>
                <SourceRows plugin={manifest.name} />
              </>
            ) : null}
            {module === "tools" && manifest.tools ? (
              <>
                <ul className="space-y-2">
                  {manifest.tools.definitions.map((tool) => (
                    <li key={tool.name} className="break-words text-sm">
                      <span className="font-mono">
                        {manifest.name}_{tool.name}
                      </span>
                      <p className="text-muted-foreground">{tool.description}</p>
                    </li>
                  ))}
                </ul>
                <div className="flex flex-wrap gap-2">
                  <Button
                    size="xs"
                    variant="outline"
                    className="rounded-md px-2.5"
                    onClick={() => setDialog({ kind: "config" })}
                  >
                    Tools config
                  </Button>
                  {manifest.tools.config.secrets.map((name) => (
                    <Button
                      key={name}
                      size="xs"
                      variant="outline"
                      className="rounded-md px-2.5"
                      onClick={() => setDialog({ kind: "secret", name })}
                    >
                      Set {name}
                      {plugin.tools?.configuredSecrets.includes(name) ? " · Saved" : ""}
                    </Button>
                  ))}
                </div>
              </>
            ) : null}
          </div>
        );
      })}
      {toggle.isError ? <Failure title="Could not change the module" error={toggle.error} /> : null}
      {dialog?.kind === "logs" ? <PluginLogs name={manifest.name} close={close} /> : null}
      {dialog?.kind === "source" ? <SourceEditor plugin={plugin} close={close} /> : null}
      {dialog?.kind === "config" ? <ToolsConfig plugin={plugin} close={close} /> : null}
      {dialog?.kind === "declaration" ? (
        <PluginEditDialog
          title={`${manifest.name} permissions`}
          label="Done"
          pending={false}
          onClose={close}
          onSave={close}
        >
          <ModulePermissions view={plugin} />
        </PluginEditDialog>
      ) : null}
      {dialog?.kind === "enable" ? (
        <PluginEditDialog
          title={`Review ${manifest.name} ${dialog.module} permissions`}
          label="Approve and enable"
          pending={toggle.isPending}
          error={toggle.error}
          onClose={close}
          onSave={() => toggle.mutate({ module: dialog.module, enabled: true })}
        >
          <ModulePermissions view={plugin} only={dialog.module} />
        </PluginEditDialog>
      ) : null}
      {dialog?.kind === "delete" ? (
        <Confirm
          title={`Delete ${manifest.name}`}
          description="Dex deletes the plugin, its subscriptions, tools, and credentials. Recorded events and Event Sessions stay available."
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
    </WorkbenchSurface>
  );
}

function ToolsConfig({ plugin, close }: { plugin: InstalledPlugin; close: () => void }) {
  const [value, setValue] = useState(JSON.stringify(plugin.tools?.config ?? {}, null, 2));
  const refresh = useRefreshPlugins();

  const save = useMutation({
    mutationFn: () =>
      setPluginToolsConfig({
        path: { name: plugin.manifest.name },
        body: parseConfig(value),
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
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => save.mutate()}
    >
      <ConfigField
        value={value}
        change={setValue}
        hint="All Bots that use these tools share this configuration."
      />
      <ConfigSchema schema={plugin.manifest.tools?.config.schema} />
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

export function BotPluginsWorkbench({ botId }: { botId: string }) {
  const path = { botId };
  const options = listBotPluginToolsOptions({ path });
  const query = useQuery(options);
  const client = useQueryClient();

  const save = useMutation({
    mutationFn: async ({ target, selected }: { target: BotPluginToolRef; selected: boolean }) => {
      const current = await client.fetchQuery({ ...options, staleTime: 0 });

      const tools = current.tools
        .filter((item) => item.selected && (item.plugin !== target.plugin || item.tool !== target.tool))
        .map(({ plugin, tool }) => ({ plugin, tool }));

      if (selected) tools.push(target);

      return setBotPluginTools({ path, body: { tools }, throwOnError: true });
    },
    onSuccess: ({ data }) => client.setQueryData(options.queryKey, data),
  });

  if (query.isError)
    return <Failure title="Could not load tools" error={query.error} retry={() => void query.refetch()} />;

  if (!query.data) return <Loading />;

  const tools = query.data.tools;

  return (
    <Section title="Plugin tools" caption="External writes require Owner approval.">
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
                  {!item.enabled ? <p className="text-muted-foreground">Tools module is off</p> : null}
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
      <Link to="/integrations" search={{ section: "plugins" }} className="text-sm underline">
        Manage plugins
      </Link>
    </Section>
  );
}
