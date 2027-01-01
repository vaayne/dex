import { useLayoutEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import {
  getBotIntegrationsOptions,
  listBotPluginToolsOptions,
  listVaultOptions,
  getBotOptions,
  getBotIntegrationsQueryKey,
  getSharedIntegrationsQueryKey,
  reloadBotIntegrationsMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { startMcpOAuth, startSharedMcpOAuth } from "../api/generated/sdk.gen";
import type { BotIntegrations, IntegrationScope, McpServer } from "../api/generated/types.gen";
import { Failure, Loading } from "../components/feedback";
import { McpWorkbench, ReloadMcpButton } from "../components/integrations/mcp-workbench";
import { BotPluginsWorkbench } from "../components/integrations/plugins-workbench";
import { SecretsWorkbench } from "../components/integrations/secrets-workbench";
import { SkillsWorkbench } from "../components/integrations/skills-workbench";
import { IntegrationTabs, type BotIntegrationSection } from "../components/integration-tabs";
import { FramedPage, Note, Section } from "../components/page";
import { Badge } from "../components/ui/badge";
import { buttonVariants } from "../components/ui/button";
import { cn } from "../lib/utils";
import { useBotId } from "../lib/bot-scope";
import {
  isLocalNativeWorkspace,
  isNativeWorkspace,
  runNativeMcpOAuth,
  supportsNativeOAuth,
} from "../lib/native-host";

export function BotIntegrationsPage({
  section,
  onSectionChange,
}: {
  section?: BotIntegrationSection;
  onSectionChange: (section: BotIntegrationSection) => void;
}) {
  const botId = useBotId();
  const bot = useQuery(getBotOptions({ path: { botId } }));

  if (bot.isError) return <Failure error={bot.error} retry={() => void bot.refetch()} />;

  if (bot.isPending) return <Loading />;

  const readOnly = bot.data.settingsReadOnly;
  const mode = section ?? "mcp";

  return (
    <FramedPage
      titleInBotBreadcrumb
      title="Integrations"
      description={
        readOnly
          ? "All projects share these read-only integrations."
          : mode === "mcp"
            ? "Reload takes effect when the Bot is idle."
            : mode === "secrets"
              ? "Bot secrets override shared secrets with the same name."
              : undefined
      }
      wide
      toolbar={<IntegrationTabs mode={mode} onSectionChange={onSectionChange} />}
    >
      {readOnly ? (
        <CoordinatorIntegrations mode={mode} />
      ) : mode === "secrets" ? (
        <SecretsWorkbench key={botId} scope={{ kind: "bot", botId }} />
      ) : mode === "plugins" ? (
        <BotPluginsWorkbench botId={botId} />
      ) : (
        <BotCatalog mode={mode} focus={section === mode} />
      )}
    </FramedPage>
  );
}

function CoordinatorIntegrations({ mode }: { mode: BotIntegrationSection }) {
  const path = { botId: useBotId() };
  const catalog = useQuery(getBotIntegrationsOptions({ path }));
  const plugins = useQuery({ ...listBotPluginToolsOptions({ path }), enabled: mode === "plugins" });
  const vault = useQuery({ ...listVaultOptions({ path }), enabled: mode === "secrets" });
  const query = mode === "plugins" ? plugins : mode === "secrets" ? vault : catalog;

  if (query.isError) return <Failure error={query.error} />;

  if (query.isPending) return <Loading />;

  const items =
    mode === "plugins"
      ? plugins.data?.tools.filter((t) => t.selected).map((t) => t.plugin + " · " + t.tool)
      : mode === "secrets"
        ? vault.data?.map((t) => t.scope + " · " + t.name)
        : (mode === "skills" ? catalog.data?.skills : catalog.data?.servers)?.map(
            (t) => t.scope + " · " + t.name,
          );

  return (
    <>
      {catalog.data ? <Configuration extensions={catalog.data} /> : null}
      {items?.length ? (
        <ul className="divide-y divide-border text-sm">
          {items.map((item) => (
            <li className="py-3 break-words" key={item}>
              {item}
            </li>
          ))}
        </ul>
      ) : (
        <Note>No entries</Note>
      )}
    </>
  );
}

type CatalogSection = "skills" | "mcp";

function BotCatalog({ mode, focus }: { mode: CatalogSection; focus: boolean }) {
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
    <div className="space-y-4">
      {query.data.reloadPending && !query.data.errors.length ? (
        <Note>Change waiting for this bot to be idle</Note>
      ) : null}
      <Configuration extensions={query.data} />
      {mode === "skills" ? (
        <SkillsWorkbench
          scope={{ kind: "bot", botId }}
          heading={focus ? focusHeading : undefined}
          skills={query.data.skills}
          levels={query.data.levels}
          extraActions={<AddLink section="skills" botId={botId} />}
        />
      ) : (
        <>
          <McpWorkbench
            scope={{ kind: "bot", botId }}
            heading={focus ? focusHeading : undefined}
            servers={query.data.servers}
            extraActions={
              <>
                <AddLink section="mcp" botId={botId} />
                <ReloadMcpButton
                  pending={reload.isPending}
                  onClick={() => reload.mutate({ path: { botId } })}
                />
              </>
            }
          />
          {reload.isError ? (
            <Failure title="Could not reload tools and MCP connections" error={reload.error} />
          ) : null}
        </>
      )}
    </div>
  );
}

function AddLink({ section, botId }: { section: CatalogSection; botId: string }) {
  return (
    <Link
      to="/integrations"
      search={{ section, target: botId, add: section === "skills" ? "skill" : "mcp" }}
      className={cn(buttonVariants({ size: "sm" }), "rounded-lg px-3")}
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
      const updateApp = "Update the Dex app to authorize MCP connections in a local workspace.";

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
