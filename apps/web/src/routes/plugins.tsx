import { playHaptic } from "../lib/native-host";
import { useState, type ChangeEvent, type ReactNode, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listBotsOptions,
  listPluginsOptions,
  listPluginSourcesOptions,
} from "../api/generated/@tanstack/react-query.gen";
import {
  createPluginSource,
  deletePlugin,
  deletePluginSource,
  inspectPlugin,
  installPlugin,
  setPluginConfig,
  setPluginEnabled,
  setPluginSourceSecret,
  updatePluginSource,
} from "../api/generated/sdk.gen";
import type {
  InstalledPlugin,
  PluginConfig,
  PluginEventRight,
  PluginPackageInput,
  PluginPackageView,
  PluginHookState,
  PluginPermissions,
  PluginSource,
  PluginSourceSettings,
} from "../api/generated/types.gen";
import { Confirm } from "../components/confirm";
import { AdaptiveOverlay } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Field, Select } from "../components/form";
import { Note, Panel, Section } from "../components/page";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Switch } from "../components/ui/switch";
import { Textarea } from "../components/ui/textarea";

type Candidate = { input: PluginPackageInput; view: PluginPackageView };

const rightLabels: Record<PluginEventRight, string> = {
  createTask: "Create Task",
  resolveWait: "Resolve waits",
};

export function PluginsCatalog({ heading }: { heading?: RefObject<HTMLHeadingElement | null> }) {
  const query = useQuery({ ...listPluginsOptions(), refetchInterval: 10000 });
  const client = useQueryClient();
  const [candidate, setCandidate] = useState<Candidate>();

  const preview = useMutation({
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
      await client.invalidateQueries({ queryKey: listPluginsOptions().queryKey });
      setCandidate(undefined);
    },
  });

  function upload(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    event.target.value = "";

    if (file) preview.mutate(file);
  }

  const plugins = query.data;
  const update = plugins?.installed.some((item) => item.manifest.name === candidate?.view.manifest.name);

  return (
    <>
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        Plugins
      </h2>
      {query.isPending ? <Loading rows={2} /> : null}
      {query.isError ? <Failure title="Could not load plugins" error={query.error} /> : null}
      {plugins && !plugins.available ? (
        <Note tone="warn">The plugin host is not available on this platform.</Note>
      ) : null}
      {plugins?.available ? (
        <>
          <Section title="Install a plugin">
            <Panel className="space-y-4 p-4">
              {plugins.builtins.map((builtIn) => {
                const name = builtIn.manifest.name;
                const existing = plugins.installed.find((item) => item.manifest.name === name);
                const action = existing ? "Update" : "Install";

                return (
                  <div key={name} className="flex items-center justify-between gap-3">
                    <div className="min-w-0">
                      <p className="break-words font-medium">{name}</p>
                      <p className="text-sm text-muted-foreground">Built-in · {builtIn.manifest.version}</p>
                    </div>
                    {existing?.digest === builtIn.digest ? (
                      <span className="text-sm text-muted-foreground">Installed</span>
                    ) : (
                      <Button
                        variant="secondary"
                        disabled={preview.isPending}
                        onClick={() => {
                          install.reset();
                          setCandidate({ input: { builtin: name }, view: builtIn });
                        }}
                      >
                        {action} {name}
                      </Button>
                    )}
                  </div>
                );
              })}
              <Field label="Upload a plugin ZIP" hint="Only install plugins from authors you trust.">
                {({ id, describedBy }) => (
                  <Input
                    id={id}
                    aria-describedby={describedBy}
                    type="file"
                    accept=".zip,application/zip"
                    disabled={preview.isPending}
                    onChange={(event) => {
                      install.reset();
                      upload(event);
                    }}
                  />
                )}
              </Field>
              {preview.isPending ? <Loading bare rows={2} /> : null}
              {preview.isError ? (
                <Failure title="Could not read the plugin ZIP" error={preview.error} />
              ) : null}
            </Panel>
          </Section>
          <Section title="Installed plugins">
            {plugins.installed.length ? (
              plugins.installed.map((plugin) => <PluginCard key={plugin.manifest.name} plugin={plugin} />)
            ) : (
              <Note>No plugins installed.</Note>
            )}
          </Section>
        </>
      ) : null}
      {candidate ? (
        <EditDialog
          title={`${update ? "Update" : "Install"} ${candidate.view.manifest.name}`}
          label={update ? "Confirm update" : "Confirm install"}
          description={`Review the permissions for version ${candidate.view.manifest.version}. The plugin can read each Source's declared secrets.`}
          pending={install.isPending}
          error={install.error}
          onClose={() => setCandidate(undefined)}
          onSave={() => install.mutate(candidate)}
        >
          <Permissions permissions={candidate.view.permissions} />
        </EditDialog>
      ) : null}
    </>
  );
}

