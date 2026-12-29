import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { renderMermaid } from "../../lib/mermaid";
import { MarkdownBody } from "../markdown-body";
import { Markdown } from "./markdown-view";
import { MermaidBlock } from "./mermaid-view";

const multiColumnTable = [
  "| Surface | Mode | Notes |",
  "| --- | --- | --- |",
  "| Desktop | Centered | Keeps comfortable reading width with wide tables scrolling cleanly. |",
  "| Pad | Compact | Short column labels must never break letter by letter. |",
].join("\n");

test("chat Markdown tables reset overflow-wrap and prevent header collapse", () => {
  const html = renderToStaticMarkup(createElement(Markdown, { text: multiColumnTable }));

  expect(html).toContain("overflow-x-auto");
  expect(html).toContain('<table class="w-full text-left text-sm break-normal [overflow-wrap:normal]">');
  expect(html).toContain("whitespace-nowrap");
  expect(html).toContain("Desktop");
  expect(html).toContain("Pad");
});

test("MarkdownBody tables apply the same overflow-wrap and nowrap header protection", () => {
  const html = renderToStaticMarkup(createElement(MarkdownBody, { content: multiColumnTable }));

  expect(html).toContain("overflow-x-auto");
  expect(html).toContain('<table class="w-full text-left text-sm break-normal [overflow-wrap:normal]">');
  expect(html).toContain("whitespace-nowrap");
  expect(html).toContain("Desktop");
});

test("mermaid fenced blocks stay source code during streaming and match case-insensitively", () => {
  const source = "flowchart LR\n  A[Start] --> B[End]";

  const streamingHtml = renderToStaticMarkup(
    createElement(Markdown, {
      text: `\`\`\`mermaid\n${source}\n\`\`\``,
      streaming: true,
    }),
  );

  expect(streamingHtml).toContain('data-mermaid-state="streaming"');
  expect(streamingHtml).toContain("A[Start] --&gt; B[End]");
  expect(streamingHtml).not.toContain('aria-label="Mermaid view"');
  expect(streamingHtml).toContain(">Copy<");

  const upperHtml = renderToStaticMarkup(
    createElement(Markdown, {
      text: `\`\`\`Mermaid\n${source}\n\`\`\``,
      streaming: false,
    }),
  );

  expect(upperHtml).toContain('data-mermaid-state="rendering"');
});

test("MermaidBlock renders SVG with Diagram/Code toggle and silent fallback on syntax errors", () => {
  const source = "graph TD\n  A --> B";
  const svg = '<svg viewBox="0 0 100 40"><text>Diagram</text></svg>';

  const diagramHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: source,
      initialOutcome: { status: "ready", text: source, svg },
      initialView: "diagram",
    }),
  );

  expect(diagramHtml).toContain('data-mermaid-state="diagram"');
  expect(diagramHtml).toContain('aria-label="Mermaid view"');
  expect(diagramHtml).toContain(">Diagram<");
  expect(diagramHtml).toContain(">Code<");
  expect(diagramHtml).toContain(">Copy<");
  expect(diagramHtml).toContain("dex-mermaid overflow-x-auto");
  expect(diagramHtml).toContain("<svg");

  const codeViewHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: source,
      initialOutcome: { status: "ready", text: source, svg },
      initialView: "code",
    }),
  );

  expect(codeViewHtml).toContain('data-mermaid-state="code"');
  expect(codeViewHtml).toContain(">Wrap<");
  expect(codeViewHtml).toContain("A --&gt; B");
  expect(codeViewHtml).not.toContain("<svg viewBox");

  const errorHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: "not valid mermaid %%%%",
      initialOutcome: { status: "error", text: "not valid mermaid %%%%" },
    }),
  );

  expect(errorHtml).toContain('data-mermaid-state="error"');
  expect(errorHtml).toContain("Could not render diagram");
  expect(errorHtml).toContain("not valid mermaid %%%%");
  expect(errorHtml).not.toContain('role="alert"');
  expect(errorHtml).not.toContain('aria-label="Mermaid view"');
});

