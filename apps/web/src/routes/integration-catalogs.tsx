import { useEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { BookOpen, Search } from "lucide-react";
import { searchMcpCatalog, searchSkillCatalog } from "../api/generated/sdk.gen";
import type {
  McpCatalogEntry,
  McpCatalogRemote,
  McpServer,
  Skill,
  SkillCatalogEntry,
} from "../api/generated/types.gen";
import { Failure } from "../components/feedback";
import { Input, Select } from "../components/form";
import { Button } from "../components/ui/button";
import { type McpDraft, requiresVault } from "../lib/mcp-declaration";
import { matchMcpPreset, type McpPreset, mcpPresetIcon, mcpPresets } from "../lib/mcp-presets";
import { skillSource } from "../lib/skill-install";
import { cn } from "../lib/utils";
import { ServerRow } from "./skills";

function useCatalogSearch() {
  const [text, setText] = useState("");
  const [q, setQuery] = useState("");
  const trimmed = text.trim();

  useEffect(() => {
    if (trimmed === q) return;

    const timer = setTimeout(() => setQuery(trimmed), 300);

    return () => clearTimeout(timer);
  }, [trimmed, q]);

  return { text, setText, q, settled: trimmed === q };
}

const directoryGrid =
  "dex-directory dex-group grid grid-cols-1 gap-x-10 gap-y-4 rounded-2xl border border-border bg-card p-4 sm:bg-sidebar dark:sm:bg-background md:grid-cols-2";

const iconTile =
  "flex size-10 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/40 text-foreground";

type DirectoryHeadingRef = Ref<HTMLHeadingElement>;

function DirectoryHeading({
  title,
  heading,
  count,
}: {
  title: string;
  heading?: DirectoryHeadingRef;
  count?: number;
}) {
  return (
    <div className="flex items-baseline gap-2">
      <h2
        ref={heading}
        tabIndex={heading ? -1 : undefined}
        className="dex-section-label text-base font-semibold outline-none"
      >
        {title}
      </h2>
      {count ? <span className="text-xs tabular-nums text-muted-foreground">{count}</span> : null}
    </div>
  );
}

function CatalogSearch({
  id,
  label,
  placeholder,
  search,
  input,
}: {
  id: string;
  label: string;
  placeholder: string;
  search: ReturnType<typeof useCatalogSearch>;
  input?: Ref<HTMLInputElement>;
}) {
  return (
    <div className="relative">
      <Search
        className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
        aria-hidden
      />
      <Input
        ref={input}
        id={id}
        aria-label={label}
        type="search"
        value={search.text}
        maxLength={200}
        placeholder={placeholder}
        className="h-10 rounded-xl border-border bg-card pl-[calc(2rem_+_4px)] sm:bg-sidebar dark:sm:bg-background max-sm:min-h-11 pointer-coarse:min-h-11 focus-visible:ring-1 focus-visible:ring-ring"
        onChange={(event) => search.setText(event.target.value)}
      />
    </div>
  );
}

export function SkillCatalog({
  heading,
  shared,
  focus,
  onInstall,
}: {
  heading: DirectoryHeadingRef;
  shared?: Skill[];
  focus: boolean;
  onInstall: (skill: SkillCatalogEntry) => void;
}) {
  const search = useCatalogSearch();
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (focus && input.current) {
      input.current.focus({ preventScroll: true });
      input.current.scrollIntoView({ block: "center" });
    }
  }, [focus]);

  const query = useInfiniteQuery({
    queryKey: ["skillCatalog", search.q],
    enabled: !!search.q && search.settled,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const { data } = await searchSkillCatalog({
        query: { q: search.q, offset: pageParam },
        signal,
        throwOnError: true,
      });

      return data;
    },
    getNextPageParam: (page) => page.nextOffset,
  });

  const skills = query.data?.pages.flatMap((page) => page.skills) ?? [];

  return (
    <div className="space-y-6">
      <DirectoryHeading title="Skills" heading={heading} count={shared?.length} />
      <div className="max-w-sm">
        <CatalogSearch
          id="skill-catalog-search"
          label="Search skill catalog"
          placeholder="Find a skill, such as PDF"
          search={search}
          input={input}
        />
      </div>
      {shared?.length ? (
        <ul role="list" className={directoryGrid}>
          {shared.map((skill) => (
            <li key={skill.name} className="flex min-w-0 items-start gap-3 [overflow-wrap:anywhere]">
              <span className={iconTile} aria-hidden>
                <BookOpen className="size-4" />
              </span>
              <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-baseline gap-x-2">
                  <h3 className="font-mono text-sm font-medium">{skill.name}</h3>
                  <span className="text-xs text-muted-foreground">Shared</span>
                </div>
                <p className={cn("text-xs", skill.error ? "text-red" : "text-muted-foreground")}>
                  {skill.error ?? skill.description}
                </p>
              </div>
            </li>
          ))}
        </ul>
      ) : shared ? (
        <p className="text-sm text-muted-foreground">No shared skills yet.</p>
      ) : null}
      {search.settled && search.q ? (
        <CatalogResults
          title="Skill catalog"
          query={query}
          empty={skills.length ? undefined : "No matching skills in catalog."}
          more="Load more skills"
        >
          {skills.map((skill) => {
            const source = skillSource(skill.sourceUrl);

            return (
              <li key={skill.id} className="flex items-start gap-3">
                <span className={iconTile} aria-hidden>
                  <BookOpen className="size-4" />
                </span>
                <div className="min-w-0 flex-1 space-y-1 [overflow-wrap:anywhere]">
                  <h3 className="text-sm font-medium">{skill.name}</h3>
                  <p className="text-xs text-muted-foreground">{skill.description}</p>
                  {source ? (
                    <a href={source} target="_blank" rel="noreferrer" className="text-xs underline">
                      {skill.author ? `Source by ${skill.author}` : "View source"}
                    </a>
                  ) : (
                    <p className="text-xs text-muted-foreground">No supported source link.</p>
                  )}
                </div>
                {source ? (
                  <Button
                    size="sm"
                    variant="outline"
                    aria-label={`Install ${skill.name}`}
                    onClick={() => onInstall(skill)}
                  >
                    Install
                  </Button>
                ) : null}
              </li>
            );
          })}
        </CatalogResults>
      ) : null}
    </div>
  );
}

