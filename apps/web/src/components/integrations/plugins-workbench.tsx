import { useMemo, useRef, useState, type ChangeEvent, type ReactNode, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  Clock,
  KeyRound,
  Pencil,
  Plus,
  Puzzle,
  Settings2,
  ShieldCheck,
  Trash2,
  Upload,
  Webhook,
  Wrench,
} from "lucide-react";
import {
  listBotPluginsOptions,
  listBotsOptions,
  listPluginsOptions,
  listPluginSourcesOptions,
  setBotPluginsMutation,
} from "../../api/generated/@tanstack/react-query.gen";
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
} from "../../api/generated/sdk.gen";
import type {
  BotPlugin,
  InstalledPlugin,
  PluginConfig,
  PluginEventRight,
  PluginHookState,
  PluginPackageInput,
  PluginPackageView,
  PluginPermissions,
  PluginSource,
  PluginSourceSettings,
} from "../../api/generated/types.gen";
import { playHaptic } from "../../lib/native-host";
import { Confirm } from "../confirm";
import { AdaptiveOverlay, SettingsDrawer } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Field, Select } from "../form";
import { Facts, Mono, Note, Panel, Section } from "../page";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { StatusBadge } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { Textarea } from "../ui/textarea";
import {
  AttentionBanner,
  CopyChip,
  WorkbenchEmpty,
  WorkbenchFilterPills,
  WorkbenchSearch,
  workbenchIconTile,
} from "./workbench";

type Candidate = { input: PluginPackageInput; view: PluginPackageView };

const rightLabels: Record<PluginEventRight, string> = {
  createTask: "Create Task",
  resolveWait: "Resolve waits",
};

function hasHookIssue(plugin: InstalledPlugin) {
  return Boolean(plugin.hook && (plugin.hook.failures > 0 || plugin.hook.lastError));
}

