import { defineCatalog } from "@json-render/core";
import { schema } from "@json-render/react/schema";
import { z } from "zod";

export const genUICatalog = defineCatalog(schema, {
  components: {
    Card: {
      props: z.object({
        title: z.string().nullable().optional(),
        description: z.string().nullable().optional(),
      }),
      slots: ["default"],
      description: "Rounded container card with optional title and description.",
    },
    Stack: {
      props: z.object({
        direction: z.enum(["vertical", "horizontal"]).nullable().optional(),
        gap: z.enum(["sm", "md", "lg"]).nullable().optional(),
        align: z.enum(["start", "center", "end", "stretch"]).nullable().optional(),
        wrap: z.boolean().nullable().optional(),
      }),
      slots: ["default"],
      description: "Flex layout container for arranging child elements vertically or horizontally.",
    },
    Grid: {
      props: z.object({
        columns: z
          .union([z.literal(1), z.literal(2), z.literal(3), z.literal(4)])
          .nullable()
          .optional(),
        gap: z.enum(["sm", "md", "lg"]).nullable().optional(),
      }),
      slots: ["default"],
      description: "Responsive multi-column grid layout (collapses cleanly on mobile).",
    },
    Tabs: {
      props: z.object({
        defaultValue: z.string().nullable().optional(),
        value: z.string().nullable().optional(),
        tabs: z.array(
          z.object({
            value: z.string(),
            label: z.string(),
          }),
        ),
      }),
      slots: ["default"],
      description: "Tabbed container. Pair with TabPanel children whose value matches each tab.",
    },
    TabPanel: {
      props: z.object({
        value: z.string(),
      }),
      slots: ["default"],
      description: "Content pane shown when its parent Tabs active value matches.",
    },
    Separator: {
      props: z.object({}),
      description: "Horizontal divider line.",
    },
    Heading: {
      props: z.object({
        text: z.string(),
        level: z.enum(["h2", "h3", "h4"]).nullable().optional(),
      }),
      description: "Section heading.",
    },
    Text: {
      props: z.object({
        text: z.string(),
        tone: z.enum(["default", "muted", "success", "warning", "danger"]).nullable().optional(),
      }),
      description: "Paragraph or inline body text.",
    },
    Badge: {
      props: z.object({
        label: z.string(),
        tone: z
          .enum(["default", "secondary", "outline", "success", "warning", "danger"])
          .nullable()
          .optional(),
      }),
      description: "Compact status pill or label.",
    },
    Metric: {
      props: z.object({
        label: z.string(),
        value: z.string(),
        detail: z.string().nullable().optional(),
        tone: z.enum(["default", "success", "warning", "danger"]).nullable().optional(),
      }),
      description: "Key-value KPI metric tile with optional trend or detail line.",
    },
    Table: {
      props: z.object({
        columns: z.array(
          z.object({
            key: z.string(),
            label: z.string(),
            align: z.enum(["left", "right"]).nullable().optional(),
          }),
        ),
        rows: z.array(z.record(z.string(), z.union([z.string(), z.number(), z.boolean(), z.null()]))),
        caption: z.string().nullable().optional(),
      }),
      description: "Structured data table with typed columns and rows.",
    },
    Alert: {
      props: z.object({
        title: z.string().nullable().optional(),
        description: z.string(),
        tone: z.enum(["info", "success", "warning", "danger"]).nullable().optional(),
      }),
      description: "Highlighted callout banner for notices, warnings, or status summaries.",
    },
    Button: {
      props: z.object({
        label: z.string(),
        variant: z.enum(["primary", "secondary", "outline", "ghost", "destructive"]).nullable().optional(),
        disabled: z.boolean().nullable().optional(),
      }),
      events: ["press"],
      description:
        "Clickable action button. Bind its 'press' event to an action such as reply, copy, or open_url.",
    },
    Input: {
      props: z.object({
        label: z.string(),
        value: z.string().nullable().optional(),
        placeholder: z.string().nullable().optional(),
        type: z.enum(["text", "number", "email", "url"]).nullable().optional(),
        hint: z.string().nullable().optional(),
      }),
      events: ["change"],
      description: 'Single-line text input. Use { "$bindState": "/field" } on value for form state.',
    },
    Textarea: {
      props: z.object({
        label: z.string(),
        value: z.string().nullable().optional(),
        placeholder: z.string().nullable().optional(),
        rows: z.number().int().min(2).max(12).nullable().optional(),
        hint: z.string().nullable().optional(),
      }),
      events: ["change"],
      description: 'Multi-line text input. Use { "$bindState": "/field" } on value for form state.',
    },
    Select: {
      props: z.object({
        label: z.string(),
        value: z.string().nullable().optional(),
        options: z.array(
          z.object({
            value: z.string(),
            label: z.string(),
          }),
        ),
        placeholder: z.string().nullable().optional(),
        hint: z.string().nullable().optional(),
      }),
      events: ["change"],
      description: 'Dropdown select input. Use { "$bindState": "/field" } on value for form state.',
    },
    Switch: {
      props: z.object({
        label: z.string(),
        checked: z.boolean().nullable().optional(),
        description: z.string().nullable().optional(),
      }),
      events: ["change"],
      description: 'Boolean toggle switch. Use { "$bindState": "/flag" } on checked for form state.',
    },
  },
  actions: {
    reply: {
      params: z.object({
        message: z.string(),
        includeState: z.boolean().nullable().optional(),
      }),
      description:
        "Send a user reply back to this conversation. Set includeState: true on form submit buttons to append bound form values.",
    },
    copy: {
      params: z.object({
        text: z.string(),
      }),
      description: "Copy text to the user's clipboard.",
    },
    open_url: {
      params: z.object({
        url: z.string(),
      }),
      description: "Open an HTTP or HTTPS link or a safe internal Dex route such as /board.",
    },
  },
});