function Permissions({ permissions }: { permissions: PluginPermissions }) {
  const rules = Object.entries(permissions.events);
  const wildcard = rules.length === 1 ? "Any event type" : "Any other event type";

  return (
    <div className="space-y-2 text-sm break-words">
      <p>Secrets: {permissions.secrets.join(", ") || "None"}</p>
      <p>Network: {permissions.origins.join(", ") || "None"}</p>
      <p>Tools: {permissions.tools.join(", ") || "None"}</p>
      <p>Hooks: {permissions.hooks.includes("task.changed") ? "Task changes of all Bots" : "None"}</p>
      <p>Tool policies: {permissions.toolPolicies.join(", ") || "None"}</p>
      <p>
        Objects:{" "}
        {permissions.objects[0] === "*" ? "Any object type" : permissions.objects.join(", ") || "None"}
      </p>
      {rules.length ? (
        <ul className="list-inside list-disc">
          {rules.map(([type, rule]) => (
            <li key={type}>
              {type === "*" ? wildcard : type}:{" "}
              {rule.may.map((right) => rightLabels[right]).join(", ") || "Record only"}
            </li>
          ))}
        </ul>
      ) : (
        <p>Events: None</p>
      )}
    </div>
  );
}

function HookState({ hook, enabled }: { hook: PluginHookState; enabled: boolean }) {
  return (
    <div className="space-y-1 text-sm break-words">
      <p>Hook: last Task change {hook.entryId || "None"}</p>
      {enabled ? null : (
        <p>
          Hook paused. When you enable the plugin, the Hook gets each Task change after its last change, in
          order.
        </p>
      )}
      {hook.failures ? <p>Failed attempts for the next change: {hook.failures}</p> : null}
      {hook.lastError ? <p className="text-muted-foreground">Last error: {hook.lastError}</p> : null}
    </div>
  );
}