export function PluginsWorkbench({ heading }: { heading?: RefObject<HTMLHeadingElement | null> }) {
  const query = useQuery({ ...listPluginsOptions(), refetchInterval: 10000 });
  const client = useQueryClient();
  const [candidate, setCandidate] = useState<Candidate>();
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "enabled" | "disabled" | "attention">("all");
  const fileInputRef = useRef<HTMLInputElement>(null);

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
  const installed = useMemo(() => plugins?.installed ?? [], [plugins?.installed]);
  const builtins = useMemo(() => plugins?.builtins ?? [], [plugins?.builtins]);
  const terms = search.trim().toLowerCase();

  const enabledCount = installed.filter((item) => item.enabled).length;
  const disabledCount = installed.filter((item) => !item.enabled).length;
  const attentionPlugins = installed.filter(hasHookIssue);

  const filteredInstalled = useMemo(() => {
    const bySearch = terms
      ? installed.filter(
          (item) =>
            item.manifest.name.toLowerCase().includes(terms) ||
            item.manifest.version.toLowerCase().includes(terms) ||
            item.permissions.tools.some((tool) => tool.toLowerCase().includes(terms)),
        )
      : installed;

    const byStatus = bySearch.filter((item) => {
      if (statusFilter === "enabled") return item.enabled;

      if (statusFilter === "disabled") return !item.enabled;

      if (statusFilter === "attention") return hasHookIssue(item);

      return true;
    });

    return [...byStatus].sort((a, b) => {
      const aAtt = hasHookIssue(a) ? 0 : a.enabled ? 1 : 2;
      const bAtt = hasHookIssue(b) ? 0 : b.enabled ? 1 : 2;

      return aAtt - bAtt || a.manifest.name.localeCompare(b.manifest.name);
    });
  }, [installed, terms, statusFilter]);

  const filteredBuiltins = useMemo(
    () =>
      terms
        ? builtins.filter(
            (item) =>
              item.manifest.name.toLowerCase().includes(terms) ||
              item.permissions.tools.some((tool) => tool.toLowerCase().includes(terms)),
          )
        : builtins,
    [builtins, terms],
  );

  const update = installed.some((item) => item.manifest.name === candidate?.view.manifest.name);

  return (
    <div className="space-y-5 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        Plugins
      </h2>
      {query.isPending ? <Loading rows={3} /> : null}
      {query.isError ? (
        <Failure title="Could not load plugins" error={query.error} retry={() => void query.refetch()} />
      ) : null}
      {plugins && !plugins.available ? (
        <Note tone="warn">The plugin host is not available on this platform.</Note>
      ) : null}

      {plugins?.available ? (
        <>
          <div className="flex flex-col gap-3">
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
              <div className="sm:w-72">
                <WorkbenchSearch
                  id="plugins-search"
                  label="Search plugins"
                  placeholder="Filter installed or built-in plugins…"
                  value={search}
                  onChange={setSearch}
                />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <input
                  ref={fileInputRef}
                  id="plugin-zip-upload"
                  aria-label="Upload a plugin ZIP"
                  type="file"
                  accept=".zip,application/zip"
                  disabled={preview.isPending}
                  className="sr-only"
                  onChange={(event) => {
                    install.reset();
                    upload(event);
                  }}
                />
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                  disabled={preview.isPending}
                  onClick={() => fileInputRef.current?.click()}
                >
                  <Upload className="size-3.5" aria-hidden />
                  <span>{preview.isPending ? "Inspecting ZIP…" : "Upload plugin ZIP"}</span>
                </Button>
              </div>
            </div>

            <WorkbenchFilterPills
              label="Filter plugins by status"
              value={statusFilter}
              onChange={setStatusFilter}
              options={[
                { id: "all", label: `All (${installed.length})` },
                { id: "enabled", label: `Enabled (${enabledCount})` },
                { id: "disabled", label: `Disabled (${disabledCount})` },
                ...(attentionPlugins.length > 0
                  ? [
                      {
                        id: "attention" as const,
                        label: `Needs attention (${attentionPlugins.length})`,
                        tone: "attention" as const,
                      },
                    ]
                  : []),
              ]}
            />
          </div>

          {preview.isPending ? <Loading bare rows={2} /> : null}
          {preview.isError ? <Failure title="Could not read the plugin ZIP" error={preview.error} /> : null}

          {attentionPlugins.length > 0 && statusFilter !== "attention" ? (
            <AttentionBanner
              tone="negative"
              label="Plugins needing attention"
              title={
                attentionPlugins.length === 1
                  ? `${attentionPlugins[0]!.manifest.name} has a hook error`
                  : `${attentionPlugins.length} plugins have hook errors`
              }
              description="Inspect hook errors or Source failures below to restore delivery."
              action={
                <Button
                  size="xs"
                  variant="secondary"
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                  onClick={() => setStatusFilter("attention")}
                >
                  Show issues
                </Button>
              }
            />
          ) : null}

          <Section
            title="Installed plugins"
            caption="Enable a plugin, edit its config, inspect granted permissions, and manage its webhook or poll Sources."
          >
            {filteredInstalled.length ? (
              <div className="space-y-4">
                {filteredInstalled.map((plugin) => (
                  <PluginWorkbenchCard key={plugin.manifest.name} plugin={plugin} />
                ))}
              </div>
            ) : installed.length > 0 ? (
              <WorkbenchEmpty
                icon={<Puzzle className="size-4" />}
                title="No matching plugins"
                description="Try clearing your search or switching the status filter."
                action={
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      setSearch("");
                      setStatusFilter("all");
                    }}
                  >
                    Clear filters
                  </Button>
                }
              />
            ) : (
              <WorkbenchEmpty
                icon={<Puzzle className="size-4" />}
                title="No plugins installed"
                description="Install a built-in plugin below or upload a signed plugin ZIP package from a trusted author."
              />
            )}
          </Section>

          <Section
            title="Install a plugin"
            caption="Review requested permissions before installing or updating. Only install ZIP packages from authors you trust."
          >
            <Panel>
              <ul role="list" className="divide-y divide-border">
                {filteredBuiltins.map((builtIn) => {
                  const name = builtIn.manifest.name;
                  const existing = installed.find((item) => item.manifest.name === name);
                  const upToDate = existing?.digest === builtIn.digest;
                  const action = existing ? "Update" : "Install";

                  const triggerKind = builtIn.manifest.trigger.webhook
                    ? "Webhook"
                    : builtIn.manifest.trigger.poll
                      ? `Poll (${Math.round(builtIn.manifest.trigger.poll.intervalSeconds / 60)} min)`
                      : "Manual";

                  return (
                    <li key={name} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                      <div className="flex min-w-0 flex-1 items-center gap-3">
                        <span className={workbenchIconTile} aria-hidden>
                          {builtIn.manifest.trigger.webhook ? (
                            <Webhook className="size-4" />
                          ) : (
                            <Puzzle className="size-4" />
                          )}
                        </span>
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <p className="break-words font-mono text-sm font-medium text-foreground">
                              {name}
                            </p>
                            <Badge variant="secondary" className="h-5 px-2 text-xs">
                              Built-in
                            </Badge>
                            <span className="text-xs text-muted-foreground">v{builtIn.manifest.version}</span>
                          </div>
                          <p className="mt-0.5 text-xs text-muted-foreground">
                            {triggerKind}
                            {builtIn.permissions.tools.length
                              ? ` · ${builtIn.permissions.tools.length} ${builtIn.permissions.tools.length === 1 ? "tool" : "tools"}`
                              : ""}
                          </p>
                        </div>
                      </div>
                      {upToDate ? (
                        <StatusBadge status="done" label="Installed" tone="positive" size="sm" />
                      ) : (
                        <Button
                          variant="outline"
                          size="sm"
                          className="max-sm:min-h-11 pointer-coarse:min-h-11"
                          disabled={preview.isPending}
                          onClick={() => {
                            install.reset();
                            setCandidate({ input: { builtin: name }, view: builtIn });
                          }}
                        >
                          {action} {name}
                        </Button>
                      )}
                    </li>
                  );
                })}
                <li className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <p className="text-sm font-medium text-foreground">Custom plugin package (.zip)</p>
                    <p className="text-xs text-muted-foreground">
                      Inspect manifest permissions before confirming installation.
                    </p>
                  </div>
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    className="max-sm:min-h-11 pointer-coarse:min-h-11"
                    disabled={preview.isPending}
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <Upload className="size-3.5" aria-hidden /> Choose ZIP
                  </Button>
                </li>
              </ul>
            </Panel>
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
          <PermissionsSummary permissions={candidate.view.permissions} />
        </EditDialog>
      ) : null}
    </div>
  );
}

