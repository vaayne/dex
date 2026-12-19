import type { McpDraft, McpHeaderDraft } from "./mcp-declaration";
import catalog from "./mcp-presets.json";

export type McpPreset = McpDraft & {
  title: string;
  description: string;
  searchText: string;
};

type PresetHeader = Omit<McpHeaderDraft, "value"> & { value?: string };

type PresetEntry = {
  name: string;
  title: string;
  icon?: string;
  description: string;
  url: string;
  auth?: string;
  headers?: readonly PresetHeader[];
  scope?: string;
  productApi?: string;
  docsUrl?: string;
  setupHint?: string;
  setupHintZh?: string;
  titleZh?: string;
  descriptionZh?: string;
  vendor?: string;
  vendorZh?: string;
  tags?: readonly string[];
};

function toPreset(entry: PresetEntry): McpPreset {
  const searchText = [
    entry.title,
    entry.name,
    entry.description,
    entry.titleZh,
    entry.descriptionZh,
    entry.vendor,
    entry.vendorZh,
    ...(entry.tags ?? []),
  ]
    .filter((part): part is string => !!part)
    .join(" ")
    .toLowerCase();

  const base = {
    name: entry.name,
    title: entry.title,
    description: entry.description,
    url: entry.url,
    docsUrl: entry.docsUrl,
    setupHint: entry.setupHint,
    searchText,
  };

  if (entry.auth === "none") return { ...base, auth: "none" };

  if (entry.auth === "oauth-client") {
    return { ...base, auth: "oauth-client", scope: entry.scope ?? "", productApi: entry.productApi };
  }

  if (entry.auth === "header") {
    return {
      ...base,
      auth: "header",
      headers: entry.headers?.map((header) => ({ ...header, value: header.value ?? "" })),
    };
  }

  return { ...base, auth: "oauth" };
}

export const mcpPresets: { group: string; servers: McpPreset[] }[] = catalog.groups.map(
  ({ group, servers }) => ({
    group,
    servers: servers.map(toPreset),
  }),
);

const iconPaths = new Map(Object.entries(catalog.icons));
const iconColors = new Map(Object.entries(catalog.colors ?? {}));

// The icon stays outside McpPreset, so the add dialog and the saved server do not receive it.
const presetIcons = new Map(
  catalog.groups.flatMap(({ servers }) =>
    servers.flatMap((entry: PresetEntry): [string, { path: string; color?: string }][] => {
      const path = entry.icon ? iconPaths.get(entry.icon) : undefined;

      return path ? [[entry.name, { path, color: iconColors.get(entry.icon ?? "") }]] : [];
    }),
  ),
);

/** Returns the SVG path (24 by 24 view box) of the product icon of a preset, if it has one. */
export function mcpPresetIcon(preset: McpPreset): { path: string; color?: string } | undefined {
  return presetIcons.get(preset.name);
}

export function matchMcpPreset(preset: McpPreset, query: string): boolean {
  const trimmed = query.trim().toLowerCase();

  if (!trimmed) return true;

  return trimmed.split(/\s+/).every((token) => preset.searchText.includes(token));
}
