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
  tags: string[];
  desc: string;
  desc_zh?: string;
  setupHint?: string;
  setupHint_zh?: string;
};

const apiKeyDescriptions = new Map<string, string>([
  ["github", "Personal access token"],
  ["tavily", "Tavily API key"],
]);

const dexSetupHints = new Map<string, string>([
  [
    "github",
    "Use a GitHub Personal Access Token, or switch to Browser OAuth with a pre-registered GitHub OAuth app in Advanced options.",
  ],
  ["tavily", "Use a Tavily API key (tvly-...)."],
  ["huggingface", "Use Browser OAuth, or switch to HTTP headers with an Authorization Bearer token."],
]);

function buildSearchText(parts: (string | undefined)[]): string {
  const words: string[] = [];

  for (const part of parts) {
    const trimmed = part?.trim();

    if (trimmed) words.push(trimmed.toLowerCase());
  }

  return words.join(" ");
}

function catalogPreset(entry: CatalogEntry): McpPreset {
  const base = {
    title: entry.name,
    description: entry.desc,
    name: entry.id,
    url: entry.url,
    docsUrl: entry.docsUrl,
    setupHint: dexSetupHints.get(entry.id) ?? entry.setupHint,
    searchText: buildSearchText([
      entry.name,
      entry.id,
      entry.desc,
      entry.name_zh,
      entry.desc_zh,
      entry.vendor,
      entry.vendor_zh,
      ...entry.tags,
    ]),
  };

  if (entry.auth === "none") return { ...base, auth: "none" };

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
          description: apiKeyDescriptions.get(entry.id) ?? "API key",
        },
      ],
    };
  }

  return { ...base, auth: "oauth" };
}

const driveScopes = ["drive.readonly", "drive.file"];

function googlePreset(
  title: string,
  description: string,
  product: string,
  scopes: string[],
  productApi?: string,
): McpPreset {
  const name = product === "gmail" ? "gmail" : `google-${product}`;

  return {
    title,
    description,
    name,
    url: `https://${product}mcp.googleapis.com/mcp/v1`,
    auth: "oauth-client",
    scope: scopes.map((scope) => `https://www.googleapis.com/auth/${scope}`).join(" "),
    productApi,
    searchText: buildSearchText([title, name, description, "google", "workspace"]),
  };
}

const googleWorkspaceServers: McpPreset[] = [
  googlePreset(
    "Gmail",
    "Find, draft, and organize email.",
    "gmail",
    ["gmail.readonly", "gmail.compose", "gmail.modify"],
    "gmail.googleapis.com",
  ),
  googlePreset(
    "Google Drive",
    "Find and manage files in Drive.",
    "drive",
    driveScopes,
    "drive.googleapis.com",
  ),
  googlePreset(
    "Google Docs",
    "Read and edit documents.",
    "docs",
    [...driveScopes, "documents.readonly", "documents"],
    "docs.googleapis.com",
  ),
  googlePreset(
    "Google Sheets",
    "Read and edit spreadsheets.",
    "sheets",
    [...driveScopes, "spreadsheets.readonly", "spreadsheets"],
    "sheets.googleapis.com",
  ),
  googlePreset(
    "Google Slides",
    "Read and edit presentations.",
    "slides",
    [...driveScopes, "presentations.readonly", "presentations"],
    "slides.googleapis.com",
  ),
  googlePreset(
    "Google Calendar",
    "Check availability and manage events.",
    "calendar",
    [
      "calendar.calendarlist.readonly",
      "calendar.events.freebusy",
      "calendar.events.readonly",
      "calendar.events",
    ],
    "calendar-json.googleapis.com",
  ),
  googlePreset(
    "Google Chat",
    "Read spaces and send messages.",
    "chat",
    [
      "chat.spaces.readonly",
      "chat.memberships.readonly",
      "chat.messages.readonly",
      "chat.messages.create",
      "chat.users.readstate",
      "chat.users.spacesettings",
    ],
    "chat.googleapis.com",
  ),
  googlePreset("Google Tasks", "Read and manage task lists.", "tasks", ["tasks.readonly", "tasks"]),
];

const cloudflareDocsPreset: McpPreset = {
  title: "Cloudflare Docs",
  description: "Search Cloudflare product documentation.",
  name: "cloudflare-docs",
  url: "https://docs.mcp.cloudflare.com/mcp",
  auth: "none",
  docsUrl: "https://developers.cloudflare.com/agents/model-context-protocol/mcp-servers-for-cloudflare/",
  searchText: buildSearchText([
    "Cloudflare Docs",
    "cloudflare-docs",
    "Search Cloudflare product documentation.",
    "docs",
    "workers",
    "edge",
  ]),
};

function catalogGroup(category: string): McpPreset[] {
  const presets: McpPreset[] = [];

  for (const entry of marketCatalog) {
    if (entry.category === category) presets.push(catalogPreset(entry));
  }

  return presets;
}

const docsSearchServers = catalogGroup("docs_search");
const context7Index = docsSearchServers.findIndex((preset) => preset.name === "context7");

if (context7Index >= 0) {
  docsSearchServers.splice(context7Index + 1, 0, cloudflareDocsPreset);
} else {
  docsSearchServers.unshift(cloudflareDocsPreset);
}

export const mcpPresets: { group: string; servers: McpPreset[] }[] = [
  { group: "Work", servers: catalogGroup("productivity") },
  { group: "Development", servers: catalogGroup("developer") },
  { group: "Google Workspace", servers: googleWorkspaceServers },
  { group: "Docs & Search", servers: docsSearchServers },
  { group: "Design & Business", servers: catalogGroup("design_business") },
  { group: "Finance & Legal", servers: catalogGroup("finance_legal") },
  { group: "Enterprise", servers: catalogGroup("enterprise") },
];

export function matchMcpPreset(preset: McpPreset, query: string): boolean {
  const trimmed = query.trim().toLowerCase();

  if (!trimmed) return true;

  const tokens = trimmed.split(/\s+/);

  return tokens.every((token) => preset.searchText.includes(token));
}