const presetAuth = {
  none: "No sign-in",
  oauth: "Browser OAuth",
  header: "Token",
  "oauth-client": "OAuth client",
};

function PresetIcon({ preset }: { preset: McpPreset }) {
  const icon = mcpPresetIcon(preset);

  if (!icon) return preset.title[0];

  return (
    <svg viewBox="0 0 24 24" className="size-5" fill={icon.color || "currentColor"}>
      <path d={icon.path} />
    </svg>
  );
}

const mcpFilters = ["All", "Configured", ...mcpPresets.map(({ group }) => group)];

type AddMcpPreset = (trigger: HTMLButtonElement, draft: McpDraft) => void;

function categoryHeadingId(group: string) {
  return `mcp-category-${group.toLowerCase().replaceAll(" ", "-")}`;
}

export function McpCatalog({
  heading,
  servers,
  onAdd,
}: {
  heading: DirectoryHeadingRef;
  servers?: McpServer[];
  onAdd: AddMcpPreset;
}) {
  const search = useCatalogSearch();
  const [filter, setFilter] = useState("All");
  const [statusFilter, setStatusFilter] = useState<"all" | "connected" | "attention">("all");
  const [showPresets, setShowPresets] = useState(false);

  const query = useInfiniteQuery({
    queryKey: ["mcpCatalog", search.q],
    enabled: !!search.q && search.settled,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const { data } = await searchMcpCatalog({
        query: { q: search.q, cursor: pageParam || undefined },
        signal,
        throwOnError: true,
      });

      return data;
    },
    getNextPageParam: (page) => page.nextCursor,
  });

  const configured = servers ?? [];

  const isAttention = (server: McpServer) =>
    server.state === "failed" || server.oauth === "reauthorize" || server.oauth === "authorize";

  const connectedServers = configured.filter(
    (server) => server.state === "connected" || (server.state === "idle" && !isAttention(server)),
  );

  const attentionServers = configured.filter(isAttention);

  const visibleServers =
    statusFilter === "connected"
      ? connectedServers
      : statusFilter === "attention"
        ? attentionServers
        : configured;

  const entries = query.data?.pages.flatMap((page) => page.servers) ?? [];
  const terms = search.text.trim().toLowerCase();
  const preview = filter === "All" && !terms;

  const groups = mcpPresets.flatMap(({ group, servers: presets }) => {
    if (!terms && filter !== "All" && filter !== group) return [];

    const matches = presets.filter((preset) => matchMcpPreset(preset, terms));

    return matches.length ? [{ group, matches }] : [];
  });

  const presetCount = mcpPresets.reduce((sum, group) => sum + group.servers.length, 0);
  const presetsExpanded = showPresets || !!terms || (filter !== "All" && filter !== "Configured");

  return (
    <div className="space-y-5 pb-24 dex-touch:pb-[calc(6rem+env(safe-area-inset-bottom))]">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        MCP
      </h2>
      <div className="flex flex-col gap-3">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <div className="sm:w-72 sm:shrink-0">
            <CatalogSearch
              id="mcp-catalog-search"
              label="Search MCP Registry"
              placeholder="Search integrations & MCPs…"
              search={search}
            />
          </div>
          {presetsExpanded ? (
            <Select
              aria-label="MCP category"
              className="h-10 max-sm:min-h-11 pointer-coarse:min-h-11 rounded-xl border-border bg-card sm:bg-sidebar dark:sm:bg-background sm:w-52"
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
        <div role="group" aria-label="Filter integrations by status" className="flex flex-wrap gap-2">
          {(
            [
              { id: "all", label: `All (${configured.length})` },
              { id: "connected", label: `Connected (${connectedServers.length})` },
              { id: "attention", label: `Needs attention (${attentionServers.length})` },
            ] as const
          ).map((pill) => (
            <button
              key={pill.id}
              type="button"
              aria-pressed={statusFilter === pill.id}
              onClick={() => setStatusFilter(pill.id)}
              className="min-h-8 max-sm:min-h-11 pointer-coarse:min-h-11 rounded-full border border-border bg-card px-3.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground sm:bg-sidebar dark:sm:bg-background aria-pressed:border-transparent aria-pressed:bg-muted aria-pressed:font-semibold aria-pressed:text-foreground"
            >
              {pill.label}
            </button>
          ))}
        </div>
      </div>

      {attentionServers.length > 0 && statusFilter !== "connected" ? (
        <section
          aria-label="Integrations needing attention"
          className="rounded-xl border border-border bg-red-tint p-3.5"
        >
          <div className="flex items-center gap-2">
            <span aria-hidden className="size-2 shrink-0 rounded-full bg-red-solid" />
            <p className="text-sm font-medium text-red">
              {attentionServers.length === 1
                ? `${attentionServers[0]!.name} needs attention`
                : `${attentionServers.length} integrations need attention`}
            </p>
          </div>
          <p className="mt-1 text-xs text-foreground/80">
            Reconnect or re-authorize affected MCP servers below so Bots can continue using their tools.
          </p>
        </section>
      ) : null}

      {filter === "All" || filter === "Configured" ? (
        visibleServers.length ? (
          <ul role="list" className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {visibleServers.map((server) => (
              <ServerRow
                key={server.name}
                server={server}
                className="rounded-xl border border-border bg-card p-3.5 sm:bg-sidebar dark:sm:bg-background"
              />
            ))}
          </ul>
        ) : servers ? (
          <section className="rounded-xl border border-border bg-card p-4 sm:bg-sidebar dark:sm:bg-background">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="text-sm font-medium text-foreground">
                  {statusFilter === "attention"
                    ? "No integrations need attention"
                    : statusFilter === "connected"
                      ? "No connected MCP servers"
                      : "Shared MCP servers"}
                </h3>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {statusFilter === "all"
                    ? "No shared MCP servers are configured yet. Add a server or browse official presets."
                    : "Try switching the status filter above to view other integrations."}
                </p>
              </div>
              {statusFilter === "all" ? (
                <span className="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground tabular-nums">
                  0 connected
                </span>
              ) : null}
            </div>
          </section>
        ) : null
      ) : null}

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-4">
        <div>
          <h3 className="text-sm font-medium text-foreground">Official presets &amp; registry</h3>
          <p className="text-xs text-muted-foreground">
            {presetCount} preconfigured MCP servers available to add.
          </p>
        </div>
        {!terms && filter === "All" ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            aria-expanded={presetsExpanded}
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            onClick={() => setShowPresets((open) => !open)}
          >
            {presetsExpanded ? "Hide presets" : `Browse official presets (${presetCount})`}
          </Button>
        ) : null}
      </div>

      {presetsExpanded && groups.length ? (
        <section className="space-y-5" aria-label="Official presets">
          {terms ? <DirectoryHeading title="Official presets" /> : null}
          {groups.map(({ group, matches }) => (
            <div key={group} className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <h3
                  id={categoryHeadingId(group)}
                  tabIndex={-1}
                  className="dex-section-label text-sm font-medium text-muted-foreground"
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
                      requestAnimationFrame(() => document.getElementById(categoryHeadingId(group))?.focus());
                    }}
                  >
                    {`View all (${matches.length})`}
                  </Button>
                ) : null}
              </div>
              <ul role="list" className={directoryGrid}>
                {(preview ? matches.slice(0, 4) : matches).map((preset) => (
                  <li key={preset.name} className="group/preset flex min-w-0 items-center gap-3">
                    <span className={cn(iconTile, "font-mono text-sm font-medium")} aria-hidden>
                      <PresetIcon preset={preset} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-baseline gap-x-2">
                        <h4 className="text-sm font-medium">{preset.title}</h4>
                        <span className="text-xs text-muted-foreground">{presetAuth[preset.auth]}</span>
                      </div>
                      <p className="truncate text-xs text-muted-foreground" title={preset.description}>
                        {preset.description}
                      </p>
                    </div>
                    {/* With a mouse, Add appears on hover or focus so the list does not fill with buttons. */}
                    <Button
                      size="sm"
                      variant="outline"
                      aria-label={`Add ${preset.title}`}
                      className="pointer-fine:opacity-0 pointer-fine:group-focus-within/preset:opacity-100 pointer-fine:group-hover/preset:opacity-100"
                      onClick={(event) => onAdd(event.currentTarget, preset)}
                    >
                      Add
                    </Button>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </section>
      ) : null}
      {search.settled && search.q ? (
        <CatalogResults
          title="MCP Registry"
          query={query}
          empty={entries.length ? undefined : "No matching servers in MCP Registry."}
          more="Load more"
        >
          {entries.map((entry) => (
            <RegistryRow key={`${entry.name}:${entry.version}`} entry={entry} onAdd={onAdd} />
          ))}
        </CatalogResults>
      ) : null}
    </div>
  );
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
    <li className="space-y-2 [overflow-wrap:anywhere]">
      <h3 className="text-sm font-medium">{title}</h3>
      <p className="text-xs text-muted-foreground">{entry.description}</p>
      {entry.addable ? (
        <ul className="space-y-2">
          {remotes.map((remote) => (
            <li key={remote.url} className="flex flex-wrap items-center gap-3">
              <span className="min-w-0 flex-1 text-xs text-muted-foreground">{remote.url}</span>
              <Button
                size="sm"
                variant="outline"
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

type CatalogStatus = {
  error: Error | null;
  isPending: boolean;
  isFetchingNextPage: boolean;
  isFetchNextPageError: boolean;
  hasNextPage: boolean;
  refetch: () => void;
  fetchNextPage: () => void;
};

function CatalogResults({
  title,
  query,
  empty,
  more,
  children,
}: {
  title: string;
  query: CatalogStatus;
  empty?: string;
  more: string;
  children: ReactNode;
}) {
  return (
    <section className="space-y-3">
      <DirectoryHeading title={title} />
      {query.isPending ? (
        <p role="status" className="text-xs text-muted-foreground">
          Searching…
        </p>
      ) : null}
      {query.error ? (
        <Failure
          title="Could not search the catalog"
          error={query.error}
          retry={() => {
            if (query.isFetchNextPageError) query.fetchNextPage();
            else query.refetch();
          }}
        />
      ) : null}
      {empty && !query.isPending && !query.error ? (
        <p className="text-xs text-muted-foreground">{empty}</p>
      ) : null}
      {!empty ? (
        <ul role="list" className={directoryGrid}>
          {children}
        </ul>
      ) : null}
      {query.hasNextPage && !query.isFetchNextPageError ? (
        <Button
          size="sm"
          variant="outline"
          disabled={query.isFetchingNextPage}
          onClick={() => query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? "Loading…" : more}
        </Button>
      ) : null}
    </section>
  );
}
