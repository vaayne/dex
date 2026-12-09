import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { buildGenUIPrompt } from "../src/lib/genui/catalog.ts";

const specTarget = "internal/session/genui_prompt_gen.txt";
const htmlTarget = "internal/session/genui_html_gen.txt";
const themePath = "apps/web/theme/dex-teapot.json";

const htmlThemeKeys = [
  "background",
  "foreground",
  "card",
  "primary",
  "primary-foreground",
  "secondary",
  "muted",
  "muted-foreground",
  "border",
  "green",
  "orange",
  "red",
  "chart-1",
  "chart-2",
  "chart-3",
  "chart-4",
];

function formatCssVars(vars, indent) {
  return htmlThemeKeys
    .flatMap((key) => {
      const value = vars[key];

      return value ? [`${indent}--${key}: ${value};`] : [];
    })
    .join("\n");
}

function buildHtmlArtifactGuide() {
  const theme = JSON.parse(readFileSync(themePath, "utf8"));
  const lightVars = formatCssVars(theme.cssVars.light, "  ");
  const darkVars = formatCssVars(theme.cssVars.dark, "    ");

  return [
    "# Dex HTML Artifacts Guide (Track 2: Standalone Pages and Custom Visualizations)",
    "",
    'Use an *.html Artifact (published with artifact_publish) when a page needs custom Canvas/SVG charts, free-form layout, bespoke animations, or standalone client-side tooling outside the json-render catalog. Prefer ```spec or *.ui.json (call genui_catalog with track "spec") when the view fits the catalog, needs reply actions back to the conversation, or needs inline preview on native macOS and iOS.',
    "",
    "## Hard Sandbox Rules (artifactCSP)",
    "- Dex serves HTML Artifacts with `Content-Security-Policy: sandbox allow-scripts; connect-src 'none'; form-action 'none'` and `X-Content-Type-Options: nosniff`.",
    '- Write one self-contained HTML file with inline `<style>` and `<script>` and `<meta name="viewport" content="width=device-width, initial-scale=1">`.',
    "- Do not call `fetch()`, `XMLHttpRequest`, `WebSocket`, or submit `<form>` (all blocked by `connect-src 'none'` and `form-action 'none'`). Embed all data directly in `<script>`.",
    "- Do not depend on external CDN scripts, stylesheets, or web fonts for core layout or functionality.",
    "- On Dex Web, HTML Artifacts render live inside a sandboxed iframe with Source toggle and Open in new tab. On native macOS and iOS, HTML Artifacts never run inside the host WebView; users open them via Quick Look, Save, or Source view.",
    "",
    "## Dex Teapot Precision Starter Tokens",
    "Reuse these Dex theme tokens (warm paper surface, hairline borders, terracotta accent, tabular numerals, system typography) so HTML Artifacts feel native to Dex in light and dark mode:",
    "",
    "```css",
    ":root {",
    lightVars,
    "  --radius: 10px;",
    '  --font-sans: -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Noto Sans SC", "Segoe UI", sans-serif;',
    "  --font-mono: ui-monospace, SFMono-Regular, Menlo, monospace;",
    "  color-scheme: light;",
    "}",
    "@media (prefers-color-scheme: dark) {",
    "  :root {",
    darkVars,
    "    color-scheme: dark;",
    "  }",
    "}",
    "body {",
    "  margin: 0;",
    "  background: var(--background);",
    "  color: var(--foreground);",
    "  font: 14px/1.5 var(--font-sans);",
    "}",
    "```",
  ].join("\n");
}

const files = [
  { target: specTarget, output: `${buildGenUIPrompt().trim()}\n` },
  { target: htmlTarget, output: `${buildHtmlArtifactGuide().trim()}\n` },
];

const check = process.argv.includes("--check");

if (check) {
  for (const { target, output } of files) {
    let current = "";

    try {
      current = readFileSync(target, "utf8");
    } catch {
      console.error(`genui drift: missing ${target}; run mise run generate:genui`);
      process.exit(1);
    }

    if (current !== output) {
      console.error(`genui drift: ${target} is out of date; run mise run generate:genui`);
      process.exit(1);
    }
  }
} else {
  for (const { target, output } of files) {
    mkdirSync(dirname(target), { recursive: true });
    writeFileSync(target, output);
  }
}
