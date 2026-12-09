import { useBotId } from "../lib/bot-scope";
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import type {
  BotIntegrations,
  BotPlugin,
  IntegrationScope,
  McpServer,
  Skill,
} from "../api/generated/types.gen";
import {
  getBotIntegrationsOptions,
  getBotIntegrationsQueryKey,
  getSharedIntegrationsQueryKey,
  listBotPluginsOptions,
  listVaultOptions,
  reloadBotIntegrationsMutation,
  setBotPluginsMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { startMcpOAuth, startSharedMcpOAuth } from "../api/generated/sdk.gen";
import { Failure, Loading } from "../components/feedback";
import { FramedPage, Mono, Note, Panel, Section } from "../components/page";
import { Badge } from "../components/ui/badge";
import { Button, buttonVariants } from "../components/ui/button";
import { Switch } from "../components/ui/switch";
import { Vault } from "../components/vault";
import {
  isLocalNativeWorkspace,
  isNativeWorkspace,
  runNativeMcpOAuth,
  supportsNativeOAuth,
} from "../lib/native-host";
import { cn } from "../lib/utils";

export type IntegrationSection = "skills" | "mcp";

export function BotIntegrationsPage({ section }: { section?: IntegrationSection }) {
  return (
    <FramedPage
      title="Integrations"
      description="Browse this Bot's effective skills, MCP servers, and plugin tools. Bot entries can override shared entries."
    >
      <BotCatalog section={section} />
    </FramedPage>
  );
}

export function BotSecretsPage() {
  const botId = useBotId();
  const vault = useQuery(listVaultOptions({ path: { botId } }));

  const botNames = new Set(
    (vault.data ?? []).filter((entry) => entry.scope === "agent").map((entry) => entry.name),
  );

  const shared = (vault.data ?? []).filter((entry) => entry.scope === "dex");

  return (
    <FramedPage
      title="Secrets"
      description="This Bot receives shared secrets and its own overrides. Editing here changes only this Bot."
    >
      <div className="mb-6">
        <Note tone="warn">
          Put secrets in the vault. Do not paste secret values in sessions, instructions, or skill files. Use
          vault:NAME to share a reference with the bot.
        </Note>
      </div>
      <Vault key={botId} target={{ scope: "agent", botId }} />
      <Section
        title="Shared secrets"
        caption="Inherited by this Bot from the shared vault. Add a Bot secret with the same name above to override it."
      >
        <Panel>
          {vault.isError ? (
            <div className="p-4">
              <Failure error={vault.error} retry={() => void vault.refetch()} />
            </div>
          ) : vault.isPending ? (
            <div className="p-4">
              <Loading />
            </div>
          ) : shared.length ? (
            <ul className="divide-y divide-border">
              {shared.map((entry) => {
                const overridden = botNames.has(entry.name);

                return (
                  <li key={entry.name} className="flex flex-wrap items-center gap-2 px-4 py-3">
                    <Mono className="min-w-0 flex-1 break-all">vault:{entry.name}</Mono>
                    {overridden ? (
                      <Badge variant="outline" className="h-5 px-2 text-xs">
                        Overridden by bot
                      </Badge>
                    ) : (
                      <Badge variant="secondary" className="h-5 px-2 text-xs">
                        Shared
                      </Badge>
                    )}
                    <time dateTime={entry.updatedAt} className="text-xs text-muted-foreground">
                      {new Date(entry.updatedAt).toLocaleString()}
                    </time>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="px-4 py-3 text-sm text-muted-foreground">No shared secrets configured.</p>
          )}
        </Panel>
      </Section>
    </FramedPage>
  );
}

function BotCatalog({ section }: { section?: IntegrationSection }) {
  const botId = useBotId();

  const query = useQuery({
    ...getBotIntegrationsOptions({ path: { botId } }),
    // An invalid configuration does not reload until its files change.
    refetchInterval: (q) => (q.state.data?.reloadPending && !q.state.data.errors.length ? 3000 : false),
  });

  const reload = useMutation({ ...reloadBotIntegrationsMutation(), onSuccess: () => query.refetch() });

  if (query.isError) return <Failure error={query.error} retry={() => void query.refetch()} />;

  if (!query.data) return <Loading />;

  return (
    <>
      {query.data.reloadPending && !query.data.errors.length ? (
        <Note>Change waiting for this bot to be idle</Note>
      ) : null}
      <Configuration extensions={query.data} />
      <IntegrationSections
        {...query.data}
        section={section}
        botId={botId}
        skillAction={<AddLink section="skills" botId={botId} />}
        mcpAction={
          <div className="flex flex-wrap items-center gap-2">
            <AddLink section="mcp" botId={botId} />
            <Button
              variant="secondary"
              size="sm"
              disabled={reload.isPending}
              onClick={() => reload.mutate({ path: { botId } })}
            >
              {reload.isPending ? "Reloading…" : "Reload"}
            </Button>
          </div>
        }
      />
      {reload.isError ? (
        <Failure title="Could not reload tools and MCP servers" error={reload.error} />
      ) : null}
      <PluginTools botId={botId} onChange={() => void query.refetch()} />
    </>
  );
}

// PluginTools selects the JS plugins whose tools this Bot gets. Installation is in Settings → Plugins.
function PluginTools({ botId, onChange }: { botId: string; onChange: () => void }) {
  const query = useQuery(listBotPluginsOptions({ path: { botId } }));

  const save = useMutation({
    ...setBotPluginsMutation(),
    onSuccess: () => {
      void query.refetch();
      onChange();
    },
  });

  if (query.isError) return <Failure error={query.error} retry={() => void query.refetch()} />;

  if (!query.data) return <Loading />;

  const plugins = query.data.plugins;

  const toggle = (plugin: BotPlugin) => {
    const selected = plugins.filter((p) => p.selected && p.name !== plugin.name).map((p) => p.name);
    save.mutate({
      path: { botId },
      body: { plugins: plugin.selected ? selected : [...selected, plugin.name] },
    });
  };

  return (
    <Section
      title="Plugin tools"
      caption="A selected plugin can use each of its enabled Sources and their secrets. The Bot gets the change when it is idle."
    >
      <List
        items={plugins.map((plugin) => (
          <li key={plugin.name} className="px-4 py-3 [overflow-wrap:anywhere]">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-xs font-medium text-foreground">{plugin.name}</span>
              <span className="text-xs text-muted-foreground">{plugin.version}</span>
              {plugin.enabled ? null : <Badge variant="outline">Disabled</Badge>}
              <span className="flex-1" />
              <Switch
                checked={plugin.selected}
                disabled={save.isPending || (!plugin.enabled && !plugin.selected)}
                aria-label={`Use ${plugin.name} tools`}
                onCheckedChange={() => toggle(plugin)}
              />
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              Tools: <Mono>{plugin.tools.join(", ")}</Mono>
            </p>
          </li>
        ))}
        empty={
          <>
            No installed plugin has tools. Install one in{" "}
            <Link to="/integrations" search={{ section: "plugins" }} className="underline">
              Integrations → Plugins
            </Link>
            .
          </>
        }
      />
      {save.isError ? <Failure title="Could not save the plugin selection" error={save.error} /> : null}
    </Section>
  );
}

function AddLink({ section, botId }: { section: IntegrationSection; botId: string }) {
  return (
    <Link
      to="/integrations"
      search={{ section, target: botId, add: section === "skills" ? "skill" : "mcp" }}
      className={buttonVariants({ size: "sm" })}
    >
      <Plus aria-hidden /> {section === "skills" ? "Add skill" : "Add MCP server"}
    </Link>
  );
}

function focusHeading(heading: HTMLHeadingElement | null) {
  if (!heading) return;

  const frame = requestAnimationFrame(() => {
    heading.focus({ preventScroll: true });
    heading.scrollIntoView({ block: "start" });
  });

  return () => cancelAnimationFrame(frame);
}

function IntegrationSections({
  skills,
  servers,
  levels,
  section,
  botId,
  skillAction,
  mcpAction,
}: Pick<BotIntegrations, "skills" | "servers"> & {
  levels?: BotIntegrations["levels"];
  section?: IntegrationSection;
  botId: string;
  skillAction: ReactNode;
  mcpAction: ReactNode;
}) {
  return (
    <>
      <Section
        title="Skills"
        headingRef={section === "skills" ? focusHeading : undefined}
        action={skillAction}
      >
        <List
          items={skills.map((skill) => (
            <SkillRow key={skill.name} skill={skill} />
          ))}
          empty="No skills available to this Bot."
        />
        {levels?.length ? (
          <details className="mt-3 text-xs text-muted-foreground">
            <summary className="cursor-pointer">Skill file levels</summary>
            <ul className="mt-2 space-y-1 [overflow-wrap:anywhere]">
              {levels.map((level) => (
                <li key={level.scope}>
                  {level.scope}: <Mono>{level.dir}/skills/</Mono>
                </li>
              ))}
            </ul>
          </details>
        ) : null}
      </Section>
      <Section
        title="MCP servers"
        headingRef={section === "mcp" ? focusHeading : undefined}
        caption="Reload refreshes this Bot's tools and MCP connections when it is idle."
        action={mcpAction}
      >
        <List
          items={servers.map((server) => (
            <ServerRow key={server.name} server={server} botId={botId} />
          ))}
          empty="No MCP servers available to this Bot."
        />
      </Section>
    </>
  );
}

export function Configuration({
  extensions: e,
}: {
  extensions: Pick<BotIntegrations, "warnings" | "errors">;
}) {
  if (!e.warnings.length && !e.errors.length) return null;

  return (
    <Section title="Configuration">
      {e.warnings.length ? (
        <Note tone="warn">
          <ul className="[overflow-wrap:anywhere]">
            {e.warnings.map((warning) => (
              <li key={warning}>{warning}</li>
            ))}
          </ul>
        </Note>
      ) : null}
      {e.errors.length ? (
        <div className="mt-3 [overflow-wrap:anywhere]">
          <Failure title="Dex cannot read some files">
            <ul>
              {e.errors.map((error) => (
                <li key={error}>{error}</li>
              ))}
            </ul>
          </Failure>
        </div>
      ) : null}
    </Section>
  );
}

function List({ items, empty }: { items: ReactNode[]; empty: ReactNode }) {
  return (
    <Panel>
      {items.length ? (
        <ul className="divide-y divide-border">{items}</ul>
      ) : (
        <p className="px-4 py-3.5 text-xs leading-relaxed text-muted-foreground">{empty}</p>
      )}
    </Panel>
  );
}

function Header({ name, scope, overrides }: { name: string; scope: Skill["scope"]; overrides: boolean }) {
  return (
    <>
      <span className="font-mono text-xs font-medium text-foreground">{name}</span>
      <span className="text-xs text-muted-foreground">
        {scope === "dex" ? "Shared" : scope}
        {overrides ? ", replaces a wider entry" : ""}
      </span>
    </>
  );
}

function ManageShared({ section }: { section: IntegrationSection }) {
  return (
    <Link to="/integrations" search={{ section }} className="text-xs text-muted-foreground underline">
      Manage in Integrations
    </Link>
  );
}

function SkillRow({ skill: s }: { skill: Skill }) {
  return (
    <li className="px-4 py-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-2">
        <Header name={s.name} scope={s.scope} overrides={s.overrides} />
        {s.scope === "dex" ? <ManageShared section="skills" /> : null}
      </div>
      <p className={`mt-1 text-xs ${s.error ? "text-red" : "text-muted-foreground"}`}>
        {s.error ?? s.description}
      </p>
    </li>
  );
}

const STATE: Record<McpServer["state"], { tone: "green" | "red" | "neutral"; label: string }> = {
  connected: { tone: "green", label: "Connected" },
  failed: { tone: "red", label: "Failed" },
  disabled: { tone: "neutral", label: "Off" },
  idle: { tone: "neutral", label: "Starts with the bot" },
};

/** Authorization is a grant. It does not mean that the connection or its tools are live. */
const AUTH: Record<NonNullable<McpServer["oauth"]>, { tone: "green" | "red" | "neutral"; label: string }> = {
  authorize: { tone: "neutral", label: "Not authorized" },
  reauthorize: { tone: "red", label: "Authorization required" },
  authorized: { tone: "green", label: "Authorized" },
};

function StateBadge({
  label,
  tone,
  name,
}: {
  label: string;
  tone: "green" | "red" | "neutral";
  name: string;
}) {
  return (
    <Badge
      title={name}
      variant={tone === "red" ? "destructive" : tone === "green" ? "secondary" : "outline"}
      className={`h-5 px-2 text-xs ${tone === "green" ? "bg-green-tint text-green" : ""}`}
    >
      <span className="sr-only">{name}: </span>
      <span>{label}</span>
    </Badge>
  );
}

export function useAuthorizeMcp(botId?: string) {
  const queryClient = useQueryClient();
  const mounted = useRef(false);

  useLayoutEffect(() => {
    mounted.current = true;

    return () => {
      mounted.current = false;
    };
  }, []);

  return useMutation({
    mutationFn: async ({ name, scope }: { name: string; scope: IntegrationScope }) => {
      const nativeHost = isNativeWorkspace() && supportsNativeOAuth();
      const inLocal = isLocalNativeWorkspace();
      const updateApp = "Update the Dex app to authorize MCP servers in a local workspace.";

      if (inLocal && !nativeHost) throw new Error(updateApp);

      const { data } = botId
        ? await startMcpOAuth({
            path: { botId, name },
            body: { scope, native: nativeHost || undefined },
            throwOnError: true,
          })
        : await startSharedMcpOAuth({
            path: { name },
            body: nativeHost ? { native: true } : undefined,
            throwOnError: true,
          });

      // Back can close the dialog while OAuth discovery is in progress.
      if (!mounted.current) return { completed: false };

      if (!nativeHost) {
        window.location.assign(data.authorizationUrl);

        return { completed: false };
      }

      if (!data.nativeStartUrl || !data.nativeNonce) {
        if (inLocal) throw new Error(updateApp);

        throw new Error(
          "This Dex server does not support in-app MCP OAuth. Open Dex in your browser and restart OAuth there, or update the Dex server.",
        );
      }

      const result = await runNativeMcpOAuth(data.nativeStartUrl, data.nativeNonce);

      if (scope === "dex") {
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: getSharedIntegrationsQueryKey() }),
          queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] }),
        ]);
      } else if (botId) {
        await queryClient.invalidateQueries({ queryKey: getBotIntegrationsQueryKey({ path: { botId } }) });
      }

      if (result.status === "error") throw new Error(result.error);

      return { completed: result.status === "ok" };
    },
    gcTime: 0,
  });
}