export function BotPluginsWorkbench({ botId }: { botId: string }) {
  const query = useQuery(listBotPluginsOptions({ path: { botId } }));
  const [search, setSearch] = useState("");

  const save = useMutation({
    ...setBotPluginsMutation(),
    onSuccess: () => {
      void query.refetch();
    },
  });

  if (query.isError) return <Failure error={query.error} retry={() => void query.refetch()} />;

  if (!query.data) return <Loading />;

  const plugins = query.data.plugins;
  const terms = search.trim().toLowerCase();

  const visible = terms
    ? plugins.filter(
        (plugin) =>
          plugin.name.toLowerCase().includes(terms) ||
          plugin.tools.some((tool) => tool.toLowerCase().includes(terms)),
      )
    : plugins;

  const toggle = (plugin: BotPlugin) => {
    const selected = plugins.filter((p) => p.selected && p.name !== plugin.name).map((p) => p.name);
    save.mutate({
      path: { botId },
      body: { plugins: plugin.selected ? selected : [...selected, plugin.name] },
    });
  };

  return (
    <div className="space-y-5 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
      <Section
        title="Plugin tools"
        caption="A selected plugin can use each of its enabled Sources and their secrets. This Bot gets the change when it is idle."
        action={
          <Link
            to="/integrations"
            search={{ section: "plugins" }}
            className="text-xs text-muted-foreground underline hover:text-foreground"
          >
            Manage plugins in Integrations
          </Link>
        }
      >
        {plugins.length > 0 ? (
          <div className="space-y-3">
            {plugins.length > 3 ? (
              <div className="max-w-xs">
                <WorkbenchSearch
                  id="bot-plugins-search"
                  label="Filter plugin tools"
                  placeholder="Filter plugins or tools…"
                  value={search}
                  onChange={setSearch}
                />
              </div>
            ) : null}
            <Panel>
              <ul role="list" className="divide-y divide-border">
                {visible.map((plugin) => (
                  <li key={plugin.name} className="px-4 py-3 [overflow-wrap:anywhere]">
                    <div className="flex flex-wrap items-center gap-3">
                      <span className={workbenchIconTile} aria-hidden>
                        <Puzzle className="size-4" />
                      </span>
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono text-sm font-medium text-foreground">{plugin.name}</span>
                          <span className="text-xs text-muted-foreground">v{plugin.version}</span>
                          {plugin.enabled ? (
                            plugin.selected ? (
                              <StatusBadge status="done" label="Active" tone="positive" size="sm" />
                            ) : (
                              <StatusBadge status="ready" label="Available" tone="neutral" size="sm" />
                            )
                          ) : (
                            <StatusBadge status="idle" label="Disabled" tone="neutral" size="sm" />
                          )}
                        </div>
                        <p className="text-xs text-muted-foreground">
                          Tools: <Mono>{plugin.tools.join(", ")}</Mono>
                        </p>
                      </div>
                      <Switch
                        checked={plugin.selected}
                        disabled={save.isPending || (!plugin.enabled && !plugin.selected)}
                        aria-label={`Use ${plugin.name} tools`}
                        onCheckedChange={() => {
                          playHaptic("light");
                          toggle(plugin);
                        }}
                      />
                    </div>
                  </li>
                ))}
              </ul>
            </Panel>
          </div>
        ) : (
          <WorkbenchEmpty
            icon={<Puzzle className="size-4" />}
            title="No installed plugin has tools"
            description={
              <>
                Install and enable a plugin with tools in{" "}
                <Link to="/integrations" search={{ section: "plugins" }} className="underline">
                  Integrations → Plugins
                </Link>
                .
              </>
            }
          />
        )}
        {save.isError ? <Failure title="Could not save the plugin selection" error={save.error} /> : null}
      </Section>
    </div>
  );
}

