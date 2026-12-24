import { useId, useMemo, useRef, useState, type ReactNode, type Ref } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  ChevronDown,
  ChevronRight,
  ExternalLink,
  Plug,
  Plus,
  RefreshCw,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import {
  getBotIntegrationsQueryKey,
  getBotMcpServerQueryKey,
  getSharedIntegrationsQueryKey,
  getSharedMcpServerQueryKey,
} from "../../api/generated/@tanstack/react-query.gen";
import {
  deleteBotMcpServer,
  deleteSharedMcpServer,
  deleteVault,
  getBotMcpServer,
  getSharedMcpServer,
  putVault,
  searchMcpCatalog,
  setBotMcpServerEnabled,
  setSharedMcpServerEnabled,
  updateBotMcpServer,
  updateSharedMcpServer,
} from "../../api/generated/sdk.gen";
import type {
  McpCatalogEntry,
  McpCatalogRemote,
  McpServer,
  McpServerDetail,
  McpServerUpdateInput,
} from "../../api/generated/types.gen";
import { useApp } from "../../lib/app-state";
import {
  checkMcpHeaders,
  type McpDraft,
  type McpHeaderDraft,
  requiresVault,
} from "../../lib/mcp-declaration";
import { matchMcpPreset, type McpPreset, mcpPresetIcon, mcpPresets } from "../../lib/mcp-presets";
import { playHaptic } from "../../lib/native-host";
import { errorText } from "../../lib/queries";
import { useListKeyboard } from "../../lib/use-list-keyboard";
import { cn, newId } from "../../lib/utils";
import { Confirm } from "../confirm";
import { SettingsDrawer } from "../dialog";
import { Failure, Loading, Spinner } from "../feedback";
import { Field, Input, RadioSegments, Select } from "../form";
import { Facts, Mono, Note } from "../page";
import { Button } from "../ui/button";
import { StatusBadge, type StatusBadgeStatus, type StatusBadgeTone } from "../ui/status-badge";
import { Switch } from "../ui/switch";
import { useAuthorizeMcp } from "../../routes/skills";
import {
  AttentionBanner,
  CopyChip,
  DrawerCard,
  ScopeBadge,
  WorkbenchEmpty,
  WorkbenchFilterPills,
  WorkbenchSearch,
  WorkbenchSurface,
  workbenchIconTile,
} from "./workbench";

export type McpWorkbenchScope = { kind: "shared" } | { kind: "bot"; botId: string };

type AddMcpPreset = (trigger: HTMLButtonElement, draft?: McpDraft) => void;

const presetAuth = {
  none: "No sign-in",
  oauth: "Browser OAuth",
  header: "Token",
  "oauth-client": "OAuth client",
};

const mcpFilters = ["All", "Configured", ...mcpPresets.map(({ group }) => group)];

const vaultNamePattern = /^[A-Za-z_][A-Za-z0-9_]*$/;

const authOptions = [
  { value: "none", label: "No authentication" },
  { value: "header", label: "HTTP headers" },
  { value: "oauth", label: "Browser OAuth" },
] as const;

function isMcpAttention(server: McpServer) {
  return (
    server.state === "failed" ||
    Boolean(server.error) ||
    (server.state !== "disabled" && (server.oauth === "reauthorize" || server.oauth === "authorize"))
  );
}

type McpBadgeSpec = { status: StatusBadgeStatus; label: string; tone: StatusBadgeTone };

function mcpPrimaryBadge(server: McpServer, botView: boolean): McpBadgeSpec {
  if (server.state === "disabled") {
    return { status: "idle", label: "Off", tone: "neutral" };
  }

  if (server.state === "failed") {
    return { status: "failed", label: "Failed", tone: "negative" };
  }

  if (server.oauth === "reauthorize") {
    return { status: "needs_attention", label: "Authorization required", tone: "negative" };
  }

  if (server.oauth === "authorize") {
    return { status: "needs_input", label: "Not authorized", tone: "notice" };
  }

  if (botView) {
    if (server.state === "connected") {
      return { status: "done", label: "Connected", tone: "positive" };
    }

    return { status: "idle", label: "Starts with the bot", tone: "neutral" };
  }

  if (server.oauth === "authorized") {
    return { status: "done", label: "Authorized", tone: "positive" };
  }

  return { status: "ready", label: "Ready", tone: "neutral" };
}

function PresetIcon({ preset }: { preset: McpPreset }) {
  const icon = mcpPresetIcon(preset);

  if (!icon) return preset.title[0];

  return (
    <svg viewBox="0 0 24 24" className="size-5" fill={icon.color || "currentColor"}>
      <path d={icon.path} />
    </svg>
  );
}

function ServerIcon({ server }: { server: McpServer }) {
  const matched = useMemo(
    () =>
      mcpPresets
        .flatMap((group) => group.servers)
        .find((preset) => preset.name.toLowerCase() === server.name.toLowerCase()),
    [server.name],
  );

  if (matched) return <PresetIcon preset={matched} />;

  if (server.transport === "stdio") return <Terminal className="size-4" aria-hidden />;

  return <Plug className="size-4" aria-hidden />;
}

function categoryHeadingId(group: string) {
  return `mcp-category-${group.toLowerCase().replaceAll(" ", "-")}`;
}

