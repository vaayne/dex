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
import { Input } from "../components/form";
import { Button } from "../components/ui/button";
import { type McpDraft, requiresVault } from "../lib/mcp-declaration";
import { matchMcpPreset, mcpPresets } from "../lib/mcp-presets";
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

const directoryGrid = "grid grid-cols-1 gap-x-10 gap-y-4 md:grid-cols-2";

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
      <h2 ref={heading} tabIndex={heading ? -1 : undefined} className="text-base font-semibold outline-none">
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
        className="rounded-md pl-9 focus-visible:ring-1 focus-visible:ring-ring"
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

// Preset ID to an icon in apps/assets/mcp-presets/. See its README for the source and the rules.
const presetIcons = new Map([
  ["notion", "notion"],
  ["atlassian", "atlassian"],
  ["asana", "asana"],
  ["intercom", "intercom"],
  ["github", "github"],
  ["linear", "linear"],
  ["sentry", "sentry"],
  ["vercel", "vercel"],
  ["cloudflare", "cloudflare"],
  ["cloudflare-docs", "cloudflare"],
  ["supabase", "supabase"],
  ["neon", "neon"],
  ["gmail", "gmail"],
  ["google-drive", "googledrive"],
  ["google-docs", "googledocs"],
  ["google-sheets", "googlesheets"],
  ["google-slides", "googleslides"],
  ["google-calendar", "googlecalendar"],
  ["google-chat", "googlechat"],
  ["google-tasks", "googletasks"],
  ["huggingface", "huggingface"],
  ["figma", "figma"],
  ["stripe", "stripe"],
  ["paypal", "paypal"],
]);

function PresetIcon({ name, title }: { name: string; title: string }) {
  const icon = presetIcons.get(name);

  if (!icon) return title[0];

  // The mask paints the one-color icon in the text color of the tile, for each theme.
  return (
    <span
      className="size-5 bg-current"
      style={{ mask: `url(/assets/mcp-presets/${icon}.svg) center / contain no-repeat` }}
    />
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

  const entries = query.data?.pages.flatMap((page) => page.servers) ?? [];
  const terms = search.text.trim().toLowerCase();
  const preview = filter === "All" && !terms;

  const groups = mcpPresets.flatMap(({ group, servers: presets }) => {
    if (!terms && filter !== "All" && filter !== group) return [];

    const matches = presets.filter((preset) => matchMcpPreset(preset, terms));

    return matches.length ? [{ group, matches }] : [];
  });

  return (
    <div className="space-y-6">
      <DirectoryHeading title="MCP servers" heading={heading} count={servers?.length} />
      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="md:w-60 md:shrink-0">
          <CatalogSearch
            id="mcp-catalog-search"
            label="Search MCP Registry"
            placeholder="Search presets and registry"
            search={search}
          />
        </div>
        <div role="group" aria-label="MCP server categories" className="flex min-w-0 gap-1 overflow-x-auto">
          {mcpFilters.map((category) => (
            <Button
              key={category}
              size="sm"
              variant="ghost"
              aria-pressed={filter === category}
              className="text-muted-foreground aria-pressed:bg-accent aria-pressed:text-foreground"
              onClick={() => setFilter(category)}
            >
              {category}
              {category === "Configured" && servers?.length ? ` (${servers.length})` : ""}
            </Button>
          ))}
        </div>
      </div>
      {filter === "All" || filter === "Configured" ? (
        servers?.length ? (
          <ul role="list" className={directoryGrid}>
            {servers.map((server) => (
              <ServerRow key={server.name} server={server} className="p-0" />
            ))}
          </ul>
        ) : filter === "Configured" && servers ? (
          <p className="text-sm text-muted-foreground">No shared MCP servers yet.</p>
        ) : null
      ) : null}
      {groups.length ? (
        <section className="space-y-5" aria-label="Official presets">
          {terms ? <DirectoryHeading title="Official presets" /> : null}
          {groups.map(({ group, matches }) => (
            <div key={group} className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <h3
                  id={categoryHeadingId(group)}
                  tabIndex={-1}
                  className="text-sm font-medium text-muted-foreground"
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
                  <li key={preset.name} className="flex min-w-0 items-center gap-3">
                    <span className={cn(iconTile, "font-mono text-sm font-medium")} aria-hidden>
                      <PresetIcon name={preset.name} title={preset.title} />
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
                    <Button
                      size="sm"
                      variant="outline"
                      aria-label={`Add ${preset.title}`}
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
          more="Load more MCP servers"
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