export function buildGenUIPrompt(): string {
  const catalog = genUICatalog.prompt({
    mode: "inline",
    system: "Use JSON Patch for inline UI in a Dex chat.",
    customRules: [
      "Use one compact Card or Stack root. Initialize form fields under /state.",
      "For feedback in a writable chat, bind submit to reply with includeState: true.",
    ],
  });

  // json-render assumes a prototype. Replace its sample requirements for factual answers.
  const reference = catalog
    // Only Button emits press. Dex has no loadCities action for the cascading Select example.
    .replace(
      /^  \{"type":"Card","props":\{\},"on":\{"press":.*$/m,
      '  {"type":"Button","props":{"label":"Send feedback"},"on":{"press":{"action":"reply","params":{"message":"Feedback","includeState":true}}},"children":[]}',
    )
    .replace('Example: A Card with on: { "press"', 'Example: A Button with on: { "press"')
    .replace(/^Example \(cascading select .*\n.*loadCities.*\n\n/m, "")
    .replace(/^Include realistic sample data.*$/m, "Use only data supported by the sources.")
    .replace(/When the user asks for a UI that displays data.*$/m, "Report an empty result in Markdown.")
    .replace(
      /Always include realistic, professional-looking sample data.*$/m,
      "Report a failed query or missing metric as unavailable, never as zero. Use labeled examples only on explicit request.",
    );

  return [
    "# Generative UI",
    "",
    "In Dex chat (including Child), proactively prefer GenUI and use `spec` when it presents the answer better, even if the user did not ask for it; do not limit it to preset categories. Component hints: Card, Stack, Heading, Text, Tabs, Table, Alert, Grid, and stateful Input/Select/Switch with visible for technical explanations, architecture comparisons, or conditional/state changes. Simple answers and copyable content can stay Markdown when that fits better. Read this reference on demand before using `spec`; respect explicit user format requests and use Markdown in external messaging apps.",
    "",
    "Use `ask_user` for blocking decisions only when this input permits questions. Never ask during Automation runs.",
    "",
    "## Inline and saved views",
    "",
    "Use the inline format below in chat. For a saved view, publish a complete JSON object",
    "with root, elements and optional state as `*.ui.json`. Do not save patch lines.",
    "For a custom page outside this catalog, publish a self-contained HTML Artifact.",
    "",
    "Only an active writable chat can send a reply after streaming ends. Artifact previews",
    "cannot submit replies. Copy needs clipboard access. Use open_url for HTTP(S) or",
    "internal routes such as /board. Use Markdown links for Artifact URLs.",
    "",
    "````text",
    reference,
    "````",
  ].join("\n");
}