function PluginCard({ plugin }: { plugin: InstalledPlugin }) {
  const name = plugin.manifest.name;
  const path = { name };
  const client = useQueryClient();
  const sourceOptions = listPluginSourcesOptions({ path });
  const sources = useQuery({ ...sourceOptions, refetchInterval: 10000 });
  const refreshSources = () => client.invalidateQueries({ queryKey: sourceOptions.queryKey });
  const refreshPlugins = () => client.invalidateQueries({ queryKey: listPluginsOptions().queryKey });
  const [dialog, setDialog] = useState<"config" | "source" | "delete">();
  const close = () => setDialog(undefined);

  const toggle = useMutation({
    mutationFn: (enabled: boolean) => setPluginEnabled({ path, body: { enabled }, throwOnError: true }),
    onSuccess: refreshPlugins,
  });

  const remove = useMutation({
    mutationFn: () => deletePlugin({ path, throwOnError: true }),
    onSuccess: refreshPlugins,
  });

  return (
    <Panel className="space-y-3 p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h3 className="font-semibold break-words">{name}</h3>
          <p className="text-sm text-muted-foreground">Version {plugin.manifest.version}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Switch
            checked={plugin.enabled}
            disabled={toggle.isPending}
            aria-label={`Enable ${name}`}
            onCheckedChange={(checked) => {
              playHaptic("light");
              toggle.mutate(checked);
            }}
          />
          <Button variant="secondary" size="sm" onClick={() => setDialog("config")}>
            Config
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              remove.reset();
              setDialog("delete");
            }}
          >
            Delete plugin
          </Button>
        </div>
      </div>
      <details className="min-w-0 text-sm">
        <summary className="cursor-pointer text-muted-foreground">Granted permissions</summary>
        <Permissions permissions={plugin.permissions} />
      </details>
      {plugin.hook ? <HookState hook={plugin.hook} enabled={plugin.enabled} /> : null}
      {toggle.isError ? <Failure title="Could not change the plugin" error={toggle.error} /> : null}
      <div className="flex items-center justify-between gap-3 border-t border-border pt-3">
        <h4 className="font-medium">Sources</h4>
        <Button variant="secondary" size="sm" onClick={() => setDialog("source")}>
          Create Source
        </Button>
      </div>
      {sources.isPending ? <Loading bare rows={1} /> : null}
      {sources.isError ? <Failure title="Could not load Sources" error={sources.error} /> : null}
      {sources.data?.length === 0 ? <Note>No Sources.</Note> : null}
      {sources.data?.map((source) => (
        <SourceRow key={source.id} plugin={plugin} source={source} refresh={refreshSources} />
      ))}
      {dialog === "config" ? <ConfigDialog plugin={plugin} close={close} saved={refreshPlugins} /> : null}
      {dialog === "source" ? <SourceDialog plugin={plugin} close={close} saved={refreshSources} /> : null}
      {dialog === "delete" ? (
        <Confirm
          title={`Delete ${name}`}
          description="Dex deletes this plugin, its Sources, and their secrets. Recorded Events stay."
          confirmLabel="Delete plugin"
          onCancel={close}
          pending={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
    </Panel>
  );
}

function SourceRow({
  plugin,
  source,
  refresh,
}: {
  plugin: InstalledPlugin;
  source: PluginSource;
  refresh: () => Promise<void>;
}) {
  const path = { name: plugin.manifest.name, sourceId: source.id };
  const [dialog, setDialog] = useState<"edit" | "delete">();
  const [secret, setSecret] = useState<string>();

  const hookURL =
    location.origin === "null" || location.hostname === "local.dex.internal"
      ? source.hookPath
      : new URL(source.hookPath, location.origin).href;

  const remove = useMutation({
    mutationFn: () => deletePluginSource({ path, throwOnError: true }),
    onSuccess: refresh,
  });

  return (
    <div className="space-y-2 border-t border-border py-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="font-medium break-words">{source.name}</p>
          {plugin.manifest.trigger.webhook ? (
            <code className="text-xs break-all" aria-label="Webhook URL">
              {hookURL}
            </code>
          ) : null}
          {plugin.manifest.trigger.poll ? (
            <p className="text-sm text-muted-foreground">
              Polls every {Math.round(plugin.manifest.trigger.poll.intervalSeconds / 60)} min
            </p>
          ) : null}
          {!source.enabled ? <p className="text-sm text-muted-foreground">Source disabled</p> : null}
        </div>
        <div className="flex flex-wrap gap-1.5">
          <Button size="xs" variant="secondary" onClick={() => setDialog("edit")}>
            Edit Source
          </Button>
          <Button
            size="xs"
            variant="secondary"
            onClick={() => {
              remove.reset();
              setDialog("delete");
            }}
          >
            Delete Source
          </Button>
          {plugin.manifest.config.secrets.map((name) => (
            <Button key={name} size="xs" variant="secondary" onClick={() => setSecret(name)}>
              Set {name}
            </Button>
          ))}
        </div>
      </div>
      {source.lastError ? <p className="text-sm text-destructive">Last error: {source.lastError}</p> : null}
      {dialog === "edit" ? (
        <SourceDialog plugin={plugin} source={source} close={() => setDialog(undefined)} saved={refresh} />
      ) : null}
      {dialog === "delete" ? (
        <Confirm
          title={`Delete ${source.name}`}
          description="Dex deletes this Source and its secrets. Its webhook URL stops working."
          confirmLabel="Delete Source"
          onCancel={() => setDialog(undefined)}
          pending={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
      {secret ? <SecretDialog path={path} secret={secret} close={() => setSecret(undefined)} /> : null}
    </div>
  );
}

function SourceDialog({
  plugin,
  source,
  close,
  saved,
}: {
  plugin: InstalledPlugin;
  source?: PluginSource;
  close: () => void;
  saved: () => Promise<void>;
}) {
  const bots = useQuery(listBotsOptions()).data?.bots ?? [];
  const [name, setName] = useState(source?.name ?? "");
  const [enabled, setEnabled] = useState(source?.enabled ?? true);
  const [taskBotId, setTaskBotId] = useState(source?.taskBotId ?? "");
  const [holdUnmatched, setHoldUnmatched] = useState(source?.holdUnmatched ?? false);
  const [config, setConfig] = useState(JSON.stringify(source?.config ?? {}, null, 2));

  const save = useMutation({
    mutationFn: async () => {
      const path = { name: plugin.manifest.name };

      const body: PluginSourceSettings = {
        name,
        enabled,
        taskBotId,
        holdUnmatched,
        config: parseConfig(config),
      };

      return source
        ? updatePluginSource({ path: { ...path, sourceId: source.id }, body, throwOnError: true })
        : createPluginSource({ path, body, throwOnError: true });
    },
    onSuccess: async () => {
      await saved();
      close();
    },
  });

  return (
    <EditDialog
      title={source ? "Edit Source" : "Create Source"}
      description="A Source has its own URL, routing settings, and secrets."
      label="Save Source"
      disabled={!name.trim()}
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => save.mutate()}
    >
      <Field label="Source name">
        {({ id }) => (
          <Input id={id} maxLength={160} value={name} onChange={(event) => setName(event.target.value)} />
        )}
      </Field>
      <Field label="Task Bot" hint="Select a Bot to create Tasks for qualifying unmatched Events.">
        {({ id, describedBy }) => (
          <Select
            id={id}
            aria-describedby={describedBy}
            value={taskBotId}
            onChange={(event) => setTaskBotId(event.target.value)}
          >
            <option value="">Do not create Tasks</option>
            {bots.map((bot) => (
              <option key={bot.id} value={bot.id}>
                {bot.name}
              </option>
            ))}
          </Select>
        )}
      </Field>
      <div className="flex flex-wrap gap-4 text-sm">
        <label className="flex items-center gap-2">
          <Switch
            checked={enabled}
            onCheckedChange={(checked) => {
              playHaptic("light");
              setEnabled(checked);
            }}
          />{" "}
          Enable Source
        </label>
        <label className="flex items-center gap-2">
          <Switch
            checked={holdUnmatched}
            onCheckedChange={(checked) => {
              playHaptic("light");
              setHoldUnmatched(checked);
            }}
          />{" "}
          Hold unmatched Events
        </label>
      </div>
      <ConfigField
        value={config}
        change={setConfig}
        hint="These keys override the plugin config for this Source."
      />
    </EditDialog>
  );
}

function ConfigDialog({
  plugin,
  close,
  saved,
}: {
  plugin: InstalledPlugin;
  close: () => void;
  saved: () => Promise<void>;
}) {
  const [value, setValue] = useState(JSON.stringify(plugin.config, null, 2));

  const save = useMutation({
    mutationFn: async () =>
      setPluginConfig({ path: { name: plugin.manifest.name }, body: parseConfig(value), throwOnError: true }),
    onSuccess: async () => {
      await saved();
      close();
    },
  });

  return (
    <EditDialog
      title={`${plugin.manifest.name} config`}
      description="These settings apply to all Sources unless a Source overrides a key."
      label="Save config"
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => save.mutate()}
    >
      <ConfigField value={value} change={setValue} hint="Do not put secrets in config." />
      <details className="text-sm">
        <summary className="cursor-pointer">Config schema</summary>
        <pre className="overflow-x-auto text-xs">
          {JSON.stringify(plugin.manifest.config.schema, null, 2)}
        </pre>
      </details>
    </EditDialog>
  );
}

function SecretDialog({
  path,
  secret,
  close,
}: {
  path: { name: string; sourceId: string };
  secret: string;
  close: () => void;
}) {
  const [value, setValue] = useState("");

  const save = useMutation({
    mutationFn: () =>
      setPluginSourceSecret({ path: { ...path, secret }, body: { value }, throwOnError: true }),
    onSuccess: close,
  });

  return (
    <EditDialog
      title={`Set ${secret}`}
      description="Dex never shows the saved secret. Save an empty value to clear it."
      label="Save secret"
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => save.mutate()}
    >
      <Field label="Secret value">
        {({ id }) => (
          <Input
            id={id}
            type="password"
            autoComplete="new-password"
            value={value}
            onChange={(event) => setValue(event.target.value)}
          />
        )}
      </Field>
    </EditDialog>
  );
}

function EditDialog({
  title,
  description,
  label,
  pending,
  disabled,
  error,
  onClose,
  onSave,
  children,
}: {
  title: string;
  description: string;
  label: string;
  pending: boolean;
  disabled?: boolean;
  error?: unknown;
  onClose: () => void;
  onSave: () => void;
  children: ReactNode;
}) {
  return (
    <AdaptiveOverlay
      title={title}
      description={description}
      pending={pending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={pending} onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={pending || disabled} onClick={onSave}>
            {pending ? "Please wait…" : label}
          </Button>
        </>
      }
    >
      {children}
      {error ? <Failure title="Could not save" error={error} /> : null}
    </AdaptiveOverlay>
  );
}

function ConfigField({
  value,
  change,
  hint,
}: {
  value: string;
  change: (value: string) => void;
  hint: string;
}) {
  return (
    <Field label="Config (JSON)" hint={hint}>
      {({ id, describedBy }) => (
        <Textarea
          id={id}
          aria-describedby={describedBy}
          rows={4}
          className="font-mono"
          value={value}
          onChange={(event) => change(event.target.value)}
        />
      )}
    </Field>
  );
}

function parseConfig(text: string): PluginConfig {
  const config: unknown = JSON.parse(text);

  // eslint-disable-next-line anti-slop/no-runtime-typeof
  if (typeof config !== "object" || config === null || Array.isArray(config))
    throw new Error("Config must be a JSON object.");

  // SAFETY: PluginConfig is an object with arbitrary JSON values.
  return config as PluginConfig;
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