function PermissionsSummary({ permissions }: { permissions: PluginPermissions }) {
  const rules = Object.entries(permissions.events);
  const wildcard = rules.length === 1 ? "Any event type" : "Any other event type";

  return (
    <div className="space-y-3 text-xs break-words">
      <Panel>
        <dl className="divide-y divide-border">
          <PermissionLine label="Secrets" value={permissions.secrets.join(", ") || "None"} />
          <PermissionLine label="Network" value={permissions.origins.join(", ") || "None"} />
          <PermissionLine label="Tools" value={permissions.tools.join(", ") || "None"} />
          <PermissionLine
            label="Hooks"
            value={permissions.hooks.includes("task.changed") ? "Task changes of all Bots" : "None"}
          />
          <PermissionLine label="Tool policies" value={permissions.toolPolicies.join(", ") || "None"} />
          <PermissionLine
            label="Objects"
            value={
              permissions.objects[0] === "*" ? "Any object type" : permissions.objects.join(", ") || "None"
            }
          />
        </dl>
      </Panel>
      <div className="rounded-xl border border-border bg-muted/30 px-3.5 py-3">
        <p className="text-xs font-medium text-foreground">Events</p>
        {rules.length ? (
          <ul className="mt-1.5 list-inside list-disc space-y-1 text-muted-foreground">
            {rules.map(([type, rule]) => (
              <li key={type}>
                {type === "*" ? wildcard : type}:{" "}
                {rule.may.map((right) => rightLabels[right]).join(", ") || "Record only"}
              </li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-muted-foreground">Events: None</p>
        )}
      </div>
    </div>
  );
}

function PermissionLine({ label, value }: { label: string; value: string }) {
  return (
    <div className="px-3.5 py-2.5">
      <p className="text-xs text-foreground">
        <span className="font-medium text-muted-foreground">{label}: </span>
        <span className="[overflow-wrap:anywhere]">{value}</span>
      </p>
    </div>
  );
}

function HookStatusStrip({ hook, enabled }: { hook: PluginHookState; enabled: boolean }) {
  const hasError = hook.failures > 0 || Boolean(hook.lastError);

  return (
    <div
      className={
        hasError
          ? "rounded-lg border border-border bg-red-tint px-3.5 py-2.5 text-xs break-words"
          : "rounded-lg border border-border bg-muted/40 px-3.5 py-2.5 text-xs break-words"
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge
          status={hasError ? "failed" : enabled ? "done" : "idle"}
          label={hasError ? "Hook error" : enabled ? "Hook active" : "Hook paused"}
          tone={hasError ? "negative" : enabled ? "positive" : "neutral"}
          size="sm"
        />
        <span className="text-muted-foreground">Last Task change: {hook.entryId || "None"}</span>
        {hook.failures > 0 ? (
          <span className="font-medium text-red tabular-nums">Failed attempts: {hook.failures}</span>
        ) : null}
      </div>
      {!enabled ? (
        <p className="mt-1.5 text-muted-foreground">
          Hook paused. When you enable the plugin, it resumes every Task change after its last entry in order.
        </p>
      ) : null}
      {hook.lastError ? <p className="mt-1.5 text-red">Last error: {hook.lastError}</p> : null}
    </div>
  );
}

function PluginWorkbenchCard({ plugin }: { plugin: InstalledPlugin }) {
  const name = plugin.manifest.name;
  const path = { name };
  const client = useQueryClient();
  const sourceOptions = listPluginSourcesOptions({ path });
  const sources = useQuery({ ...sourceOptions, refetchInterval: 10000 });
  const refreshSources = () => client.invalidateQueries({ queryKey: sourceOptions.queryKey });
  const refreshPlugins = () => client.invalidateQueries({ queryKey: listPluginsOptions().queryKey });
  const [dialog, setDialog] = useState<"config" | "source" | "delete" | "permissions">();
  const close = () => setDialog(undefined);

  const toggle = useMutation({
    mutationFn: (enabled: boolean) => setPluginEnabled({ path, body: { enabled }, throwOnError: true }),
    onSuccess: refreshPlugins,
  });

  const remove = useMutation({
    mutationFn: () => deletePlugin({ path, throwOnError: true }),
    onSuccess: refreshPlugins,
  });

  const sourceList = sources.data ?? [];
  const sourceErrors = sourceList.filter((item) => Boolean(item.lastError)).length;
  const issue = hasHookIssue(plugin) || sourceErrors > 0;

  return (
    <Panel className="divide-y divide-border">
      <div className="space-y-3 p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 flex-1 items-start gap-3">
            <span className={workbenchIconTile} aria-hidden>
              {plugin.manifest.trigger.webhook ? (
                <Webhook className="size-4" />
              ) : (
                <Puzzle className="size-4" />
              )}
            </span>
            <div className="min-w-0 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="font-mono text-sm font-semibold text-foreground break-words">{name}</h3>
                <span className="text-xs text-muted-foreground">v{plugin.manifest.version}</span>
                <StatusBadge
                  status={issue ? "failed" : plugin.enabled ? "done" : "idle"}
                  label={issue ? "Needs attention" : plugin.enabled ? "Enabled" : "Disabled"}
                  tone={issue ? "negative" : plugin.enabled ? "positive" : "neutral"}
                  size="sm"
                />
              </div>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                {plugin.manifest.trigger.webhook ? <span>Webhook trigger</span> : null}
                {plugin.manifest.trigger.poll ? (
                  <span className="inline-flex items-center gap-1">
                    <Clock className="size-3" aria-hidden />
                    Polls every {Math.round(plugin.manifest.trigger.poll.intervalSeconds / 60)} min
                  </span>
                ) : null}
                {plugin.permissions.tools.length > 0 ? (
                  <span className="inline-flex items-center gap-1">
                    <Wrench className="size-3" aria-hidden />
                    {plugin.permissions.tools.join(", ")}
                  </span>
                ) : null}
                <span className="tabular-nums">
                  {sourceList.length} {sourceList.length === 1 ? "Source" : "Sources"}
                </span>
              </div>
            </div>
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
            <Button variant="outline" size="sm" onClick={() => setDialog("config")}>
              <Settings2 className="size-3.5" aria-hidden /> Config
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setDialog("permissions")}>
              <ShieldCheck className="size-3.5" aria-hidden /> Permissions
            </Button>
            <Button
              variant="ghost"
              size="sm"
              className="text-red hover:bg-red-tint hover:text-red"
              onClick={() => {
                remove.reset();
                setDialog("delete");
              }}
            >
              <Trash2 className="size-3.5" aria-hidden /> Delete plugin
            </Button>
          </div>
        </div>

        {plugin.hook ? <HookStatusStrip hook={plugin.hook} enabled={plugin.enabled} /> : null}
        {toggle.isError ? <Failure title="Could not change the plugin" error={toggle.error} /> : null}
      </div>

      <div className="bg-muted/20 p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-baseline gap-2">
            <h4 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Sources</h4>
            <span className="text-xs tabular-nums text-muted-foreground">{sourceList.length}</span>
          </div>
          <Button variant="secondary" size="xs" onClick={() => setDialog("source")}>
            <Plus className="size-3.5" aria-hidden /> Create Source
          </Button>
        </div>

        {sources.isPending ? <Loading bare rows={1} /> : null}
        {sources.isError ? (
          <Failure
            title="Could not load Sources"
            error={sources.error}
            retry={() => void sources.refetch()}
          />
        ) : null}
        {sources.data?.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            No Sources yet. Create a Source to get a webhook URL or configure polling and secrets.
          </p>
        ) : null}
        {sourceList.length > 0 ? (
          <ul
            role="list"
            className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card"
          >
            {sourceList.map((source) => (
              <SourceRow key={source.id} plugin={plugin} source={source} refresh={refreshSources} />
            ))}
          </ul>
        ) : null}
      </div>

      {dialog === "config" ? <ConfigDialog plugin={plugin} close={close} saved={refreshPlugins} /> : null}
      {dialog === "source" ? <SourceDialog plugin={plugin} close={close} saved={refreshSources} /> : null}
      {dialog === "permissions" ? (
        <SettingsDrawer
          title={`${name} permissions`}
          description={`Granted permissions for version ${plugin.manifest.version}.`}
          onClose={close}
          footer={
            <Button variant="secondary" size="sm" onClick={close}>
              Done
            </Button>
          }
        >
          <PermissionsSummary permissions={plugin.permissions} />
          <Panel>
            <Facts
              rows={[
                ["Version", plugin.manifest.version],
                ["Digest", <Mono key="digest">{plugin.digest.slice(0, 16)}…</Mono>],
              ]}
            />
          </Panel>
        </SettingsDrawer>
      ) : null}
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
    <li className="space-y-2.5 px-3.5 py-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <p className="text-sm font-medium text-foreground break-words">{source.name}</p>
            <StatusBadge
              status={source.lastError ? "failed" : source.enabled ? "done" : "idle"}
              label={source.lastError ? "Error" : source.enabled ? "Active" : "Disabled"}
              tone={source.lastError ? "negative" : source.enabled ? "positive" : "neutral"}
              size="sm"
            />
            {source.holdUnmatched ? (
              <Badge variant="outline" className="h-5 px-2 text-xs">
                Holds unmatched
              </Badge>
            ) : null}
          </div>
          {plugin.manifest.trigger.webhook ? (
            <div>
              <CopyChip value={hookURL} ariaLabel="Webhook URL" />
            </div>
          ) : null}
          {plugin.manifest.trigger.poll ? (
            <p className="text-xs text-muted-foreground">
              Polls every {Math.round(plugin.manifest.trigger.poll.intervalSeconds / 60)} min
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {plugin.manifest.config.secrets.map((secretName) => (
            <Button key={secretName} size="xs" variant="outline" onClick={() => setSecret(secretName)}>
              <KeyRound className="size-3" aria-hidden /> Set {secretName}
            </Button>
          ))}
          <Button size="xs" variant="secondary" onClick={() => setDialog("edit")}>
            <Pencil className="size-3" aria-hidden /> Edit Source
          </Button>
          <Button
            size="xs"
            variant="ghost"
            className="text-red hover:bg-red-tint hover:text-red"
            onClick={() => {
              remove.reset();
              setDialog("delete");
            }}
          >
            <Trash2 className="size-3" aria-hidden /> Delete Source
          </Button>
        </div>
      </div>
      {source.lastError ? (
        <div className="rounded-md bg-red-tint px-3 py-2 text-xs text-red">
          Last error: {source.lastError}
        </div>
      ) : null}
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
    </li>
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
      <details className="rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs">
        <summary className="cursor-pointer font-medium text-foreground">Config schema</summary>
        <pre className="mt-2 overflow-x-auto font-mono text-xs text-muted-foreground">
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
          rows={5}
          className="font-mono text-xs"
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
