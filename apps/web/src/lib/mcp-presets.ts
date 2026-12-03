import type { McpDraft } from "./mcp-declaration";
import marketCatalog from "./mcp-market-catalog.json";

export type McpPreset = McpDraft & {
  title: string;
  description: string;
  searchText: string;
};

type CatalogEntry = {
  id: string;
  name: string;
  name_zh?: string;
  vendor?: string;
  vendor_zh?: string;
  category: string;
  url: string;
  docsUrl?: string;
  auth?: string;
  tokenLabel?: string;
  scope?: string;
  productApi?: string;
  tags: string[];
  desc: string;
  desc_zh?: string;
  setupHint?: string;
  setupHint_zh?: string;
};

const groupOrder: readonly (readonly [category: string, label: string])[] = [
  ["productivity", "Work"],
  ["developer", "Development"],
  ["google_workspace", "Google Workspace"],
  ["docs_search", "Docs & Search"],
  ["design_business", "Design & Business"],
  ["finance_legal", "Finance & Legal"],
  ["enterprise", "Enterprise"],
];

function toPreset(entry: CatalogEntry): McpPreset {
  const searchText = [
    entry.name,
    entry.id,
    entry.desc,
    entry.name_zh,
    entry.desc_zh,
    entry.vendor,
    entry.vendor_zh,
    ...entry.tags,
  ]
    .filter((part): part is string => !!part)
    .join(" ")
    .toLowerCase();

  const base = {
    title: entry.name,
    description: entry.desc,
    name: entry.id,
    url: entry.url,
    docsUrl: entry.docsUrl,
    setupHint: entry.setupHint,
    searchText,
  };

  if (entry.auth === "none") return { ...base, auth: "none" };

  if (entry.auth === "oauth-client") {
    return { ...base, auth: "oauth-client", scope: entry.scope ?? "", productApi: entry.productApi };
  }

  if (entry.auth === "api_key") {
    return {
      ...base,
      auth: "header",
      headers: [
        {
          name: "Authorization",
          value: "",
          prefix: "Bearer ",
          secret: true,
          required: true,
          description: entry.tokenLabel ?? "API key",
        },
      ],
    };
  }

  return { ...base, auth: "oauth" };
}

const byCategory = new Map<string, McpPreset[]>();

for (const entry of marketCatalog) {
  const list = byCategory.get(entry.category);

  if (list) list.push(toPreset(entry));
  else byCategory.set(entry.category, [toPreset(entry)]);
}

export const mcpPresets: { group: string; servers: McpPreset[] }[] = groupOrder.flatMap(
  ([category, group]) => {
    const servers = byCategory.get(category);

    return servers?.length ? [{ group, servers }] : [];
  },
);

export function matchMcpPreset(preset: McpPreset, query: string): boolean {
  const trimmed = query.trim().toLowerCase();

  if (!trimmed) return true;

  return trimmed.split(/\s+/).every((token) => preset.searchText.includes(token));
}