export function McpWorkbench({
  scope,
  heading,
  servers,
  onAdd,
  extraActions,
  renderServices,
}: {
  scope: McpWorkbenchScope;
  heading?: Ref<HTMLHeadingElement>;
  servers?: McpServer[];
  onAdd?: AddMcpPreset;
  extraActions?: ReactNode;
  renderServices?: (text: string, hasServers: boolean, clear: () => void) => ReactNode;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const [search, setSearch] = useState("");
  // Keep local tool names and Agent requests out of the public registry.
  const [registryTerm, setRegistryTerm] = useState("");

  function changeSearch(value: string) {
    setSearch(value);
    setRegistryTerm("");
  }

  const inputRef = useRef<HTMLInputElement>(null);
  const list = useListKeyboard({ search: inputRef, enabled: scope.kind === "shared" });
  const [filter, setFilter] = useState("All");
  const [statusFilter, setStatusFilter] = useState<"all" | "ready" | "attention" | "off">("all");
  const [showPresets, setShowPresets] = useState(false);
  const [selectedName, setSelectedName] = useState<string>();

  const registryQuery = useInfiniteQuery({
    queryKey: ["mcpCatalog", registryTerm],
    enabled: scope.kind === "shared" && !!registryTerm,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const { data } = await searchMcpCatalog({
        query: { q: registryTerm, cursor: pageParam || undefined },
        signal,
        throwOnError: true,
      });

      return data;
    },
    getNextPageParam: (page) => page.nextCursor,
  });

  const configured = useMemo(() => servers ?? [], [servers]);
  const terms = search.trim().toLowerCase();

  const matchingConfigured = useMemo(() => {
    const filtered = terms
      ? configured.filter(
          (server) =>
            server.name.toLowerCase().includes(terms) ||
            (server.transport ?? "").toLowerCase().includes(terms) ||
            (server.error ?? "").toLowerCase().includes(terms) ||
            server.tools.some((tool) => tool.toLowerCase().includes(terms)),
        )
      : configured;

    return [...filtered].sort((a, b) => {
      const aAtt = isMcpAttention(a) ? 0 : a.state === "disabled" ? 2 : 1;
      const bAtt = isMcpAttention(b) ? 0 : b.state === "disabled" ? 2 : 1;

      return aAtt - bAtt || a.name.localeCompare(b.name);
    });
  }, [configured, terms]);

  const attentionServers = configured.filter(isMcpAttention);

  const failedServers = configured.filter(
    (server) => server.state === "failed" || server.oauth === "reauthorize",
  );

  const disabledServers = configured.filter((server) => server.state === "disabled");

  const visibleServers = matchingConfigured.filter((server) => {
    if (statusFilter === "attention") return isMcpAttention(server);

    if (statusFilter === "off") return server.state === "disabled";

    if (statusFilter === "ready") return server.state !== "disabled" && !isMcpAttention(server);

    return true;
  });

  const filterOptions: {
    id: "all" | "ready" | "attention" | "off";
    label: string;
    tone?: "neutral" | "attention";
  }[] = [
    { id: "all", label: "All" },
    ...(attentionServers.length > 0
      ? [
          {
            id: "attention" as const,
            label: `Attention (${attentionServers.length})`,
            tone: "attention" as const,
          },
        ]
      : []),
    ...(disabledServers.length > 0 ? [{ id: "off" as const, label: `Off (${disabledServers.length})` }] : []),
  ];

  const entries = registryQuery.data?.pages.flatMap((page) => page.servers) ?? [];
  const preview = filter === "All" && !terms;

  const groups = mcpPresets.flatMap(({ group, servers: presets }) => {
    if (!terms && filter !== "All" && filter !== group) return [];

    const matches = presets.filter((preset) => matchMcpPreset(preset, terms));

    return matches.length ? [{ group, matches }] : [];
  });

  const presetCount = mcpPresets.reduce((sum, group) => sum + group.servers.length, 0);
  const presetsExpanded = showPresets || !!terms || (filter !== "All" && filter !== "Configured");

  const selectedServer = selectedName ? configured.find((item) => item.name === selectedName) : undefined;

  return (
    <div ref={list} className="space-y-5 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        {renderServices ? "Tools" : "MCP"}
      </h2>

      <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <div className="sm:w-72 sm:shrink-0">
            <WorkbenchSearch
              inputRef={inputRef}
              id="mcp-catalog-search"
              label={scope.kind === "shared" ? "Search tools" : "Search MCP servers"}
              placeholder={scope.kind === "shared" ? "Search tools and services…" : "Filter Bot MCP servers…"}
              value={search}
              onChange={changeSearch}
            />
          </div>
          {scope.kind === "shared" && presetsExpanded && !terms ? (
            <Select
              aria-label="MCP category"
              className="h-8 rounded-lg border-input bg-popover text-xs sm:w-48"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
            >
              {mcpFilters.map((category) => (
                <option key={category} value={category}>
                  {category === "All" ? "All categories" : category}
                  {category === "Configured" && configured.length ? ` (${configured.length})` : ""}
                </option>
              ))}
            </Select>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {filterOptions.length > 1 ? (
            <WorkbenchFilterPills
              label="Filter integrations by status"
              value={statusFilter}
              onChange={setStatusFilter}
              options={filterOptions}
            />
          ) : null}
          {extraActions}
        </div>
      </div>

      {renderServices?.(search, visibleServers.length > 0, () => changeSearch(""))}
      {failedServers.length > 0 && statusFilter !== "ready" && statusFilter !== "off" ? (
        <AttentionBanner
          tone="negative"
          label="Integrations needing attention"
          title={
            failedServers.length === 1
              ? `${failedServers[0]!.name} needs attention`
              : `${failedServers.length} MCP servers need attention`
          }
          description="Reauthorize, edit, or reload affected servers below so Bots can call their tools."
          action={
            statusFilter !== "attention" ? (
              <Button
                size="xs"
                variant="secondary"
                className="rounded-md"
                onClick={() => setStatusFilter("attention")}
              >
                Show issues
              </Button>
            ) : undefined
          }
        />
      ) : null}

      {filter === "All" || filter === "Configured" ? (
        visibleServers.length ? (
          <WorkbenchSurface>
            <ul role="list" className="divide-y divide-border">
              {visibleServers.map((server) => (
                <McpServerRow
                  key={server.name}
                  server={server}
                  botId={botId}
                  onInspect={() => setSelectedName(server.name)}
                />
              ))}
            </ul>
          </WorkbenchSurface>
        ) : servers && !renderServices ? (
          <WorkbenchEmpty
            icon={<Plug className="size-4" />}
            title={
              terms
                ? "No matching MCP servers"
                : statusFilter === "attention"
                  ? "No integrations need attention"
                  : statusFilter === "off"
                    ? "No disabled MCP servers"
                    : statusFilter === "ready"
                      ? "No active MCP servers"
                      : botId
                        ? "No MCP servers for this Bot"
                        : "No shared MCP servers yet"
            }
            description={
              terms
                ? "Try another name, transport, or tool filter."
                : statusFilter !== "all"
                  ? "Switch the status filter above to see other configured servers."
                  : scope.kind === "shared"
                    ? "Add a Streamable HTTP server manually, pick an official preset below, or search the MCP Registry."
                    : "Add a Bot-specific MCP server or configure shared servers in global Integrations."
            }
            action={
              statusFilter !== "all" || terms ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="rounded-lg px-3"
                  onClick={() => {
                    setStatusFilter("all");
                    changeSearch("");
                  }}
                >
                  Clear filters
                </Button>
              ) : undefined
            }
          />
        ) : null
      ) : null}

      {scope.kind === "shared" && onAdd ? (
        <>
          {terms ? (
            <Button size="sm" variant="outline" onClick={() => setRegistryTerm(search.trim())}>
              Search MCP Registry
            </Button>
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
              <div>
                <h3 className="text-sm font-medium text-foreground">Official presets</h3>
                <p className="text-xs text-muted-foreground">{presetCount} preconfigured MCP servers.</p>
              </div>
              {filter === "All" ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="rounded-lg px-3 text-xs"
                  aria-expanded={presetsExpanded}
                  onClick={() => setShowPresets((open) => !open)}
                >
                  {presetsExpanded ? "Hide presets" : `Browse official presets (${presetCount})`}
                </Button>
              ) : null}
            </div>
          )}

          {presetsExpanded && groups.length ? (
            <section className="space-y-5" aria-label="Official presets">
              {terms ? (
                <h3 className="dex-section-label font-display text-base font-semibold text-foreground">
                  Official presets
                </h3>
              ) : null}
              {groups.map(({ group, matches }) => (
                <div key={group} className="space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <h3
                      id={categoryHeadingId(group)}
                      tabIndex={-1}
                      className="dex-section-label text-sm font-medium text-muted-foreground outline-none"
                    >
                      {group}
                    </h3>
                    {preview && matches.length > 4 ? (
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={`View all ${group} presets`}
                        onClick={() => {
                          setFilter(group);
                          requestAnimationFrame(() =>
                            document.getElementById(categoryHeadingId(group))?.focus(),
                          );
                        }}
                      >
                        {`View all (${matches.length})`}
                      </Button>
                    ) : null}
                  </div>
                  <WorkbenchSurface>
                    <ul
                      role="list"
                      className="dex-directory grid grid-cols-1 gap-x-8 gap-y-4 p-4 md:grid-cols-2"
                    >
                      {(preview ? matches.slice(0, 4) : matches).map((preset) => (
                        <li key={preset.name} className="group/preset flex min-w-0 items-center gap-3">
                          <span
                            className={cn(workbenchIconTile, "font-mono text-sm font-medium")}
                            aria-hidden
                          >
                            <PresetIcon preset={preset} />
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-baseline gap-x-2">
                              <h4 className="text-sm font-medium text-foreground">{preset.title}</h4>
                              <span className="text-xs text-muted-foreground">{presetAuth[preset.auth]}</span>
                            </div>
                            <p className="truncate text-xs text-muted-foreground" title={preset.description}>
                              {preset.description}
                            </p>
                          </div>
                          <Button
                            size="sm"
                            variant="outline"
                            aria-label={`Add ${preset.title}`}
                            className="rounded-lg px-3 pointer-fine:opacity-0 pointer-fine:group-focus-within/preset:opacity-100 pointer-fine:group-hover/preset:opacity-100"
                            onClick={(event) => onAdd(event.currentTarget, preset)}
                          >
                            Add
                          </Button>
                        </li>
                      ))}
                    </ul>
                  </WorkbenchSurface>
                </div>
              ))}
            </section>
          ) : null}

          {registryTerm ? (
            <section className="space-y-3" aria-label="MCP Registry results">
              <h3 className="dex-section-label font-display text-base font-semibold text-foreground">
                MCP Registry
              </h3>
              {registryQuery.isPending ? (
                <p role="status" className="text-xs text-muted-foreground">
                  Searching…
                </p>
              ) : null}
              {registryQuery.error ? (
                <Failure
                  title="Could not search the catalog"
                  error={registryQuery.error}
                  retry={() => {
                    if (registryQuery.isFetchNextPageError) void registryQuery.fetchNextPage();
                    else void registryQuery.refetch();
                  }}
                />
              ) : null}
              {!registryQuery.isPending && !registryQuery.error && entries.length === 0 ? (
                <p className="text-xs text-muted-foreground">No matching servers in MCP Registry.</p>
              ) : null}
              {entries.length > 0 ? (
                <WorkbenchSurface>
                  <ul role="list" className="divide-y divide-border">
                    {entries.map((entry) => (
                      <RegistryRow key={`${entry.name}:${entry.version}`} entry={entry} onAdd={onAdd} />
                    ))}
                  </ul>
                </WorkbenchSurface>
              ) : null}
              {registryQuery.hasNextPage && !registryQuery.isFetchNextPageError ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="rounded-lg px-3"
                  disabled={registryQuery.isFetchingNextPage}
                  onClick={() => void registryQuery.fetchNextPage()}
                >
                  {registryQuery.isFetchingNextPage ? "Loading…" : "Load more"}
                </Button>
              ) : null}
            </section>
          ) : null}
        </>
      ) : null}

      {selectedName ? (
        <McpDetailDrawer
          scope={scope}
          name={selectedName}
          summary={selectedServer}
          onClose={() => setSelectedName(undefined)}
        />
      ) : null}
    </div>
  );
}

