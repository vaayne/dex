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
      description: "Open an https:// link or a safe internal Dex route such as /board.",
    },
  },
});

export const genUICustomRules = [
  "Use plain Markdown for ordinary answers, explanations, lists, and code snippets.",
  "Use a ```spec fenced block only when structured UI genuinely helps: interactive forms, decision cards, KPI dashboards, tabbed summaries, or rich comparison tables.",
  "When publishing a reusable or persistent interactive view as an Artifact, write the JSON spec to a *.ui.json file and publish it with artifact_publish.",
  "For free-form custom pages, bespoke visualizations, Canvas/SVG demos, or standalone apps outside this component catalog, publish an *.html file with artifact_publish instead.",
  "Keep specs compact and focused: prefer one clear Card or Stack root, initialize bound form fields under /state, and bind submit Buttons to the reply action with includeState: true.",
];

export function buildGenUIPrompt(): string {
  return genUICatalog.prompt({
    mode: "inline",
    system:
      "Dex Generative UI catalog reference. Emit a ```spec fenced JSONL block in your reply only when structured interactive UI helps the user.",
    customRules: genUICustomRules,
  });
}