test("fenced code blocks use a single tinted frame and compact 28px header bar", () => {
  const html = renderToStaticMarkup(createElement(Markdown, { text: "```ts\nconst gap = 12;\n```" }));

  expect(html).toContain("dex-content-frame");
  expect(html).toContain("dex-content-frame-bar flex h-7");
  expect(html).toContain("dex-frame-action");
  expect(html).toContain("dex-code-pre overflow-x-auto bg-transparent");
  expect(html).not.toContain("min-h-11");
});

test("markdown h4, calibrated inline code, and streaming wrap flag", () => {
  const sample = "#### Handoff checklist\n\nSet `display: grid` on the wrapper.";
  const html = renderToStaticMarkup(createElement(Markdown, { text: sample }));

  expect(html).toContain(
    '<h4 class="mt-5 mb-1 font-sans text-dex-prose leading-snug font-semibold tracking-[-0.01em] text-foreground">',
  );
  expect(html).toContain('<code class="dex-inline-code inline rounded-md bg-muted px-1.5 py-0.5 font-mono">');
  expect(html).not.toContain('font-mono text-sm">display: grid');
  expect(html).not.toContain('data-streaming="true"');

  const streamingHtml = renderToStaticMarkup(createElement(Markdown, { text: sample, streaming: true }));
  expect(streamingHtml).toContain('data-streaming="true"');
});

test("renderMermaid safely returns ok=false without throwing on blank input or missing DOM", async () => {
  expect(await renderMermaid("   ", false)).toEqual({ ok: false });
  expect(await renderMermaid("graph TD\n  A --> B", true)).toEqual({ ok: false });
});

test("user markup stays literal beside code, links and private-use characters", () => {
  const text = [
    '<div><a href="https://fake.org">example</a></div>',
    "**first**\n**second**",
    "inline <strong>literal</strong> **限制：**这篇 &#57344; \uE001",
    "<https://example.org> <me@example.org> [x](<https://a.com/b c>) [path](/\uE000/%EE%80%81)",
    "`<i>&lt;`",
    "```unknown\n<a>&lt; &#57344; \uE000\n```",
  ].join("\n\n");

  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).toContain(
    "&lt;div&gt;&lt;a href=&quot;https://fake.org&quot;&gt;example&lt;/a&gt;&lt;/div&gt;",
  );
  expect(html).toMatch(/first<\/strong>\n<strong[^>]*>second/);
  expect(html).toContain("&lt;strong&gt;literal&lt;/strong&gt;");
  expect(html).toContain(">限制：</strong>这篇 \uE000 \uE001");
  expect(html).toContain('href="https://example.org"');
  expect(html).toContain('href="mailto:me@example.org"');
  expect(html).toContain('href="https://a.com/b%20c"');
  expect(html).toContain('href="/%EE%80%80/%EE%80%81"');
  expect(html).toContain("&lt;i&gt;&amp;lt;</code>");
  expect(html).toContain("<code>&lt;a&gt;&amp;lt; &amp;#57344; \uE000</code>");
});

test("chat and Task render GFM and filter decoded URLs before creating links and images", () => {
  const text = [
    "<div>hidden</div>",
    "- [x] ~~done~~\n- [ ] https://example.org",
    "[bad](javascript&colon;alert) ![bad](data&#58;text/plain,test) [bad](java&#x73;cript:alert)",
    "[local](/tasks/1?q=a:b) [mail](mailto:a@example.org) [remote](//example.org)",
  ].join("\n\n");

  const chat = renderToStaticMarkup(createElement(Markdown, { text }));
  const task = renderToStaticMarkup(createElement(MarkdownBody, { content: text }));

  for (const html of [chat, task]) {
    expect(html).not.toMatch(/hidden|javascript:|<img|data:text/);
    expect(html).toContain("<del>done</del>");
    expect(html).toMatch(/<input[^>]*disabled=""[^>]*checked=""/);
    expect(html).toContain('href="https://example.org"');
  }

  expect(chat).toContain('href="/tasks/1?q=a:b"');
  expect(chat).toContain('href="mailto:a@example.org"');
  expect(task.match(/href=/g)).toHaveLength(1);
});
