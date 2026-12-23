import { useState, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Puzzle } from "lucide-react";
import {
  listBotPluginToolsOptions,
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
  PluginManifest,
  PluginPackageInput,
  PluginPackageView,
} from "../../api/generated/types.gen";
import { Confirm } from "../confirm";
import { Failure, Loading } from "../feedback";
import { Note, Section } from "../page";
import { Button } from "../ui/button";
import { Switch } from "../ui/switch";
import { ConfigField, ConfigSchema, parseConfig, PluginEditDialog, PluginSecretDialog } from "./plugin-form";
import { SourceEditor, SourceRows } from "./sources-workbench";
import { DrawerCard, WorkbenchEmpty, WorkbenchSearch, WorkbenchSurface } from "./workbench";

type Candidate = { input: PluginPackageInput; view: PluginPackageView };

type ModuleName = "sources" | "tools";

function useRefreshPlugins() {
  const client = useQueryClient();

  return () =>
    Promise.all([
      client.invalidateQueries({ queryKey: listPluginsOptions().queryKey }),
      client.invalidateQueries({ queryKey: listSourcesOptions().queryKey }),
      client.invalidateQueries({ queryKey: [{ _id: "listBotPluginTools" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getSource" }] }),
      client.invalidateQueries({ queryKey: [{ _id: "getSourceSession" }] }),
    ]);
}

export function PluginsWorkbench({
  heading,
  fileInputRef,
}: {
  heading?: RefObject<HTMLHeadingElement | null>;
  fileInputRef: RefObject<HTMLInputElement | null>;
}) {
  const query = useQuery(listPluginsOptions());
  const refresh = useRefreshPlugins();
  const [candidate, setCandidate] = useState<Candidate>();
  const [search, setSearch] = useState("");

  const inspect = useMutation({
    mutationFn: async (file: File) => {
      const input = { package: await encodeZip(file) };
      const { data: view } = await inspectPlugin({ body: input, throwOnError: true });

      return { input, view };
    },
    onSuccess: setCandidate,
  });

  const install = useMutation({
    mutationFn: ({ input, view }: Candidate) =>
      installPlugin({
        body: { ...input, digest: view.digest, permissions: view.permissions },
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      setCandidate(undefined);
    },
  });

  const installed = query.data?.installed ?? [];
  const queryText = search.trim().toLowerCase();
  const update = installed.some((item) => item.manifest.name === candidate?.view.manifest.name);

  const matches = ({ manifest }: PluginPackageView) =>
    [manifest.name, ...(manifest.tools?.definitions ?? []).map((tool) => tool.name)].some((value) =>
      value.toLowerCase().includes(queryText),
    );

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
          <div className="max-w-72">
            <WorkbenchSearch
              id="plugins-search"
              label="Search plugins"
              placeholder="Filter plugins…"
              value={search}
              onChange={setSearch}
            />
          </div>
          <input
            ref={fileInputRef}
            aria-label="Upload a plugin ZIP"
            type="file"
            accept=".zip,application/zip"
            disabled={inspect.isPending || install.isPending}
            className="sr-only"
            onChange={(event) => {
              const file = event.target.files?.[0];
              event.target.value = "";

              if (file) {
                install.reset();
                inspect.mutate(file);
              }
            }}
          />
          {inspect.isPending ? <Loading label="Inspecting ZIP" bare rows={1} /> : null}
          {inspect.isError ? <Failure title="Could not inspect the ZIP" error={inspect.error} /> : null}
          <Section title="Installed plugins">
            <div className="space-y-4">
              {installed.filter(matches).map((plugin) => (
                <PluginCard key={plugin.manifest.name} plugin={plugin} />
              ))}
              {!installed.filter(matches).length ? (
                <WorkbenchEmpty
                  icon={<Puzzle className="size-4" />}
                  title={queryText ? "No matching plugins" : "No plugins installed"}
                  description={
                    queryText
                      ? "Change your search to see more packages."
                      : "Choose a built-in package or upload a ZIP."
                  }
                />
              ) : null}
            </div>
          </Section>
          <Section title="Available plugins">
            {query.data.builtins.some(matches) ? (
              <WorkbenchSurface>
                <ul className="divide-y divide-border">
                  {query.data.builtins.filter(matches).map((view) => {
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
                              setCandidate({ input: { builtin: name }, view });
                            }}
                          >
                            {existing ? "Update" : "Install"} {name}
                          </Button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </WorkbenchSurface>
            ) : (
              <p className="text-sm text-muted-foreground">No matching built-in packages.</p>
            )}
          </Section>
        </>
      ) : null}
      {candidate ? (
        <PluginEditDialog
          title={`${update ? "Update" : "Install"} ${candidate.view.manifest.name}`}
          label={update ? "Confirm update" : "Confirm install"}
          description={`Review the module permissions for version ${candidate.view.manifest.version}.`}
          pending={install.isPending}
          error={install.error}
          onClose={() => setCandidate(undefined)}
          onSave={() => install.mutate(candidate)}
        >
          <ModuleDeclaration manifest={candidate.view.manifest} />
        </PluginEditDialog>
      ) : null}
    </div>
  );
}

function ModuleDeclaration({ manifest, only }: { manifest: PluginManifest; only?: ModuleName }) {
  return (
    <div className="space-y-3">
      {(["sources", "tools"] as const).map((name) => {
        if (only && only !== name) return null;
        const module = manifest[name];

        if (!module) return null;

        return (
          <DrawerCard key={name} className="space-y-2 p-4 text-sm break-words">
            <h4 className="font-semibold">{name === "sources" ? "Sources" : "Tools"}</h4>
            {name === "sources" && manifest.sources?.webhook ? <p>Signed webhook</p> : null}
            {name === "sources" && manifest.sources?.poll ? (
              <p>Poll every {manifest.sources.poll.intervalSeconds} s</p>
            ) : null}
            {name === "tools" ? (
              <p>{manifest.tools?.definitions.map((tool) => tool.name).join(", ")}</p>
            ) : null}
            <p>Credentials: {module.config.secrets.join(", ") || "None"}</p>
            <p>
              Network:{" "}
              {(name === "sources"
                ? manifest.sources?.fetch?.origins.join(", ")
                : manifest.tools?.fetch?.origins
                    .map(({ origin, methods }) => `${origin} (${methods.join(", ")})`)
                    .join(", ")) || "None"}
            </p>
          </DrawerCard>
        );
      })}
    </div>
  );
}

function PluginCard({ plugin }: { plugin: InstalledPlugin }) {
  const { manifest } = plugin;
  const path = { name: manifest.name };
  const refresh = useRefreshPlugins();
  const [dialog, setDialog] = useState<"declaration" | "config" | "source" | "delete" | ModuleName>();
  const [secret, setSecret] = useState<string>();
  const close = () => setDialog(undefined);

  const toggle = useMutation({
    mutationFn: ({ module, enabled }: { module: ModuleName; enabled: boolean }) =>
      setPluginModuleEnabled({
        path: { ...path, module },
        body: { enabled, digest: plugin.digest },
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      close();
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
            onClick={() => setDialog("declaration")}
          >
            Permissions
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="rounded-lg px-3"
            onClick={() => {
              remove.reset();
              setDialog("delete");
            }}
          >
            Delete plugin
          </Button>
        </div>
      </div>
      {(["sources", "tools"] as const).map((module) => {
        if (!manifest[module]) return null;
        const label = module === "sources" ? "Sources" : "Tools";
        const status = plugin[module];

        return (
          <div key={module} className="space-y-3 p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h4 className="text-sm font-semibold">{label}</h4>
              {status?.enabled ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="rounded-lg px-3"
                  disabled={toggle.isPending}
                  onClick={() => toggle.mutate({ module, enabled: false })}
                >
                  Disable {manifest.name} {label}
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="outline"
                  className="rounded-lg px-3"
                  onClick={() => {
                    toggle.reset();
                    setDialog(module);
                  }}
                >
                  Enable {manifest.name} {label}
                </Button>
              )}
            </div>
            {module === "sources" && manifest.sources ? (
              <>
                <Button size="xs" variant="ghost" className="rounded-md" onClick={() => setDialog("source")}>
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
                    onClick={() => setDialog("config")}
                  >
                    Tools config
                  </Button>
                  {manifest.tools.config.secrets.map((name) => (
                    <Button
                      key={name}
                      size="xs"
                      variant="outline"
                      className="rounded-md px-2.5"
                      onClick={() => setSecret(name)}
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
      {dialog === "source" ? <SourceEditor plugin={plugin} close={close} /> : null}
      {dialog === "config" ? <ToolsConfig plugin={plugin} close={close} /> : null}
      {dialog === "declaration" ? (
        <PluginEditDialog
          title={`${manifest.name} permissions`}
          label="Done"
          pending={false}
          onClose={close}
          onSave={close}
        >
          <ModuleDeclaration manifest={manifest} />
        </PluginEditDialog>
      ) : null}
      {dialog === "sources" || dialog === "tools" ? (
        <PluginEditDialog
          title={`Review ${manifest.name} ${dialog} permissions`}
          label="Approve and enable"
          pending={toggle.isPending}
          error={toggle.error}
          onClose={close}
          onSave={() => toggle.mutate({ module: dialog, enabled: true })}
        >
          <ModuleDeclaration manifest={manifest} only={dialog} />
        </PluginEditDialog>
      ) : null}
      {dialog === "delete" ? (
        <Confirm
          title={`Delete ${manifest.name}`}
          description="Dex deletes the package, its subscriptions, tools, and credentials. Recorded events and Event Sessions stay available."
          confirmLabel="Delete plugin"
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
            await setPluginToolsSecret({ path: { ...path, secret }, body: { value }, throwOnError: true });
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

function encodeZip(file: File): Promise<string> {
  if (file.size > 5 * 1024 * 1024 + 128 * 1024) return Promise.reject(new Error("The ZIP is too large."));

  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error);
    reader.onload = () => resolve(String(reader.result).split(",", 2)[1] ?? "");
    reader.readAsDataURL(file);
  });
}