function McpServerRow({
  server,
  botId,
  onInspect,
}: {
  server: McpServer;
  botId?: string;
  onInspect: () => void;
}) {
  const shared = server.scope === "dex";
  const canAuthorize = Boolean(server.oauth && server.state !== "disabled" && !(botId && shared));
  const authorizeLabel = server.oauth === "authorize" ? "Authorize" : "Reauthorize";
  const authorize = useAuthorizeMcp(botId);
  const badge = mcpPrimaryBadge(server, Boolean(botId));

  const showSecondaryAuth =
    Boolean(botId) &&
    server.state !== "disabled" &&
    server.oauth === "authorized" &&
    badge.label !== "Authorized";

  return (
    <li className="group relative flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-muted/30 [overflow-wrap:anywhere]">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
        <button
          type="button"
          data-list-row
          aria-label={`Inspect ${server.name}`}
          aria-haspopup="dialog"
          onClick={onInspect}
          className="flex min-w-0 flex-1 items-center gap-3 rounded-lg text-left outline-none after:absolute after:inset-0 focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className={workbenchIconTile} aria-hidden>
            <ServerIcon server={server} />
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-sm font-medium text-foreground">{server.name}</span>
              {botId || server.overrides ? (
                <ScopeBadge scope={server.scope} overrides={server.overrides} />
              ) : null}
              {!botId ? (
                <span className="text-xs text-muted-foreground">MCP · {server.tools.length} tools</span>
              ) : null}
              {server.transport ? <Mono>{server.transport}</Mono> : null}
            </span>
            <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs font-normal text-muted-foreground">
              {botId && server.tools.length > 0 ? (
                <span className="tabular-nums">
                  {server.tools.length} {server.tools.length === 1 ? "tool" : "tools"}
                </span>
              ) : server.state === "disabled" ? (
                <span>Disabled</span>
              ) : server.oauth === "reauthorize" ? (
                <span className="text-red">Needs a new grant</span>
              ) : server.oauth === "authorize" ? (
                <span>Browser sign-in required</span>
              ) : (
                <span>Streamable HTTP</span>
              )}
            </span>
          </span>
          <ChevronRight
            className="size-4 shrink-0 text-muted-foreground transition-colors group-hover:text-foreground sm:hidden"
            aria-hidden
          />
        </button>

        <div className="flex flex-wrap items-center gap-2 pl-10 sm:shrink-0 sm:pl-0">
          {botId && shared ? (
            <Link
              to="/integrations"
              search={{ section: "mcp" }}
              className="relative z-10 text-xs text-muted-foreground underline hover:text-foreground"
            >
              Manage in Integrations
            </Link>
          ) : null}
          {canAuthorize ? (
            <Button
              size="xs"
              variant={server.oauth === "reauthorize" ? "default" : "outline"}
              className="relative z-10 rounded-md px-2.5"
              disabled={authorize.isPending}
              onClick={() => authorize.mutate({ name: server.name, scope: server.scope })}
            >
              {authorize.isPending ? "Authorizing…" : authorizeLabel}
            </Button>
          ) : null}
          <StatusBadge status={badge.status} label={badge.label} tone={badge.tone} size="sm" />
          {showSecondaryAuth ? (
            <StatusBadge status="done" label="Authorized" tone="positive" size="sm" />
          ) : null}
          <ChevronRight
            className="hidden size-4 shrink-0 text-muted-foreground transition-colors group-hover:text-foreground sm:block"
            aria-hidden
          />
        </div>
      </div>

      {authorize.isError ? (
        <div className="relative z-10 pl-10">
          <Failure error={authorize.error} title="Could not complete authorization" />
        </div>
      ) : null}
      {server.error ? (
        <div className="ml-10 rounded-md bg-red-tint px-3 py-2 text-xs text-red">{server.error}</div>
      ) : null}
    </li>
  );
}