export function McpServerStatus({ server: s, botView }: { server: McpServer; botView: boolean }) {
  const state = STATE[s.state];
  const auth = s.oauth && s.state !== "disabled" ? AUTH[s.oauth] : undefined;

  return (
    <>
      {auth ? <StateBadge name="Authorization" label={auth.label} tone={auth.tone} /> : null}
      {botView || s.state === "disabled" ? (
        <StateBadge name={botView ? "Connection" : "Declaration"} label={state.label} tone={state.tone} />
      ) : null}
    </>
  );
}

export function ServerRow({
  server: s,
  botId,
  className,
}: {
  server: McpServer;
  botId?: string;
  className?: string;
}) {
  const shared = s.scope === "dex";
  // Bot Settings manages only the Bot's own entries. Shared entries are authorized on the global page.
  const canAuthorize = s.oauth && s.state !== "disabled" && !(botId && shared);
  const authorizeLabel = s.oauth === "authorize" ? "Authorize" : "Reauthorize";
  const authorize = useAuthorizeMcp(botId);

  return (
    <li className={cn("px-4 py-3 [overflow-wrap:anywhere]", className)}>
      <div className="flex flex-wrap items-center gap-2">
        <Header name={s.name} scope={s.scope} overrides={s.overrides} />
        {s.transport ? <Mono>{s.transport}</Mono> : null}
        {botId && shared ? <ManageShared section="mcp" /> : null}
        <span className="flex-1" />
        <McpServerStatus server={s} botView={!!botId} />
        {canAuthorize ? (
          <Button
            size="sm"
            variant="outline"
            disabled={authorize.isPending}
            onClick={() => authorize.mutate({ name: s.name, scope: s.scope })}
          >
            {authorize.isPending ? "Authorizing…" : authorizeLabel}
          </Button>
        ) : null}
      </div>
      {authorize.isError ? (
        <Failure error={authorize.error} title="Could not complete authorization" />
      ) : null}
      {s.oauth === "reauthorize" ? (
        <p className="mt-1 text-xs text-red">This connection needs a new grant.</p>
      ) : null}
      {botId && s.tools.length ? (
        <p className="mt-1 font-mono text-xs text-muted-foreground">{s.tools.join(", ")}</p>
      ) : null}
      {s.error ? <p className="mt-1 text-xs text-red">{s.error}</p> : null}
    </li>
  );
}
