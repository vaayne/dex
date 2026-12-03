import type { McpDraft } from "./mcp-declaration";

type Preset = McpDraft & { title: string; description: string };

const driveScopes = ["drive.readonly", "drive.file"];

function googlePreset(
  title: string,
  description: string,
  product: string,
  scopes: string[],
  productApi?: string,
): Preset {
  return {
    title,
    description,
    name: product === "gmail" ? "gmail" : `google-${product}`,
    url: `https://${product}mcp.googleapis.com/mcp/v1`,
    auth: "oauth-client",
    scope: scopes.map((scope) => `https://www.googleapis.com/auth/${scope}`).join(" "),
    productApi,
  };
}

export const mcpPresets: { group: string; servers: Preset[] }[] = [
  {
    group: "Work",
    servers: [
      {
        title: "Notion",
        description: "Find and edit pages and databases.",
        name: "notion",
        url: "https://mcp.notion.com/mcp",
        auth: "oauth",
      },
      {
        title: "Linear",
        description: "Track issues and projects.",
        name: "linear",
        url: "https://mcp.linear.app/mcp",
        auth: "oauth",
      },
      {
        title: "Atlassian",
        description: "Work with Jira issues and Confluence pages.",
        name: "atlassian",
        url: "https://mcp.atlassian.com/v2/mcp",
        auth: "oauth",
      },
      {
        title: "Figma",
        description: "Read design files and component details.",
        name: "figma",
        url: "https://mcp.figma.com/mcp",
        auth: "oauth",
      },
      {
        title: "Stripe",
        description: "Work with payments, customers, and billing.",
        name: "stripe",
        url: "https://mcp.stripe.com",
        auth: "oauth",
      },
      {
        title: "PayPal",
        description: "Work with payments and invoices.",
        name: "paypal",
        url: "https://mcp.paypal.com/mcp",
        auth: "oauth",
      },
    ],
  },
  {
    group: "Development",
    servers: [
      {
        title: "GitHub",
        description: "Work with repositories, issues, and pull requests.",
        name: "github",
        url: "https://api.githubcopilot.com/mcp/",
        auth: "header",
        headers: [
          {
            name: "Authorization",
            value: "",
            prefix: "Bearer ",
            secret: true,
            required: true,
            description: "Personal access token",
          },
        ],
      },
      {
        title: "Sentry",
        description: "Find and examine application errors.",
        name: "sentry",
        url: "https://mcp.sentry.dev/mcp",
        auth: "oauth",
      },
      {
        title: "Vercel",
        description: "Inspect projects and deployments.",
        name: "vercel",
        url: "https://mcp.vercel.com",
        auth: "oauth",
      },
      {
        title: "Supabase",
        description: "Work with Supabase projects and databases.",
        name: "supabase",
        url: "https://mcp.supabase.com/mcp",
        auth: "oauth",
      },
      {
        title: "Hugging Face",
        description: "Find models, datasets, and Spaces.",
        name: "hugging-face",
        url: "https://huggingface.co/mcp",
        auth: "none",
      },
    ],
  },
  {
    group: "Google Workspace",
    servers: [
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
    ],
  },
  {
    group: "Documentation",
    servers: [
      {
        title: "Context7",
        description: "Find library documentation and code examples.",
        name: "context7",
        url: "https://mcp.context7.com/mcp",
        auth: "none",
      },
      {
        title: "Cloudflare Docs",
        description: "Search Cloudflare product documentation.",
        name: "cloudflare-docs",
        url: "https://docs.mcp.cloudflare.com/mcp",
        auth: "none",
      },
      {
        title: "DeepWiki",
        description: "Read documentation for public GitHub repositories.",
        name: "deepwiki",
        url: "https://mcp.deepwiki.com/mcp",
        auth: "none",
      },
    ],
  },
];