type EditAuth = "none" | "header" | "oauth";

type HeaderRow = McpHeaderDraft & { id: string; keepHidden?: boolean };

function McpDetailDrawer({
  scope,
  name,
  summary,
  onClose,
}: {
  scope: McpWorkbenchScope;
  name: string;
  summary?: McpServer;
  onClose: () => void;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const queryClient = useQueryClient();
  const { notify } = useApp();
  const [editing, setEditing] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const detailQuery = useQuery({
    queryKey: botId
      ? getBotMcpServerQueryKey({ path: { botId, name } })
      : getSharedMcpServerQueryKey({ path: { name } }),
    queryFn: async ({ signal }) => {
      const { data } = botId
        ? await getBotMcpServer({ path: { botId, name }, signal, throwOnError: true })
        : await getSharedMcpServer({ path: { name }, signal, throwOnError: true });

      return data;
    },
  });

  const detail = detailQuery.data;
  const authorize = useAuthorizeMcp(botId);

  const invalidate = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: getSharedIntegrationsQueryKey() }),
      queryClient.invalidateQueries({ queryKey: getSharedMcpServerQueryKey({ path: { name } }) }),
      botId
        ? queryClient.invalidateQueries({ queryKey: getBotIntegrationsQueryKey({ path: { botId } }) })
        : queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] }),
      botId
        ? queryClient.invalidateQueries({ queryKey: getBotMcpServerQueryKey({ path: { botId, name } }) })
        : Promise.resolve(),
    ]);
  };

  const toggle = useMutation({
    mutationFn: async (enabled: boolean) => {
      if (botId) {
        const { data } = await setBotMcpServerEnabled({
          path: { botId, name },
          body: { enabled },
          throwOnError: true,
        });

        return data;
      }

      const { data } = await setSharedMcpServerEnabled({
        path: { name },
        body: { enabled },
        throwOnError: true,
      });

      return data;
    },
    onSuccess: async (next) => {
      await invalidate();
      notify(
        next.disabled
          ? `${name} disabled. Applies when ${botId ? "this Bot is" : "Bots are"} idle.`
          : `${name} enabled. Applies when ${botId ? "this Bot is" : "Bots are"} idle.`,
      );
    },
  });

  const remove = useMutation({
    mutationFn: async () => {
      if (botId) {
        await deleteBotMcpServer({ path: { botId, name }, throwOnError: true });
      } else {
        await deleteSharedMcpServer({ path: { name }, throwOnError: true });
      }
    },
    onSuccess: async () => {
      await invalidate();
      notify(
        botId && detail?.overrides
          ? `Removed Bot override for ${name}. Inherited shared settings restored.`
          : `Deleted ${name}.`,
      );
      setConfirmDelete(false);
      onClose();
    },
  });

  const canDelete = !botId || detail?.scope === "agent";
  const isOverride = Boolean(botId && detail?.scope === "agent" && detail.overrides);
  const canEdit = Boolean(detail);
  const effectiveOAuth = detail?.oauthStatus ?? summary?.oauth;

  const canAuthorize = Boolean(
    detail && !detail.disabled && effectiveOAuth && !(botId && detail.scope === "dex"),
  );

  const badge = detail
    ? mcpPrimaryBadge(
        {
          name: detail.name,
          scope: detail.scope,
          overrides: detail.overrides,
          transport: detail.transport,
          state: detail.state,
          tools: detail.tools,
          oauth: detail.oauthStatus,
          error: detail.error,
        },
        Boolean(botId),
      )
    : undefined;

  const busy = toggle.isPending || remove.isPending || authorize.isPending;

  return (
    <>
      <SettingsDrawer
        title={name}
        description={
          botId
            ? detail?.scope === "dex"
              ? "Inherited from shared Integrations. Toggle off or edit to customize for this Bot."
              : detail?.overrides
                ? "Bot-level override replacing the shared declaration."
                : "Bot-specific MCP server declaration."
            : "Shared MCP declaration inherited by all Bots unless overridden."
        }
        pending={busy}
        onClose={() => {
          setEditing(false);
          onClose();
        }}
        footer={
          editing ? null : (
            <div className="flex w-full flex-wrap items-center justify-between gap-2">
              {canDelete ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-red hover:bg-red-tint hover:text-red"
                  disabled={busy || !detail}
                  onClick={() => {
                    remove.reset();
                    setConfirmDelete(true);
                  }}
                >
                  <Trash2 className="size-3.5" aria-hidden />
                  {isOverride ? "Restore inherited" : "Delete server"}
                </Button>
              ) : (
                <Link
                  to="/integrations"
                  search={{ section: "mcp" }}
                  className="inline-flex items-center gap-1 text-xs text-muted-foreground underline hover:text-foreground"
                >
                  Manage shared entry <ExternalLink className="size-3" aria-hidden />
                </Link>
              )}
              <div className="flex flex-wrap items-center gap-2">
                {canEdit && detail ? (
                  <Button variant="outline" size="sm" disabled={busy} onClick={() => setEditing(true)}>
                    {botId && detail.scope === "dex" ? "Override for Bot" : "Edit"}
                  </Button>
                ) : null}
                <Button variant="secondary" size="sm" disabled={busy} onClick={onClose}>
                  Done
                </Button>
              </div>
            </div>
          )
        }
      >
        {detailQuery.isPending ? (
          <Loading rows={3} />
        ) : detailQuery.isError ? (
          <Failure
            title="Could not load MCP server details"
            error={detailQuery.error}
            retry={() => void detailQuery.refetch()}
          />
        ) : detail && editing ? (
          <McpEditForm
            scope={scope}
            detail={detail}
            onCancel={() => setEditing(false)}
            onSaved={async () => {
              await invalidate();
              setEditing(false);
              notify(`Saved ${name}. Applies when ${botId ? "this Bot is" : "Bots are"} idle.`);
            }}
          />
        ) : detail ? (
          <div className="space-y-4">
            <DrawerCard className="flex items-center justify-between gap-4 px-4 py-3">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  {badge ? (
                    <StatusBadge status={badge.status} label={badge.label} tone={badge.tone} size="sm" />
                  ) : null}
                  <ScopeBadge scope={detail.scope} overrides={detail.overrides} />
                </div>
                <p className="text-xs text-muted-foreground">
                  {detail.disabled
                    ? botId && detail.hasShared && !detail.url && !detail.command
                      ? "Disabled for this Bot only. Turn on to restore the shared server."
                      : "Disabled. Bots will not connect to this server."
                    : botId
                      ? "Changes take effect on next Bot reload or idle transition."
                      : "Open Bots pick up changes when they become idle."}
                </p>
              </div>
              <label className="flex shrink-0 items-center gap-2 text-xs font-medium text-foreground">
                <Switch
                  checked={!detail.disabled}
                  disabled={busy}
                  aria-label={`Enable ${detail.name}`}
                  onCheckedChange={(checked) => {
                    playHaptic("light");
                    toggle.mutate(checked);
                  }}
                />
                <span>{detail.disabled ? "Off" : "Enabled"}</span>
              </label>
            </DrawerCard>

            {toggle.isError ? <Failure title="Could not update server state" error={toggle.error} /> : null}

            {detail.error ? <Failure title="Server error" error={detail.error} /> : null}

            {canAuthorize ? (
              <DrawerCard className="flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0 flex-1 space-y-0.5">
                  <p className="text-xs font-medium text-foreground">Browser OAuth</p>
                  <p className="text-xs text-muted-foreground">
                    {effectiveOAuth === "authorized"
                      ? "Encrypted grant stored. Reauthorize if scopes changed."
                      : effectiveOAuth === "reauthorize"
                        ? "Previous grant expired or rejected. Reauthorize to reconnect."
                        : "Sign in through this browser to store an encrypted OAuth grant."}
                  </p>
                </div>
                <Button
                  size="sm"
                  variant={effectiveOAuth === "authorized" ? "outline" : "default"}
                  className="shrink-0 self-start sm:self-center"
                  disabled={busy}
                  onClick={() => authorize.mutate({ name: detail.name, scope: detail.scope })}
                >
                  {authorize.isPending ? (
                    <>
                      <Spinner /> Authorizing…
                    </>
                  ) : effectiveOAuth === "authorize" ? (
                    "Authorize"
                  ) : (
                    "Reauthorize"
                  )}
                </Button>
              </DrawerCard>
            ) : null}

            {authorize.isError ? (
              <Failure title="Could not complete authorization" error={authorize.error} />
            ) : null}

            <DrawerCard>
              <Facts rows={buildMcpFactRows(detail)} />
            </DrawerCard>

            {detail.headers && Object.keys(detail.headers).length > 0 ? (
              <div className="space-y-2">
                <h3 className="text-xs font-medium text-muted-foreground">HTTP headers</h3>
                <DrawerCard>
                  <Facts
                    monoLabels
                    rows={Object.entries(detail.headers).map(([key, val]) => [
                      key,
                      <Mono key={key}>{val}</Mono>,
                    ])}
                  />
                </DrawerCard>
              </div>
            ) : null}

            {detail.env && Object.keys(detail.env).length > 0 ? (
              <div className="space-y-2">
                <h3 className="text-xs font-medium text-muted-foreground">Environment variables</h3>
                <DrawerCard>
                  <Facts
                    monoLabels
                    rows={Object.entries(detail.env).map(([key, val]) => [key, <Mono key={key}>{val}</Mono>])}
                  />
                </DrawerCard>
              </div>
            ) : null}

            {botId ? (
              <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-xs font-medium text-muted-foreground">Discovered tools</h3>
                  <span className="text-xs tabular-nums text-muted-foreground">{detail.tools.length}</span>
                </div>
                {detail.tools.length > 0 ? (
                  <DrawerCard className="p-3">
                    <ul className="flex flex-wrap gap-1.5">
                      {detail.tools.map((tool) => (
                        <li
                          key={tool}
                          className="inline-flex items-center gap-1 rounded-md border border-border bg-muted/40 px-2 py-1 font-mono text-xs text-foreground"
                        >
                          <Wrench className="size-3 text-muted-foreground" aria-hidden />
                          {tool}
                        </li>
                      ))}
                    </ul>
                  </DrawerCard>
                ) : (
                  <Note>
                    {detail.state === "connected"
                      ? "Connected, but this server advertised no tools."
                      : "Tools appear here once the Bot connects or reloads this server."}
                  </Note>
                )}
              </div>
            ) : null}
          </div>
        ) : null}
      </SettingsDrawer>

      {confirmDelete && detail ? (
        <Confirm
          title={isOverride ? `Restore inherited ${detail.name}` : `Delete ${detail.name}`}
          description={
            isOverride
              ? "Removes this Bot's override so it inherits the shared MCP declaration again."
              : botId
                ? "Removes this MCP declaration from this Bot. Secrets in the vault stay untouched."
                : "Removes this shared MCP declaration for all Bots without a Bot-level override. Vault secrets stay untouched."
          }
          confirmLabel={isOverride ? "Restore inherited" : "Delete server"}
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
    </>
  );
}

function McpEditForm({
  scope,
  detail,
  onCancel,
  onSaved,
}: {
  scope: McpWorkbenchScope;
  detail: McpServerDetail;
  onCancel: () => void;
  onSaved: () => Promise<void>;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const isStdio = detail.transport === "stdio";
  const [url, setUrl] = useState(detail.url ?? "");
  const [command, setCommand] = useState(detail.command ?? "");
  const [argsText, setArgsText] = useState((detail.args ?? []).join("\n"));
  const [cwd, setCwd] = useState(detail.cwd ?? "");

  const [auth, setAuth] = useState<EditAuth>(
    detail.oauth ? "oauth" : detail.headers && Object.keys(detail.headers).length > 0 ? "header" : "none",
  );

  const [headers, setHeaders] = useState<HeaderRow[]>(() =>
    Object.entries(detail.headers ?? {}).map(([key, value]) => ({
      id: newId(),
      name: key,
      value,
      secret: value === "[hidden]" || requiresVault(key) || value.includes("${vault:"),
      keepHidden: value === "[hidden]",
    })),
  );

  const [envRows, setEnvRows] = useState<{ id: string; name: string; value: string }[]>(() =>
    Object.entries(detail.env ?? {}).map(([key, value]) => ({ id: newId(), name: key, value })),
  );

  const [advanced, setAdvanced] = useState(
    Boolean(detail.oauth?.clientId || detail.oauth?.clientSecret || detail.oauth?.scope),
  );

  const [clientId, setClientId] = useState(detail.oauth?.clientId ?? "");

  const [secretName, setSecretName] = useState(
    detail.oauth?.clientSecret?.startsWith("vault:")
      ? detail.oauth.clientSecret.slice("vault:".length)
      : detail.oauth?.clientSecret === "[hidden]"
        ? "[hidden]"
        : "",
  );

  const [oauthScope, setOauthScope] = useState(detail.oauth?.scope ?? "");
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string>();
  const advancedId = useId();

  const trimmedSecret = secretName.trim();

  const secretError =
    trimmedSecret && trimmedSecret !== "[hidden]" && !vaultNamePattern.test(trimmedSecret)
      ? "Use a vault name: letters, digits, and _."
      : trimmedSecret && !clientId.trim()
        ? "Add a Client ID for this client secret."
        : undefined;

  const headerError = !isStdio && auth === "header" ? checkMcpHeaders(headers) : undefined;

  const canSave =
    !saving &&
    (isStdio
      ? Boolean(command.trim())
      : Boolean(url.trim()) && !headerError && !(auth === "oauth" && secretError));

  async function submit() {
    if (!canSave) return;

    setSaving(true);
    setSaveError(undefined);
    const createdVaultKeys: string[] = [];
    const vaultScope = botId ? "agent" : "dex";
    const vaultPath = { botId: botId ?? "default" };

    try {
      const body: McpServerUpdateInput = {
        type: isStdio ? "stdio" : "http",
        disabled: detail.disabled,
      };

      if (isStdio) {
        body.command = command.trim();

        const parsedArgs = argsText
          .split(/\r?\n/)
          .map((line) => line.trim())
          .filter(Boolean);

        if (parsedArgs.length) body.args = parsedArgs;

        if (cwd.trim()) body.cwd = cwd.trim();

        const envMap: Record<string, string> = {};

        for (const row of envRows) {
          const key = row.name.trim();

          if (key) envMap[key] = row.value;
        }

        if (Object.keys(envMap).length) body.env = envMap;
      } else {
        body.url = url.trim();

        if (auth === "oauth") {
          const oauth: NonNullable<McpServerUpdateInput["oauth"]> = {};

          if (clientId.trim()) oauth.clientId = clientId.trim();

          if (trimmedSecret) {
            oauth.clientSecret = trimmedSecret === "[hidden]" ? "[hidden]" : `vault:${trimmedSecret}`;

            if (detail.oauth?.tokenEndpointAuthMethod) {
              oauth.tokenEndpointAuthMethod = detail.oauth.tokenEndpointAuthMethod;
            }
          }

          if (oauthScope.trim()) oauth.scope = oauthScope.trim();

          body.oauth = oauth;
        } else if (auth === "header") {
          const headerMap: Record<string, string> = {};
          const suffix = newId().replaceAll("-", "");
          const pendingWrites: { key: string; value: string }[] = [];

          for (const row of headers) {
            const key = row.name.trim();
            const val = row.value.trim();

            if (
              val === "[hidden]" ||
              /\$\{vault:[A-Za-z_][A-Za-z0-9_]*\}|^vault:[A-Za-z_][A-Za-z0-9_]*$/.test(val)
            ) {
              headerMap[key] = val;
            } else if (row.secret || requiresVault(key)) {
              const vaultKey = `MCP_${detail.name.replaceAll("-", "_")}_${suffix}_${pendingWrites.length + 1}`;
              pendingWrites.push({ key: vaultKey, value: val });
              headerMap[key] = `\${vault:${vaultKey}}`;
            } else {
              headerMap[key] = val;
            }
          }

          if (pendingWrites.length) {
            const results = await Promise.allSettled(
              pendingWrites.map(({ key, value }) =>
                putVault({
                  path: vaultPath,
                  body: { scope: vaultScope, name: key, value },
                  throwOnError: true,
                }),
              ),
            );

            for (let i = 0; i < results.length; i++) {
              if (results[i]?.status === "fulfilled") createdVaultKeys.push(pendingWrites[i]!.key);
            }

            const failed = results.find((result) => result.status === "rejected");

            if (failed) throw failed.reason;
          }

          body.headers = headerMap;
        }
      }

      if (botId) {
        await updateBotMcpServer({ path: { botId, name: detail.name }, body, throwOnError: true });
      } else {
        await updateSharedMcpServer({ path: { name: detail.name }, body, throwOnError: true });
      }

      await onSaved();
    } catch (error) {
      if (createdVaultKeys.length) {
        await Promise.allSettled(
          createdVaultKeys.map((key) =>
            deleteVault({ path: vaultPath, query: { scope: vaultScope, name: key } }),
          ),
        );
      }

      setSaveError(errorText(error));
    } finally {
      setSaving(false);
    }
  }

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
    >
      {isStdio ? (
        <>
          <Field label="Command">
            {({ id }) => (
              <Input
                id={id}
                value={command}
                onChange={(event) => setCommand(event.target.value)}
                disabled={saving}
                required
              />
            )}
          </Field>
          <Field label="Arguments" hint="One argument per line.">
            {({ id, describedBy }) => (
              <textarea
                id={id}
                aria-describedby={describedBy}
                rows={3}
                value={argsText}
                onChange={(event) => setArgsText(event.target.value)}
                disabled={saving}
                className="w-full rounded-dex-field border border-input bg-background px-3 py-2 font-mono text-xs text-foreground outline-none focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
              />
            )}
          </Field>
          <Field label="Working directory" hint="Optional. Relative paths start at the Bot workspace.">
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                value={cwd}
                onChange={(event) => setCwd(event.target.value)}
                disabled={saving}
              />
            )}
          </Field>
          <div className="space-y-2">
            <span className="text-xs font-medium text-foreground">Environment variables</span>
            {envRows.map((row, index) => (
              <div key={row.id} className="grid grid-cols-[1fr_1fr_auto] items-center gap-2">
                <Input
                  aria-label={`Env ${index + 1} name`}
                  placeholder="KEY"
                  value={row.name}
                  disabled={saving}
                  onChange={(event) =>
                    setEnvRows((prev) =>
                      prev.map((item) => (item.id === row.id ? { ...item, name: event.target.value } : item)),
                    )
                  }
                />
                <Input
                  aria-label={`Env ${index + 1} value`}
                  placeholder="vault:NAME or value"
                  value={row.value}
                  disabled={saving}
                  onChange={(event) =>
                    setEnvRows((prev) =>
                      prev.map((item) =>
                        item.id === row.id ? { ...item, value: event.target.value } : item,
                      ),
                    )
                  }
                />
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  disabled={saving}
                  onClick={() => setEnvRows((prev) => prev.filter((item) => item.id !== row.id))}
                >
                  Remove
                </Button>
              </div>
            ))}
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={saving}
              onClick={() => setEnvRows((prev) => [...prev, { id: newId(), name: "", value: "" }])}
            >
              <Plus aria-hidden /> Add variable
            </Button>
          </div>
        </>
      ) : (
        <>
          <Field
            label="Server URL"
            hint="HTTPS, or HTTP on loopback. Keep ?[hidden] to preserve a hidden query string."
          >
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                value={url}
                onChange={(event) => setUrl(event.target.value)}
                disabled={saving}
                required
              />
            )}
          </Field>
          <div className="flex flex-col gap-1.5">
            <span aria-hidden className="text-xs font-medium text-foreground">
              Authentication
            </span>
            <RadioSegments
              label="Authentication"
              options={authOptions}
              value={auth}
              onChange={(next) => {
                if (!saving) setAuth(next);
              }}
              className="[&_button]:px-2 [&_button]:text-xs"
            />
          </div>
          {auth === "header" ? (
            <div className="space-y-3">
              {headers.map((row, index) => {
                const secret = row.secret || requiresVault(row.name);

                const update = (next: Partial<HeaderRow>) =>
                  setHeaders((prev) =>
                    prev.map((item) => (item.id === row.id ? { ...item, ...next } : item)),
                  );

                return (
                  <div key={row.id} className="space-y-2.5 rounded-lg border border-border p-3">
                    <Field label={`Header ${index + 1} name`}>
                      {({ id }) => (
                        <Input
                          id={id}
                          value={row.name}
                          onChange={(event) => update({ name: event.target.value })}
                          disabled={saving}
                          required
                        />
                      )}
                    </Field>
                    <Field
                      label={`Header ${index + 1} value`}
                      hint="Use [hidden] to keep an existing secret, or ${vault:NAME} to reference a vault entry."
                    >
                      {({ id, describedBy }) => (
                        <Input
                          id={id}
                          aria-describedby={describedBy}
                          type={
                            secret && row.value !== "[hidden]" && !row.value.includes("${vault:")
                              ? "password"
                              : "text"
                          }
                          value={row.value}
                          onChange={(event) => update({ value: event.target.value, keepHidden: false })}
                          disabled={saving}
                          required
                        />
                      )}
                    </Field>
                    <div className="flex items-center justify-between gap-2">
                      <label className="flex items-center gap-2 text-xs text-muted-foreground">
                        <Switch
                          checked={secret}
                          disabled={saving || requiresVault(row.name)}
                          onCheckedChange={(checked) => update({ secret: checked })}
                          aria-label={`Header ${index + 1} secret`}
                          size="sm"
                        />
                        Store in vault
                      </label>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        disabled={saving}
                        onClick={() => setHeaders((prev) => prev.filter((item) => item.id !== row.id))}
                      >
                        Remove
                      </Button>
                    </div>
                  </div>
                );
              })}
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={saving}
                onClick={() =>
                  setHeaders((prev) => [...prev, { id: newId(), name: "", value: "", secret: false }])
                }
              >
                <Plus aria-hidden /> Add header
              </Button>
              {headerError ? <p className="text-xs text-muted-foreground">{headerError}</p> : null}
            </div>
          ) : null}
          {auth === "oauth" ? (
            <div className="space-y-3">
              <Button
                type="button"
                size="xs"
                variant="ghost"
                aria-expanded={advanced}
                aria-controls={advancedId}
                onClick={() => setAdvanced((open) => !open)}
              >
                {advanced ? <ChevronDown aria-hidden /> : <ChevronRight aria-hidden />}
                OAuth client options
              </Button>
              {advanced ? (
                <div id={advancedId} className="space-y-3 rounded-lg border border-border p-3">
                  <Field label="Client ID">
                    {({ id }) => (
                      <Input
                        id={id}
                        value={clientId}
                        onChange={(event) => setClientId(event.target.value)}
                        disabled={saving}
                      />
                    )}
                  </Field>
                  <Field
                    label="Client secret vault name"
                    hint="Vault name at this scope, or [hidden] to keep the stored secret."
                    error={secretError}
                  >
                    {({ id, describedBy, invalid }) => (
                      <Input
                        id={id}
                        aria-describedby={describedBy}
                        aria-invalid={invalid || undefined}
                        value={secretName}
                        onChange={(event) => setSecretName(event.target.value)}
                        disabled={saving}
                        spellCheck={false}
                      />
                    )}
                  </Field>
                  <Field label="Scope">
                    {({ id }) => (
                      <Input
                        id={id}
                        value={oauthScope}
                        onChange={(event) => setOauthScope(event.target.value)}
                        disabled={saving}
                      />
                    )}
                  </Field>
                </div>
              ) : null}
            </div>
          ) : null}
        </>
      )}

      {saveError ? <Failure title="Could not update MCP server" error={saveError} /> : null}

      <div className="flex items-center justify-end gap-2 border-t border-border pt-3">
        <Button type="button" variant="secondary" size="sm" disabled={saving} onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={!canSave}>
          {saving ? (
            <>
              <Spinner /> Saving…
            </>
          ) : (
            "Save changes"
          )}
        </Button>
      </div>
    </form>
  );
}

function buildMcpFactRows(detail: McpServerDetail): [string, ReactNode][] {
  const rows: [string, ReactNode][] = [
    [
      "Scope",
      detail.scope === "dex"
        ? "Shared (all Bots)"
        : detail.overrides
          ? "Bot override (replaces shared)"
          : "Bot only",
    ],
    [
      "Transport",
      detail.transport === "http"
        ? "Streamable HTTP"
        : detail.transport === "stdio"
          ? "Stdio (control host)"
          : "Disable-only override",
    ],
  ];

  if (detail.url) rows.push(["Server URL", <CopyChip key="url" value={detail.url} />]);

  if (detail.command) {
    rows.push(["Command", <Mono key="cmd">{detail.command}</Mono>]);

    if (detail.args?.length) rows.push(["Arguments", <Mono key="args">{detail.args.join(" ")}</Mono>]);

    if (detail.cwd) rows.push(["Working dir", <Mono key="cwd">{detail.cwd}</Mono>]);
  }

  rows.push([
    "Authentication",
    detail.oauth
      ? "Browser OAuth"
      : detail.headers && Object.keys(detail.headers).length > 0
        ? "HTTP headers"
        : "None",
  ]);

  if (detail.oauth?.clientId) rows.push(["OAuth Client ID", <Mono key="cid">{detail.oauth.clientId}</Mono>]);

  if (detail.oauth?.clientSecret)
    rows.push(["Client secret", <Mono key="csec">{detail.oauth.clientSecret}</Mono>]);

  if (detail.oauth?.scope) rows.push(["OAuth scope", <Mono key="scope">{detail.oauth.scope}</Mono>]);

  return rows;
}

function registryDraft(entry: McpCatalogEntry, remote: McpCatalogRemote): McpDraft {
  const name = entry.name
    .split("/")
    .at(-1)
    ?.toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "");

  const headers = remote.headers.flatMap((header) => {
    const secret = header.isSecret || requiresVault(header.name);

    return header.isRequired
      ? [
          {
            name: header.name,
            value: secret ? "" : (header.value ?? ""),
            secret,
            description: header.description,
            required: true,
          },
        ]
      : [];
  });

  return {
    name: name?.slice(0, 32) || "mcp-server",
    url: remote.url,
    auth: headers.length ? "header" : "none",
    headers,
  };
}

function RegistryRow({ entry, onAdd }: { entry: McpCatalogEntry; onAdd: AddMcpPreset }) {
  const title = entry.title || entry.name;
  const remotes = entry.remotes.filter((remote) => remote.addable);

  return (
    <li className="space-y-2 px-4 py-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline gap-2">
        <h4 className="text-sm font-medium text-foreground">{title}</h4>
        <span className="font-mono text-xs text-muted-foreground">{entry.version}</span>
      </div>
      <p className="text-xs text-muted-foreground">{entry.description}</p>
      {entry.addable ? (
        <ul className="space-y-2">
          {remotes.map((remote) => (
            <li key={remote.url} className="flex flex-wrap items-center gap-3">
              <span className="min-w-0 flex-1 font-mono text-xs text-muted-foreground">{remote.url}</span>
              <Button
                size="sm"
                variant="outline"
                className="rounded-lg px-3"
                aria-label={remotes.length > 1 ? `Add ${title} at ${remote.url}` : `Add ${title}`}
                onClick={(event) => onAdd(event.currentTarget, registryDraft(entry, remote))}
              >
                Add
              </Button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-muted-foreground">{entry.reason}</p>
      )}
    </li>
  );
}

export function ReloadMcpButton({ pending, onClick }: { pending: boolean; onClick: () => void }) {
  return (
    <Button variant="secondary" size="sm" className="rounded-lg px-3" disabled={pending} onClick={onClick}>
      <RefreshCw className={cn("size-3.5", pending && "dex-anim-spin-fast")} aria-hidden />
      <span>{pending ? "Reloading…" : "Reload"}</span>
    </Button>
  );
}
